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

	"trun/internal/client"
	"trun/internal/config"
	"trun/internal/daemon"
	"trun/internal/hook"
	"trun/internal/install"
	"trun/internal/legacy"
	"trun/internal/repo"
	"trun/internal/version"
)

const helpText = `trun runs heavy jobs when there is free CPU.

Usage:
  trun [options] [VAR=value…] <command>     runs a command
  trun [options] <task> [args] [-- flags]   runs a task from .trun.toml

Options:
  --cores N        cores it asks for, and the most it gets (by default, those of its
                   profile, and a long test that uses them up may get more)
  --timeout S      terminates it after S seconds and returns 124
  --max-wait S     leaves the queue after S seconds and returns 75
  --local          only here, if it needs something on this machine; otherwise trun chooses
  --reason TEXT    with --local, what it needs from this machine; an agent has to say it
  --host NAME      only on that machine
  --alone          with no other job of its project on that machine, to check a failure or measure times
  --no-rewrite     does not adjust the runner's workers
  --dry-run        says what it would do, without running anything
  --json           trun's messages in JSON, on stderr
  --quiet          no trun messages, except notices and errors

Look:
  trun status [--json]   what is running and what is waiting
  trun top               the same, live
  trun stats [--days N] [--summary] [--json]
                         how the split is going and what reserves the most cores; with
                         --summary, only the first. In --json, cpu_hours is what was
                         reserved, cores_granted_h what was granted and cpu_used_h
                         what was used
  trun logs <id> [-f]    output of a job
  trun tasks             tasks of this repo
  trun recipe            what the tests of this folder need on the other machines, and
                         how to fix it; trun recipe prepare [machine] tries it now
  trun panel             opens the panel in the browser

Control:
  trun cancel <id>       cancels a job; one from another machine, <machine>/<id>
  trun bump <id>         puts it at the front of the queue
  trun pause | resume    pauses or resumes the queue
  trun config [get [key] | set <key> <value>]

Your machines:
  trun link              links other machines of your Tailscale account
  trun unlink <machine>  removes it from all of them
  trun order [machine…]  shows or changes where jobs go first; --free, to the most idle one
  trun drain <machine>   stops sending it jobs; undrain sends them again
  trun unlock <machine>  releases reserved cores that got stuck
  trun prune [--dry-run] deletes now the copies of projects that are not used and the
                         dependencies above the maximum; --dry-run only says which

Install:
  trun setup [--no-hook] [--timeouts]   configuration, service and agents' hook
  trun doctor                           diagnosis
`

func Main(args []string) int {
	if filepath.Base(args[0]) == "trund" {
		return serveAll()
	}
	args = args[1:]
	o := client.Options{JSON: os.Getenv("TRUN_FORMAT") == "json", MaxWait: -1}
	i := 0
	for ; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		name, value, together := strings.Cut(args[i], "=")
		take := func() (string, bool) {
			if together {
				return value, true
			}
			if i+1 < len(args) {
				i++
				return args[i], true
			}
			return "", false
		}
		seconds := func() (time.Duration, bool) {
			v, ok := take()
			f, err := strconv.ParseFloat(v, 64)
			return time.Duration(f * float64(time.Second)), ok && err == nil && f >= 0
		}
		ok := true
		switch name {
		case "--":
			o.CommandLine = true
		case "-h", "--help":
			fmt.Print(helpText)
			return 0
		case "--version":
			if len(args) > i+1 && (args[i+1] == "--full" || args[i+1] == "--completa") { // the second is how an earlier version asks
				fmt.Println("trun " + version.Full())
			} else {
				fmt.Println("trun " + version.Short(version.Full()))
			}
			return 0
		case "--cores":
			var v string
			if v, ok = take(); ok {
				n, err := strconv.Atoi(v)
				o.Cores, ok = n, err == nil && n > 0
			}
		case "--timeout":
			o.Timeout, ok = seconds()
			ok = ok && o.Timeout > 0
		case "--max-wait":
			o.MaxWait, ok = seconds()
		case "--host":
			o.Host, ok = take()
		case "--local":
			o.Local = true
		case "--reason":
			o.Reason, ok = take()
			o.Reason = strings.TrimSpace(o.Reason)
			ok = ok && o.Reason != ""
		case "--alone":
			o.Alone = true
		case "--no-rewrite":
			o.NoRewrite = true
		case "--dry-run":
			o.DryRun = true
		case "--json":
			o.JSON = true
		case "--quiet":
			o.Quiet = true
		default:
			return usage("unknown option: " + args[i])
		}
		if !ok {
			return usage("invalid value for " + name)
		}
		if o.CommandLine {
			i++
			break
		}
	}
	args = args[i:]
	if len(args) == 0 {
		if o == (client.Options{MaxWait: -1}) {
			return shortMenu()
		}
		fmt.Print(helpText)
		return client.ExitUsage
	}
	if o.Local && o.Host != "" {
		return usage("--local and --host cannot be used together")
	}
	if o.Reason != "" && !o.Local {
		return usage("--reason says why --local is used, and --local is missing here")
	}
	if !o.CommandLine {
		if o.DryRun && args[0] == "prune" { // it must not delete because of where the option goes
			args = append(args, "--dry-run")
		}
		if f, ok := commands[args[0]]; ok {
			return f(args[1:], o.JSON)
		}
	}
	return client.Execute(o, args)
}

