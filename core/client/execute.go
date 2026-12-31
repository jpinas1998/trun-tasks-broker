// Package client is the `trun` command: it asks trund for a turn, runs the job and returns its
// output and its exit code without altering them (4.1).
package client

import (
	"bytes"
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
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"trun/core/commands"
	"trun/core/config"
	"trun/core/daemon"
	"trun/core/history"
	"trun/core/mirror"
	"trun/core/outcome"
	"trun/core/plan"
	"trun/core/proc"
	"trun/core/process"
	"trun/core/profile"
	"trun/core/recipe"
	"trun/core/repo"
	"trun/core/share"
	"trun/core/shell"
	"trun/core/system"
	"trun/core/text"
)

const (
	exitCancelled = 128 + int(syscall.SIGTERM)

	envJob   = "TRUN_JOB"
	envCores = "TRUN_CORES"
)

type Options struct {
	Cores       int
	Timeout     time.Duration
	MaxWait     time.Duration // <0 = no limit
	Local       bool
	Reason      string // why --local (RF-08)
	Host        string
	Alone       bool // with no other job of its project on that machine
	Whole       bool // no other machine helps with it (0015, R-17)
	NoRewrite   bool
	DryRun      bool
	JSON        bool
	Quiet       bool
	CommandLine bool // `trun -- x`: do not look for a task with that name
}

type execution struct {
	o          Options
	s          *Output
	cfg        config.Global
	projConfig *config.Project
	cwd        string
	vars       []string // VAR=value before the command
	argv       []string
	original   string
	relaunched history.Relaunch // to launch it again from the panel
	class      profile.Class
	requires   []string
	censor     *text.Censor
	signalsOf  chan os.Signal
	terminal   process.Terminal
	agent      bool
	keystrokes keyboard

	// To be able to run on another machine (leave.go)
	repo     repo.Repo
	root     string
	origin   mirror.Origin
	taskName string
	taskUses []string      // what the task says it uses; nil if it does not
	usage    profile.Usage // where it is launched
	away     profile.Usage // on another machine
	use      *daemon.Use
	repeats  bool // it can be launched twice: a test, a build, a check, or a script that says so (R-25)
	others   int  // how many other machines there are
	ped      daemon.Request
	staying  staying
	quiet    bool // the input is a pipe that has not said anything yet
	recipes  []recipe.Recipe
	named    []string       // the files of the project that say what is installed
	checks   []recipe.Check // how it is known there that they are any good
	trials   trials
	umask    int
	outputs  []string // relative to the root
	known    bool     // trun knows the outputs; the project does not declare them
	reports  []string
	blindly  bool              // it leaves without knowing which files it leaves behind: all of them are listed
	alias    map[string]string // other ways of naming the project in the command

	// What goes on happening (rounds.go)
	id             int
	noTrund        error
	lost           bool // trund was lost
	waited         time.Duration
	cuttings       int
	notHere        bool   // it could not be repeated here: something is missing
	leaves         bool   // it has to go to another machine: with --host, or because this one cannot run it
	needsC         bool   // its module of Go has files for the compiler of C (0014, R-10)
	crowded        *round // the one with others of its project around, that is being repeated alone (alone.go)
	hostBefore     string // what the request said before that
	hereBefore     string
	aloneUntil     time.Time // when it stops waiting to be alone
	stdin          stdin
	interrupted    atomic.Bool // Ctrl-C was typed in the command's terminal: trun gets no signal
	typed          atomic.Bool // somebody has answered it there, as with pytest --pdb
	alone          string      // how it ended up, if it overlapped (0006)
	files          string      // the ones of the project when a test failed (0011, R-7)
	earlier        *round      // the one from another machine that is being checked here
	pending        *round      // the last one that could not run, in case there is no other
	relaunchedFrom string
	repeatedFrom   string
	fallback       string // why it ran here if it was meant to leave
	remarks        []string
	journey        []history.Stage

	// What it used and why it moved (0005)
	lostAt      time.Time    // when trund was lost
	latest      *round       // the last one that ran
	spent       process.Used // by all of them together
	exhausted   bool         // --max-wait ran out
	repeatedFor string       // why it ended up elsewhere
}

