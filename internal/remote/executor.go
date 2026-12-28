package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"trun/internal/config"
	"trun/internal/mirror"
	"trun/internal/proc"
	"trun/internal/process"
	"trun/internal/profile"
	"trun/internal/text"
)

const (
	grace            = 10 * time.Second // between SIGTERM and SIGKILL, when cancelling
	cutGrace         = 3 * time.Second  // and if whoever launched it has been lost: in 20 s nothing is left (R-23)
	maxInstallOutput = 256 << 10
)

// executor runs a job from another machine. It is a process apart from the service: if trund
// dies, it loses its input and terminates what it launched.
type executor struct {
	t      *Pipe
	a      HostInfo
	o      Order
	d      mirror.Target
	folder string // the copy, without links
	env    []string
	input  struct { // the one given to the command if the one here is a silent pipe
		sync.Mutex
		w         *os.File
		closedOne bool
	}
	end End

	mu      sync.Mutex
	p       *process.Process
	used    process.Used // by the last one that ended
	stopped bool         // whatever is running has to be terminated
	grace   time.Duration
	data    chan []byte // chunks of the package; nil closes one
	copies  chan Copy
	bye     chan struct{}
	goOn    chan struct{}
}

// Execute serves a job over standard input and output (`trun executor`). around asks trund what the
// job of a machine, by its key and its number, ran next to.
func Execute(input io.Reader, output io.Writer, around func(key string, id int) json.RawMessage) error {
	e := &executor{t: NewPipe(input, output), data: make(chan []byte), copies: make(chan Copy, 1), bye: make(chan struct{}), goOn: make(chan struct{}, 1), grace: grace}
	for _, x := range []struct {
		kind byte
		v    any
	}{{THost, &e.a}, {TOrder, &e.o}} {
		kind, b, err := e.t.Receive()
		if err != nil {
			return err
		}
		if kind != x.kind {
			return fmt.Errorf("%c was expected and %c arrived", x.kind, kind)
		}
		if err := json.Unmarshal(b, x.v); err != nil {
			return err
		}
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	// If the service stops, the system may send the signal to both at once: the job must not be
	// left loose. And an output nobody reads any more does not kill it halfway.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	go func() {
		<-signals
		e.terminate(cutGrace)
		stop()
	}()
	go e.listen(stop)
	e.end.System = runtime.GOOS
	if err := e.job(ctx); err != nil {
		return err
	}
	if e.end.Stage == "" && around != nil {
		e.end.Around = around(e.a.Key, e.o.ID)
	}
	if err := e.t.SendJSON(TEnd, e.end); err != nil {
		return err
	}
	select { // let the last of it arrive before closing
	case <-e.bye:
	case <-time.After(time.Minute):
	}
	return nil
}

// listen serves what whoever launches sends. If they are lost, everything is terminated.
func (e *executor) listen(stop func()) {
	defer close(e.bye)
	for {
		kind, b, err := e.t.Receive()
		if err != nil {
			e.terminate(cutGrace)
			stop()
			return
		}
		switch kind {
		case TCopy:
			var c Copy
			_ = json.Unmarshal(b, &c)
			e.copies <- c
		case TData:
			e.data <- b
		case TDataEnd:
			e.data <- nil
		case TTerminate:
			m := grace
			if len(b) == 1 {
				m = time.Duration(b[0]) * time.Second
			}
			e.terminate(m)
		case TProceed:
			select {
			case e.goOn <- struct{}{}:
			default:
			}
		case TBye:
			return
		case TCloseInput:
			e.closeInput()
		case TKeys, TSize, TSignal:
			e.mu.Lock()
			p := e.p
			e.mu.Unlock()
			switch {
			case kind == TSignal && len(b) == 1 && p == nil:
				e.terminate(grace)
			case kind == TSignal && len(b) == 1:
				p.Forward(syscall.Signal(b[0]))
			case p != nil && kind == TKeys:
				p.Keys(b)
			case p != nil:
				var t process.Terminal
				_ = json.Unmarshal(b, &t)
				p.Size(t.Rows, t.Columns)
			}
		}
	}
}

func (e *executor) terminate(m time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stopped, e.grace = true, m
	if e.p != nil {
		go e.p.Terminate(m)
	}
}

