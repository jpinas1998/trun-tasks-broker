package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"

	"trun/internal/channel"
	"trun/internal/config"
	"trun/internal/history"
	"trun/internal/link"
	"trun/internal/plan"
)

// A job belongs to the machine that launched it, which keeps its output (0004, R-3). What the
// panel asks about one from another machine is asked to that machine, and this same code
// answers.

// Query is a question to a machine of the group.
type Query struct {
	What     string `json:"what"`
	ID       int    `json:"id,omitempty"`
	N        int    `json:"n,omitempty"`
	Since    int64  `json:"since,omitempty"`
	TextLine string `json:"text,omitempty"`
	Yes      bool   `json:"yes,omitempty"`
	Days     [2]int `json:"days,omitzero"`
	Who      string `json:"who,omitempty"` // the machine it is asked from

	Project string      `json:"project,omitempty"`
	Needs   []plan.Need `json:"needs,omitempty"`

	Names []string `json:"names,omitempty"` // copies of folders that no longer exist
	GB    float64  `json:"gb,omitempty"`

	key string // of the machine that asks
}

type answers struct {
	Error  string          `json:"error,omitempty"`
	Code   string          `json:"code,omitempty"`
	Body   json.RawMessage `json:"body,omitempty"`
	Stream bool            `json:"stream,omitempty"` // the bytes come after it
}

// Failure that the panel can explain.
type Failure struct{ Code, TextLine string }

func (f *Failure) Error() string { return f.TextLine }

const (
	NotThere     = "not_there"
	NoConnection = "offline"
	Deleted      = "deleted"
)

const queryDeadline = 10 * time.Second

// Patience is how long a question may take: what is installed has hundreds of thousands of files, and
// the first time all of them have to be looked at.
func Patience(what string) time.Duration {
	if what == "rubbish" || what == "prune" {
		return 3 * time.Minute
	}
	return queryDeadline
}

// query asks the machine with that key, which may be this one. If the answer is bytes, they come
// in the second value and have to be closed.
func (d *Daemon) query(ctx context.Context, key string, c Query) (json.RawMessage, io.ReadCloser, error) {
	if c.What == "cancel" && c.ID < 0 { // a trial goes on although whoever asked for it is gone
		if !d.cancelTrial(key, c.ID) {
			return nil, nil, errNoTrial
		}
		return nil, nil, nil
	}
	if key == d.local.Key || d.network == nil {
		d.mu.Lock()
		c.Who, c.key = d.local.Name, d.local.Key
		d.mu.Unlock()
		v, f, err := d.answer(ctx, c)
		if err != nil || f != nil {
			return nil, f, err
		}
		b, err := json.Marshal(v)
		return b, nil, err
	}
	d.mu.Lock()
	name := d.name(key)
	d.mu.Unlock()
	if d.network.Doc().Member(d.network.Self(), key) == nil {
		return nil, nil, &Failure{NotThere, "that machine is no longer linked"}
	}
	if !d.network.Situation(key).Connected {
		return nil, nil, &Failure{NoConnection, "there is no connection with " + name}
	}
	b, _ := json.Marshal(c)
	ax, end := context.WithTimeout(ctx, Patience(c.What))
	defer end()
	e, err := d.network.Open(ax, key, link.Header{Kind: "query", Body: b})
	if err != nil {
		return nil, nil, &Failure{NoConnection, name + " does not answer"}
	}
	var r answers
	if err := e.Receive(&r, Patience(c.What)); err != nil {
		e.Close()
		return nil, nil, &Failure{NoConnection, name + " does not answer"}
	}
	if r.Error != "" {
		e.Close()
		return nil, nil, &Failure{r.Code, r.Error}
	}
	if !r.Stream {
		e.Close()
		return r.Body, nil, nil
	}
	v := e.Live()
	context.AfterFunc(ctx, func() { v.Close() })
	return nil, v, nil
}

// receiveQuery answers another machine of the group.
func (d *Daemon) receiveQuery(e *channel.Conn, head link.Header) {
	defer e.Close()
	var c Query
	if json.Unmarshal(head.Body, &c) != nil {
		return
	}
	d.mu.Lock()
	c.Who, c.key = d.name(e.Key), e.Key
	d.mu.Unlock()
	ctx, end := context.WithCancel(context.Background())
	defer end()
	v, f, err := d.answer(ctx, c)
	var r answers
	var x *Failure
	switch {
	case errors.As(err, &x):
		r.Code, r.Error = x.Code, x.TextLine
	case err != nil:
		r.Error = err.Error()
	case f != nil:
		r.Stream = true
	default:
		r.Body, _ = json.Marshal(v)
	}
	if e.Send(r) != nil || f == nil {
		if f != nil {
			f.Close()
		}
		return
	}
	defer f.Close()
	t := e.Live()
	defer t.Close()
	go func() { // if the other one hangs up, reading stops
		_, _ = io.Copy(io.Discard, t)
		end()
	}()
	if _, err := io.Copy(t, f); err == nil {
		_ = t.EndWrite()
		<-ctx.Done() // the one that asks closes, once it has read everything
	}
}

