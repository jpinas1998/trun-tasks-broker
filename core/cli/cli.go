// Package cli interprets the command line (section 7.1).
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"trun/core/client"
	"trun/core/commands"
	"trun/core/config"
	"trun/core/daemon"
	"trun/core/hook"
	"trun/core/install"
	"trun/core/legacy"
	"trun/core/repo"
	"trun/core/version"
)

func Main(args []string) int {
	if filepath.Base(args[0]) == "trund" {
		return serveAll()
	}
	l, err := commands.Read(args[1:])
	js := os.Getenv("TRUN_FORMAT") == "json"
	switch {
	case err != nil:
		return wrong(err)
	case l.Help:
		fmt.Print(commands.General())
		return 0
	case l.Version:
		if len(l.Rest) > 0 && (l.Rest[0] == "--full" || l.Rest[0] == "--completa") { // the second is how an earlier version asks
			fmt.Println("trun " + version.Full())
		} else {
			fmt.Println("trun " + version.Short(version.Full()))
		}
		return 0
	case l.Call != nil && l.Call.Help:
		fmt.Print(l.Call.Text())
		return 0
	case l.Call != nil:
		l.Call.JSON = l.Call.JSON || js
		return run[l.Call.Name](*l.Call)
	case len(l.Rest) == 0 && len(args) == 1:
		return shortMenu()
	case len(l.Rest) == 0:
		return wrong(commands.Job.Wrong("the command is missing"))
	}
	o := options(l.Job)
	o.JSON, o.CommandLine = o.JSON || js, l.Bare
	switch {
	case o.Local && o.Host != "":
		return wrong(commands.Job.Wrong("--local and --host cannot be used together"))
	case o.Reason != "" && !o.Local:
		return wrong(commands.Job.Wrong("--reason says why --local is used, and --local is missing here"))
	}
	return client.Execute(o, l.Rest)
}

// options are the ones of a job. The table has already checked their values.
func options(c commands.Call) client.Options {
	seconds := func(name string) time.Duration {
		f, _ := strconv.ParseFloat(c.Value(name), 64)
		return time.Duration(f * float64(time.Second))
	}
	o := client.Options{MaxWait: -1, Timeout: seconds("--timeout"), Host: c.Value("--host"), Local: c.Has("--local"), Reason: strings.TrimSpace(c.Value("--reason")),
		Alone: c.Has("--alone"), Whole: c.Has("--whole"), NoRewrite: c.Has("--no-rewrite"), DryRun: c.Has("--dry-run"), JSON: c.JSON, Quiet: c.Has("--quiet")}
	o.Cores, _ = strconv.Atoi(c.Value("--cores"))
	if c.Has("--max-wait") {
		o.MaxWait = seconds("--max-wait")
	}
	return o
}

func hasOthers() bool {
	r, err := client.Ask(daemon.Msg{T: "hello"})
	return err == nil && r.Others > 0
}

// wrong says what trun has not understood, and how it is written (0013, R-17).
func wrong(err error) int {
	fmt.Fprintln(os.Stderr, "trun:", err)
	if m := (*commands.Misuse)(nil); errors.As(err, &m) {
		fmt.Fprintf(os.Stderr, "Usage: %s\nTry `%s`.\n", m.Command.Usage(), strings.Join(strings.Fields("trun "+m.Command.Name+" --help"), " "))
	}
	return commands.ExitUsage
}

func failure(err error) int {
	fmt.Fprintln(os.Stderr, "trun:", err)
	return 1
}

// run is what each command of the table does.
var run map[string]func(commands.Call) int

func init() {
	action := func(t, doneCh string) func(commands.Call) int {
		return func(commands.Call) int {
			if _, err := client.Ask(daemon.Msg{T: t}); err != nil {
				return failure(err)
			}
			fmt.Println(doneCh)
			return 0
		}
	}
	run = map[string]func(commands.Call) int{
		"status": status, "top": top, "stats": stats, "logs": logs, "tasks": tasks, "config": configure,
		"pause":    action("pause", "Queue paused: what is running finishes and nothing new starts."),
		"resume":   action("resume", "Queue resumed."),
		"cancel":   cancelJob,
		"bump":     bump,
		"link":     linkPeers,
		"unlink":   unlink,
		"order":    order,
		"drain":    use(false),
		"undrain":  use(true),
		"unlock":   unstick,
		"prune":    clean,
		"recipe":   showRecipe,
		"panel":    openPanel,
		"executor": executor,
		"environ":  readEnviron,
		"entorno":  readEnviron, // how a daemon of an earlier version asks until it restarts
		"setup":    install.Setup,
		"doctor":   install.Doctor,
		"install":  install.Install,
		"hook":     func(commands.Call) int { return hook.Execute(os.Stdin, os.Stderr, hasOthers) },
		"daemon":   func(commands.Call) int { return serveAll() },
		"help":     explain,
	}
}

func explain(c commands.Call) int {
	switch {
	case len(c.Args) == 0:
		fmt.Print(commands.General())
	case c.Args[0] == "agents":
		fmt.Print(commands.Guide())
	default:
		x := commands.Find(c.Args[0])
		if x == nil {
			return wrong(c.Wrong("trun has no command called %q", c.Args[0]))
		}
		fmt.Print(x.Text())
	}
	return 0
}

func serveAll() int {
	if err := daemon.ServeAll(); err != nil {
		return failure(err)
	}
	return 0
}