func (e *executor) job(ctx context.Context) error {
	if e.o.Copy == "" || e.o.Copy != filepath.Base(e.o.Copy) || !filepath.IsLocal(e.o.Copy) || !filepath.IsLocal(e.a.Peer) {
		return errors.New("invalid copy name")
	}
	syscall.Umask(e.o.Umask & 0o777)
	e.d = mirror.Target{Store: config.Path("mirrors", e.a.Peer, e.o.Copy+".git"), Folder: config.Path("work", e.a.Peer, e.o.Copy)}
	if err := os.MkdirAll(e.d.Folder, 0o700); err != nil {
		return e.noCopy(err)
	}
	for _, f := range []string{e.d.Folder, e.d.Store} { // for the clean-up of R-15
		_ = os.Chtimes(f, time.Now(), time.Now())
	}
	var err error
	if e.folder, err = filepath.EvalSymlinks(e.d.Folder); err != nil {
		return e.noCopy(err)
	}
	t0 := time.Now()
	if err := e.copyFrom(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return e.noCopy(err)
	}
	e.end.SyncMS = time.Since(t0).Milliseconds()
	e.environ()
	if ss := text.Secrets(e.a.Environ); len(ss) > 0 {
		if err := e.t.SendJSON(TSecrets, ss); err != nil {
			return err
		}
	}
	if err := e.install(ctx); err != nil || e.end.Stage != "" {
		return err
	}
	return e.runCmd(ctx)
}

func (e *executor) noCopy(err error) error {
	e.end.Stage, e.end.Detail, e.end.Code = StageCopy, err.Error(), 1
	return nil
}

// copyFrom leaves the folder like the one of whoever launches. If something fails it is asked
// for again, whole (R-22).
func (e *executor) copyFrom(ctx context.Context) error {
	lacks := Has{Commit: e.d.Latest(ctx)}
	for {
		if err := e.t.SendJSON(THas, lacks); err != nil {
			return err
		}
		var c Copy
		select {
		case c = <-e.copies:
		case <-ctx.Done():
			return ctx.Err()
		}
		err := e.receive(ctx, c)
		if err == nil {
			err = e.d.Put(ctx, c.Commit, c.Excludes)
		}
		if err == nil {
			err = e.d.Repository(c.Branch, c.Excludes)
		}
		if err == nil || c.Whole || ctx.Err() != nil {
			return err
		}
		if err := e.d.Forget(); err != nil {
			return err
		}
		lacks = Has{Error: err.Error()}
	}
}

func (e *executor) receive(ctx context.Context, c Copy) error {
	if !c.HasData {
		return nil
	}
	if c.Whole {
		if err := e.d.Forget(); err != nil {
			return errors.Join(err, e.discard(ctx))
		}
	}
	r, w := io.Pipe()
	doneCh := make(chan error, 1)
	go func() {
		err := e.d.Receive(ctx, r, c.Excludes)
		r.CloseWithError(errors.New("git has ended")) // if they are still writing, they must not be left waiting
		doneCh <- err
	}()
	for {
		select {
		case b := <-e.data:
			if b == nil {
				w.Close()
				return <-doneCh
			}
			_, _ = w.Write(b) // if it fails, Receive tells; the rest is dropped
		case <-ctx.Done():
			w.CloseWithError(ctx.Err())
			<-doneCh
			return ctx.Err()
		}
	}
}