// Execute launches a command or a task and returns the exit code.
func Execute(o Options, args []string) int {
	e := &execution{o: o, s: NewOutput(o.JSON, o.Quiet), agent: strings.HasPrefix(origin(), "agent: "), terminal: process.MyTerminal()}
	e.cwd, _ = os.Getwd()
	var err error
	if e.cfg, err = config.Load(); err != nil {
		e.s.Notice(commands.ConfigInvalid, err.Error())
	}
	known, err := repo.Load(e.cwd, e.cfg)
	if e.projConfig = known.Config; err != nil {
		e.s.Notice(commands.ConfigInvalid, err.Error())
	}
	if known.Notice != "" {
		e.s.Notice(commands.ProjectAmbiguous, known.Notice)
	}
	e.original = shell.Join(args)
	e.relaunched = history.Relaunch{Args: append(o.args(), args...), Cwd: e.cwd}
	e.vars, e.argv = profile.Assignments(args)
	if len(e.argv) == 0 {
		fmt.Fprintln(os.Stderr, "trun: the command is missing")
		return commands.ExitUsage
	}
	rules := profile.Rules(e.cfg, e.projConfig)
	if e.projConfig != nil {
		e.requires = e.projConfig.Project.Requires
		if t, ok := e.projConfig.Tasks[e.argv[0]]; ok && !o.CommandLine {
			if code := e.task(t, rules); code != 0 {
				return code
			}
		}
	}
	if e.class.Name == "" {
		e.class = profile.Classify(rules, e.argv, e.cwd)
	}
	e.requires = append(slices.Clone(e.requires), e.class.Requires...)
	e.censor = text.NewCensor(append(os.Environ(), e.vars...))
	if e.censor.Redact(e.original) != e.original {
		e.relaunched.Args, e.relaunched.Secret = nil, true
	}
	e.locate()

	e.signalsOf = make(chan os.Signal, 8)
	signal.Notify(e.signalsOf, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE) // a `| head` must not kill us halfway
	switch {
	case o.DryRun:
		signal.Reset()
		return e.dryRun()
	case os.Getenv(envJob) != "":
		return e.nested()
	case e.class.Name == profile.Interactive:
		return e.interactive()
	}
	return e.enqueue()
}

// locate says which project the command belongs to and which folder would have to be copied.
func (e *execution) locate() {
	e.repo = repo.Of(e.cwd)
	if !e.repo.HasGit() && e.projConfig != nil {
		e.repo = repo.Of(e.projConfig.Root)
	}
	e.root = e.repo.Root
	if r, err := filepath.EvalSymlinks(e.cwd); err == nil {
		e.cwd = r // the root already comes without links: the paths have to match
	}
	e.umask = mask() // before anything runs at once with something else: it is of the whole process
	e.origin = mirror.Origin{Root: e.root, Store: config.Path("objects", mirror.Fingerprint(e.root)+".git")}
	if e.repo.HasGit() {
		e.origin.Common = e.repo.Common
	}
	if e.projConfig != nil {
		for _, i := range e.projConfig.Copy.Include { // in .trun.toml they are relative to its folder
			if rel, err := filepath.Rel(e.root, filepath.Join(resolvedDir(e.projConfig.Root), i)); err == nil && filepath.IsLocal(rel) {
				e.origin.Include = append(e.origin.Include, filepath.ToSlash(rel))
			}
		}
	}
	e.repeats = e.class.Name == profile.Test && !profile.LeavesUnknown(e.argv, e.given(), e.cwd) || e.class.Name == profile.Build || e.class.Repeat || profile.Uses(e.argv, e.given(), nil, e.cwd, profile.Declares{}).Checks
}

func resolvedDir(d string) string {
	if r, err := filepath.EvalSymlinks(d); err == nil {
		return r
	}
	return d
}

// task replaces the name with its command from .trun.toml (RF-33).
func (e *execution) task(t config.Task, rules []profile.Rule) int {
	name, args := e.argv[0], e.argv[1:]
	if i := slices.Index(args, "--"); i >= 0 {
		args = append(slices.Clone(args[:i]), args[i+1:]...)
	}
	line := t.Run
	if extra := shell.Join(args); strings.Contains(line, "{args}") {
		line = strings.TrimSpace(strings.ReplaceAll(line, "{args}", extra))
	} else if extra != "" {
		line += " " + extra
	}
	argv, simple := shell.Split(line)
	if !simple {
		argv = []string{"/bin/sh", "-c", line}
	}
	vars, argv := profile.Assignments(argv)
	if len(argv) == 0 {
		fmt.Fprintf(os.Stderr, "trun: task %q has no command\n", name)
		return commands.ExitUsage
	}
	e.vars, e.argv = append(e.vars, vars...), argv
	if err := os.Chdir(e.projConfig.Root); err == nil {
		e.cwd = e.projConfig.Root
	}
	e.taskName = name
	e.class = profile.Classify(rules, e.argv, e.cwd)
	if r, ok := profile.Find(rules, t.Profile); ok {
		e.class.As(rules, r, e.argv, e.cwd)
	}
	if t.Outputs != nil {
		e.class.Outputs = t.Outputs
	}
	if t.Repeat != nil {
		e.class.Repeat = *t.Repeat
	}
	if t.Cores != nil {
		e.class.Asks(*t.Cores)
	}
	if t.LocalFallback != "" {
		e.class.LocalFallback = t.LocalFallback
	}
	e.requires, e.taskUses = append(slices.Clone(e.requires), t.Requires...), t.Uses
	return 0
}