// jobOf reads a job as `trun status` writes it: 12, #12 or, of another machine, mini/12.
func jobOf(c commands.Call) (host string, id int, err error) {
	host, num, ok := strings.Cut(c.Args[0], "/")
	if !ok {
		host, num = "", c.Args[0]
	}
	if id, err = strconv.Atoi(strings.TrimPrefix(num, "#")); err != nil || id == 0 || ok && host == "" {
		return "", 0, c.Wrong("%q is not a job number", c.Args[0])
	}
	return host, id, nil
}

// jobHere is the same for what is only done on the machine that launched the job (0013, R-21).
func jobHere(c commands.Call) (id int, code int) {
	host, id, err := jobOf(c)
	if err != nil {
		return 0, wrong(err)
	}
	if host == "" {
		return id, 0
	}
	e, err := snapshot()
	if err != nil {
		return 0, failure(err)
	}
	m, err := peerCalled(e, host)
	if err != nil {
		return 0, failure(err)
	}
	if !m.Self {
		return 0, failure(fmt.Errorf("#%d was launched on %q: run `trun %s %d` there, or a person can do it in the panel", id, m.Name, c.Name, id))
	}
	return id, 0
}

func peerCalled(e *daemon.State, name string) (daemon.MachineState, error) {
	var ns []string
	for _, m := range e.Machines {
		if strings.EqualFold(m.Name, name) {
			return m, nil
		}
		ns = append(ns, m.Name)
	}
	return daemon.MachineState{}, fmt.Errorf("there is no machine called %q; there are: %s", name, strings.Join(ns, ", "))
}

func bump(c commands.Call) int {
	id, code := jobHere(c)
	if code != 0 {
		return code
	}
	if _, err := client.Ask(daemon.Msg{T: "bump", ID: id}); err != nil {
		return failure(err)
	}
	fmt.Printf("#%d moves to the front of the queue.\n", id)
	return 0
}

func toJSON(v any) int {
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	_ = e.Encode(v)
	return 0
}

func tasks(c commands.Call) int {
	cwd, _ := os.Getwd()
	g, _ := config.Load()
	k, err := repo.Load(cwd, g)
	if err != nil {
		return failure(err)
	}
	p := k.Config
	if p == nil {
		p = &config.Project{}
	}
	if c.JSON {
		if p.Tasks == nil {
			return toJSON(struct{}{})
		}
		return toJSON(p.Tasks)
	}
	if len(p.Tasks) == 0 {
		fmt.Println("This repo defines no tasks in .trun.toml, nor in its section of config.toml. `trun tasks --help` says how.")
		return 0
	}
	var ns []string
	width := 0
	for n := range p.Tasks {
		ns = append(ns, n)
		width = max(width, len(n))
	}
	slices.Sort(ns)
	for _, n := range ns {
		t := p.Tasks[n]
		fmt.Printf("%-*s  %s\n%*s  %s\n", width, n, t.Summary, width, "", t.Run)
	}
	return 0
}

func configure(c commands.Call) int {
	switch a := c.Args; {
	case len(a) == 0 || a[0] == "get" && len(a) == 1:
		b, err := os.ReadFile(config.Path("config.toml"))
		if os.IsNotExist(err) {
			b, err = config.Baseline(), nil
		}
		if err != nil {
			return failure(err)
		}
		fmt.Print(string(b))
		return 0
	case a[0] == "get" && len(a) == 2:
		v, err := config.ValueOf(a[1])
		if err != nil {
			return failure(err)
		}
		fmt.Println(v)
		return 0
	case a[0] == "set" && len(a) == 3:
		if err := config.Set(a[1], a[2]); err != nil {
			return failure(err)
		}
		if _, err := client.Ask(daemon.Msg{T: "reload"}); err != nil {
			return failure(fmt.Errorf("saved, but trund does not answer: %w", err))
		}
		fmt.Printf("%s = %s, already applied.\n", a[1], a[2])
		switch k := legacy.TOMLKey(a[1]); {
		case k == "admission.reserve":
			fmt.Println("Only on this machine: each one has its own. The jobs that are running keep what they took.")
		case k == "admission.test_cores_max":
			fmt.Println("Only on this machine: each one has its own. It counts for the jobs that start from now on.")
		case k == "cleanup.deps_max_gb":
			return afterDeps()
		case strings.HasPrefix(k, "cleanup."):
			return afterCleanup()
		}
		return 0
	}
	return wrong(c.Wrong("it is `trun config get [<key>]` or `trun config set <key> <value>`"))
}

func logs(c commands.Call) int {
	id, code := jobHere(c)
	if code != 0 {
		return code
	}
	follow := c.Has("-f")
	r, err := client.Ask(daemon.Msg{T: "job", ID: id})
	if err != nil {
		return failure(err)
	}
	if r.Job.Log == "" {
		return failure(fmt.Errorf("#%d has no output yet (%s)", id, r.Job.State))
	}
	f, err := os.Open(r.Job.Log)
	if os.IsNotExist(err) {
		return failure(fmt.Errorf("the output of #%d has expired", id))
	}
	if err != nil {
		return failure(err)
	}
	defer func() { f.Close() }()
	for {
		finished := !r.Job.End.IsZero() // it is looked at before copying so as not to lose the end
		if _, err := io.Copy(os.Stdout, f); err != nil || !follow || finished {
			return 0
		}
		time.Sleep(300 * time.Millisecond)
		if r, err = client.Ask(daemon.Msg{T: "job", ID: id}); err != nil {
			return failure(err)
		}
		if n := daemon.Replaced(f); n != nil {
			f.Close()
			f = n
			fmt.Fprintf(os.Stderr, "[trun] #%d is repeated: its output starts again\n", id)
		}
	}
}