func hasOthers() bool {
	r, err := client.Ask(daemon.Msg{T: "hello"})
	return err == nil && r.Others > 0
}

func usage(s string) int {
	fmt.Fprintf(os.Stderr, "trun: %s\nTry `trun --help`.\n", s)
	return client.ExitUsage
}

func failure(err error) int {
	fmt.Fprintln(os.Stderr, "trun:", err)
	return 1
}

var commands map[string]func([]string, bool) int

func init() {
	action := func(t, doneCh string) func([]string, bool) int {
		return func([]string, bool) int {
			if _, err := client.Ask(daemon.Msg{T: t}); err != nil {
				return failure(err)
			}
			fmt.Println(doneCh)
			return 0
		}
	}
	about := func(t, doneCh string) func([]string, bool) int {
		return func(a []string, _ bool) int {
			id, err := idOf(a)
			if err != nil {
				return usage(err.Error())
			}
			if _, err := client.Ask(daemon.Msg{T: t, ID: id}); err != nil {
				return failure(err)
			}
			fmt.Printf(doneCh+"\n", id)
			return 0
		}
	}
	commands = map[string]func([]string, bool) int{
		"status": status, "top": top, "stats": stats, "logs": logs, "tasks": tasks, "config": configure,
		"pause":    action("pause", "Queue paused: what is running finishes and nothing new starts."),
		"resume":   action("resume", "Queue resumed."),
		"cancel":   cancelJob,
		"bump":     about("bump", "#%d moves to the front of the queue."),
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
		"hook":     func([]string, bool) int { return hook.Execute(os.Stdin, os.Stderr, hasOthers) },
		"daemon":   func([]string, bool) int { return serveAll() },
		"help":     func([]string, bool) int { fmt.Print(helpText); return 0 },
	}
}

func serveAll() int {
	if err := daemon.ServeAll(); err != nil {
		return failure(err)
	}
	return 0
}

func idOf(a []string) (int, error) {
	if len(a) == 0 {
		return 0, errors.New("the job number is missing")
	}
	n, err := strconv.Atoi(strings.TrimPrefix(a[0], "#"))
	if err != nil {
		return 0, fmt.Errorf("%q is not a job number", a[0])
	}
	return n, nil
}

func toJSON(v any) int {
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", "  ")
	_ = e.Encode(v)
	return 0
}

func tasks(_ []string, js bool) int {
	cwd, _ := os.Getwd()
	g, _ := config.Load()
	k, err := repo.Load(cwd, g)
	if err != nil {
		return failure(err)
	}
	p := k.Config
	if p == nil || len(p.Tasks) == 0 {
		fmt.Println("This repo defines no tasks in .trun.toml, nor in its section of config.toml.")
		return 0
	}
	if js {
		return toJSON(p.Tasks)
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

func configure(a []string, _ bool) int {
	switch {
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
	case a[0] == "get":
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
	return usage("usage: `trun config get [key]` or `trun config set <key> <value>`")
}

func logs(a []string, _ bool) int {
	follow := slices.Contains(a, "-f")
	a = slices.DeleteFunc(slices.Clone(a), func(s string) bool { return s == "-f" })
	id, err := idOf(a)
	if err != nil {
		return usage(err.Error())
	}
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