func exists(cmd string, vars []string) bool {
	for _, v := range vars {
		if p, ok := strings.CutPrefix(v, "PATH="); ok && !strings.Contains(cmd, "/") {
			for _, d := range filepath.SplitList(p) {
				if st, err := os.Stat(filepath.Join(d, cmd)); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
					return true
				}
			}
			return false
		}
	}
	_, err := exec.LookPath(cmd)
	return err == nil
}

func (e *execution) requested() int {
	n := e.class.Cores
	if e.o.Cores > 0 {
		n = e.o.Cores
	}
	return max(1, n) // each machine trims it to what it has
}

// most is how many cores it could use up, if it is a test whose workers trun sets (0011, R-1 and R-6).
func (e *execution) most() int {
	if e.o.NoRewrite || e.o.Cores > 0 {
		return 0
	}
	return e.class.Most(e.argv)
}

func (e *execution) petitionMsg(t string) daemon.Msg {
	name := e.repo.Name
	if e.projConfig != nil && e.projConfig.Project.Name != "" {
		name = e.projConfig.Project.Name
	}
	m := &history.Measures{}
	if e.o.Local {
		e.ped.LocalReason = e.censor.Redact(e.o.Reason)
		m.LocalReason = &e.ped.LocalReason
	}
	lost := int64(0)
	if e.id > 0 && !e.lostAt.IsZero() {
		lost = time.Since(e.lostAt).Milliseconds()
	}
	return daemon.Msg{T: t, Request: &e.ped, Card: card, Relaunch: &e.relaunched, LostMS: lost, Job: &history.Job{ID: max(0, e.id), Measures: m, Origin: origin(), Repo: name, Worktree: e.repo.Tree, Cwd: e.cwd,
		Profile: e.class.Name, Runner: e.class.Runner, CmdOriginal: e.censor.Redact(e.original), CoresRequested: e.ped.Cores,
		Project: e.ped.Project, Fingerprint: e.ped.Fingerprint, Kind: e.ped.Kind(), Repeatable: e.repeats, Loose: e.ped.Loose, Needs: append(slices.Clone(e.ped.Requires), e.ped.Tools...)}}
}

// What the panel sets when relaunching: it does not belong to the job, so it does not go into
// its environment.
const (
	envOrigin = "TRUN_ORIGIN"
	envCard   = "TRUN_CARD"
)

var card, launcher = unsetVar(envCard), unsetVar(envOrigin)

// hush: nobody reads the stderr of a job relaunched from the panel once it is in the queue, and
// whoever gave it is trund: if it restarts, writing there would kill it (0004, R-9).
func hush() {
	if card == "" {
		return
	}
	card = ""
	if f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0); err == nil {
		_ = unix.Dup2(int(f.Fd()), int(os.Stderr.Fd()))
		f.Close()
	}
}

func unsetVar(n string) string {
	v := os.Getenv(n)
	_ = os.Unsetenv(n)
	return v
}

// args are the options as they were written, minus the reason for --local: they are for
// launching it again from the panel, and a person does that.
func (o Options) args() (r []string) {
	seg := func(d time.Duration) string { return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) }
	if o.Cores > 0 {
		r = append(r, "--cores", strconv.Itoa(o.Cores))
	}
	if o.Timeout > 0 {
		r = append(r, "--timeout", seg(o.Timeout))
	}
	if o.MaxWait >= 0 {
		r = append(r, "--max-wait", seg(o.MaxWait))
	}
	if o.Local {
		r = append(r, "--local")
	}
	if o.Host != "" {
		r = append(r, "--host", o.Host)
	}
	if o.Alone {
		r = append(r, "--alone")
	}
	if o.Whole {
		r = append(r, "--whole")
	}
	if o.NoRewrite {
		r = append(r, "--no-rewrite")
	}
	if o.CommandLine {
		r = append(r, "--")
	}
	return r
}

func origin() string {
	switch {
	case launcher != "":
		return launcher
	case os.Getenv("CLAUDECODE") != "":
		return "agent: Claude Code"
	case os.Getenv("CODEX_SANDBOX") != "" || os.Getenv("CODEX_THREAD_ID") != "" || os.Getenv("CODEX_CI") != "":
		return "agent: Codex"
	}
	return "terminal"
}

func (e *execution) final(n int) []string {
	if e.o.NoRewrite {
		return e.argv
	}
	return e.class.Adjust(e.argv, n)
}

// environ prepares the job's variables (RF-27). What the user wrote before the command takes
// precedence over trun's.
func (e *execution) environ(id, n int) []string {
	v := []string{envJob + "=" + strconv.Itoa(id), envCores + "=" + strconv.Itoa(n), "PYTEST_XDIST_AUTO_NUM_WORKERS=" + strconv.Itoa(n),
		"DJANGO_TEST_PROCESSES=" + strconv.Itoa(n)}
	if e.cfg.OS.OneBlasThread {
		for _, k := range []string{"OMP", "MKL", "OPENBLAS", "NUMEXPR"} {
			v = append(v, k+"_NUM_THREADS=1")
		}
		v = append(v, "VECLIB_MAXIMUM_THREADS=1")
	}
	return slices.Concat(os.Environ(), v, e.varsNow(false))
}

