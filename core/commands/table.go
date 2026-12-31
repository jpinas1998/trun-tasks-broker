// Package commands says once which commands trun has, what each one takes and what its codes mean
// (0013, R-26). From here come the dispatch, the help and what the hook knows of trun's options.
package commands

import (
	"slices"
	"strconv"
	"strings"
)

// Option of a command. One with Value takes the next word, or what comes after "=".
type Option struct {
	Name  string
	Value string
	Help  string
	valid func(string) bool // nil: anything goes
	needs string            // what a valid one is
}

// Command of trun's own.
type Command struct {
	Name     string
	Args     string // as they are written in the usage line
	Min, Max int    // how many; Max -1, any number
	Options  []Option
	What     string // in a line
	More     string
	Examples []string
	Person   string // what only a person can do with it
	Group    string
	Internal bool // trun calls it, also in other versions: nothing is checked
}

const (
	look     = "Look"
	control  = "Control"
	machines = "Your machines"
	install  = "Install"
	help     = "Help"
)

var groups = []string{look, control, machines, install, help}

func positive(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n > 0
}

func seconds(s string) bool {
	f, err := strconv.ParseFloat(s, 64)
	return err == nil && f >= 0 && f < 1e9
}

func moreThanZero(s string) bool {
	f, _ := strconv.ParseFloat(s, 64)
	return seconds(s) && f > 0
}

func written(s string) bool { return strings.TrimSpace(s) != "" }

// Job is `trun <command>`: what runs a job.
var Job = Command{
	Args: "[VAR=value…] <command>",
	Options: []Option{
		{Name: "--cores", Value: "N", valid: positive, needs: "a whole number from 1", Help: "cores it asks for, and the most it gets (by default, those of its profile, and a long test that uses them up may get more)"},
		{Name: "--timeout", Value: "S", valid: moreThanZero, needs: "seconds, such as 300", Help: "terminates it after S seconds and returns 124"},
		{Name: "--max-wait", Value: "S", valid: seconds, needs: "seconds, such as 60", Help: "leaves the queue after S seconds and returns 75"},
		{Name: "--local", Help: "only here, if it needs something already on this machine; otherwise trun chooses"},
		{Name: "--reason", Value: "TEXT", valid: written, needs: "a text", Help: "with --local, what it needs from this machine; an agent has to say it"},
		{Name: "--host", Value: "NAME", valid: written, needs: "the name of a machine", Help: "only on that machine"},
		{Name: "--alone", Help: "with no other job of its project on that machine, to check a failure or measure times"},
		{Name: "--whole", Help: "a long pytest runs on a single machine, without another one helping"},
		{Name: "--no-rewrite", Help: "does not adjust the runner's workers"},
		{Name: "--dry-run", Help: "says what it would do, without running anything"},
		{Name: "--json", Help: "trun's messages in JSON, on stderr"},
		{Name: "--quiet", Help: "no trun messages, except notices and errors"},
	},
}

var inJSON = Option{Name: "--json", Help: "in JSON"}

const (
	jobArg     = "[<machine>/]<id>"
	machineArg = "<machine>"
)

