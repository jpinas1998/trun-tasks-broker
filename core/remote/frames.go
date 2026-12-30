// Package remote is the conversation between whoever launches a job and whoever runs it on
// another machine (0003). Both ends are the `trun` command: the trunds only carry it.
package remote

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"sync"

	"trun/core/process"
	"trun/core/recipe"
	"trun/core/suite"
	"trun/core/system"
)

// Kinds of frame.
const (
	THost       = 'A' // trund → executor: HostInfo, first of all
	TOrder      = 'O' // whoever launches → executor: Order
	THas        = 'T' // executor → whoever launches: which copy is already there
	TCopy       = 'C' // whoever launches → executor: Copy
	TData       = 'D' // chunk of the package of the copy, or of what comes back
	TDataEnd    = 'd'
	TPhase      = 'F' // executor → whoever launches: Phase
	TStdout     = 's'
	TStderr     = 'e'
	TKeys       = 'k'
	TCloseInput = 'c' // the pipe data could come through was closed
	TSize       = 'w'
	TSignal     = 'n' // one byte: the signal
	TTerminate  = 'x' // terminate the whole tree; one byte: the seconds it is given
	TProceed    = 'a' // whoever launches knows it is about to start: it can no longer be repeated (R-25)
	TSecrets    = 'q' // executor → whoever launches: those of its environment, so that they are not stored here
	TEnd        = 'Z' // executor → whoever launches: End
	TBye        = 'z' // whoever launches: I have it all
	TSuite      = 'S' // what the two runs of a test suite tell each other (0015): suite.Message

	chunk    = 64 << 10
	maxFrame = 32 << 20
	Protocol = 1
)

// Pipe carries frames in both directions.
type Pipe struct {
	r  *bufio.Reader
	mu sync.Mutex
	w  io.Writer
}

func NewPipe(r io.Reader, w io.Writer) *Pipe { return &Pipe{r: bufio.NewReaderSize(r, chunk), w: w} }

func (t *Pipe) Send(kind byte, b []byte) error {
	c := make([]byte, 5, 5+len(b))
	c[0] = kind
	binary.BigEndian.PutUint32(c[1:], uint32(len(b)))
	t.mu.Lock()
	defer t.mu.Unlock()
	_, err := t.w.Write(append(c, b...))
	return err
}

func (t *Pipe) SendJSON(kind byte, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return t.Send(kind, b)
}

