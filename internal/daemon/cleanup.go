package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"trun/internal/config"
	"trun/internal/mirror"
	"trun/internal/remote"
	"trun/internal/system"
	"trun/internal/text"
)

const (
	notLately  = time.Hour        // what was used since then is not deleted (0007, R-21)
	lookAtDisk = 10 * time.Minute // between two attempts to make room
)

var freeDisk = system.FreeDisk // the tests play a full disk

// Rubbish is something a clean-up deletes (0007, R-23).
type Rubbish struct {
	Kind  string    `json:"kind"`
	Name  string    `json:"name"`
	Bytes int64     `json:"bytes"`
	Used  time.Time `json:"used,omitzero"`
	Asks  bool      `json:"asks,omitempty"` // only once a person confirms the maximum

	folder string
	deps   []string
	card   mirror.Card
}

const (
	WholeCopy    = "copy"         // of another machine's folder
	Dependencies = "dependencies" // what is installed in one: its code stays
	Sent         = "sent"         // what is kept here to send a folder
)

// cleaned is what is remembered from one clean-up to the next.
type cleaned struct {
	Last    time.Time `json:"last,omitzero"`
	DepsMax float64   `json:"deps_max_gb,omitempty"` // in use; without it, the first clean-up waits for a person
}

// withDeps is a copy from another machine with something installed.
type withDeps struct {
	folder string
	deps   []string
	bytes  int64
	used   time.Time
	noted  time.Time // when it was installed
}

func cleanedPath() string { return config.Path("cleaned.json") }

func (d *Daemon) readCleaned() {
	if b, err := os.ReadFile(cleanedPath()); err == nil {
		_ = json.Unmarshal(b, &d.cleaned)
	}
}

// saveCleaned with d.mu held.
func (d *Daemon) saveCleaned() {
	b, _ := json.Marshal(d.cleaned)
	if err := config.WriteAtomic(cleanedPath(), b, 0o600); err != nil {
		d.reg.Printf("the last clean-up could not be recorded: %v", err)
	}
}

func inBytes(gb float64) int64 {
	if gb <= 0 {
		return math.MaxInt64
	}
	return int64(gb * (1 << 30))
}

// cleanUpDue says whether it is time. It looks at the clock on the wall: the other one stops while
// the machine sleeps (R-19). With d.mu held.
func (d *Daemon) cleanUpDue(now time.Time) bool {
	since := now.Round(0).Sub(d.cleaned.Last.Round(0))
	return since < 0 || since >= time.Duration(d.cfg.Cleanup.EveryDays)*24*time.Hour
}

// cleaningUp cleans every so many days for as long as trund runs. On starting, and on waking up,
// there are more urgent things.
func (d *Daemon) cleaningUp(ctx context.Context) {
	for first := true; ; first = false {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
		d.mu.Lock()
		due := d.cleanUpDue(time.Now())
		d.mu.Unlock()
		if due {
			d.cleanCopies(ctx)
		} else if first {
			d.lookAgain(ctx)
		}
	}
}

// lookAgain measures what is installed and counts what would be deleted: what a person sees before
// saying yes has to be what is there. If it is being cleaned, that already does it.
func (d *Daemon) lookAgain(ctx context.Context) {
	if !d.cleaning.TryLock() {
		return
	}
	defer d.cleaning.Unlock()
	d.lookDeps(ctx)
	d.countCleanup()
}

// cleanCopies deletes what is no longer needed (0003, R-15): the copies from other machines unused
// for work_ttl_days, those of folders from here that no longer exist, wherever they are, and the
// dependencies that are too many (0007, R-20). It returns what it has deleted on this machine.
func (d *Daemon) cleanCopies(ctx context.Context) []Rubbish {
	d.cleaning.Lock()
	defer d.cleaning.Unlock()
	d.mu.Lock()
	since, max := d.cleaned.Last, time.Duration(d.days[1])*24*time.Hour
	d.mu.Unlock()
	now := time.Now()
	if since.IsZero() {
		since = now.Add(-24 * time.Hour)
	}
	since = since.Add(-time.Hour) // what was in use in the last one was not compacted

	gone, waiting := d.delete(d.rubbish(ctx, nil))
	go func() { // it may be a lot, and there is no need to wait for it
		discard(waiting)
		remote.DropAside()
	}()

	for _, c := range copiesHere() {
		if store := storeOf(c); usedSince(store, since) {
			d.compact(ctx, store, c)
		}
	}
	for _, f := range mirror.Cards(config.Path("objects")) {
		if !f.Surplus() && now.Sub(f.Used) <= max && usedSince(f.Store, since) {
			d.compact(ctx, f.Store, "")
		}
	}
	d.mu.Lock()
	d.cleaned.Last = now
	d.saveCleaned()
	d.mu.Unlock()
	d.countCleanup()
	return gone
}

