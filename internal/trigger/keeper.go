// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package trigger

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mughr4m/harbour/internal/run"
)

const (
	stateFile = "triggers.json" // In the folder of the service, so it goes with the service.

	// A time that is older than this was missed, because the computer slept.
	lateAfter = 5 * time.Minute
	mostCount = 1000 // Missed times are counted up to here.
	killTime  = 2 * time.Second
)

// State is what the service remembers.
type State struct {
	Process int           `json:"process"` // Of the service that wrote it.
	Began   time.Time     `json:"began"`   // When the service was set up. Earlier times do not count.
	Memory  map[int]*Past `json:"triggers"`
}

// Past is what one trigger has done.
type Past struct {
	Done   time.Time   `json:"done,omitzero"` // Times up to here are dealt with.
	Starts []time.Time `json:"starts,omitempty"`
	Run    string      `json:"run,omitempty"` // The last one.
	Access *Access     `json:"access,omitempty"`
}

// Access says whether the service can read the project. macOS may ask the owner
// first, and until then the trigger starts nothing.
type Access struct {
	Known   bool   `json:"known"`
	Problem string `json:"problem,omitempty"`
}

// ReadState returns what the service remembers. Without a file it is empty.
func ReadState(folder string) (*State, error) {
	state := &State{Memory: map[int]*Past{}}
	text, err := os.ReadFile(filepath.Join(folder, stateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return state, nil
	}
	if err == nil {
		err = json.Unmarshal(text, state)
	}
	if state.Memory == nil {
		state.Memory = map[int]*Past{}
	}
	return state, err
}

// Process is a program that the keeper has started.
type Process interface {
	Wait() (code int, output string) // Called once.
	Kill()
}

// Keeper carries out the list. It reads no project itself, because macOS can
// stop a program there until the owner has answered a question.
type Keeper struct {
	Data   string // Harbour's own folder.
	Folder string // Of the service.
	Say    func(format string, args ...any)

	Check func(*Trigger) (Process, error)              // Reads the project once.
	Start func(t *Trigger, id string) (Process, error) // Starts a run with this number.

	mu       sync.Mutex // Guards everything below.
	state    *State
	last     time.Time // Of the last look at the clock.
	problem  string    // With the list, so that it is reported once.
	runs     map[int]*child
	checking *child
	checked  map[int]bool // The triggers that were checked since the start of the service.
	ending   bool
	waits    sync.WaitGroup
}

type child struct {
	Process
	run string
}

// Begin prepares the keeper before the service is ready.
func (k *Keeper) Begin() error {
	state, err := ReadState(k.Folder)
	if err != nil {
		k.Say("The memory of the triggers is damaged and begins again: %v", err)
		state = &State{Memory: map[int]*Past{}}
	}
	if state.Began.IsZero() {
		state.Began = time.Now().Round(0).UTC()
	}
	state.Process = os.Getpid()
	for _, past := range state.Memory {
		past.Access = nil // macOS can ask again after an update.
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.state, k.runs, k.checked = state, map[int]*child{}, map[int]bool{}
	return k.save()
}

func (k *Keeper) save() error { return save(filepath.Join(k.Folder, stateFile), k.state) }

// Tick looks at the clock and starts what is due.
func (k *Keeper) Tick(now time.Time) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	now = now.Round(0) // Only the clock on the wall goes on during sleep.
	before := k.last
	if k.last = now; before.IsZero() || before.After(now) {
		before = now
	}
	list, err := Read(k.Data)
	if err != nil {
		if k.problem != err.Error() {
			k.problem = err.Error()
			k.Say("No trigger starts anything: %v", err)
		}
		return nil
	}
	k.problem = ""
	changed := false
	for id := range k.state.Memory {
		if list.Find(id) == nil {
			delete(k.state.Memory, id)
			delete(k.checked, id)
			changed = true
		}
	}
	for _, t := range list.Triggers {
		past := k.state.Memory[t.ID]
		if past == nil {
			past = &Past{}
			k.state.Memory[t.ID] = past
			changed = true
		}
		if !k.checked[t.ID] {
			if k.checking == nil {
				k.check(t, past)
				changed = true
			}
			continue
		}
		if past.Access == nil || !past.Access.Known {
			continue // No time is lost, because it counts later.
		}
		// The times since the last look. A time in the future comes from a clock
		// that was changed.
		from := latest(k.state.Began, t.Since, list.Resumed, past.Done)
		if from.After(now) {
			from = before
		}
		due, late, err := t.due(from, now)
		if err != nil {
			due, late = 0, false // The list was changed by hand. The command shows the mistake.
		}
		if due > 0 {
			past.Done = now
			changed = true
			if err := k.act(t, past, list.Paused, due, late, now); err != nil {
				return errors.Join(err, k.save())
			}
		}
	}
	if !changed {
		return nil
	}
	return k.save()
}

func latest(times ...time.Time) (last time.Time) {
	for _, at := range times {
		if at.After(last) {
			last = at
		}
	}
	return last
}

// due counts the times after one moment and up to another. They are late if none
// of them is recent.
func (t *Trigger) due(from, now time.Time) (count int, late bool, err error) {
	times, zone, err := t.times()
	if err != nil {
		return 0, false, err
	}
	for at := times.Next(from, t.Since, zone); !at.IsZero() && !at.After(now) && count < mostCount; at = times.Next(at, t.Since, zone) {
		count++
	}
	recent := times.Next(latest(from, now.Add(-lateAfter)), t.Since, zone)
	return count, recent.IsZero() || recent.After(now), nil
}

// act starts at most one run, or notes why it does not.
func (k *Keeper) act(t *Trigger, past *Past, paused bool, due int, late bool, now time.Time) error {
	recent := past.Starts[:0]
	for _, start := range past.Starts {
		if age := now.Sub(start); age >= 0 && age < time.Hour {
			recent = append(recent, start)
		}
	}
	past.Starts = recent
	missed := fmt.Sprintf("%d %s passed while the computer was asleep or off", due, plural(due, "time", "times"))
	if due == mostCount {
		missed = "more than " + missed
	}
	reason := "its time has come"
	if late {
		reason = missed
	}
	skip := ""
	switch {
	case paused:
		skip = "the triggers are paused"
	case late && t.Missed == Skip:
		skip = missed
	case k.busy(t.ID, past.Run):
		skip = fmt.Sprintf("run %s of this trigger is still active", past.Run)
	case len(past.Starts) >= t.Most:
		skip = fmt.Sprintf("it reached its limit of %d %s in an hour", t.Most, plural(t.Most, "start", "starts"))
	}
	if skip != "" {
		return note(k.Data, Entry{Time: now, Trigger: t.ID, Event: Skipped, Reason: skip})
	}
	id := run.NewID(now)
	// The start is saved first, so that a crash cannot repeat it without an end.
	past.Starts, past.Run = append(past.Starts, now), id
	if err := errors.Join(k.save(), note(k.Data, Entry{Time: now, Trigger: t.ID, Event: Started, Run: id, Reason: reason})); err != nil {
		return err
	}
	process, err := k.Start(t, id)
	if err != nil {
		return note(k.Data, Entry{Time: now, Trigger: t.ID, Event: Ended, Run: id, Status: run.Broken, Reason: err.Error()})
	}
	c := &child{process, id}
	k.runs[t.ID] = c
	k.waits.Go(func() {
		code, output := process.Wait()
		k.mu.Lock()
		defer k.mu.Unlock()
		if k.runs[t.ID] == c {
			delete(k.runs, t.ID)
		}
		entry := Entry{Time: time.Now().Round(0), Trigger: t.ID, Event: Ended, Run: id}
		_, _ = run.Recover(k.Data) // The run can have been cut off.
		if result, err := run.Find(k.Data, id); err == nil {
			entry.Status, entry.Reason = result.Status, result.Reason
		} else if k.ending {
			entry.Status, entry.Reason = run.Interrupted, "Harbour was stopped before the run began"
		} else {
			entry.Status, entry.Reason = run.Broken, Explain(code, output)
		}
		if err := note(k.Data, entry); err != nil {
			k.Say("The end of run %s was not saved: %v", id, err)
		}
	})
	return nil
}

// busy reports whether the last run of a trigger goes on. After a restart of the
// service, only the list of runs knows it.
func (k *Keeper) busy(trigger int, last string) bool {
	if k.runs[trigger] != nil {
		return true
	}
	if last == "" {
		return false
	}
	active, _ := run.Active(k.Data)
	for _, o := range active {
		if strings.HasPrefix(o.ID, last) {
			return true
		}
	}
	return false
}

// check lets another program read the project, one at a time. macOS then asks
// its question now, and not when the owner is asleep.
func (k *Keeper) check(t *Trigger, past *Past) {
	k.checked[t.ID] = true
	past.Access = &Access{}
	process, err := k.Check(t)
	if err != nil {
		past.Access = &Access{Known: true, Problem: err.Error()}
		return
	}
	k.checking = &child{Process: process}
	k.waits.Go(func() {
		code, output := process.Wait()
		k.mu.Lock()
		defer k.mu.Unlock()
		k.checking = nil
		if k.ending {
			return
		}
		past.Access = &Access{Known: true}
		if code != 0 {
			past.Access.Problem = Explain(code, output)
		}
		if err := k.save(); err != nil {
			k.Say("The memory of the triggers was not saved: %v", err)
		}
	})
}

// End lets runs go on that have begun. The others would only start now.
func (k *Keeper) End() {
	k.mu.Lock()
	k.ending = true
	if k.checking != nil {
		k.checking.Kill()
	}
	for _, c := range k.runs {
		if begun, _ := filepath.Glob(filepath.Join(k.Data, "runs", c.run+"*", "run.json")); len(begun) == 0 {
			c.Kill()
		}
	}
	k.mu.Unlock()
	ended := make(chan struct{})
	go func() { k.waits.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(killTime):
	}
}

// Explain turns the output of a program that has failed into one line.
func Explain(code int, output string) string {
	const longest = 500
	if strings.Contains(output, "operation not permitted") {
		return "macOS does not let Harbour read this folder. To allow it: System Settings > Privacy & Security > Files & Folders"
	}
	text := strings.Join(strings.Fields(output), " ")
	if len(text) > longest {
		text = strings.ToValidUTF8(text[:longest], "") + " ..."
	}
	if text == "" {
		text = fmt.Sprintf("it ended with code %d and without a reason", code)
	}
	return strings.TrimPrefix(text, "harbour: ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
