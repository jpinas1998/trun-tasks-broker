package daemon

import (
	"encoding/json"
	"time"

	"trun/core/group"
	"trun/core/history"
	"trun/core/link"
	"trun/core/outcome"
	"trun/core/plan"
	"trun/core/system"
)

// Words is the vocabulary the client speaks. A trun from before RNF-18, which was still running
// when this one was installed, does not say it: it is spoken to in its own.
const Words = 2

// Msg is one JSON line of the local socket (7.3). T says what it is: from the client, run,
// phase, again, done, tunnel, mark, hello, dry, status, stats, job, cancel, bump, pause, resume,
// reload, stop, link and action; from the daemon, queued, admit, none, try, cancel,
// step, ok and error.
type Msg struct {
	T string `json:"t"`
	V int    `json:"v,omitempty"` // from the client: Words

	// run and dry
	Job     *history.Job `json:"job,omitempty"`     // in done, what is known at the end
	Request *Request     `json:"request,omitempty"` // also in again and hello
	Host    string       `json:"host,omitempty"`    // hello: the name that was written
	Adopt   bool         `json:"adopt,omitempty"`   // it was already running when the daemon went down
	LostMS  int64        `json:"lost_ms,omitempty"` // it asks for a turn again under its number: how long it has been without a daemon

	Relaunch *history.Relaunch `json:"relaunch,omitempty"`
	Card     string            `json:"card,omitempty"` // the panel launched it, and it waits to know its number

	// phase
	Phase    string `json:"phase,omitempty"`
	PID      int    `json:"pid,omitempty"`
	CmdFinal string `json:"cmd_final,omitempty"`
	Log      string `json:"log,omitempty"`

	// done
	State string          `json:"state,omitempty"`
	Exit  int             `json:"exit,omitempty"`
	Tests *outcome.Digest `json:"tests,omitempty"`

	// queued, admit and none
	ID       int         `json:"id,omitempty"`
	Position int         `json:"position,omitempty"`
	Reason   string      `json:"reason,omitempty"`
	Running  []string    `json:"running,omitempty"`
	CPU      float64     `json:"cpu,omitempty"`
	Machine  string      `json:"machine,omitempty"`
	Key      string      `json:"key,omitempty"`  // of the machine; in cancel, of whoever launched it
	Away     bool        `json:"away,omitempty"` // it runs on another machine: the tunnel has to be opened
	Network  string      `json:"network,omitempty"`
	Cores    int         `json:"cores,omitempty"`
	Takes    plan.Tenths `json:"cores_taken,omitempty"` // of them, from the budget (0009); in dry, what it is expected to use
	From     string      `json:"from,omitempty"`        // dry: where that comes from
	Climbs   *plan.Step  `json:"climbs,omitempty"`      // dry: how many it could get there, and why (0011, R-10)
	Ports    []int       `json:"ports,omitempty"`       // dry: the ones it opens here, as learnt (0016, R-7)
	// cores: what is known of a test with others than these (0011, R-7)
	Passed   int               `json:"passed_cores,omitempty"` // the most it has ever passed with
	Fewer    *history.Job      `json:"fewer,omitempty"`        // the last one with fewer, if it failed
	Failing  map[string]string `json:"failing,omitempty"`      // where Job failed: the name of each machine, by key
	Limit    *system.Limit     `json:"limit,omitempty"`
	Notice   string            `json:"notice,omitempty"`
	Last     bool              `json:"last,omitempty"`   // here, because no other one could (R-26)
	Before   string            `json:"before,omitempty"` // why it did not go to the first one of the order
	FirstRun *FirstRun         `json:"first_run,omitempty"`
	Broken   []string          `json:"broken,omitempty"`   // the machines where its recipe does not work, once a day
	NotHere  string            `json:"not_here,omitempty"` // what is missing where it was launched: it will not be possible to check it; also in hello

	// hello
	Others int    `json:"others,omitempty"` // how many other machines there are
	Stays  string `json:"stays,omitempty"`  // that build no longer leaves here, and what to declare (R-30)

	Learned *Learned    `json:"learned,omitempty"` // mark
	Suite   *SuiteFiles `json:"suite,omitempty"`   // suite: what is known of the files of a command on the machine of key (0015, R-14)
	Overlap *Overlap    `json:"overlap,omitempty"` // with whom it ran at the same time (0006, R-7)

	// status and stats
	Days    int              `json:"days,omitempty"`
	Project string           `json:"project,omitempty"` // status: what finished lately, only of this one
	All     *State           `json:"all,omitempty"`
	Rows    []history.Row    `json:"rows,omitempty"`
	SumUp   bool             `json:"sum_up,omitempty"` // also the summary (0005, R-8)
	Summary *history.Summary `json:"summary,omitempty"`

	// machines: what the console and the panel do (machines.go)
	Action  string          `json:"action,omitempty"`
	Person  bool            `json:"person,omitempty"` // a person asks for it in a terminal
	Body    json.RawMessage `json:"body,omitempty"`
	Notices []link.Notice   `json:"notices,omitempty"`
	Step    *link.Step      `json:"step,omitempty"`
	Error   string          `json:"error,omitempty"`
	Code    string          `json:"code,omitempty"` // the one in 7.5, if it has one
}