func usedSince(store string, since time.Time) bool {
	st, err := os.Stat(filepath.Join(store, "refs", "trun"))
	return err == nil && st.ModTime().After(since)
}

// makeRoom deletes until there is room on the disk again, before this machine stops taking jobs
// (0007, R-19 and R-20).
func (d *Daemon) makeRoom(ctx context.Context) {
	d.cleaning.Lock()
	defer d.cleaning.Unlock()
	remote.DropAside()
	for {
		gone, waiting := d.delete(d.rubbish(ctx, nil))
		discard(waiting)
		n := freeDisk(config.Dir())
		d.mu.Lock()
		stays := len(gone) == 0 || !d.isLow(n) || ctx.Err() != nil
		if stays {
			d.makingRoom = false
			d.noteDisk(n)
		}
		d.mu.Unlock()
		if stays {
			d.countCleanup()
			return
		}
	}
}

// rubbish is what a clean-up would delete now, and what it would if a person confirmed the maximum.
// gone are copies of folders that no longer exist where they came from.
func (d *Daemon) rubbish(ctx context.Context, gone []string) (r []Rubbish) {
	d.mu.Lock()
	max := time.Duration(d.days[1]) * 24 * time.Hour
	d.mu.Unlock()
	for _, c := range copiesHere() {
		if st, err := os.Stat(c); err == nil && (slices.Contains(gone, c) || time.Since(st.ModTime()) > max) {
			r = append(r, Rubbish{Kind: WholeCopy, Name: nameOf(c), Bytes: system.Size(c) + system.Size(storeOf(c)), Used: st.ModTime(), folder: c})
		}
	}
	for _, f := range mirror.Cards(config.Path("objects")) {
		if f.Surplus() || time.Since(f.Used) > max { // unused, there it expires all the same; if it is needed again, it goes whole
			r = append(r, Rubbish{Kind: Sent, Name: f.Root, Bytes: system.Size(f.Store), Used: f.Used, card: f})
		}
	}
	d.lookDeps(ctx)
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	r = slices.DeleteFunc(r, func(x Rubbish) bool { return x.folder != "" && d.inUse(x.folder) })
	all, short := slices.Clone(d.withDeps), d.lacks(freeDisk(config.Dir()))
	for _, x := range r {
		short -= x.Bytes
		all = slices.DeleteFunc(all, func(y withDeps) bool { return y.folder == x.folder })
	}
	free := func(x withDeps) bool { return now.Sub(x.used) >= notLately && !d.inUse(x.folder) }
	have := func(x withDeps, asks bool) Rubbish {
		return Rubbish{Kind: Dependencies, Name: nameOf(x.folder), Bytes: x.bytes, Used: x.used, Asks: asks, folder: x.folder, deps: x.deps}
	}
	var sure []withDeps
	if d.cleaned.DepsMax > 0 { // nothing is deleted for the first time without a person, not even if the disk is short
		sure = tooMany(all, inBytes(d.cleaned.DepsMax), short, free)
		for _, x := range sure {
			r = append(r, have(x, false))
		}
	}
	if d.depsAsk() {
		for _, x := range tooMany(all, inBytes(d.cfg.Cleanup.DepsMaxGB), short, free) {
			if !slices.ContainsFunc(sure, func(y withDeps) bool { return y.folder == x.folder }) {
				r = append(r, have(x, true))
			}
		}
	}
	return r
}