// varsNow are the variables of the command in this run, here or on another machine: a command of Go
// has some more (0014, R-9 to R-11).
func (e *execution) varsNow(away bool) []string {
	settings, lost := e.goSettings()
	if !away {
		settings = append(settings, lost...)
	}
	r := slices.Concat(e.vars, profile.GoVars(e.argv, e.vars, settings, e.cwd, e.crowded != nil || e.earlier != nil, away))
	if away && e.needsC && !slices.ContainsFunc(e.vars, func(v string) bool { return strings.HasPrefix(v, "CGO_ENABLED=") }) {
		r = append(r, "CGO_ENABLED=1") // with no compiler of C it fails, and does not leave tests out
	}
	return r
}

func (e *execution) dryRun() int {
	if e.class.Name == profile.Interactive {
		e.s.emit("dry_run", fields{"profile": e.class.Name, "command_line": e.argv, "reason": "it does not go through the queue"}, false,
			"interactive: it would run now, locally and without queueing: %s", shell.Join(e.argv))
		return 0
	}
	if code := e.greet(); code != 0 {
		return code
	}
	r, err := Ask(e.petitionMsg("dry"))
	if err != nil {
		e.s.Error(commands.DaemonUnavailable, err.Error())
		return 1
	}
	mach, when := r.Machine, "it would start now"
	if mach == "" {
		mach, when = "the first one that can", "it would wait in the queue"
		if e.others == 0 {
			mach = system.Name()
		}
	}
	u := e.usage
	if r.Away {
		u = e.away
	}
	uses := e.shares(u, r.Ports)
	limit := "those of that machine"
	if r.Limit != nil {
		limit = r.Limit.TextLine
	}
	cmd := shell.Join(append(slices.Clone(e.vars), e.final(r.Cores)...))
	expected, known := "", any(nil)
	switch { // with reserve = "asked", what is expected does not matter there
	case r.From == "":
	case strings.HasPrefix(r.From, daemon.NotKnown):
		expected = ", all reserved for it: what it uses is " + r.From
	default:
		expected, known = fmt.Sprintf(", expected to use %s: %s", r.Takes, r.From), r.Takes
	}
	step := ""
	if r.Climbs != nil {
		step = fmt.Sprintf("\n       if free   up to %d cores: %s", r.Climbs.Cores, r.Climbs.Why)
	}
	extra := ""
	if e.others > 0 && e.ped.Here != "" {
		if e.ped.Here != r.Reason {
			extra = "\n       stays     " + e.ped.Here
		}
		if e.staying.how != "" {
			extra += "\n       declare   " + e.staying.how
		}
	}
	e.s.emit("dry_run", fields{"profile": e.class.Name, "runner": e.class.Runner, "machine": mach, "cores": r.Cores, "cores_expected": known, "expected_from": r.From, "step": r.Climbs,
		"os_limit": limit, "command_line": cmd, "project": e.ped.Project, "uses": append([]string{}, u.Resources...), "uses_from": u.From, "unknown": u.Unknown, "writes": e.use.Writes, "folder": append([]string{}, e.use.Folder...), "ports": append([]int{}, r.Ports...), "reason": r.Reason, "admitted": r.Machine != "", "stays": e.staying.why, "declare": e.staying.how}, false,
		"simulation: %s\n       profile   %s · %s\n       machine   %s\n       cores     %d%s%s\n       limit     %s\n       command   %s\n       project   %s\n       uses      %s\n       reason    %s%s",
		when, e.class.Name, e.class.Runner, mach, r.Cores, expected, step, limit, e.censor.Redact(cmd), e.ped.Project, uses, r.Reason, extra)
	return 0
}

// shares says what a command uses and where that comes from (0006, R-18), what it does in its folder
// and the ports it opens (0016, R-12).
func (e *execution) shares(u profile.Usage, ports []int) string {
	s := "nothing in common with others of the project"
	if slices.Contains(u.Resources, profile.Common) {
		s = "what is common in the project"
	} else if len(u.Resources) > 0 {
		s = strings.Join(u.Resources, ", ")
	}
	if s += " (" + u.From + ")"; u.Unknown && len(u.Resources) == 0 && u.From == profile.BuiltIn {
		but := ""
		if len(ports) > 0 {
			but = ", apart from its ports,"
		}
		s = "trun does not know this command, and takes it that" + but + " it shares nothing with others of the project (if it does, declare it in `[uses]` of .trun.toml)"
	}
	switch {
	case e.use.Writes:
		s += ", and it needs the whole folder"
	case len(e.use.Folder) > 0:
		s += ", and it writes " + strings.Join(e.use.Folder, ", ")
	}
	for i, n := range ports {
		s += fmt.Sprintf("%s %d", map[bool]string{true: "; it waits for whatever opens port", false: " or"}[i == 0], n)
	}
	if len(ports) > 0 {
		s += ", learnt from earlier runs here (`[uses]` rules over it)"
	}
	return s
}