// discard reads what is already on its way.
func (e *executor) discard(ctx context.Context) error {
	for {
		select {
		case b := <-e.data:
			if b == nil {
				return nil
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// environ joins that of this machine's terminal, what travels and what trun sets, with the
// project's tools in front (R-13 and R-17).
func (e *executor) environ() {
	n := strconv.Itoa(e.o.Cores)
	mineOnes := []string{"TRUN_JOB=" + strconv.Itoa(e.o.ID), "TRUN_CORES=" + n, "PYTEST_XDIST_AUTO_NUM_WORKERS=" + n,
		"DJANGO_TEST_PROCESSES=" + n, "GIT_CEILING_DIRECTORIES=" + filepath.Dir(e.folder), "PWD=" + filepath.Join(e.folder, e.o.Cwd)}
	if e.a.Threads {
		for _, k := range []string{"OMP", "MKL", "OPENBLAS", "NUMEXPR"} {
			mineOnes = append(mineOnes, k+"_NUM_THREADS=1")
		}
		mineOnes = append(mineOnes, "VECLIB_MAXIMUM_THREADS=1")
	}
	e.env = slices.Concat(e.a.Environ, e.o.Environ, mineOnes)
	var ahead []string
	for _, d := range append([]string{e.o.Cwd, "."}, dirs(e.o.Deps)...) {
		for _, b := range []string{".venv/bin", "node_modules/.bin"} {
			if r := filepath.Join(e.folder, d, b); !slices.Contains(ahead, r) {
				ahead = append(ahead, r)
			}
		}
	}
	path := process.ValueOf(e.env, "PATH")
	if path == "" {
		path = "/usr/local/bin:/usr/bin:/bin"
	}
	e.env = append(e.env, "PATH="+strings.Join(append(ahead, path), ":"))
	e.env = append(e.env, translate(e.o.Vars, e.o.Root, e.folder)...)
}

func dirs(ds []profile.Dependency) (r []string) {
	for _, d := range ds {
		r = append(r, d.Dir)
	}
	return r
}

// finds says whether a program is in the job's PATH.
func (e *executor) finds(prog, dir string) bool { return process.Find(prog, dir, e.env) != "" }

// install puts the dependencies in place if any lockfile has changed (R-14).
func (e *executor) install(ctx context.Context) error {
	notesFile := filepath.Join(e.d.Store, "dependencies.json")
	type doneTask struct {
		Fingerprint string   `json:"fingerprint"`
		Leaves      []string `json:"leaves,omitempty"` // dependency folders there were at the end
	}
	doneOnes := map[string]doneTask{}
	if b, err := os.ReadFile(notesFile); err == nil {
		_ = json.Unmarshal(b, &doneOnes)
	}
	something := false
	t0 := time.Now()
	for i, d := range e.o.Deps {
		if !filepath.IsLocal(d.Dir) || len(d.Install) == 0 {
			continue
		}
		dir := filepath.Join(e.folder, d.Dir)
		h := sha256.New()
		fmt.Fprintf(h, "%q", d.Install)
		for _, l := range d.Lockfiles {
			if filepath.IsLocal(l) {
				b, _ := os.ReadFile(filepath.Join(dir, l))
				fmt.Fprintf(h, "%s %d %s", l, len(b), b)
			}
		}
		fingerprint := hex.EncodeToString(h.Sum(nil)[:12])
		which := d.Dir + " " + strings.Join(d.Install, " ") // there may be more than one in a folder
		missing := func(n string) bool {                    // a job may have deleted it
			_, err := os.Stat(filepath.Join(e.d.Folder, filepath.FromSlash(n)))
			return err != nil
		}
		if x := doneOnes[which]; x.Fingerprint == fingerprint && !slices.ContainsFunc(x.Leaves, missing) {
			continue
		}
		something = true
		line := strings.Join(d.Install, " ")
		_ = e.t.SendJSON(TPhase, Phase{Phase: PhaseInstalling, TextLine: line, SyncMS: e.end.SyncMS})
		if !e.finds(d.Install[0], dir) {
			return e.missing(d.Install[0])
		}
		stdout := &queue{max: maxInstallOutput}
		w := NewPaths(stdout, e.o.Root, e.folder, e.d.Folder)
		code, err := e.launch(ctx, process.Options{Argv: append(e.limit(fmt.Sprintf("-deps%d", i)), d.Install...), Dir: dir,
			Env: append(slices.Clone(e.env), "CI=1", "HUSKY=0"), Output: w, Error: w, Terminal: process.Terminal{Together: true}})
		if err != nil {
			return err
		}
		w.Drain()
		if code != 0 {
			e.end.Stage, e.end.Code, e.end.Detail, e.end.Output = StageDeps, code, line, stdout.final()
			e.end.DepsMS = time.Since(t0).Milliseconds()
			if code == 127 {
				e.end.Missing = whoIsMissing(stdout.final())
			}
			return nil
		}
		leaves, err := e.d.Installed(ctx) // after each one: the next one may fail
		if err != nil {
			return e.noCopy(err)
		}
		mine := "" // those of its folder: another installation will have its own
		if d.Dir != "." && d.Dir != "" {
			mine = filepath.ToSlash(filepath.Clean(d.Dir)) + "/"
		}
		leaves = slices.DeleteFunc(leaves, func(n string) bool { return !strings.HasPrefix(n, mine) })
		doneOnes[which] = doneTask{fingerprint, leaves}
		b, _ := json.Marshal(doneOnes)
		if err := os.WriteFile(notesFile, b, 0o600); err != nil {
			return e.noCopy(err)
		}
	}
	if something {
		e.end.DepsMS = time.Since(t0).Milliseconds()
	}
	return nil
}

// openInput gives the command a pipe as silent as that of whoever launched it. With the input
// closed, a command that reads it would believe there was no data.
func (e *executor) openInput() (*os.File, error) {
	e.input.Lock()
	defer e.input.Unlock()
	if !e.o.Quiet || e.input.closedOne {
		return nil, nil
	}
	r, w, err := os.Pipe()
	e.input.w = w
	return r, err
}

func (e *executor) closeInput() {
	e.input.Lock()
	defer e.input.Unlock()
	if e.input.closedOne = true; e.input.w != nil {
		e.input.w.Close()
		e.input.w = nil
	}
}

// queue keeps only the end of what is written, over both outputs at once.
type queue struct {
	mu  sync.Mutex
	b   []byte
	max int
}

func (c *queue) final() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.b)
}

func (c *queue) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.b = append(c.b, b...)
	if len(c.b) > 2*c.max {
		c.b = bytes.Clone(c.b[len(c.b)-c.max:])
	}
	return len(b), nil
}

var reMissing = regexp.MustCompile(`(?m)(?:command not found: (\S+)|(\S+): (?:command )?not found|env: [‘'"]?([^\s:’'"]+)[’'"]?: No such file)`)

// whoIsMissing gets the name of the program from a "command not found".
func whoIsMissing(b []byte) string {
	ms := reMissing.FindAllSubmatch(b, -1)
	if len(ms) == 0 {
		return ""
	}
	m := ms[len(ms)-1]
	return string(bytes.Join(m[1:], nil))
}

func (e *executor) missing(prog string) error {
	e.end.Stage, e.end.Missing, e.end.Code, e.end.Detail = StageMissing, prog, 127, "not found: "+prog
	return nil
}

// limit is the prefix that sets this machine's limits.
func (e *executor) limit(suffix string) []string {
	p := slices.Clone(e.a.Limit.Prefix)
	for i, x := range p {
		if strings.HasPrefix(x, "--unit=") {
			p[i] = x + suffix
		}
	}
	return p
}

// launch runs a command and waits for it to end, leaving nothing behind.
func (e *executor) launch(ctx context.Context, o process.Options) (int, error) {
	e.mu.Lock()
	if e.stopped {
		e.mu.Unlock()
		return 128 + int(syscall.SIGTERM), ctx.Err()
	}
	p, err := process.Spawn(o)
	if err != nil {
		e.mu.Unlock()
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return 127, nil
		}
		return 0, err
	}
	e.p = p
	e.mu.Unlock()
	<-p.End
	e.mu.Lock()
	m := time.Second
	if e.stopped {
		m = e.grace
	}
	e.p, e.used = nil, p.Used()
	e.mu.Unlock()
	proc.Terminate(p.Cmd.Process.Pid, m) // whatever goes on in the background uses the copy
	return p.Code(), ctx.Err()
}