// answer replies to a query on this machine.
func (d *Daemon) answer(ctx context.Context, c Query) (any, io.ReadCloser, error) {
	switch c.What {
	case "detail":
		x, err := d.detail(c.ID)
		return x, nil, err
	case "output":
		path, err := d.outputOf(c.ID)
		if err != nil {
			return nil, nil, err
		}
		s, err := readOutput(path, c.N)
		return s, nil, err
	case "search":
		path, err := d.outputOf(c.ID)
		if err != nil {
			return nil, nil, err
		}
		h, err := findOutput(ctx, path, c.TextLine)
		return h, nil, err
	case "download":
		path, err := d.outputOf(c.ID)
		if err != nil {
			return nil, nil, err
		}
		f, err := os.Open(path)
		return nil, f, err
	case "follow":
		f, err := follow(ctx, outputPath(c.ID), c.Since, func() bool { return d.stillAlive(c.ID) })
		return nil, f, err
	case "relaunch":
		id, err := d.relaunchJob(ctx, c.ID)
		return id, nil, err
	case "cancel":
		d.mu.Lock()
		defer d.mu.Unlock()
		return nil, nil, d.cancelJob(c.ID, c.Who)
	case "recipe":
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.knowledge.outputOf(c.Project, c.Needs), nil, nil
	case "bump":
		d.mu.Lock()
		defer d.mu.Unlock()
		if !d.plan.Bump(c.ID) {
			return nil, nil, fmt.Errorf("#%d is not in the queue", c.ID)
		}
		d.evaluate()
		d.tellOthers()
		return nil, nil, nil
	case "cores":
		return nil, nil, d.setCores(c.N)
	case "surplus":
		d.mu.Lock()
		uses := d.days
		d.mu.Unlock()
		s, k := surplusOnes(uses, c.Days)
		return [2]int{s, k}, nil, nil
	case "rubbish":
		var gone []string
		for _, n := range c.Names {
			gone = append(gone, d.copyOf(c.key, n))
		}
		g := Garbage{Items: d.rubbish(ctx, gone)}
		d.mu.Lock()
		defer d.mu.Unlock()
		g.Bytes, g.MaxGB, g.Asks = d.depsBytes(), d.cfg.Cleanup.DepsMaxGB, d.depsAsk()
		return g, nil, nil
	case "shared":
		if len(c.Names) != 1 {
			return nil, nil, errors.New("it does not say which copy")
		}
		return d.sharedIn(d.copyOf(c.key, c.Names[0])), nil, nil
	case "deps":
		return nil, nil, d.confirmDeps(c.Yes, c.GB, true)
	case "deps_max":
		return nil, nil, d.setDepsMax(c.GB)
	case "notice": // Claude Code's (R-16)
		if PutNotice == nil {
			return nil, nil, errors.New("the notice cannot be set")
		}
		d.mu.Lock()
		env := d.environ
		d.mu.Unlock()
		if env == nil {
			env = os.Environ()
		}
		err := PutNotice(env, c.Yes)
		d.lookInstallation()
		return nil, nil, err
	}
	return nil, nil, fmt.Errorf("unknown request: %s", c.What)
}

// What the package that installs knows, without depending on it here.
var (
	// Installation says how trun starts, what is missing for it to go on without a session and
	// where Claude Code's notice is.
	Installation func(env []string) (startup, noSession string, c Claude)
	PutNotice    func(env []string, yes bool) error
)

func (d *Daemon) lookInstallation() {
	if Installation == nil {
		return
	}
	d.mu.Lock()
	env := d.environ
	d.mu.Unlock()
	if env == nil {
		return
	}
	a, s, c := Installation(env)
	d.mu.Lock()
	changes := d.starts != a || d.noSession != s || d.claude != c
	d.starts, d.noSession, d.claude = a, s, c
	d.mu.Unlock()
	if changes {
		d.tellOthers()
	}
}

// setCores changes how many cores this machine leaves for trun.
func (d *Daemon) setCores(n int) error {
	if n < 1 || n > config.Logical() {
		return fmt.Errorf("it can be from 1 to %d cores", config.Logical())
	}
	return d.set("admission.budget", itoa(n))
}

// set writes a setting of this machine and puts it to work.
func (d *Daemon) set(key, value string) error {
	if err := config.Set(key, value); err != nil {
		return err
	}
	d.reload()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.configError != "" {
		return errors.New(d.configError)
	}
	d.tellOthers()
	return nil
}

func itoa(n int) string { return fmt.Sprint(n) }

// Detail is everything that is shown about a job.
type Detail struct {
	history.Job
	Position   int    `json:"position,omitempty"`
	Reason     string `json:"reason,omitempty"`
	NoOutput   string `json:"no_output,omitempty"`   // deleted, or there never was one
	NoRelaunch string `json:"no_relaunch,omitempty"` // why it cannot
	Live       bool   `json:"live,omitempty"`        // queued or running
	Maximum    string `json:"maximum,omitempty"`     // the seconds of `--timeout`, if it was launched with it
}