// nested: we are already inside an admitted job (RF-12).
func (e *execution) nested() int {
	n, err := strconv.Atoi(os.Getenv(envCores))
	if err != nil || n < 1 {
		n = e.requested()
	}
	id, _ := strconv.Atoi(os.Getenv(envJob))
	argv := e.final(n)
	if code := e.missingHere(); code != 0 {
		return code
	}
	if e.o.Timeout == 0 {
		signal.Reset()
		if err := process.ReplaceSelf(argv, e.environ(id, n)); err != nil {
			e.s.Error(commands.CommandNotFound, err.Error())
			return commands.ExitNotFound
		}
	}
	code, _, _ := e.runCmd(argv, e.environ(id, n), live(io.Discard), nil, e.o.Timeout, nil)
	return code
}

// interactive: development servers and watch modes take no turn, because they never end. Only
// their priority is lowered.
func (e *execution) interactive() int {
	if e.o.Host != "" && !strings.EqualFold(e.o.Host, system.Name()) {
		if r, err := Ask(daemon.Msg{T: "hello", Host: e.o.Host}); err != nil || r.Away {
			fmt.Fprintln(os.Stderr, "trun: a development server or a watch mode does not go to another machine")
			return commands.ExitUsage
		}
	}
	if code := e.missingHere(); code != 0 {
		return code
	}
	l := system.Limiting(e.cfg.OS, 0, 1, os.Getpid())
	if runtime.GOOS != "darwin" { // a cgroup of 1 core would choke the server
		l = system.Limit{TextLine: fmt.Sprintf("nice %d", e.cfg.OS.Nice), Prefix: []string{"nice", "-n", strconv.Itoa(e.cfg.OS.Nice)}}
	}
	e.s.phase("run", fields{"profile": e.class.Name, "os_limit": l.TextLine}, "▶ interactive · no queue · %s", l.TextLine)
	signal.Reset()
	if e.o.Timeout > 0 {
		code, _, _ := e.runCmd(append(l.Prefix, e.argv...), slices.Concat(os.Environ(), e.vars), live(io.Discard), nil, e.o.Timeout, nil)
		return code
	}
	if err := process.ReplaceSelf(append(l.Prefix, e.argv...), slices.Concat(os.Environ(), e.vars)); err != nil {
		e.s.Error(commands.CommandNotFound, err.Error())
	}
	return commands.ExitNotFound
}

type response struct {
	m   daemon.Msg
	err error
}

func (e *execution) listen(c *Connection) <-chan response {
	ch := make(chan response, 4)
	go func() {
		for {
			m, err := c.Receive()
			if err == nil && m.T == "try" {
				go e.tries(m)
				continue
			}
			ch <- response{m, err}
			if err != nil {
				return
			}
		}
	}()
	return ch
}

// runHere runs on this machine a job that already has room. If trund restarts, c and ch end up being
// those of the new one.
func (e *execution) runHere(c *Connection, ch *<-chan response, m daemon.Msg, waits time.Duration) *round {
	argv := e.final(m.Cores)
	p := &round{admission: m, names: e.namesBefore(m), began: time.Now(), cmd: e.censor.Redact(shell.Join(append(slices.Clone(e.vars), argv...)))}
	e.s.phase("admission", fields{"id": m.ID, "machine": m.Machine, "cores": m.Cores, "reason": m.Reason, "wait_ms": waits.Milliseconds()}, "")
	changedCh := ""
	if p.cmd != e.censor.Redact(e.original) {
		changedCh = " · " + p.cmd
	}
	if m.Before != "" {
		changedCh += " · " + m.Before
	}
	e.s.phase("run", fields{"id": m.ID, "profile": e.class.Name, "machine": m.Machine, "cores": m.Cores, "os_limit": m.Limit.TextLine, "command_line": p.cmd},
		"▶ #%d %s · %s · %s · %s · waited %s%s", m.ID, e.class.Name, m.Machine, text.Plural(m.Cores, "core", "cores"), m.Limit.TextLine, text.Duration(waits), changedCh)

	path := logPath(m.ID)
	reg, shut := e.openLog(path)
	cancelJob := make(chan struct{})
	p.joined = e.reRegister(p, path, waits)
	conn := &conn{e: e, c: c, ch: ch, request: p.joined, cancelJob: cancelJob, end: make(chan struct{}), released: make(chan struct{})}
	var stdout, stderr io.Writer = os.Stdout, os.Stderr
	if e.holdsHere() { // also when repeated: if it is cancelled, the first one is shown
		stdout, stderr = e.hold(p)
		e.saysHeld(m.ID)
	}
	env := e.environ(m.ID, m.Cores)
	s := e.sharesHere(m, argv, env, p.began)
	if s != nil {
		env = s.main.Environ(env)
	}
	defer s.close()
	p.code, p.state, p.used = e.runCmd(append(slices.Clone(m.Limit.Prefix), argv...), env, channels{stdout, stderr, reg}, cancelJob, e.o.Timeout, func(pid int) {
		_ = c.Send(daemon.Msg{T: "phase", Phase: "running", PID: pid, CmdFinal: p.cmd, Log: path})
		conn.request.PID = pid
		go conn.watch()
	})
	if s != nil && (p.state == "ok" || p.state == "failed") {
		s.finish(p, cancelJob, func(left time.Duration) (int, string) {
			code, state, used := e.runCmd(append(system.Again(m.Limit.Prefix, "-again"), argv...), env, channels{stdout, stderr, reg}, cancelJob, left, conn.runs)
			p.used.Add(used)
			p.used.RanMS += used.RanMS
			return code, state
		})
	}
	p.end = time.Now()
	e.ran(p)
	shut()
	p.res, p.fingerprint = e.parse(m.ID)
	conn.shut()
	if s != nil {
		s.close()
		e.joint(p, s)
	}
	return p
}

