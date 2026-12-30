// Package process starts a command and carries its output without altering it: here, to where
// trun's was going; in a job from another machine, to the connection with it.
package process

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"trun/core/proc"
	"trun/core/text"
)

// Terminal says which streams of whoever launches are a terminal, and its size.
type Terminal struct {
	Input    bool   `json:"input,omitempty"`
	Output   bool   `json:"output,omitempty"`
	Error    bool   `json:"error,omitempty"`
	Together bool   `json:"together,omitempty"` // output and error go to the same place
	Rows     uint16 `json:"rows,omitempty"`
	Columns  uint16 `json:"columns,omitempty"`
}

// MyTerminal describes the streams of this process.
func MyTerminal() Terminal {
	t := Terminal{Input: IsTTY(os.Stdin) && inForeground(os.Stdin), Output: IsTTY(os.Stdout), Error: IsTTY(os.Stderr), Together: sameTarget(os.Stdout, os.Stderr)}
	t.measure()
	return t
}

func (t *Terminal) measure() {
	f := os.Stdout
	if !t.Output {
		f = os.Stderr
	}
	if t.Output || t.Error {
		if w, err := pty.GetsizeFull(f); err == nil {
			t.Rows, t.Columns = w.Rows, w.Cols
		}
	}
}

// OnChange reports every change in the size of the terminal.
func (t Terminal) OnChange(f func(rows, columns uint16)) {
	if !t.Output && !t.Error {
		return
	}
	changedCh := make(chan os.Signal, 1)
	signal.Notify(changedCh, syscall.SIGWINCH)
	go func() {
		for range changedCh {
			t.measure()
			f(t.Rows, t.Columns)
		}
	}()
}

// RawMode lets the terminal send every key, Ctrl-C included, to the command.
func RawMode() (restore func()) {
	old, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return func() {}
	}
	var once sync.Once
	return func() { once.Do(func() { _ = term.Restore(int(os.Stdin.Fd()), old) }) }
}

