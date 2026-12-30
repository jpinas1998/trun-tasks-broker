package cli

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"trun/internal/client"
	"trun/internal/daemon"
	"trun/internal/remote"
)

// 0012, CA-19: whether what is installed is shared, with how many, or why not and what changes it.
func TestSharingAsItIsRead(t *testing.T) {
	const line = "    If what it installs does not depend on the code of the branch, share it, in .trun.toml:\n      [dependencies]\n      share = true\n"
	on := func(s daemon.Shared) []client.SharedOn { return []client.SharedOn{{Peer: "mac", Shared: s}} }
	for _, x := range []struct {
		s    client.Sharing
		want string
	}{
		{client.Sharing{}, ""},
		{client.Sharing{Machines: on(daemon.Shared{Copies: 3})}, "  On mac, shared by 3 copies.\n"},
		{client.Sharing{Machines: on(daemon.Shared{Cannot: true})}, "  On mac each copy installs its own: trun cannot share dependencies on that machine.\n"},
		{client.Sharing{Sharing: remote.Sharing{Why: "a script", Line: "share = true"}, Machines: on(daemon.Shared{Why: "a script", Line: "share = true"})}, "  Each copy installs its own: a script.\n" + line},
		{client.Sharing{Machines: on(daemon.Shared{Why: "a script", Line: "share = true"})}, "  On mac this copy has its own for now: it will be shared the next time they are installed.\n"},
		{client.Sharing{Machines: on(daemon.Shared{})}, "  On mac this copy has its own for now: it will be shared the next time they are installed.\n"},
		{client.Sharing{Machines: on(daemon.Shared{Why: "x is installed from a path of the project"})}, "  Each copy installs its own: x is installed from a path of the project.\n"},
	} {
		var b strings.Builder
		sharing(func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }, x.s)
		if b.String() != x.want {
			t.Errorf("%q", b.String())
		}
	}
}

// CA-15 and CA-19: what a clean-up would delete names each environment once.
func TestGarbageAsItIsRead(t *testing.T) {
	used := time.Now().Add(-72 * time.Hour)
	s := garbage(daemon.Garbage{Peer: "mac", Items: []daemon.Rubbish{
		{Kind: daemon.Dependencies, Name: "acme/shop, Node", Bytes: 1 << 30, Used: used, Shared: true, In: []string{"nuc/a", "nuc/b", "nuc/c"}},
		{Kind: daemon.Dependencies, Name: "acme/api, Python", Bytes: 1 << 30, Used: used, Shared: true, UpTo: true},
		{Kind: daemon.Dependencies, Name: "own@main from nuc", Bytes: 1 << 30, Used: used, In: []string{"nuc/own"}},
		{Kind: daemon.Dependencies, Name: "acme/shop, Python", Bytes: 1 << 30, Used: used, Shared: true, In: []string{"nuc/a", "nuc/b"}},
		{Kind: daemon.Dependencies, Name: "from an earlier version", Bytes: 1 << 30, Used: used}}})
	for _, x := range []string{"mac: the dependencies of 5 copies, 1 environment that no copy uses (up to 5.0 GB)", "acme/shop, Node ", "  in 3 copies\n", "  in 2 copies\n", "  in no copy  up to that much: uv keeps part of it"} {
		if !strings.Contains(s, x) {
			t.Errorf("%q is missing in:\n%s", x, s)
		}
	}
	if strings.Count(s, "  in ") != 3 {
		t.Error(s)
	}
}