// Request is what has to be known about a job to choose a machine for it. It is the same for the
// trund of whoever launches as for that of whoever runs it.
type Request struct {
	Project     string            `json:"project"`
	Folder      string            `json:"folder"`
	Mode        string            `json:"mode"`
	Max         int               `json:"max"`
	Cores       int               `json:"cores"`
	Runner      string            `json:"runner,omitempty"`
	Host        string            `json:"host,omitempty"` // key
	Here        string            `json:"here,omitempty"`
	LocalReason string            `json:"local_reason,omitempty"` // what --reason said
	Forbid      bool              `json:"forbid,omitempty"`
	Requires    []string          `json:"requires,omitempty"`
	Tools       []string          `json:"tools,omitempty"`
	Lock        string            `json:"lock,omitempty"`
	Toml        string            `json:"toml,omitempty"`
	Fingerprint string            `json:"fingerprint,omitempty"` // of the command and its folder
	Command     string            `json:"command,omitempty"`     // the same, without its variables nor where its program is (0016, R-6)
	Avoid       map[string]string `json:"avoid,omitempty"`
	Recheck     bool              `json:"recheck,omitempty"`
	WasMissing  bool              `json:"was_missing,omitempty"`
	NotHere     string            `json:"not_here,omitempty"`
	OwnWait     bool              `json:"own_wait,omitempty"`
	Loose       bool              `json:"loose,omitempty"` // neither git nor .trun.toml: it does not belong to any project

	OwnMode bool  `json:"own_mode,omitempty"` // Mode and Max are the project's, and not the common setting
	Alone   bool  `json:"alone,omitempty"`    // with no other of its project on that machine (0006, R-8)
	Again   bool  `json:"again,omitempty"`    // because it overlapped with others, and not because --alone asks for it
	Use     *Use  `json:"use,omitempty"`      // nil: it comes from an earlier version
	UsualMS int64 `json:"usual_ms,omitempty"` // how long it usually takes; trund fills it in for the others

	Expected plan.Tenths `json:"cores_expected,omitempty"` // what it is expected to use: that too (0009, R-7)

	// Of a test that may be given more cores than it asks for (0011)
	Most         int         `json:"most_cores,omitempty"`          // the ones it could use up; 0, none more
	Same         int         `json:"same_cores,omitempty"`          // it is repeated: the ones the first run had (R-8)
	Step         int         `json:"step_cores,omitempty"`          // on the machine that is asked for room; trund fills it in
	StepExpected plan.Tenths `json:"step_cores_expected,omitempty"` // what it is expected to use with them; that too

	Needs   []plan.Need `json:"needs,omitempty"`    // its recipes, and the runner that uses each one (0007)
	Setting string      `json:"setting,omitempty"`  // fingerprint of its test values and its checks
	Around  string      `json:"around,omitempty"`   // and of the rest of what its project says
	Bare    bool        `json:"bare,omitempty"`     // NotHere is only that nothing is installed here
	NoTrial bool        `json:"no_trial,omitempty"` // it names something that does not travel
}

// Use is what a job shares with others of its project and of its folder, as whoever launches it sees
// it (0016, R-1 to R-3).
type Use struct {
	Here   []string `json:"here,omitempty"`   // on the machine that launches it, with its terminal
	Away   []string `json:"away,omitempty"`   // on the others, with what travels
	Says   bool     `json:"says,omitempty"`   // the project declares it
	Open   bool     `json:"open,omitempty"`   // on the others, a variable of theirs could make it use its database
	Names  []string `json:"names,omitempty"`  // the variables of that kind it brings, which hold over theirs
	Writes bool     `json:"writes,omitempty"` // it needs its folder for itself
	Kind   string   `json:"kind"`             // the runners of all its parts
	Types  bool     `json:"types,omitempty"`  // it only checks types: it reads its folder and nothing else

	Folder   []string `json:"folder,omitempty"`   // what it writes in its folder, if another one could write the same
	Unknown  bool     `json:"unknown,omitempty"`  // trun does not know what it does
	Environs []string `json:"environs,omitempty"` // where its dependencies really are
	Installs bool     `json:"installs,omitempty"` // and it changes them
}

