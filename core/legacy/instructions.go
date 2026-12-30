package legacy

// Text is one that an earlier version gave to copy: how many lines it has and the start of the
// SHA-256 of all of them, without the spaces at the end of each one.
type Text struct {
	Lines int
	Sum   string
}

// Instructions are the ones for CLAUDE.md and AGENTS.md from before 0013, which the person pasted by
// hand.
var Instructions = []Text{
	{14, "9b3c955aa60a9d67"}, // from before RNF-18
	{14, "76a2c9da7167b5ec"},
	{14, "f7bb8bc7fae01f33"},
}