// reRegister is what a job that already had room is told to trund again with, if it restarts.
func (e *execution) reRegister(p *round, path string, waits time.Duration) *daemon.Msg {
	request, m := e.petitionMsg("run"), p.admission
	t := request.Job
	t.ID, t.CoresGranted, t.Taken, t.Machine, t.Key, t.Network, t.OSLimit = m.ID, m.Cores, m.Takes, m.Machine, m.Key, m.Network, m.Limit.TextLine
	t.CmdFinal, t.Log, t.State = p.cmd, path, "running"
	t.QueuedAt, t.StartedAt = p.began.Add(-waits), p.began
	return &request
}

// conn keeps trund informed while the command runs. If trund restarts, the job goes on and
// registers again.
type conn struct {
	e         *execution
	c         *Connection
	ch        *<-chan response
	request   *daemon.Msg
	cancelJob chan struct{}
	end       chan struct{} // the command ended
	mu        sync.Mutex    // c and request, if the command is launched again
	released  chan struct{} // watch no longer uses c nor ch
}

func (l *conn) watch() {
	defer close(l.released)
	warnedAt := false
	for {
		select {
		case <-l.end:
			return
		case r := <-*l.ch:
			if r.err == nil {
				if r.m.T == "cancel" && !warnedAt {
					warnedAt = true
					close(l.cancelJob)
				}
				continue
			}
		}
		l.c.Close()
		for {
			select {
			case <-l.end:
				return
			case <-time.After(time.Second):
			}
			c, err := dial()
			if err != nil {
				continue
			}
			l.mu.Lock()
			l.request.Adopt = true
			back := c.Send(*l.request) == nil
			if back {
				*l.c, *l.ch = *c, l.e.listen(c) // whoever launched it goes on with the same connection
			}
			l.mu.Unlock()
			if back {
				break
			}
			c.Close()
		}
	}
}

// runs says which process is the job's now.
func (l *conn) runs(pid int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.request.PID = pid
	_ = l.c.Send(daemon.Msg{T: "phase", Phase: "running", PID: pid})
}

// shut leaves the connection to whoever launched the job.
func (l *conn) shut() {
	close(l.end)
	if l.request.PID > 0 {
		<-l.released
	}
}

// channels is where the output of a command goes.
type channels struct{ stdout, stderr, log io.Writer }

// live shows it as it comes out.
func live(log io.Writer) channels { return channels{os.Stdout, os.Stderr, log} }