// kind are the runners of all its parts (0006, R-7).
func (p *Request) Kind() string {
	if p.Use != nil {
		return p.Use.Kind
	}
	return p.Runner
}

func (p *Request) plan(id int) *plan.Job {
	t := &plan.Job{ID: id, Requested: max(1, p.Cores), Runner: p.Runner, QueuedAt: time.Now()}
	p.putInto(t)
	return t
}

func (p *Request) putInto(t *plan.Job) {
	t.Project, t.Folder, t.Mode, t.Max = p.Project, p.Folder, p.Mode, p.Max
	t.Host, t.Here, t.LocalReason, t.Forbid, t.Requires, t.Tools = p.Host, p.Here, p.LocalReason, p.Forbid, p.Requires, p.Tools
	t.Lock, t.Toml, t.Avoid, t.Recheck, t.WasMissing = p.Lock, p.Toml, p.Avoid, p.Recheck, p.WasMissing
	t.NotHere, t.OwnWait, t.Fingerprint, t.Command = p.NotHere, p.OwnWait, p.Fingerprint, p.Command
	t.Needs, t.Setting, t.Around, t.Bare, t.NoTrial = p.Needs, p.Setting, p.Around, p.Bare, p.NoTrial
	t.OwnMode, t.Alone, t.Says, t.Usual = p.OwnMode, p.Alone, false, time.Duration(p.UsualMS)*time.Millisecond
	if t.Expected, t.Steps = p.Expected, nil; p.Step > 0 {
		t.Steps = map[string]plan.Step{plan.AnyMachine: {Cores: p.Step, Expected: p.StepExpected}}
	}
	if u := p.Use; u != nil {
		t.UsesHere, t.Uses, t.Says, t.Writes, t.Kind, t.Types = u.Here, u.Away, u.Says, u.Writes, u.Kind, u.Types
		t.Leaves, t.Unknown, t.Environs, t.Installs = u.Folder, u.Unknown, u.Environs, u.Installs
	} else { // whoever does not say it could use anything
		t.UsesHere, t.Uses, t.Writes, t.Kind, t.OwnMode = []string{plan.Common}, []string{plan.Common}, true, p.Runner, true
	}
}

// FirstRun says whether that command has already passed on the machine that is going to run it,
// and how many tests were skipped the last time it was checked (R-20 and R-27).
type FirstRun struct {
	Past    bool `json:"past,omitempty"`
	Skipped int  `json:"skipped,omitempty"`
}

// Learned is what is learnt from a job: that a machine is good for it, that it is not, or that
// that build stays where it is launched.
type Learned struct {
	DidInstall  bool       `json:"did_install,omitempty"` // the dependencies have been installed there: the mark for that no longer holds
	Peer        string     `json:"peer,omitempty"`        // key of the one that ran it
	Fits        int        `json:"fits,omitempty"`        // cores: there it failed with more, and the same code passed with these (0011, R-7)
	Unsure      bool       `json:"unsure,omitempty"`      // or only went better with them: nothing is said of its runner (R-8)
	Project     string     `json:"project"`
	Runner      string     `json:"runner,omitempty"`
	Fingerprint string     `json:"fingerprint,omitempty"`
	Uses        []string   `json:"uses,omitempty"` // the programs of the command
	Good        bool       `json:"good,omitempty"`
	Skipped     int        `json:"skipped,omitempty"`
	Mark        *plan.Mark `json:"mark,omitempty"`
	Stays       string     `json:"stays,omitempty"`
	Together    *Together  `json:"together,omitempty"` // how it ended, if it overlapped with others of its project
	Ran         *Ran       `json:"ran,omitempty"`      // how it ended there, whatever it had around it

	// Of the recipes (0007)
	Needs        []plan.Need   `json:"needs,omitempty"`
	Setting      string        `json:"setting,omitempty"`
	Around       string        `json:"around,omitempty"`
	Loaded       *Loaded       `json:"loaded,omitempty"`        // where it was launched
	Forget       bool          `json:"forget,omitempty"`        // a test fails there: another command may have it too (R-18)
	LoadsNothing string        `json:"loads_nothing,omitempty"` // there, and it does where it was launched: the cause
	NotInstalled *NotInstalled `json:"not_installed,omitempty"`

	Suite *history.Learnt `json:"suite,omitempty"` // of the files of a test suite (0015, R-14)
}

