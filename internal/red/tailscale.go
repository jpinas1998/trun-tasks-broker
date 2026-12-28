// Package network knows which machines are from the same account, at which addresses each one is
// and which network is best to talk to them: the Wi-Fi if it answers and Tailscale only if not
// (0002, R-18 to R-24).
package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// PeerNode is a machine of the Tailscale account.
type PeerNode struct {
	ID          string   `json:"id"`
	Name        string   `json:"nombre"`
	System      string   `json:"sistema"` // macos, linux, windows…
	IPs         []string `json:"ips"`
	OnlineState bool     `json:"en_linea"`
	Direct      string   `json:"directo,omitempty"` // address over which Tailscale goes direct
	Repeated    string   `json:"repetidor,omitempty"`
	Port        int      `json:"-"` // only in tests: several machines in one
}

// Account is what Tailscale says of this machine and of your others.
type Account struct {
	Missing string // the missing step, or empty if it is ready
	Yo      PeerNode
	OwnerID int64
	Peers   []PeerNode // of the same account, without phones or tagged machines
}

const (
	NeedsInstall  = "Tailscale is missing on this machine: install it from https://tailscale.com/download and sign in with your account."
	NeedsLogin    = "You have not signed in to Tailscale: open it and log in, or run `tailscale up`."
	NeedsApproval = "Tailscale is installed, but this machine still has to be approved in your account: do it at https://login.tailscale.com/admin/machines."
	NeedsStart    = "Tailscale is stopped: open it, or run `tailscale up`."
)

// envTailscale allows using another program in tests.
const envTailscale = "TRUN_TAILSCALE"

func program() string {
	if p := os.Getenv(envTailscale); p != "" {
		return p
	}
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p
	}
	for _, p := range []string{"/usr/local/bin/tailscale", "/opt/homebrew/bin/tailscale", "/usr/bin/tailscale", "/usr/sbin/tailscale",
		"/Applications/Tailscale.app/Contents/MacOS/Tailscale"} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func ask(ctx context.Context, args ...string) ([]byte, error) {
	p := program()
	if p == "" {
		return nil, exec.ErrNotFound
	}
	ctx, end := context.WithTimeout(ctx, 5*time.Second)
	defer end()
	c := exec.CommandContext(ctx, p, args...)
	if strings.HasSuffix(p, "/Contents/MacOS/Tailscale") {
		c.Env = append(os.Environ(), "TAILSCALE_BE_CLI=1") // without this it opens the application
	}
	return c.Output()
}

type tsNode struct {
	ID, HostName, DNSName, OS, CurAddr, Relay string
	UserID                                    int64
	TailscaleIPs, Tags                        []string
	Online                                    bool
	TrunPuerto                                int
}

func (n tsNode) peerNode() PeerNode {
	name, _, _ := strings.Cut(n.DNSName, ".")
	if name == "" {
		name = strings.ToLower(n.HostName)
	}
	so := strings.ToLower(n.OS)
	return PeerNode{ID: n.ID, Name: name, System: so, IPs: n.TailscaleIPs, OnlineState: n.Online, Direct: n.CurAddr, Repeated: n.Relay, Port: n.TrunPuerto}
}

// MyAccount asks Tailscale which machines you have.
func MyAccount(ctx context.Context) Account {
	b, err := ask(ctx, "status", "--json")
	var s struct {
		BackendState string
		Self         *tsNode
		Peer         map[string]tsNode
	}
	if json.Unmarshal(b, &s) != nil || s.BackendState == "" {
		if errors.Is(err, exec.ErrNotFound) {
			return Account{Missing: NeedsInstall}
		}
		return Account{Missing: NeedsStart}
	}
	switch s.BackendState {
	case "Running":
	case "NeedsMachineAuth":
		return Account{Missing: NeedsApproval}
	case "NeedsLogin", "NoState":
		return Account{Missing: NeedsLogin}
	default:
		return Account{Missing: NeedsStart}
	}
	if s.Self == nil || len(s.Self.TailscaleIPs) == 0 {
		return Account{Missing: NeedsStart}
	}
	c := Account{Yo: s.Self.peerNode(), OwnerID: s.Self.UserID}
	ownOnes(s.Self.TailscaleIPs)
	for _, p := range s.Peer {
		if p.UserID != s.Self.UserID || len(p.Tags) > 0 || !slices.Contains([]string{"macos", "linux", "windows"}, strings.ToLower(p.OS)) {
			continue
		}
		c.Peers = append(c.Peers, p.peerNode())
	}
	slices.SortFunc(c.Peers, func(a, b PeerNode) int { return strings.Compare(a.Name, b.Name) })
	return c
}

// Who asks this machine's Tailscale whose an incoming connection is. It only answers for those
// of its same account, without tags (R-7).
func Who(ctx context.Context, remoteOne string) (PeerNode, error) {
	b, err := ask(ctx, "whois", "--json", remoteOne)
	if err != nil {
		return PeerNode{}, errors.New("it is not known whose the connection is: Tailscale does not answer for it")
	}
	var w struct {
		Node struct {
			StableID, Name, ComputedName string
			User                         int64
			Tags                         []string
		}
		UserProfile struct{ ID int64 }
	}
	if err := json.Unmarshal(b, &w); err != nil {
		return PeerNode{}, err
	}
	c := MyAccount(ctx)
	switch {
	case c.Missing != "":
		return PeerNode{}, errors.New(c.Missing)
	case len(w.Node.Tags) > 0:
		return PeerNode{}, errors.New("it is a tagged machine, without an owner")
	case w.UserProfile.ID == 0 || w.UserProfile.ID != c.OwnerID:
		return PeerNode{}, errors.New("it is from another Tailscale account")
	}
	n, _, _ := strings.Cut(w.Node.Name, ".")
	if n == "" {
		n = w.Node.ComputedName
	}
	return PeerNode{ID: w.Node.StableID, Name: n}, nil
}

// System of this machine, with the name the capabilities use.
func System() string {
	if runtime.GOOS == "darwin" {
		return "macos"
	}
	return runtime.GOOS
}

func portOf(dir string) (host string, port int) {
	a, err := netip.ParseAddrPort(dir)
	if err == nil {
		return a.Addr().String(), int(a.Port())
	}
	i := strings.LastIndexByte(dir, ':')
	if i < 0 {
		return dir, 0
	}
	p, _ := strconv.Atoi(dir[i+1:])
	return dir[:i], p
}

// InstallLine is what gets pasted in another machine's terminal to put trun on it (0002, R-1).
// Empty if Tailscale is not there.
func InstallLine(ctx context.Context, port int) string {
	for _, ip := range MyAccount(ctx).Yo.IPs {
		if strings.Contains(ip, ".") {
			u := fmt.Sprintf("http://%s:%d/instalar", ip, port)
			return "(curl -fsSL " + u + " || wget -qO- " + u + ") | sh"
		}
	}
	return ""
}

// WhyMissing sums up what is missing, so that the panel knows what to show.
func WhyMissing(missing string) string {
	return map[string]string{NeedsInstall: "instalar", NeedsLogin: "sesion", NeedsApproval: "aprobar", NeedsStart: "arrancar"}[missing]
}