// Keys leaves a terminal giving each key as it is pressed, for a question or a menu. It is left as it
// was with what it returns, and also if a signal ends trun meanwhile. atEnd, if any, is done in both
// cases.
func Keys(f *os.File, atEnd func()) (restore func(), err error) {
	old, err := term.MakeRaw(int(f.Fd()))
	if err != nil {
		return nil, err
	}
	killed, done := make(chan os.Signal, 1), make(chan struct{})
	signal.Notify(killed, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	var once sync.Once
	restore = func() {
		once.Do(func() {
			if atEnd != nil {
				atEnd()
			}
			_ = term.Restore(int(f.Fd()), old)
			signal.Stop(killed) // after restoring: a second signal would end it halfway
			close(done)
		})
	}
	go func() {
		select {
		case s := <-killed:
			restore()
			signal.Reset(s)
			_ = syscall.Kill(os.Getpid(), s.(syscall.Signal))
		case <-done:
		}
	}()
	return restore, nil
}

// Options of a command.
type Options struct {
	Argv, Env []string
	Dir       string
	Terminal  Terminal
	Output    io.Writer
	Error     io.Writer
	// Inherited is the input of this process, if the command receives it as is. Without it, on a
	// terminal it is written with Keys and, if not, the command receives nothing.
	Inherited *os.File
}

// Process is the running command.
type Process struct {
	Cmd    *exec.Cmd
	End    chan struct{}
	copies []*mirror
	ptmx   *os.File // terminal of the command, if it has one
	samePG bool     // it shares a group with trun: the terminal already sends it Ctrl-C
	state  syscall.WaitStatus
	meter  proc.Meter
	began  time.Time
	lasted time.Duration
}

// lookEvery is how often what the command and its descendants use is looked at.
const lookEvery = 5 * time.Second

// Used is what an execution took. Zero is what could not be measured.
type Used struct {
	CPUMS int64 `json:"cpu_ms,omitempty"`
	RAMMB int64 `json:"ram_mb,omitempty"` // the most the whole tree took at once
	RanMS int64 `json:"ran_ms,omitempty"` // the command alone, without what trun does before and after
}

// Add joins two executions of the same job. How long each one ran is not added up.
func (u *Used) Add(o Used) { u.CPUMS, u.RAMMB = u.CPUMS+o.CPUMS, max(u.RAMMB, o.RAMMB) }

func (p *Process) measure() {
	t := time.NewTicker(lookEvery)
	defer t.Stop()
	for {
		select {
		case <-p.End:
			return
		case <-t.C:
			p.meter.Look(p.Cmd.Process.Pid)
		}
	}
}

// Used is what it took, once it has ended. The system does not count the children of what is cut
// short, and what is seen of the tree misses what lives between two looks: the larger one is
// closer (0005, R-6).
func (p *Process) Used() Used {
	cpu, ram := p.meter.Total()
	if s := p.Cmd.ProcessState; s != nil {
		cpu = max(cpu, s.UserTime()+s.SystemTime())
	}
	return Used{CPUMS: int64((cpu + time.Millisecond - 1) / time.Millisecond), RAMMB: (ram + 1<<20 - 1) >> 20, RanMS: p.lasted.Milliseconds()}
}

// Terminate ends the command and all its descendants, once what they have used is noted.
func (p *Process) Terminate(grace time.Duration) {
	p.meter.Look(p.Cmd.Process.Pid)
	proc.Terminate(p.Cmd.Process.Pid, grace)
}

type mirror struct {
	doneCh   chan struct{}
	reading  atomic.Bool
	lastByte atomic.Int64
}

// Spawn starts the command keeping what it sees: if trun's output is a terminal, so is its own;
// and if output and error go to the same place, they share a single stream so that they do not
// get out of order.
func Spawn(o Options) (*Process, error) {
	t := o.Terminal
	p := &Process{Cmd: exec.Command(o.Argv[0], o.Argv[1:]...), End: make(chan struct{})}
	p.Cmd.Env, p.Cmd.Dir = o.Env, o.Dir
	if r := Find(o.Argv[0], o.Dir, o.Env); r != "" { // with the PATH of the command, not trun's
		p.Cmd.Path, p.Cmd.Err = r, nil
	}
	if o.Inherited != nil {
		p.Cmd.Stdin = o.Inherited
	}
	var shut []*os.File
	defer func() {
		for _, f := range shut {
			f.Close()
		}
	}()

	switch {
	case t.Output || t.Error:
		ptmx, tty, err := pty.Open()
		if err != nil {
			return nil, err
		}
		shut = append(shut, tty)
		p.ptmx = ptmx
		p.Size(t.Rows, t.Columns)
		visible, ctty := o.Output, 1
		if t.Output {
			p.Cmd.Stdout = tty
		} else {
			visible, ctty = o.Error, 2
		}
		if t.Error {
			p.Cmd.Stderr = tty
		}
		if t.Input {
			p.Cmd.Stdin, ctty = tty, 0
		}
		p.Cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: ctty}
		p.copyFrom(ptmx, visible)
	case t.Input && o.Inherited != nil:
		p.samePG = true
	default:
		p.Cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}

	pipe := func(target io.Writer) (*os.File, error) {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		shut = append(shut, w)
		p.copyFrom(r, target)
		return w, nil
	}
	if !t.Output {
		w, err := pipe(o.Output)
		if err != nil {
			return nil, err
		}
		p.Cmd.Stdout = w
		if !t.Error && t.Together {
			p.Cmd.Stderr = w
		}
	}
	if p.Cmd.Stderr == nil {
		w, err := pipe(o.Error)
		if err != nil {
			return nil, err
		}
		p.Cmd.Stderr = w
	}

	p.began = time.Now()
	if err := p.Cmd.Start(); err != nil {
		return nil, err
	}
	go p.measure()
	go func() {
		_ = p.Cmd.Wait()
		p.lasted = time.Since(p.began)
		p.state, _ = p.Cmd.ProcessState.Sys().(syscall.WaitStatus)
		p.drain()
		close(p.End)
	}()
	return p, nil
}