// runCmd launches the command and waits for it to end, attending to signals, timeout and
// cancellation.
func (e *execution) runCmd(argv, env []string, to channels, cancelJob <-chan struct{}, limit time.Duration, onStart func(int)) (code int, state string, used process.Used) {
	restore := func() {}
	defer func() { restore() }()
	input := os.Stdin
	if e.crowded != nil && e.stdin.unknown() {
		if f, err := os.Open(os.DevNull); err == nil {
			defer f.Close()
			input = f
		}
	}
	p, err := process.Spawn(process.Options{Argv: argv, Env: env, Terminal: e.terminal, Inherited: input,
		Output: io.MultiWriter(to.stdout, mute{to.log}), Error: io.MultiWriter(to.stderr, mute{to.log})})
	if err != nil {
		e.s.Error(commands.CommandNotFound, err.Error())
		return commands.ExitNotFound, "failed", used
	}
	if t := e.terminal; t.Output || t.Error {
		if t.Input {
			restore = e.raw(p.Keys)
		}
		t.OnChange(p.Size)
	}
	if onStart != nil {
		onStart(p.Cmd.Process.Pid)
	}
	var deadline <-chan time.Time
	if limit > 0 {
		deadline = time.After(limit)
	}
	terminate := func() { go p.Terminate(10 * time.Second) }
	for {
		select {
		case <-p.End:
			code, used = p.Code(), p.Used()
			switch {
			case state == "timeout":
				proc.Terminate(p.Cmd.Process.Pid, 0) // grandchildren that outlived their parent
				return commands.ExitTimeout, state, used
			case state != "":
				proc.Terminate(p.Cmd.Process.Pid, 0)
				return code, state, used
			case code == 0:
				return code, "ok", used
			case e.interrupted.Load():
				proc.Terminate(p.Cmd.Process.Pid, 0)
				return code, "cancelled", used
			}
			return code, "failed", used
		case s := <-e.signalsOf:
			state = "cancelled"
			p.Forward(s.(syscall.Signal))
		case <-deadline:
			state, deadline = "timeout", nil
			terminate()
		case <-cancelJob:
			state, cancelJob = "cancelled", nil
			terminate()
		}
	}
}

func (e *execution) openLog(path string) (io.Writer, func()) {
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	// Another file, and not the same one emptied: whoever is following it can tell.
	if e.crowded != nil {
		_ = os.Rename(path, aside(e.crowded.admission.ID))
	} else {
		_ = os.Remove(path)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return io.Discard, func() {}
	}
	r := process.NewLog(f, e.censor)
	return r, r.Shut
}

var numbers = regexp.MustCompile(`[0-9]+`)

// parse reads the end of the log: summaries always come at the end. The fingerprint is that of
// the output without colours or numbers, which change from one time to another.
func (e *execution) parse(id int) (r *outcome.Digest, fingerprint string) {
	f, err := os.Open(logPath(id))
	if err != nil {
		return nil, ""
	}
	defer f.Close()
	const queue = 4 << 20
	if st, err := f.Stat(); err == nil && st.Size() > queue {
		_, _ = f.Seek(-queue, io.SeekEnd)
	}
	b, _ := io.ReadAll(f)
	if e.class.Name == profile.Test {
		r = outcome.Parse(e.class.Runner, string(b))
	}
	return r, mirror.Fingerprint(numbers.ReplaceAllString(daemon.Clean(string(b)), "0"))
}

func (e *execution) digest(p *round) {
	id, code, state, r, d := p.admission.ID, p.code, p.state, p.res, p.lasts()
	c := fields{"id": id, "state": state, "exit_code": code, "duration_ms": d.Milliseconds(), "machine": p.admission.Machine}
	for k, v := range map[string]string{"network": p.admission.Network, "relaunched_from": e.relaunchedFrom, "repeated_from": e.repeatedFrom} {
		if v != "" {
			c[k] = v
		}
	}
	if len(e.remarks) > 0 {
		c["notes"] = e.remarks
	}
	parts := []string{fmt.Sprintf("■ #%d exit %d", id, code), text.Duration(d), p.where()}
	if state == "timeout" || state == "cancelled" || state == "cut_off" {
		parts = append(parts, text.State(state))
	}
	if e.relaunchedFrom != "" && state != "cut_off" {
		parts = append(parts, "launched again after being cut off on "+e.relaunchedFrom)
	}
	if r != nil {
		c["tests"] = r
		if r.Zero() {
			parts = append(parts, "0 tests run")
		} else {
			passed := text.Plural(r.OK, "passed", "passed")
			if p.help != nil && p.help.Tests != (share.Tally{}) { // if nothing of what it did counts, it is as if it had run on one
				passed, c["machines"] = p.onBoth(), p.machines()
			}
			parts = append(parts, passed, text.Plural(r.Failed, "failed", "failed"))
		}
		if r.Skipped > 0 || !r.Zero() {
			parts = append(parts, text.Plural(r.Skipped, "skipped", "skipped"))
		}
	}
	e.s.phase("result", c, "%s", strings.Join(parts, " · "))
	defer func() {
		for _, n := range e.remarks {
			if !e.s.JSON && !e.s.Quiet {
				fmt.Fprintln(os.Stderr, "[trun]   "+n)
			}
		}
	}()
	if r == nil {
		return
	}
	if r.Zero() && state != "timeout" && state != "cancelled" {
		e.s.Notice(commands.NoTestsCollected, "the runner did not run any test")
	}
	if e.s.JSON || e.s.Quiet {
		return
	}
	for i, f := range r.Failures {
		if i == 10 {
			fmt.Fprintf(os.Stderr, "[trun]   … and %d more: trun logs %d\n", len(r.Failures)-10, id)
			break
		}
		place := f.File
		if f.Line > 0 {
			place += ":" + strconv.Itoa(f.Line)
		}
		fmt.Fprintf(os.Stderr, "[trun]   ✖ %s · %s · %s\n", place, f.Test, f.Msg)
	}
}