func (t *Pipe) Receive() (kind byte, b []byte, err error) {
	var c [5]byte
	if _, err = io.ReadFull(t.r, c[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(c[1:])
	if n > maxFrame {
		return 0, nil, fmt.Errorf("frame of %d bytes", n)
	}
	b = make([]byte, n)
	_, err = io.ReadFull(t.r, b)
	return c[0], b, err
}

// writer sends what is written as frames of one kind.
type writer struct {
	t    *Pipe
	kind byte
}

func (e writer) Write(b []byte) (n int, err error) {
	for len(b) > 0 {
		x := b[:min(len(b), chunk)]
		if err := e.t.Send(e.kind, x); err != nil {
			return n, err
		}
		n += len(x)
		b = b[len(x):]
	}
	return n, nil
}

// Writer sends whatever is written to it as frames of that kind.
func (t *Pipe) Writer(kind byte) io.Writer { return writer{t, kind} }

// HostInfo is what the machine that runs it provides.
type HostInfo struct {
	Peer    string       `json:"peer"` // the folder of whoever launches
	Key     string       `json:"key"`
	Limit   system.Limit `json:"limit"`
	Threads bool         `json:"threads"` // a single thread in the numeric libraries (RF-27)
	Environ []string     `json:"environ"`

	FromScratch bool `json:"from_scratch,omitempty"` // what is installed there of its recipes is no good
}

// Order is what whoever launches asks for.
type Order struct {
	ID          int              `json:"id"`
	Root        string           `json:"root"` // where it is launched
	Copy        string           `json:"copy"` // name of the folder at the target
	Cwd         string           `json:"cwd"`  // inside the project
	Argv        []string         `json:"argv"`
	Vars        []string         `json:"vars"`             // written before the command
	Environ     []string         `json:"environ"`          // the ones that do travel (R-13)
	Values      []string         `json:"values,omitempty"` // of the tests: the command and the checks get them, and the installation does not (0007, R-7)
	Umask       int              `json:"umask"`
	Cores       int              `json:"cores"`
	Terminal    process.Terminal `json:"terminal"`
	Quiet       bool             `json:"quiet,omitempty"`        // the input is a pipe that brings nothing yet: it must wait there too
	Deps        []recipe.Step    `json:"deps"`                   // for an earlier version, which knows no recipes
	Recipes     []recipe.Recipe  `json:"recipes,omitempty"`      // what it needs (0007, R-1)
	FromScratch bool             `json:"from_scratch,omitempty"` // whatever is installed is no good
	ComesBack   []string         `json:"comes_back"`             // outputs
	WholeOnes   bool             `json:"all_whole,omitempty"`    // that command generates them: they replace the ones here
	Repeats     bool             `json:"repeats,omitempty"`      // it can be run again on another machine
	Trial       *Trial           `json:"trial,omitempty"`        // it is not a job: the command is not run (0007, R-8)
	Reports     []string         `json:"reports"`                // files the command names, with the paths from here

	// 0012. Without a project, the one that sends it is of an earlier version, and nothing is shared.
	Project string   `json:"project,omitempty"`
	Share   *bool    `json:"share,omitempty"`   // what the project says of it
	Install []string `json:"install,omitempty"` // variables that reach the installation: the command does not get them from here

	Suite *suite.Order `json:"suite,omitempty"` // another machine may run part of it, or this one runs part of what another does (0015)
}

// Copy announces which snapshot is to be put in place. Without HasData, the executor already has
// it.
type Copy struct {
	Commit   string `json:"commit"`
	Excludes string `json:"excludes"`
	Branch   string `json:"branch,omitempty"` // empty if git is not used there
	Whole    bool   `json:"whole"`
	HasData  bool   `json:"has_data"`
}

// Has is the last copy there. Error says why it has to be sent whole.
type Has struct {
	Commit string `json:"commit"`
	Error  string `json:"error,omitempty"`
}

// Phases of a job on another machine.
const (
	PhaseTaken      = "taken" // the copy is there: a trial goes on even if whoever asked for it goes away
	PhaseInstalling = "installing"
	PhaseRunning    = "running"
)

type Phase struct {
	Phase    string `json:"phase"`
	TextLine string `json:"text,omitempty"`
	Reuses   bool   `json:"reuses,omitempty"` // the text is not a command: it takes what another job installed (0012)
	Waits    bool   `json:"waits,omitempty"`  // and that job has not finished
	SyncMS   int64  `json:"sync_ms,omitempty"`
	DepsMS   int64  `json:"deps_ms,omitempty"`
}

// Stages it can end at without the command having run.
const (
	StageCopy    = "copy"
	StageDeps    = "dependencies"
	StageMissing = "missing"
)

// End says how it ended.
type End struct {
	Code         int      `json:"code"`
	Stage        string   `json:"stage,omitempty"` // empty: the command ran
	Detail       string   `json:"detail,omitempty"`
	Missing      string   `json:"missing,omitempty"` // the tool that is not there
	Recipe       string   `json:"recipe,omitempty"`  // the one that could not be installed
	Output       []byte   `json:"output,omitempty"`  // that of the installation that failed
	SyncMS       int64    `json:"sync_ms"`
	DepsMS       int64    `json:"deps_ms"`
	MS           int64    `json:"ms"`
	System       string   `json:"system"`
	Changed      []string `json:"changed,omitempty"`
	Added        []string `json:"added,omitempty"`
	Ignored      []string `json:"ignored,omitempty"`
	StillMissing []string `json:"still_missing,omitempty"` // outputs that were expected and are not there
	NoFallback   string   `json:"no_fallback,omitempty"`   // the command ended, but what it leaves could not be sent

	Commit string  `json:"commit,omitempty"` // the code it was tried with
	Tried  []Tried `json:"tried,omitempty"`

	Used process.Used `json:"used,omitzero"` // by the command, without the installation

	Around json.RawMessage `json:"around,omitempty"` // what trund knows of the ones it ran next to (0006, R-7)

	Suite *suite.Outcome `json:"suite,omitempty"` // nil if nothing was added to the command
}