// All of them, in the order the help shows them.
var All = []Command{
	{Name: "status", Group: look, What: "what is running and what is waiting",
		Options: []Option{{Name: "--here", Help: "only the jobs of the project of this folder"}, inJSON},
		More: "With --here come the jobs of this project in all its worktrees, whichever of your machines launched them, and the last five that finished of those launched on this one. " +
			"Its JSON is an object with project, running, queue, recent and unseen, the machines that do not answer. In each job, id is what `trun cancel` takes, from is the machine that launched it, machine the one that runs it (null while it waits), " +
			"and position its place in the queue, which is of all the projects.",
		Examples: []string{"trun status --here", "trun status --here --json"}},
	{Name: "top", Group: look, What: "what is running and what is waiting, live", More: "It needs a terminal; without one, `trun status`.", Examples: []string{"trun top"}},
	{Name: "stats", Group: look, What: "how jobs are shared out among your machines and what reserves the most cores",
		Options: []Option{{Name: "--days", Value: "N", valid: positive, needs: "a whole number from 1", Help: "how many days back (7 by default)"},
			{Name: "--summary", Help: "only how they are shared out"}, inJSON},
		More:     "In --json, cpu_hours is what was reserved, cores_granted_h what was granted and cpu_used_h what was used.",
		Examples: []string{"trun stats --days 1 --summary"}},
	{Name: "logs", Group: look, Args: jobArg, Min: 1, Max: 1, What: "output of a job",
		Options:  []Option{{Name: "-f", Help: "goes on until the job ends"}},
		More:     "The id is the number in `[trun] ▶ #12` and in `trun status`. The output of a job is kept on the machine that launched it.",
		Examples: []string{"trun logs 12", "trun logs 12 -f"}},
	{Name: "tasks", Group: look, What: "tasks of this repo, which run with `trun <task>`", Options: []Option{inJSON},
		More: "They are written in the .trun.toml of the project: a table [task.check] with run = \"npm run lint && npm test\".", Examples: []string{"trun tasks"}},
	{Name: "recipe", Group: look, Args: "[prepare [<machine>]]", Max: 2, Options: []Option{inJSON},
		What:     "what the tests of this folder need on the other machines, and how to fix it",
		More:     "With prepare it tries it now, on all of them or on one: 0 if they are ready, 1 if one does not work and 75 if it could not be tried.",
		Examples: []string{"trun recipe", "trun recipe prepare"}},
	{Name: "panel", Group: look, What: "opens the panel in the browser", Person: "open the panel", Examples: []string{"trun panel"}},

	{Name: "cancel", Group: control, Args: jobArg, Min: 1, Max: 1, What: "cancels a job, whichever machine launched it", Examples: []string{"trun cancel 12", "trun cancel mini/12"}},
	{Name: "bump", Group: control, Args: jobArg, Min: 1, Max: 1, What: "puts a job at the front of the queue", More: "Only a job launched on this machine: each one has its own queue.", Examples: []string{"trun bump 12"}},
	{Name: "pause", Group: control, What: "pauses the queue of all your machines", More: "What is running finishes and nothing new starts until `trun resume`.", Examples: []string{"trun pause"}},
	{Name: "resume", Group: control, What: "resumes the queue", Examples: []string{"trun resume"}},
	{Name: "config", Group: control, Args: "[get [<key>] | set <key> <value>]", Max: 3, What: "shows the settings or changes one, which applies at once",
		Examples: []string{"trun config get admission.budget", "trun config set admission.budget 0.5"}},

	{Name: "link", Group: machines, What: "links other machines of your Tailscale account, and updates the older ones", Person: "link machines", Examples: []string{"trun link"}},
	{Name: "unlink", Group: machines, Args: machineArg, Min: 1, Max: 1, What: "removes a machine from all the others", Person: "unlink machines", Examples: []string{"trun unlink mini"}},
	{Name: "order", Group: machines, Args: "[<machine>…]", Max: -1, What: "shows or changes where jobs go first",
		Options:  []Option{{Name: "--free", Help: "to the most idle one; the order only breaks ties"}, inJSON},
		More:     "Without arguments it only shows it. It holds for all your machines.",
		Examples: []string{"trun order", "trun order mini laptop"}},
	{Name: "drain", Group: machines, Args: machineArg, Min: 1, Max: 1, What: "stops sending jobs to a machine", More: "What it has running finishes, and it can go on sending its own.", Examples: []string{"trun drain mini"}},
	{Name: "undrain", Group: machines, Args: machineArg, Min: 1, Max: 1, What: "sends jobs to a machine again", Examples: []string{"trun undrain mini"}},
	{Name: "unlock", Group: machines, Args: machineArg, Min: 1, Max: 1, What: "releases the cores still reserved for a machine that went away", Examples: []string{"trun unlock mini"}},
	{Name: "prune", Group: machines, What: "deletes now the copies of projects that are not used and the dependencies above the maximum",
		Options:  []Option{{Name: "--dry-run", Help: "only says which"}, {Name: "--json", Help: "with --dry-run, in JSON"}},
		Person:   "delete copies and dependencies (anyone can look, with --dry-run)",
		Examples: []string{"trun prune --dry-run"}},

	{Name: "setup", Group: install, What: "configuration, service, and what your agents need to use trun",
		Options: []Option{{Name: "--no-hook", Help: "does not add Claude Code's hook, which stops the heavy commands launched without trun; one already there stays"},
			{Name: "--timeouts", Help: "raises the time limits of Claude Code's commands to 15 minutes, and 60 at most"},
			{Name: "--instructions", Help: "adds trun's instructions to Claude Code's CLAUDE.md and Codex's AGENTS.md without asking; launched by a person, also what they had refused, the hook included"},
			{Name: "--no-instructions", Help: "neither asks about them nor touches those files"}},
		More: "It can be repeated: it leaves what is already there. At the end it asks a person whether to add the instructions; an agent has to ask them and then use --instructions. " +
			"The person's own text about trun is never touched, and what they deleted, changed or refused, only if they launch --instructions themselves: if it finds something it cannot touch, it does the rest and returns 2.",
		Examples: []string{"trun setup", "trun setup --instructions"}},
	{Name: "doctor", Group: install, What: "checks the installation and the connection with each machine", More: "It returns 1 only if something prevents running.", Examples: []string{"trun doctor"}},
	{Name: "install", Group: install, Max: 0, What: "puts this program on this machine: `make install` and the line of `trun link` use it",
		Options:  []Option{{Name: "--from", Value: "FOLDER", valid: written, needs: "a folder", Help: "where the programs are"}, {Name: "--key", Value: "KEY", valid: written, needs: "a key", Help: "of the machine that gives the line"}},
		Examples: []string{"trun install --from dist"}},

	{Name: "help", Group: help, Args: "[<command> | agents]", Max: 1, What: "help of a command, or the guide for agents", Examples: []string{"trun help logs", "trun help agents"}},

	{Name: "hook", Internal: true, What: "Claude Code calls it before each command"},
	{Name: "daemon", Internal: true, What: "the service"},
	{Name: "executor", Internal: true, What: "the service runs with it the jobs of other machines"},
	{Name: "environ", Internal: true, What: "the service reads with it the variables of the terminal"},
	{Name: "entorno", Internal: true, What: "how a service of an earlier version asks for the same"},
}

// Find gives the command with that name; nil if there is none.
func Find(name string) *Command {
	if i := slices.IndexFunc(All, func(c Command) bool { return c.Name == name }); i >= 0 {
		return &All[i]
	}
	return nil
}

func (c *Command) option(name string) *Option {
	if i := slices.IndexFunc(c.Options, func(o Option) bool { return o.Name == name }); i >= 0 {
		return &c.Options[i]
	}
	return nil
}

// TakesValue says whether a word is an option of a job that takes the next one.
func TakesValue(name string) bool {
	o := Job.option(name)
	return o != nil && o.Value != ""
}