// Find looks for a program with the PATH of an environment. Empty if it is not there.
func Find(prog, dir string, env []string) string {
	holds := func(f string) bool {
		st, err := os.Stat(f)
		return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
	}
	if strings.Contains(prog, "/") {
		if f := prog; filepath.IsAbs(f) && holds(f) || holds(filepath.Join(dir, f)) {
			return f
		}
		return ""
	}
	for _, d := range filepath.SplitList(ValueOf(env, "PATH")) {
		if f := filepath.Join(d, prog); filepath.IsAbs(d) && holds(f) {
			return f
		}
	}
	return ""
}

// ValueOf a variable in an environment: the last time it appears wins.
func ValueOf(env []string, n string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], n+"="); ok {
			return v
		}
	}
	return ""
}

// Size sets the size of the command's terminal.
func (p *Process) Size(rows, columns uint16) {
	if p.ptmx != nil && rows > 0 {
		_ = pty.Setsize(p.ptmx, &pty.Winsize{Rows: rows, Cols: columns})
	}
}

// Keys writes to the command's terminal.
func (p *Process) Keys(b []byte) {
	if p.ptmx != nil {
		_, _ = p.ptmx.Write(b)
	}
}

func (p *Process) copyFrom(from io.ReadCloser, a io.Writer) {
	c := &mirror{doneCh: make(chan struct{})}
	p.copies = append(p.copies, c)
	go func() {
		defer close(c.doneCh)
		defer from.Close() // if nobody reads any more, the command gets SIGPIPE, as it would without trun
		b := make([]byte, 32<<10)
		for {
			c.reading.Store(true)
			n, err := from.Read(b)
			c.lastByte.Store(time.Now().UnixNano())
			c.reading.Store(false)
			if n > 0 {
				if _, e := a.Write(b[:n]); e != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
}

// drain waits for everything the command wrote to come out. If a process it left in the
// background keeps the stream open, it does not wait for it for ever.
func (p *Process) drain() {
	since := time.Now()
	for _, c := range p.copies {
		for waitingFor := true; waitingFor; {
			select {
			case <-c.doneCh:
				waitingFor = false
			case <-time.After(20 * time.Millisecond):
				staying := time.Since(time.Unix(0, max(c.lastByte.Load(), since.UnixNano())))
				waitingFor = !(c.reading.Load() && staying > 500*time.Millisecond)
			}
		}
	}
}

// Code it ended with; 128+N if it was killed by a signal.
func (p *Process) Code() int {
	if p.state.Signaled() {
		return 128 + int(p.state.Signal())
	}
	return p.state.ExitStatus()
}

// Forward passes the signal to the command and to all its descendants (RF-10).
func (p *Process) Forward(s syscall.Signal) {
	p.meter.Look(p.Cmd.Process.Pid)
	myOne := syscall.Getpgrp()
	for _, x := range proc.Tree(p.Cmd.Process.Pid) {
		if s == syscall.SIGINT && p.samePG && x.PGID == myOne {
			continue
		}
		_ = syscall.Kill(x.PID, s)
	}
}

func IsTTY(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }

func inForeground(f *os.File) bool {
	g, err := unix.IoctlGetInt(int(f.Fd()), unix.TIOCGPGRP)
	return err == nil && g == syscall.Getpgrp()
}

func sameTarget(a, b *os.File) bool {
	x, e1 := a.Stat()
	y, e2 := b.Stat()
	return e1 == nil && e2 == nil && os.SameFile(x, y)
}

// ReplaceSelf replaces trun with the command, with nothing in between.
func ReplaceSelf(argv, env []string) error {
	path, err := exec.LookPath(argv[0])
	if err != nil && !errors.Is(err, exec.ErrDot) {
		return err
	}
	return syscall.Exec(path, argv, env)
}

// LogFile stores the output on disk without secrets, also when output and error are copied at
// the same time.
type LogFile struct {
	mu sync.Mutex
	r  *text.LogFile
	c  io.Closer
}

func NewLog(f io.WriteCloser, c *text.Censor) *LogFile {
	return &LogFile{r: &text.LogFile{W: f, C: c}, c: f}
}

func (s *LogFile) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.r.Write(b)
}

func (s *LogFile) Shut() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.r.Shut()
	s.c.Close()
}