// tooMany are the ones unused for longest, until the rest fits in the maximum and the disk has what
// it lacks (R-20). The ones that are not free stay, and count (R-21).
func tooMany(all []withDeps, max, short int64, free func(withDeps) bool) (r []withDeps) {
	total := int64(0)
	for _, x := range all {
		total += x.bytes
	}
	for _, x := range slices.SortedFunc(slices.Values(all), func(a, b withDeps) int { return a.used.Compare(b.used) }) {
		if total <= max && short <= 0 {
			break
		}
		if x.bytes > 0 && free(x) {
			r, total, short = append(r, x), total-x.bytes, short-x.bytes
		}
	}
	return r
}

// lookDeps measures what is installed in the copies that have been used since the last time.
func (d *Daemon) lookDeps(ctx context.Context) {
	d.mu.Lock()
	before := map[string]withDeps{}
	for _, x := range d.withDeps {
		before[x.folder] = x
	}
	d.mu.Unlock()
	all := []withDeps{}
	for _, c := range copiesHere() {
		st, err := os.Stat(c)
		if err != nil {
			continue
		}
		t := target(c)
		x := withDeps{folder: c, used: st.ModTime()}
		if n, err := os.Stat(remote.Notes(t)); err == nil {
			x.noted = n.ModTime()
		}
		if y, ok := before[c]; ok && y.used.Equal(x.used) && y.noted.Equal(x.noted) {
			all = append(all, y)
			continue
		}
		if x.deps, err = remote.Dependencies(ctx, t); err != nil {
			continue // halfway through arriving, or without its store: it expires as a whole
		}
		for _, f := range x.deps {
			x.bytes += system.Size(filepath.Join(c, filepath.FromSlash(f)))
		}
		if len(x.deps) > 0 {
			all = append(all, x)
		}
	}
	if ctx.Err() != nil {
		return
	}
	d.mu.Lock()
	d.withDeps, d.lookedDeps = all, true
	d.settleDeps()
	d.mu.Unlock()
}

func (d *Daemon) depsBytes() (n int64) {
	for _, x := range d.withDeps {
		n += x.bytes
	}
	return n
}

// settleDeps puts the maximum to use: at once if it is a higher one; if it is lower, only when a
// person confirms it. The first time too, unless there is nothing to delete (R-22). With d.mu held.
func (d *Daemon) settleDeps() {
	asks, before := d.cfg.Cleanup.DepsMaxGB, d.cleaned.DepsMax
	if before > 0 {
		d.cleaned.DepsMax = max(asks, before)
	} else if first := max(asks, config.Default().Cleanup.DepsMaxGB); d.lookedDeps {
		if n := d.depsBytes(); n == 0 || n <= inBytes(first) && d.lacks(freeDisk(config.Dir())) <= 0 {
			d.cleaned.DepsMax = first
		}
	}
	if d.cleaned.DepsMax != before {
		d.saveCleaned()
	}
}

// depsAsk says whether a maximum waits for a person. With d.mu held.
func (d *Daemon) depsAsk() bool {
	return d.lookedDeps && (d.cleaned.DepsMax == 0 || d.cfg.Cleanup.DepsMaxGB < d.cleaned.DepsMax)
}

// depsNow is what is told of the dependencies; nil until they are looked at. With d.mu held.
func (d *Daemon) depsNow() *Deps {
	if !d.lookedDeps {
		return nil
	}
	r := &Deps{Bytes: d.depsBytes(), MaxGB: d.cfg.Cleanup.DepsMaxGB, Uses: d.cleaned.DepsMax, Asks: d.depsAsk()}
	if r.Asks {
		now := time.Now()
		for _, x := range tooMany(d.withDeps, inBytes(r.MaxGB), d.lacks(freeDisk(config.Dir())), func(x withDeps) bool { return now.Sub(x.used) >= notLately && !d.inUse(x.folder) }) {
			r.Frees += x.bytes
		}
	}
	return r
}

// Garbage is what a clean-up would delete on a machine.
type Garbage struct {
	Key   string    `json:"key"`
	Peer  string    `json:"peer"`
	Self  bool      `json:"self,omitempty"`
	Items []Rubbish `json:"items"`
	Bytes int64     `json:"bytes"` // what all that is installed for others takes up
	MaxGB float64   `json:"max_gb"`
	Asks  bool      `json:"asks,omitempty"` // that maximum waits for a person
	Error string    `json:"error,omitempty"`
}