// NotInstalled is a recipe that failed on installing in a job.
type NotInstalled struct {
	plan.Ready
	Code   int    `json:"code"`
	Output []byte `json:"output,omitempty"`
}

// RunningJob is a job running on a machine, as it tells the others.
type RunningJob struct {
	Origin      string    `json:"origin"` // key of whoever launched it
	Since       string    `json:"since,omitempty"`
	ID          int       `json:"id"`
	Project     string    `json:"project"`
	Folder      string    `json:"folder"`
	Repo        string    `json:"repo"`
	Worktree    string    `json:"worktree"`
	Runner      string    `json:"runner"`
	CommandLine string    `json:"command_line"`
	Cores       int       `json:"cores"`
	StartedAt   time.Time `json:"started_at"`

	Takes plan.Tenths `json:"cores_taken,omitempty"` // from the budget (0009); 0 in an earlier version: all of them

	Uses   []string `json:"uses,omitempty"` // what it shares there with others of its project (0006)
	Writes bool     `json:"writes,omitempty"`
	Kind   string   `json:"kind,omitempty"` // the runners of all its parts; empty in an earlier version
	Toml   string   `json:"toml,omitempty"`

	UsualMS int64 `json:"usual_ms,omitempty"` // how long it usually takes; 0, it is not known

	Trial bool `json:"trial,omitempty"` // it is not a job: it prepares the environment of one (0007, R-10)
	Helps bool `json:"helps,omitempty"` // it runs files of a test suite that runs on another machine (0015, R-4)
}

// job is how the planner sees it.
func (c RunningJob) job() *plan.Job {
	t := &plan.Job{ID: c.ID, Origin: c.Origin, Project: c.Project, Folder: c.Folder, Granted: c.Cores, Takes: c.Takes, Runner: c.Runner, Uses: c.Uses, UsesHere: c.Uses, Writes: c.Writes, Kind: c.Kind,
		Trial: c.Trial, Helps: c.Helps, Toml: c.Toml, Usual: time.Duration(c.UsualMS) * time.Millisecond, Started: c.StartedAt}
	if c.Helps {
		t.ID = -c.ID
	}
	if c.Kind == "" {
		t.Uses, t.UsesHere, t.Writes, t.Kind = []string{plan.Common}, []string{plan.Common}, true, c.Runner
	}
	return t
}

// State is the full snapshot of the daemon: what status and top show.
type State struct {
	Version  string         `json:"version"`
	PID      int            `json:"pid"`
	Paused   bool           `json:"paused"`
	Machines []MachineState `json:"machines"`
	Running  []history.Job  `json:"running"`
	Queue    []InQueue      `json:"queue"`
	Recent   []history.Job  `json:"recent"`
	Mode     string         `json:"mode"`
	Notices  []link.Notice  `json:"notices,omitempty"`
	Config   string         `json:"config,omitempty"` // what is wrong in config.toml
	Port     string         `json:"port,omitempty"`   // why the machines' one cannot be opened
}

// Neighbours is the answer to "which machines can I link".
type Neighbours struct {
	Peers   []link.Neighbour `json:"peers"`
	Missing string           `json:"missing,omitempty"`
}

// Choice are the ticked machines, by their identity in Tailscale.
type Choice struct {
	IDs []string `json:"ids"`
}

type Previous = group.Previous

// Cleaned is the answer to `trun prune`: how many copies have been removed here and who has been
// asked for the same.
type Cleaned struct {
	Here   int       `json:"here"`
	Gone   []Rubbish `json:"gone,omitempty"`
	Others []string  `json:"others,omitempty"`
}

// States of a machine.
const (
	OnlineState  = "online"
	HeldBack     = "held_back"
	Down         = "down"
	SwitchedOff  = "unused"
	OtherVersion = "other_version"
)