func (e *executor) runCmd(ctx context.Context) error {
	dir := filepath.Join(e.folder, e.o.Cwd)
	argv := translate(e.o.Argv, e.o.Root, e.folder)
	if !e.finds(argv[0], dir) {
		return e.missing(argv[0])
	}
	if err := e.t.SendJSON(TPhase, Phase{Phase: PhaseRunning, SyncMS: e.end.SyncMS, DepsMS: e.end.DepsMS}); err != nil {
		return err
	}
	if !e.o.Repeats { // whoever launches must know first: if it is cut off now, it is not repeated
		select {
		case <-e.goOn:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	final := &queue{max: 4 << 10}
	stdout := NewPaths(io.MultiWriter(e.t.Writer(TStdout), final), e.o.Root, e.folder, e.d.Folder)
	bad := NewPaths(io.MultiWriter(e.t.Writer(TStderr), final), e.o.Root, e.folder, e.d.Folder)
	t0 := time.Now()
	enters, err := e.openInput()
	if err != nil {
		return err
	}
	code, err := e.launch(ctx, process.Options{Argv: append(e.limit(""), argv...), Dir: dir, Env: e.env, Inherited: enters, Output: stdout, Error: bad, Terminal: e.o.Terminal})
	if e.closeInput(); enters != nil {
		enters.Close()
	}
	if err != nil {
		return err
	}
	stdout.Drain()
	bad.Drain()
	e.end.Code, e.end.MS, e.end.Used = code, time.Since(t0).Milliseconds(), e.used
	if code == 127 && e.o.Repeats { // a script may have done things before: its code counts (R-25)
		e.end.Stage, e.end.Missing, e.end.Detail = StageMissing, whoIsMissing(final.final()), "the command ended with 127"
		return nil
	}
	m, err := e.d.Look(ctx)
	if err != nil {
		e.end.Detail = "the files it left could not be looked at: " + err.Error()
	}
	e.end.Changed, e.end.Added, e.end.Ignored = m.Changed, e.d.Open(m.Added, e.o.ComesBack), e.d.Open(m.Ignored, e.o.ComesBack)
	return e.giveBack(ctx)
}
