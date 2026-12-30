// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package trigger

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mughr4m/harbour/internal/run"
)

// begin is a Wednesday.
var begin = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

// fake is a program that ends when the test says so.
type fake struct {
	once   sync.Once
	ended  chan struct{}
	code   int
	output string
	killed bool
}

func (f *fake) Wait() (int, string) { <-f.ended; return f.code, f.output }
func (f *fake) Kill()               { f.killed = true; f.end(-1, "") }
func (f *fake) end(code int, output string) {
	f.once.Do(func() { f.code, f.output = code, output; close(f.ended) })
}

// world is a keeper with a clock and programs that belong to the test.
type world struct {
	*Keeper
	t      *testing.T
	now    time.Time
	checks []*fake
	starts []*fake
	refuse error // To start a run.
	hold   bool  // The checks do not end by themselves.
	said   []string
}

func newWorld(t *testing.T, triggers ...*Trigger) *world {
	t.Helper()
	w := &world{t: t, now: begin}
	w.Keeper = &Keeper{Data: t.TempDir(), Folder: t.TempDir(), Say: func(format string, args ...any) { w.said = append(w.said, fmt.Sprintf(format, args...)) }}
	w.Check = func(*Trigger) (Process, error) {
		f := &fake{ended: make(chan struct{})}
		if !w.hold {
			f.end(0, "")
		}
		w.checks = append(w.checks, f)
		return f, nil
	}
	w.Start = func(_ *Trigger, id string) (Process, error) {
		if w.refuse != nil {
			return nil, w.refuse
		}
		f := &fake{ended: make(chan struct{})}
		w.starts = append(w.starts, f)
		return f, nil
	}
	w.change(func(list *List) error {
		for _, one := range triggers {
			if one.Zone == "" {
				one.Zone = "UTC"
			}
			if one.Most == 0 {
				one.Most = 60
			}
			if one.Since.IsZero() {
				one.Since = begin
			}
			if _, err := list.Add(one); err != nil {
				return err
			}
		}
		return nil
	})
	// The tests have a clock of their own, so the service is as old as that.
	if err := run.WriteJSON(filepath.Join(w.Folder, stateFile), &State{Began: begin}); err != nil {
		t.Fatal(err)
	}
	w.restart()
	return w
}

func (w *world) change(change func(*List) error) {
	w.t.Helper()
	if err := Change(w.Data, change); err != nil {
		w.t.Fatal(err)
	}
}

// restart is a new service with the same files.
func (w *world) restart() {
	w.t.Helper()
	w.Keeper = &Keeper{Data: w.Data, Folder: w.Folder, Say: w.Say, Check: w.Check, Start: w.Start}
	if err := w.Begin(); err != nil {
		w.t.Fatal(err)
	}
	w.settle()
}

// settle lets the checks of all triggers end.
func (w *world) settle() {
	w.t.Helper()
	for range 5 {
		w.tick()
		if !w.hold {
			w.until("the check ends", func() bool { return w.checking == nil })
		}
	}
}

