package commands

// Exit codes of trun's own (7.5). The rest are the command's.
const (
	ExitUsage    = 2
	ExitRetry    = 75
	ExitCut      = 76
	ExitTimeout  = 124
	ExitNotFound = 127
)

// Exit says what one of them means and what to do about it.
type Exit struct {
	Code  int
	Means string
	Do    string
}

var Exits = []Exit{
	{ExitUsage, "trun refused: a wrong option, something only a person can do, a command its hook stopped, or a file `trun setup --instructions` left as it was", "read what it says; repeating it will not help"},
	{ExitRetry, "it never ran: --max-wait ran out or no machine can run it", "read why before retrying"},
	{ExitCut, "it was cut off halfway on another machine, and it is not known whether it finished", "check it before repeating it"},
	{ExitTimeout, "--timeout ran out and it was terminated", "raise it, or find out what hangs"},
	{ExitNotFound, "the command does not exist", "check its name and the PATH"},
}

// Code is one of trun's own errors: its name does not change, and it says how to fix it (RF-67).
type Code struct{ Name, Hint string }

// Codes are all the ones that are shown, in the order they are declared.
var Codes []Code

func code(name, hint string) Code {
	Codes = append(Codes, Code{name, hint})
	return Codes[len(Codes)-1]
}

var (
	DaemonUnavailable = code("DAEMON_UNAVAILABLE", "check ~/.trun/daemon.log; it runs locally with low priority")
	QueueTimeout      = code("QUEUE_TIMEOUT", "try again later or raise --max-wait")
	NoCapableMachine  = code("NO_CAPABLE_MACHINE", "run `trun doctor` or check `requires`")
	FallbackForbidden = code("FALLBACK_FORBIDDEN", "wait for another machine or change `local_fallback`")
	PeerUnreachable   = code("PEER_UNREACHABLE", "check that it is on and has a network; `trun doctor` tests the connection")
	VersionMismatch   = code("VERSION_MISMATCH", "a person has to update it, from the panel or with `trun link`")
	LinkLost          = code("LINK_LOST", "check on the other machine whether it finished before launching it again")
	RemotePathMissing = code("REMOTE_PATH_MISSING", "install it on that machine; in the meantime the job goes to another one")
	SyncFailed        = code("SYNC_FAILED", "the job goes to another machine")
	DepsInstallFailed = code("DEPS_INSTALL_FAILED", "find out why on that machine; the job goes to another one")
	FilesLeft         = code("FILES_LEFT", "declare them in `outputs` or repeat with --local")
	ForeignBinaries   = code("FOREIGN_BINARIES", "repeat with --local if it is going to run here")
	LocalForced       = code("LOCAL_FORCED", "remove --local and trun chooses the one with room, or say with --reason what it needs from this one")
	CommandNotFound   = code("COMMAND_NOT_FOUND", "check the name and the PATH; `trun --help` lists trun's own commands")
	ConfigInvalid     = code("CONFIG_INVALID", "fix the file; in the meantime the previous settings still apply")
	ProjectAmbiguous  = code("PROJECT_AMBIGUOUS", "use that name in config.toml")
	NoTestsCollected  = code("NO_TESTS_COLLECTED", "check the filter or the path")
)

// CodeOf is the one with that name; one that is not here, as another version may send, has no hint.
func CodeOf(name string) Code {
	for _, c := range Codes {
		if c.Name == name {
			return c
		}
	}
	return Code{Name: name}
}
