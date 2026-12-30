package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"trun/internal/daemon"
	"trun/internal/link"
)

// Person says whether there is someone in front: a real terminal and no agent (0002, R-6).
func Person() bool {
	return origin() == "terminal" && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

// Agent says whether a known agent launched this.
func Agent() bool { return strings.HasPrefix(origin(), "agent: ") }

// Keyboard is where the person in front types; nil if there is nobody. With taken, the standard input
// is something else, as in `curl … | sh`, and the terminal itself is opened.
func Keyboard(taken bool) *os.File {
	if Person() {
		return os.Stdin
	}
	if !taken || origin() != "terminal" || !term.IsTerminal(int(os.Stdout.Fd())) {
		return nil
	}
	t, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil
	}
	return t
}

// open connects to trund and starts it if needed.
func open() (*Connection, error) {
	c, err := dial()
	if err == nil {
		return c, nil
	}
	if err := start(); err != nil {
		return nil, err
	}
	for limit := time.Now().Add(patience); time.Now().Before(limit); {
		time.Sleep(20 * time.Millisecond)
		if c, err = dial(); err == nil {
			return c, nil
		}
	}
	return nil, err
}

// Action asks for something about the machines and leaves the answer in res, if it is not nil.
func Action(name string, body, res any) error {
	return askSteps(context.Background(), daemon.Msg{T: "action", Action: name}, body, res, nil)
}

// Link links the chosen machines. Cancelling ctx leaves the ones that were already done.
func Link(ctx context.Context, ids []string, progress func(link.Step)) (r []link.Step, err error) {
	return r, askSteps(ctx, daemon.Msg{T: "link"}, daemon.Choice{IDs: ids}, &r, progress)
}

func askSteps(ctx context.Context, m daemon.Msg, body, res any, progress func(link.Step)) error {
	c, err := open()
	if err != nil {
		return fmt.Errorf("trund does not answer: %w", err)
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	if body != nil {
		if m.Body, err = json.Marshal(body); err != nil {
			return err
		}
	}
	m.Person = Person()
	if progress == nil {
		_ = c.SetDeadline(time.Now().Add(10*time.Second + daemon.Patience(m.Action)))
	}
	if err := c.Send(m); err != nil {
		return err
	}
	for {
		r, err := c.Receive()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		switch r.T {
		case "step":
			if progress != nil && r.Step != nil {
				progress(*r.Step)
			}
		case "ok":
			if res == nil || len(r.Body) == 0 {
				return nil
			}
			return json.Unmarshal(r.Body, res)
		case "error":
			return errors.New(r.Error)
		}
	}
}

// Warn tells, after a job, what is waiting for a person. It is answered with `trun`.
func Warn(notices []link.Notice) {
	for _, a := range notices {
		fmt.Fprintf(os.Stderr, "[trun] ⚠ %s %s\n", NoticeText(a), WhatToDo(a))
	}
}

// WhatToDo says how a notice is answered from the terminal.
func WhatToDo(a link.Notice) string {
	return map[string]string{link.NoticeRequest: "A person answers it by typing `trun`.",
		link.NoticeLinked:   "A person dismisses it or undoes it by typing `trun`.",
		link.NoticeUnlinked: "A person dismisses it by typing `trun`."}[a.Kind]
}

// NoticeText says in words what has happened.
func NoticeText(a link.Notice) string {
	switch a.Kind {
	case link.NoticeRequest:
		return fmt.Sprintf("\"%s\", from your account, wants to link with this machine.", a.Who)
	case link.NoticeLinked:
		return fmt.Sprintf("\"%s\" linked this machine with its own on %s.", a.Who, time.UnixMilli(a.When).Format("Jan 2 at 15:04"))
	case link.NoticeUnlinked:
		return "This machine was unlinked from another of yours: it stays on its own, with its settings."
	}
	return ""
}
