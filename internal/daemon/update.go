package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"trun/internal/channel"
	"trun/internal/config"
	"trun/internal/link"
	"trun/internal/plan"
	"trun/internal/programs"
	"trun/internal/version"
)

// offer describes a program that is about to be sent.
type offer struct {
	Platform string `json:"platform"`
	Version  string `json:"version,omitempty"`
	Bytes    int64  `json:"bytes,omitempty"`
	Sum      string `json:"sum,omitempty"`
	Error    string `json:"error,omitempty"`
}

// giveProgram sends another machine of the group the program of a system.
func (d *Daemon) giveProgram(e *channel.Conn, c link.Header) {
	defer e.Close()
	var o offer
	if json.Unmarshal(c.Body, &o) != nil {
		return
	}
	b, err := programs.Load(o.Platform)
	if err != nil {
		_ = e.Send(offer{Error: err.Error()})
		return
	}
	o.Version, o.Bytes, o.Sum = version.Full(), int64(len(b)), programs.Sum(b)
	if e.Send(o) != nil {
		return
	}
	v := e.Live()
	if _, err := v.Write(b); err == nil {
		_ = v.EndWrite()
		_, _ = io.Copy(io.Discard, v) // it waits until the other one has it
	}
}

func (d *Daemon) askProgram(key, platform string) (b []byte, show string, err error) {
	ctx, end := context.WithTimeout(context.Background(), 10*time.Minute)
	defer end()
	c, _ := json.Marshal(offer{Platform: platform})
	e, err := d.network.Open(ctx, key, link.Header{Kind: "program", Body: c})
	if err != nil {
		return nil, "", err
	}
	defer e.Close()
	var o offer
	if err := e.Receive(&o, channel.Silence); err != nil {
		return nil, "", err
	}
	if o.Error != "" {
		return nil, "", errors.New(o.Error)
	}
	if o.Bytes <= 0 || o.Bytes > programs.Maximum {
		return nil, "", errors.New("the program does not have a credible size")
	}
	b = make([]byte, o.Bytes)
	if _, err := io.ReadFull(e.Live(), b); err != nil {
		return nil, "", err
	}
	if programs.Sum(b) != o.Sum {
		return nil, "", errors.New("the program arrived damaged")
	}
	return b, o.Version, nil
}

// update brings this machine and another one to an agreement: the older one takes the program of
// the newer, never the other way round (R-13).
func (d *Daemon) update(key string) error {
	s := d.network.Situation(key)
	switch {
	case key == d.network.Self():
		return errors.New("choose another machine: this one is updated from a newer one")
	case !s.Connected:
		return errors.New("it is not connected")
	}
	switch version.Compare(version.Full(), s.Version) {
	case 0:
		return nil
	case 1:
		d.beginsUpdate(key)
		if err := d.network.Send(key, "update", nil); err != nil {
			d.updateFailed(key, err.Error())
			return err
		}
		return nil
	}
	d.beginsUpdate(key)
	go d.catchUp(key, false)
	return nil
}

func (d *Daemon) beginsUpdate(key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.updateFailures, key)
	d.updating[key] = true
}

// updateFailed remembers why no agreement could be reached with a machine.
func (d *Daemon) updateFailed(key, why string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.updating, key)
	d.updateFailures[key] = why
	d.reg.Printf("could not update with %s: %s", d.name(key), why)
}

// catchUp takes the program of a newer machine and restarts with it when what is running ends.
// If that machine asked for it and it does not work out, it is told.
func (d *Daemon) catchUp(key string, request bool) {
	d.mu.Lock()
	peers := d.renewing
	if peers == "" {
		d.renewing = key
	}
	d.mu.Unlock()
	if peers == key {
		return // already on it, and whoever started will answer
	}
	err := errors.New("it is already updating with another machine")
	if peers == "" {
		err = d.renew(key)
		d.mu.Lock()
		d.renewing, d.plan.Closed = "", false
		d.evaluate()
		d.mu.Unlock()
	}
	if err != nil {
		d.updateFailed(key, err.Error())
		if request {
			_ = d.network.Send(key, "not_updated", err.Error())
		}
	}
}

func (d *Daemon) renew(key string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	newOnes, newer := map[string][]byte{}, ""
	for _, p := range programs.Platforms {
		b, v, err := d.askProgram(key, p)
		if err != nil {
			if p == programs.Is() {
				return err
			}
			continue // the other one does not have it: the one there is stays
		}
		if version.Compare(v, version.Full()) <= 0 {
			return fmt.Errorf("its version (%s) is not newer than this one (%s)", v, version.Full())
		}
		newOnes[p], newer = b, v
	}
	ownBinary := newOnes[programs.Is()]
	if ownBinary == nil {
		return errors.New("it does not have the program for this system")
	}
	// From now on nothing new starts: what waits in the queue goes on afterwards.
	d.reg.Printf("update ready: it will be applied when what is running finishes")
	d.mu.Lock()
	d.plan.Closed = true
	d.mu.Unlock()
	// What was sent by a machine that is no longer linked is not installed.
	expelled := func() error {
		if d.network.Doc().Member(d.network.Self(), key) == nil {
			return errors.New("it is no longer linked")
		}
		return nil
	}
	for {
		if err := expelled(); err != nil {
			return err
		}
		d.mu.Lock()
		// Also what was launched here and runs on another: its connections go through this
		// trund.
		freePort := !slices.ContainsFunc(d.plan.Machines, func(m *plan.Machine) bool { return len(m.Running()) > 0 })
		d.mu.Unlock()
		if freePort {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err := expelled(); err != nil {
		return err
	}
	if err := config.WriteAtomic(exe, ownBinary, 0o755); err != nil {
		return err
	}
	_ = programs.Save(newOnes, newer)
	d.reg.Printf("program updated: trund restarts with it")
	// It replaces itself: it works the same as a service or on its own, and the clients that
	// wait ask for a turn again.
	var env []string
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "TRUN_JOB=") {
			env = append(env, v)
		}
	}
	d.onStop()
	err = syscall.Exec(exe, []string{exe, "daemon"}, env)
	d.mu.Lock()
	d.stopped = false // it goes on being this one
	d.mu.Unlock()
	return err
}