func (w *world) until(what string, done func() bool) {
	w.t.Helper()
	for range 500 {
		w.mu.Lock()
		ok := done()
		w.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	w.t.Fatalf("not in time: %s", what)
}

func (w *world) tick() {
	w.t.Helper()
	if err := w.Tick(w.now); err != nil {
		w.t.Fatal(err)
	}
}

// pass lets the time go on as it does for the service.
func (w *world) pass(length time.Duration) {
	w.t.Helper()
	for end := w.now.Add(length); w.now.Before(end); {
		w.now = w.now.Add(30 * time.Second)
		w.tick()
	}
}

// sleep lets the time go on without the service.
func (w *world) sleep(length time.Duration) {
	w.t.Helper()
	w.now = w.now.Add(length)
	w.tick()
}

func (w *world) end(code int, output string) {
	w.t.Helper()
	w.starts[len(w.starts)-1].end(code, output)
	w.until("the run ends", func() bool { return len(w.runs) == 0 })
}

// events is the log in short.
func (w *world) events() string {
	w.t.Helper()
	entries, err := Log(w.Data)
	if err != nil {
		w.t.Fatal(err)
	}
	var lines []string
	for _, entry := range entries {
		lines = append(lines, strings.TrimSpace(fmt.Sprintf("%s %s %s", entry.Event, entry.Status, entry.Reason)))
	}
	return strings.Join(lines, "\n")
}

func (w *world) started(want int) {
	w.t.Helper()
	if len(w.starts) != want {
		w.t.Fatalf("%d starts, want %d. The log:\n%s", len(w.starts), want, w.events())
	}
}

func TestStartsAtItsTime(t *testing.T) {
	w := newWorld(t, &Trigger{Schedule: "30 12 * * *", Folder: "/a"})
	w.pass(29 * time.Minute)
	w.started(0)
	w.pass(time.Minute)
	w.started(1)
	w.pass(time.Hour)
	w.started(1)
	w.end(5, "harbour: the disk\nis full\n")
	if got := w.events(); got != "started  its time has come\nended error the disk is full" {
		t.Error(got)
	}
	w.pass(23 * time.Hour)
	w.started(2)
}

func TestSeveralMissedTimesStartOneRun(t *testing.T) {
	w := newWorld(t, &Trigger{Schedule: "every 1h", Missed: Once, Folder: "/a"})
	w.sleep(8*time.Hour + 30*time.Minute)
	w.started(1)
	if got := w.events(); !strings.Contains(got, "8 times passed while the computer was asleep or off") {
		t.Error(got)
	}
	w.end(0, "")
	w.pass(30 * time.Minute)
	w.started(2) // The next regular time.
	w.end(0, "")

	// The computer was off, which ends the service as well.
	w.now = w.now.Add(5*time.Hour + 20*time.Minute)
	w.restart()
	w.started(3)
	w.restart()
	w.started(3)
}

func TestMissedTimesCanBeSkipped(t *testing.T) {
	w := newWorld(t, &Trigger{Schedule: "0 2 * * *", Missed: Skip, Folder: "/a"})
	w.sleep(20 * time.Hour)
	w.started(0)
	if got := w.events(); got != "skipped  1 time passed while the computer was asleep or off" {
		t.Error(got)
	}
	// Two minutes late is on time.
	w.now = begin.Add(37 * time.Hour)
	w.tick()
	w.sleep(62 * time.Minute)
	w.started(1)
}

func TestALongTimeIsCountedQuickly(t *testing.T) {
	w := newWorld(t, &Trigger{Schedule: "* * * * *", Missed: Once, Folder: "/a"})
	began := time.Now()
	w.sleep(3 * 365 * 24 * time.Hour)
	if took := time.Since(began); took > time.Second {
		t.Errorf("it took %s", took)
	}
	w.started(1)
}

func TestOneRunAtATime(t *testing.T) {
	w := newWorld(t, &Trigger{Schedule: "every 10m", Folder: "/a"}, &Trigger{Schedule: "every 10m", Folder: "/b"})
	w.pass(10 * time.Minute)
	w.started(2) // Another project is not in the way.
	w.pass(10 * time.Minute)
	w.started(2)
	if got := w.events(); strings.Count(got, "is still active") != 2 {
		t.Error(got)
	}
}

func TestLimitForAnHour(t *testing.T) {
	w := newWorld(t, &Trigger{Schedule: "every 5m", Most: 3, Folder: "/a"})
	for i := range 12 {
		w.pass(5 * time.Minute)
		if i < 3 {
			w.end(0, "")
		}
	}
	w.started(3)
	if got := w.events(); strings.Count(got, "skipped  it reached its limit of 3 starts in an hour") != 9 {
		t.Error(got)
	}
	w.restart() // The limit does not begin again.
	w.started(3)
	w.pass(5 * time.Minute)
	w.started(4)
}

func TestPause(t *testing.T) {
	w := newWorld(t, &Trigger{Schedule: "every 30m", Missed: Once, Folder: "/a"})
	w.change(func(list *List) error { list.Paused = true; return nil })
	w.pass(2 * time.Hour)
	w.started(0)
	if got := w.events(); strings.Count(got, "skipped  the triggers are paused") != 4 {
		t.Error(got)
	}
	// The computer sleeps, and the owner goes on before the service looks again.
	w.now = w.now.Add(3*time.Hour + 10*time.Minute)
	w.change(func(list *List) error { list.Paused, list.Resumed = false, w.now; return nil })
	w.tick()
	w.started(0)
	w.pass(20 * time.Minute)
	w.started(1)
}

func TestChangedClock(t *testing.T) {
	w := newWorld(t, &Trigger{Schedule: "every 1h", Missed: Once, Folder: "/a"})
	w.pass(time.Hour)
	w.started(1)
	w.end(0, "")
	w.sleep(-48 * time.Hour)
	w.started(1)
	w.pass(2 * time.Hour)
	if len(w.starts) < 2 {
		t.Error("it waits until the clock is back at the old time")
	}
}

func TestAccessComesFirst(t *testing.T) {
	w := newWorld(t, &Trigger{Schedule: "every 10m", Missed: Once, Folder: "/a"})
	if len(w.checks) != 1 {
		t.Fatalf("%d checks", len(w.checks))
	}
	w.hold = true
	w.change(func(list *List) error {
		_, err := list.Add(&Trigger{Schedule: "every 1h", Zone: "UTC", Missed: Once, Most: 4, Folder: "/b", Since: begin})
		return err
	})
	w.pass(65 * time.Minute)
	w.started(1) // Only the first trigger.
	state, err := ReadState(w.Folder)
	if err != nil || state.Memory[2].Access.Known || !state.Memory[1].Access.Known {
		t.Fatalf("%+v %v", state.Memory[2], err)
	}
	w.checks[1].end(2, "open /b/harbour.yml: operation not permitted")
	w.until("the check ends", func() bool { return w.checking == nil })
	w.tick()
	w.started(2) // Its time was not lost. The run says what is wrong.
	if state, _ = ReadState(w.Folder); !strings.Contains(state.Memory[2].Access.Problem, "Privacy & Security") {
		t.Errorf("%+v", state.Memory[2].Access)
	}
}

func TestEndLetsRunsGoOn(t *testing.T) {
	w := newWorld(t, &Trigger{Schedule: "every 10m", Folder: "/a"}, &Trigger{Schedule: "every 10m", Folder: "/b"})
	w.pass(10 * time.Minute)
	w.started(2)
	folder := filepath.Join(w.Data, "runs", w.runs[1].run+"-01") // One version of a recipe.
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "run.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	w.End()
	if w.starts[0].killed || !w.starts[1].killed {
		t.Errorf("killed: %v %v", w.starts[0].killed, w.starts[1].killed)
	}
	if got := w.events(); !strings.Contains(got, "ended interrupted Harbour was stopped before the run began") {
		t.Error(got)
	}
	w.starts[0].end(0, "")
	w.until("the end is noted", func() bool { return len(w.runs) == 0 }) // Before its folder is removed.
}

func TestProblems(t *testing.T) {
	w := newWorld(t, &Trigger{Schedule: "every 10m", Folder: "/a"})
	w.refuse = errors.New("no more processes")
	w.pass(10 * time.Minute)
	if got := w.events(); !strings.HasSuffix(got, "ended error no more processes") {
		t.Error(got)
	}
	w.refuse = nil
	name := filepath.Join(w.Data, listFile)
	for _, text := range []string{"{broken", `{"version": 2}`, `{"version": 1, "triggers": [null]}`} {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		w.said, w.problem = nil, "" // The same problem is reported only once.
		w.pass(20 * time.Minute)
		if len(w.said) != 1 {
			t.Errorf("%s: %q", text, w.said)
		}
		if err := Change(w.Data, func(*List) error { return nil }); err == nil {
			t.Error("a damaged list was replaced")
		}
	}
	w.started(0)
	if err := os.WriteFile(filepath.Join(w.Folder, stateFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.Begin(); err != nil || !strings.Contains(w.said[len(w.said)-1], "damaged") {
		t.Errorf("%v %q", err, w.said)
	}
}

func TestList(t *testing.T) {
	list := &List{}
	add := func(one Trigger) (int, bool, error) {
		replaced, err := list.Add(&one)
		return one.ID, replaced, err
	}
	if id, _, err := add(Trigger{Folder: "/a", Schedule: "every 1h", Suggested: true}); id != 1 || err != nil {
		t.Error(id, err)
	}
	if id, replaced, err := add(Trigger{Folder: "/a", Schedule: "every 2h", Suggested: true}); id != 1 || !replaced || err != nil || list.Triggers[0].Schedule != "every 2h" {
		t.Error("the new suggestion was not accepted in its place:", id, replaced, err)
	}
	if _, _, err := add(Trigger{Folder: "/a", Schedule: "every 2h"}); err == nil {
		t.Error("the same trigger twice")
	}
	if id, _, err := add(Trigger{Folder: "/a", Schedule: "every 2h", Only: "3.13"}); id != 2 || err != nil {
		t.Error(id, err)
	}
	list.Triggers = list.Triggers[:1]
	if id, _, _ := add(Trigger{Folder: "/b", Schedule: "every 1h"}); id != 3 {
		t.Error("a number was used again:", id)
	}
	for i := len(list.Triggers); i <= mostEntries; i++ {
		_, _, err := add(Trigger{Folder: fmt.Sprint("/", i), Schedule: "every 1h"})
		if (err == nil) != (i < mostEntries) {
			t.Errorf("trigger %d: %v", i+1, err)
		}
	}
	for text, want := range map[string]bool{"every 15m": false, "every 10m": true, "0,1,2,3,4 2 * * *": true, "0 * * * *": false} {
		if one := (&Trigger{Schedule: text, Most: 4, Since: begin}); one.Crowded(begin) != want {
			t.Errorf("%s: %v", text, !want)
		}
	}
}

func TestLogStaysShort(t *testing.T) {
	data := t.TempDir()
	reason := strings.Repeat("x", 1000)
	for i := range 2500 {
		if err := note(data, Entry{Trigger: i, Reason: reason, Status: run.Failed}); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(filepath.Join(data, logFile))
	if err != nil || info.Size() > maxLog+2000 {
		t.Errorf("%v %v", info, err)
	}
	entries, err := Log(data)
	if err != nil || len(entries) < 400 || entries[len(entries)-1].Trigger != 2499 {
		t.Errorf("%d entries, %v", len(entries), err)
	}
	for i, entry := range entries {
		if entry.Reason != reason || i > 0 && entry.Trigger != entries[i-1].Trigger+1 {
			t.Fatalf("entry %d is damaged", i)
		}
	}
}

func TestExplain(t *testing.T) {
	for output, want := range map[string]string{
		"":                             "it ended with code 3 and without a reason",
		"harbour: a\n  b\n":            "a b",
		"x: operation not permitted":   "macOS does not let",
		strings.Repeat("é", 400) + "z": "é ...",
	} {
		if got := Explain(3, output); !strings.Contains(got, want) || len(got) > 520 {
			t.Errorf("%q: %q", output, got)
		}
	}
}