// maximum looks for `--timeout` among the options, which go before the command.
func maximum(r *history.Relaunch) string {
	if r != nil {
		for i, a := range r.Args {
			if a == "--timeout" && i+1 < len(r.Args) {
				return r.Args[i+1]
			}
			if a == "--" {
				break
			}
		}
	}
	return ""
}

func (d *Daemon) detail(id int) (*Detail, error) {
	x := &Detail{}
	d.mu.Lock()
	if t := d.jobs[id]; t != nil {
		x.Job, x.Live = t.reg, true
		for i, p := range d.plan.Queue {
			if p.ID == id {
				x.State, x.Position, x.Reason = "queued", i+1, p.Reason
			}
		}
	}
	d.mu.Unlock()
	if !x.Live {
		if d.hist == nil {
			return nil, &Failure{NotThere, "there is no history on that machine"}
		}
		t, err := d.hist.One(id)
		if err != nil {
			return nil, err
		}
		if t == nil {
			return nil, &Failure{NotThere, fmt.Sprintf("job #%d does not exist", id)}
		}
		x.Job = *t
		x.Live = t.End.IsZero() // trund has just started and it is not yet known whether it goes on
	}
	if _, err := os.Stat(outputPath(id)); err != nil {
		x.NoOutput = Deleted
		if x.StartedAt.IsZero() || x.ExitCode != nil && *x.ExitCode == 127 && x.CmdFinal == "" {
			x.NoOutput = "there never was one"
		}
	}
	if !x.Live {
		x.NoRelaunch = noRelaunch(x.Relaunch)
	}
	x.From, x.Maximum = d.local.Key, maximum(x.Relaunch)
	return x, nil
}

// stillAlive says whether a job from here has not finished. When trund starts, the ones that
// were running take a second to come back: in the meantime they have no end in the history.
func (d *Daemon) stillAlive(id int) bool {
	d.mu.Lock()
	this := d.jobs[id] != nil
	d.mu.Unlock()
	if this || d.hist == nil {
		return this
	}
	t, err := d.hist.One(id)
	return err == nil && t != nil && t.End.IsZero()
}

// noRelaunch says why a job cannot be launched again; empty if it can (R-9).
func noRelaunch(r *history.Relaunch) string {
	switch {
	case r == nil:
		return "It was launched with an earlier version of trun, which did not store how to repeat it."
	case r.Secret:
		return "The command had a secret, and trun does not store it: launch it yourself."
	}
	f, err := os.Open(r.Cwd)
	if err == nil {
		_, err = f.Readdirnames(1)
		f.Close()
	}
	switch {
	case os.IsNotExist(err):
		return "Its folder no longer exists: " + r.Cwd
	case errors.Is(err, os.ErrPermission) && runtime.GOOS == "darwin":
		return "macOS does not let trun read " + r.Cwd + ". Give it permission in System Settings › Privacy & Security › Files and Folders."
	case errors.Is(err, os.ErrPermission):
		return "trun cannot read " + r.Cwd + "."
	}
	return ""
}

func (d *Daemon) outputOf(id int) (string, error) {
	r := outputPath(id)
	if _, err := os.Stat(r); err != nil {
		return "", &Failure{Deleted, "the output is no longer there"}
	}
	return r, nil
}

// relaunchJob launches a job again, in its folder and with the environment of the person's
// terminal (R-9). It returns the number of the new one.
func (d *Daemon) relaunchJob(ctx context.Context, id int) (int, error) {
	x, err := d.detail(id)
	if err != nil {
		return 0, err
	}
	if x.Live {
		return 0, errors.New("it is still running")
	}
	if x.NoRelaunch != "" {
		return 0, errors.New(x.NoRelaunch)
	}
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	card, ch := random(), make(chan int, 1)
	d.mu.Lock()
	env := d.environ
	d.cards[card] = ch
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.cards, card)
		d.mu.Unlock()
	}()
	if env == nil {
		env = os.Environ()
	}
	c := exec.Command(exe, x.Relaunch.Args...)
	c.Dir = x.Relaunch.Cwd
	c.Env = append(env[:len(env):len(env)], "TRUN_HOME="+config.Dir(), "TRUN_CARD="+card, "TRUN_ORIGIN=panel", "PWD="+x.Relaunch.Cwd)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // it goes on if trund restarts
	var says strings.Builder
	c.Stderr = &firstOnes{w: &says}
	if err := c.Start(); err != nil {
		return 0, err
	}
	ends := make(chan error, 1)
	go func() { ends <- c.Wait() }()
	select {
	case n := <-ch:
		d.reg.Printf("#%d is launched again as #%d", id, n)
		return n, nil
	case <-ends:
		select {
		case n := <-ch:
			return n, nil
		default:
		}
		return 0, fmt.Errorf("could not be launched again: %s", strings.TrimSpace(says.String()))
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-time.After(queryDeadline - time.Second):
		return 0, errors.New("it was launched, but it has not reached the queue yet")
	}
}