// noDaemon runs locally with low priority when trund does not answer: trun must never leave an
// agent blocked (RF-11, RNF-06).
func (e *execution) noDaemon() int {
	if e.crowded != nil { // nobody can say when it would be alone: what there is counts (0006, R-8)
		return e.noGap(nil, "trund does not answer")
	}
	switch {
	case e.o.Host != "" && e.ped.Here == "":
		e.s.Error(commands.DaemonUnavailable, "without trund it cannot be sent to "+e.o.Host)
		return commands.ExitRetry
	case e.ped.Forbid && e.ped.Here == "":
		e.s.Error(commands.FallbackForbidden, "without trund it cannot be sent to another machine, and `local_fallback = \"forbid\"` does not let it run here")
		return commands.ExitRetry
	}
	if e.earlier != nil {
		e.earlier.collected.Discard()
	}
	if code := e.missingHere(); code != 0 {
		e.earlier.show()
		return code
	}
	n := max(1, min(e.requested(), e.cfg.CoresBudget(config.Logical())))
	argv := e.final(n)
	l := system.Limiting(e.cfg.OS, 0, n, os.Getpid())
	t, now := e.petitionMsg("run").Job, time.Now()
	t.State, t.QueuedAt, t.StartedAt = "running", now, now
	t.Machine, t.CoresGranted, t.OSLimit = system.Name(), n, l.TextLine
	t.CmdFinal, t.LocalFallback = e.censor.Redact(shell.Join(argv)), "trund does not answer"
	h, err := history.Open()
	if err == nil {
		defer h.Shut()
		if was, _ := h.One(t.ID); t.ID > 0 && was != nil && was.CmdOriginal == t.CmdOriginal { // it was already in the queue: it is the same job (0005, R-3)
			t.QueuedAt, t.Measures.WithRoom = was.QueuedAt, nil
			if was.Measures != nil && was.StartedAt.IsZero() {
				t.Measures.Waited = plan.AddWait(was.Measures.Waited, plan.Wait{Cause: plan.CauseStopped, MS: now.Sub(was.Seen()).Milliseconds()})
			}
			err = h.Save(t)
		} else {
			err = h.Create(t)
		}
	}
	if err != nil {
		t.ID = -os.Getpid()
	}
	t.Log = logPath(t.ID)
	e.s.phase("run", fields{"id": t.ID, "profile": e.class.Name, "machine": t.Machine, "cores": n, "os_limit": l.TextLine, "command_line": t.CmdFinal},
		"▶ #%d %s · %s · %s · %s · no queue", t.ID, e.class.Name, t.Machine, text.Plural(n, "core", "cores"), l.TextLine)
	reg, shut := e.openLog(t.Log)
	code, state, used := e.runCmd(append(slices.Clone(l.Prefix), argv...), e.environ(t.ID, n), live(reg), nil, e.o.Timeout, nil)
	e.spent.Add(used)
	shut()
	res, _ := e.parse(t.ID)
	t.State, t.ExitCode, t.Tests, t.End = state, &code, res, time.Now()
	e.measures(used).Into(t.Measures)
	if err == nil {
		_ = h.Save(t)
	}
	e.digest(&round{admission: daemon.Msg{ID: t.ID, Machine: t.Machine}, code: code, state: state, res: res, began: t.StartedAt, end: t.End})
	return code
}

// keyboard hands out what is typed in the terminal: a single reader for the whole life of the
// process, because a read left halfway would keep the first key of the next one.
type keyboard struct {
	once sync.Once
	a    atomic.Pointer[func([]byte)]
}

// raw passes every key to the command, Ctrl-C included, until it is restored.
func (e *execution) raw(to func([]byte)) (restore func()) {
	comesBack := process.RawMode()
	e.interrupted.Store(false)
	a := func(b []byte) {
		if bytes.ContainsAny(b, "\x03\x1c") { // Ctrl-C and Ctrl-\: what fails after them is not repeated
			e.interrupted.Store(true)
		}
		if b[0] != '\x1b' { // what starts like that is often the terminal itself, answering where the cursor is
			e.typed.Store(true)
		}
		to(b)
	}
	e.keystrokes.a.Store(&a)
	e.keystrokes.once.Do(func() {
		go func() {
			b := make([]byte, 4<<10)
			for {
				n, err := os.Stdin.Read(b)
				if f := e.keystrokes.a.Load(); f != nil && n > 0 {
					(*f)(b[:n])
				}
				if err != nil {
					return
				}
			}
		}()
	})
	var once sync.Once
	return func() { once.Do(func() { e.keystrokes.a.Store(nil); comesBack() }) }
}