// wouldDelete asks all the machines, and each one says which of its copies are of folders from here
// that no longer exist (R-23).
func (d *Daemon) wouldDelete(ctx context.Context) []Garbage {
	names := map[string][]string{}
	for _, f := range mirror.Cards(config.Path("objects")) {
		if f.Surplus() {
			for k, n := range f.Copies {
				names[k] = append(names[k], n)
			}
		}
	}
	d.mu.Lock()
	ms := d.machines()
	d.mu.Unlock()
	r := make([]Garbage, len(ms))
	var all sync.WaitGroup
	for i, m := range ms {
		all.Go(func() {
			b, _, err := d.query(ctx, m.Key, Query{What: "rubbish", Names: names[m.Key]})
			if err == nil {
				err = json.Unmarshal(b, &r[i])
			} else if m.State != Down && !m.ByRecipe {
				err = errors.New("its version of trun cannot say it: update it")
			}
			if r[i].Key, r[i].Peer, r[i].Self = m.Key, m.Name, m.Self; err != nil {
				r[i].Error = err.Error()
			}
		})
	}
	all.Wait()
	return r
}

// confirmDeps answers for a person whether to keep only the maximum they have seen. With a "no", the
// one in use comes back; the first time there is none, and it goes on waiting. cleans says whether
// it is cleaned now, or whoever calls does it.
func (d *Daemon) confirmDeps(yes bool, seen float64, cleans bool) error {
	d.settings.Lock()
	defer d.settings.Unlock()
	d.mu.Lock()
	asks, uses := d.cfg.Cleanup.DepsMaxGB, d.cleaned.DepsMax
	if yes && seen != asks {
		d.mu.Unlock()
		return errChange
	}
	if yes {
		d.cleaned.DepsMax = asks
		d.saveCleaned()
		d.reg.Printf("clean-up: the dependencies take up %g GB at most", asks)
	}
	d.mu.Unlock()
	if yes {
		if cleans {
			go d.cleanCopies(context.Background())
		}
		return nil
	}
	if uses == 0 {
		return nil
	}
	return config.Set("cleanup.deps_max_gb", fmt.Sprint(uses)) // it is read again by itself
}

// setDepsMax changes the maximum of this machine, from the panel. A lower one that would delete
// something waits for a person, like any other.
func (d *Daemon) setDepsMax(gb float64) error {
	if gb <= 0 || gb > maxDepsGB {
		return fmt.Errorf("it can be up to %d GB", maxDepsGB)
	}
	ctx, end := context.WithTimeout(context.Background(), 10*time.Second)
	defer end()
	d.lookAgain(ctx)
	return d.set("cleanup.deps_max_gb", fmt.Sprint(gb))
}

const maxDepsGB = 10_000

// delete takes all that out of the way and says what is gone and what has to be deleted from the
// disk. A job that arrives in between finds it whole or does not find it: renaming is done with
// d.mu held, and without it no job begins (CA-14).
func (d *Daemon) delete(rs []Rubbish) (gone []Rubbish, waiting []string) {
	var bytes int64
	for _, x := range rs {
		if x.Asks {
			continue
		}
		var to []string
		var err error
		switch x.Kind {
		case Sent:
			if x.card.Surplus() && !d.warnSurplus(x.card) {
				continue
			}
			err = x.card.Forget()
		default:
			d.mu.Lock()
			st, e := os.Stat(x.folder)
			if e != nil || !st.ModTime().Equal(x.Used) || d.inUse(x.folder) {
				d.mu.Unlock()
				continue // it has been used since it was looked at
			}
			if x.Kind == WholeCopy {
				to, err = takeOutCopy(x.folder)
			} else {
				to, err = remote.TakeOutDependencies(target(x.folder), x.deps)
				_ = os.Chtimes(x.folder, x.Used, x.Used) // nobody has used it
			}
			d.withDeps = slices.DeleteFunc(d.withDeps, func(y withDeps) bool { return y.folder == x.folder })
			d.mu.Unlock()
		}
		waiting = append(waiting, to...)
		if err != nil {
			d.reg.Printf("clean-up: %v", err)
			continue
		}
		gone, bytes = append(gone, x), bytes+x.Bytes
	}
	if len(gone) > 0 {
		d.reg.Printf("clean-up: %s deleted", Summary(gone))
	}
	return gone, waiting
}