type MachineState struct {
	Key          string   `json:"key"`
	Name         string   `json:"name"`
	Self         bool     `json:"self,omitempty"`
	System       string   `json:"system"`
	CPU          float64  `json:"cpu"`
	InUse        int      `json:"cores_in_use"` // Taken, rounded up
	Budget       int      `json:"budget"`
	Logical      int      `json:"logical_cores"`
	State        string   `json:"state"`
	Use          bool     `json:"use"`
	HeldBack     bool     `json:"held_back,omitempty"` // it does not admit because of the CPU
	Capabilities []string `json:"capabilities"`
	Version      string   `json:"version"`
	Since        int64    `json:"since,omitempty"` // offline since, in ms

	Network  string  `json:"network,omitempty"`
	MS       float64 `json:"latency_ms,omitempty"`
	Direct   bool    `json:"direct,omitempty"`
	Repeater string  `json:"relay,omitempty"`
	Notice   string  `json:"notice,omitempty"`

	RunningJobs []RunningJob `json:"running_jobs,omitempty"`
	Marks       []plan.Mark  `json:"marks,omitempty"`
	Recipes     []plan.Ready `json:"recipes,omitempty"`    // how the ones it has tried are there (0007, R-14)
	Apart       []ApartPair  `json:"apart,omitempty"`      // runners that do not overlap there, because they clashed (0006, R-9)
	NotTaking   string       `json:"not_taking,omitempty"` // why it takes no jobs from others
	DiskGB      float64      `json:"disk_gb,omitempty"`    // free

	// Panel (0004)
	LaunchedJobs []Launched `json:"launched,omitempty"`
	CPUHour      []int      `json:"cpu_hour,omitempty"` // average of each minute of the last hour
	RAM          float64    `json:"ram_gb,omitempty"`
	RAMUsed      float64    `json:"ram_used_gb,omitempty"`
	NoSession    string     `json:"no_session,omitempty"` // the command still needed for it to go on after the session closes
	Startup      string     `json:"startup,omitempty"`    // how it starts on power-up
	Cleanup      *Cleanup   `json:"cleanup,omitempty"`
	Claude       Claude     `json:"claude"`
	Clock        int64      `json:"clock,omitempty"`       // its time, to compare its times with the one here
	ByResource   bool       `json:"by_resource,omitempty"` // it understands concurrency = "resource" (0006, R-16)
	ByRecipe     bool       `json:"by_recipe,omitempty"`   // it tries recipes before taking jobs (0007, R-8)
	ByFile       bool       `json:"by_file,omitempty"`     // it can run some files of a suite of another one (0015)

	Taken plan.Tenths `json:"cores_taken"`      // from its budget, by its jobs (0009, R-8)
	ByUse bool        `json:"by_use,omitempty"` // reserve = "used": a job takes there what it is expected to use

	TestCores int `json:"test_cores_max,omitempty"` // what a long test may be given there (0011); 0 in an earlier version

	Updating bool `json:"updating,omitempty"` // it was asked for from here and has not been applied yet
}

// Launched is a job queued or running, as told by the machine that launched it. It is named by
// machine and number (0004, R-3).
type Launched struct {
	From        string      `json:"from"`
	ID          int         `json:"id"`
	Project     string      `json:"project"`
	Loose       bool        `json:"loose,omitempty"`
	Repo        string      `json:"repo"`
	Worktree    string      `json:"worktree"`
	Runner      string      `json:"runner"`
	CommandLine string      `json:"command_line"`
	Origin      string      `json:"origin"`
	State       string      `json:"state"`          // queued, copying, installing or running
	Peer        string      `json:"peer,omitempty"` // where it runs
	Cores       int         `json:"cores,omitempty"`
	Takes       plan.Tenths `json:"cores_taken,omitempty"`
	Helper      string      `json:"helper,omitempty"` // and the one that runs some of its files meanwhile (0015, R-18)
	HelperCores int         `json:"helper_cores,omitempty"`

	Help      *history.Help `json:"help,omitempty"` // the same with when it joined, and also once it has ended
	Position  int           `json:"position,omitempty"`
	Reason    string        `json:"reason,omitempty"` // why it waits
	QueuedAt  time.Time     `json:"queued_at"`
	StartedAt time.Time     `json:"started_at,omitzero"`

	Measures *history.Measures `json:"measures,omitempty"` // what it has waited, while it is in the queue (0005)
}

// Claude says in how many Claude Code folders of a machine the notice is (R-16).
type Claude struct {
	Folders    int `json:"folders"`
	WithNotice int `json:"with"`
}

type InQueue struct {
	history.Job
	Position int    `json:"position"`
	Reason   string `json:"reason"`
}