// takeOutCopy takes out a copy from another machine and its store. A job that arrives afterwards
// receives it whole again.
func takeOutCopy(folder string) (to []string, err error) {
	store := storeOf(folder)
	for _, x := range []string{store, folder} {
		t, err := remote.TakeOut(x)
		if t != "" {
			to = append(to, t)
		}
		if err != nil {
			return to, err
		}
	}
	_ = os.Remove(store + ".lock")
	return to, nil
}

func discard(waiting []string) {
	for _, x := range waiting {
		_ = mirror.Remove(x)
	}
}

func storeOf(copy string) string {
	return config.Path("mirrors", filepath.Base(filepath.Dir(copy)), filepath.Base(copy)+".git")
}

func target(copy string) mirror.Target { return mirror.Target{Store: storeOf(copy), Folder: copy} }

// nameOf a copy, for a person: "web@main from nuc".
func nameOf(copy string) string {
	plain := func(s string) string {
		if i := strings.LastIndexByte(s, '-'); i > 0 {
			return s[:i]
		}
		return s
	}
	return plain(filepath.Base(copy)) + " from " + plain(filepath.Base(filepath.Dir(copy)))
}

func (d *Daemon) compact(ctx context.Context, store, folder string) {
	d.mu.Lock()
	busyOne := folder != "" && d.inUse(folder)
	d.mu.Unlock()
	if busyOne {
		return
	}
	if err := mirror.Compact(ctx, store); err != nil && ctx.Err() == nil {
		d.reg.Printf("clean-up of %s: %v", filepath.Base(store), err)
	}
}

// warnSurplus tells the machines that have a copy of a deleted folder to remove it. It is false
// if one has not found out: it is tried again tomorrow.
func (d *Daemon) warnSurplus(f mirror.Card) bool {
	if d.network == nil {
		return false
	}
	every := true
	for key, name := range f.Copies {
		if d.network.Doc().Member(d.network.Self(), key) == nil {
			continue // it no longer belongs to the group: there it expires
		}
		if d.network.Send(key, "surplus", name) != nil {
			every = false
		}
	}
	return every
}

// copyOf is where the copy that another machine calls that way is; empty if there is none.
func (d *Daemon) copyOf(key, name string) string {
	if name == "" || !filepath.IsLocal(name) || name != filepath.Base(name) {
		return ""
	}
	d.mu.Lock()
	hisOne := folderOf(d.name(key), key)
	d.mu.Unlock()
	if c := config.Path("work", hisOne, name); isFolder(c) {
		return c
	}
	return ""
}

// surplus: another machine says that one of its copies is no longer needed.
func (d *Daemon) surplus(key, name string) {
	c := d.copyOf(key, name)
	st, err := os.Stat(c)
	if c == "" || err != nil {
		return
	}
	d.cleaning.Lock()
	defer d.cleaning.Unlock()
	_, waiting := d.delete([]Rubbish{{Kind: WholeCopy, Name: nameOf(c), Bytes: system.Size(c) + system.Size(storeOf(c)), Used: st.ModTime(), folder: c}})
	discard(waiting)
}

// Summary says it in one line: "2 copies and the dependencies of 1 more, 3.4 GB".
func Summary(rs []Rubbish) string {
	n, bytes := map[string]int{}, int64(0)
	for _, x := range rs {
		n[x.Kind]++
		bytes += x.Bytes
	}
	var what []string
	if c := n[WholeCopy]; c > 0 {
		what = append(what, text.Plural(c, "copy", "copies"))
	}
	if c := n[Dependencies]; c > 0 {
		what = append(what, "the dependencies of "+text.Plural(c, "copy", "copies"))
	}
	if c := n[Sent]; c > 0 {
		what = append(what, "what was kept to send "+text.Plural(c, "folder", "folders"))
	}
	return strings.Join(what, ", ") + " (" + text.Bytes(bytes) + ")"
}

func isFolder(r string) bool {
	st, err := os.Lstat(r)
	return err == nil && st.IsDir()
}
