// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"os"
	ossignal "os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// until waits for something that another goroutine does.
func until(t *testing.T, what string, done func() bool) {
	t.Helper()
	for range 200 {
		if done() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("not in time: %s", what)
}

func states(t *testing.T, w *Watcher) string {
	t.Helper()
	runs, err := w.Runs()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, o := range runs {
		out = append(out, o.Name+" "+string(o.State))
	}
	return strings.Join(out, ", ")
}

func TestWatchAndStop(t *testing.T) {
	data := t.TempDir()
	w := NewWatcher(data)
	if got := states(t, w); got != "" {
		t.Errorf("runs in an empty folder: %s", got)
	}
	ctx, stopped := ossignal.NotifyContext(t.Context(), os.Interrupt)
	defer stopped()
	ended := make(chan *Result)
	go func() {
		ended <- Run(ctx, Options{Folder: project(t, "name: live\nsteps: [{name: A, run: hello}, {name: B, run: wait}]"), Data: data, Engine: &fake{}})
	}()
	until(t, "the run is visible", func() bool { return states(t, w) == "live running" })
	runs, _ := w.Runs()
	o := runs[0]
	if o.Process != os.Getpid() || strings.Join(o.Steps, " ") != "A B" || o.Result != nil {
		t.Errorf("%+v", o)
	}

	tail, err := OpenLog(o.Folder)
	if err != nil {
		t.Fatal(err)
	}
	defer tail.Close()
	var log []string
	read := func(want string) func() bool {
		return func() bool {
			events, err := tail.Next()
			if err != nil {
				t.Fatal(err)
			}
			for _, event := range events {
				log = append(log, string(event.Source)+":"+event.Text)
			}
			return strings.Contains(strings.Join(log, "\n"), want)
		}
	}
	until(t, "the log is live", read("begin:B"))
	if text := strings.Join(log, "\n"); !strings.Contains(text, "stdout:harbour: hello") || !strings.Contains(text, "end:passed") {
		t.Errorf("log: %s", text)
	}

	for _, reason := range []string{"wrong \x1b[31mbranch\n", "too late"} {
		if err := o.Cancel(Request{By: ByCommand, Reason: reason}); err != nil {
			t.Fatal(err)
		}
	}
	if !look(o.Folder).Ending {
		t.Error("the request is not shown")
	}
	if result := <-ended; result.Status != Canceled || result.Reason != "the run was stopped with harbour cancel: wrong branch" || result.Canceled == nil || result.Canceled.By != ByCommand || result.Canceled.Time.IsZero() {
		t.Errorf("%s: %s, %+v", result.Status, result.Reason, result.Canceled)
	}
	until(t, "the end of the log", read("end:canceled"))
	if got := states(t, w); got != "live canceled" {
		t.Error(got)
	}
	if err := o.Cancel(Request{}); err == nil {
		t.Error("an ended run was stopped again")
	}
}

func TestInterruptedRun(t *testing.T) {
	data := t.TempDir()
	folder := filepath.Join(data, "runs", "20260101-000000-abcdef")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	// Nobody holds the lock, as after a crash.
	if err := os.WriteFile(filepath.Join(folder, planFile), []byte(`{"id":"20260101-000000-abcdef","name":"x","process":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := states(t, NewWatcher(data)); got != "x interrupted" {
		t.Error(got)
	}
	if err := look(folder).signal(os.Interrupt.(syscall.Signal)); err == nil {
		t.Error("a signal was sent to a process that is not a run")
	}
	if _, err := Find(data, ""); err == nil {
		t.Error("a run without a result was found")
	}
	if left, err := endedSets(filepath.Join(data, "runs")); err != nil || len(left) != 1 {
		t.Errorf("the cleanup does not see it: %v %v", left, err)
	}
}

func TestTailReadsWholeLines(t *testing.T) {
	folder := t.TempDir()
	file, err := os.Create(filepath.Join(folder, "log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	tail, err := OpenLog(folder)
	if err != nil {
		t.Fatal(err)
	}
	defer tail.Close()
	for _, part := range []struct {
		text string
		want int
	}{{`{"text":"a"}` + "\n" + `{"te`, 1}, {`xt":"b"`, 0}, {"}\n", 1}, {"", 0}} {
		_, _ = file.WriteString(part.text)
		if events, err := tail.Next(); err != nil || len(events) != part.want {
			t.Errorf("after %q: %v %v", part.text, events, err)
		}
	}
	_, _ = file.WriteString("broken\n")
	if _, err := tail.Next(); err == nil {
		t.Error("a damaged line was not noticed")
	}
}

func TestRunsShareMemory(t *testing.T) {
	data := t.TempDir() // The fake computer has 16 GB, so runs share 8.
	start := func(ctx context.Context, second int, memory, script string) (*fake, chan *Result) {
		f, ended := &fake{}, make(chan *Result, 1)
		id := NewID(time.Date(2026, 1, 1, 0, 0, second, 0, time.UTC))
		folder := project(t, "limits: {memory: "+memory+"}\nsteps: [{run: "+script+"}]")
		go func() { ended <- Run(ctx, Options{ID: id, Folder: folder, Data: data, Engine: f}) }()
		until(t, "run "+id+" is visible", func() bool { return look(filepath.Join(data, "runs", id)) != nil })
		return f, ended
	}
	first, stopFirst := context.WithCancel(t.Context())
	defer stopFirst()
	_, one := start(first, 1, "5GB", "wait")
	until(t, "the first run has room", func() bool {
		found, _ := filepath.Glob(filepath.Join(data, "runs", "*", roomFile))
		return len(found) == 1
	})
	second, stopSecond := context.WithCancel(t.Context())
	defer stopSecond()
	big, two := start(second, 2, "6GB", "a")
	small, three := start(t.Context(), 3, "2GB", "a")

	time.Sleep(2 * waitEvery)
	if len(two)+len(three) != 0 {
		t.Fatal("a run did not wait")
	}
	seen, err := NewWatcher(data).Runs()
	if err != nil || len(seen) != 3 {
		t.Fatalf("%d runs, %v", len(seen), err)
	}
	for i, o := range seen { // The newest is first.
		if o.Waiting != (i < 2) || o.State != Running || o.Share != 8<<30 || o.CPUs == 0 {
			t.Errorf("%s: %+v", o.ID, o)
		}
	}
	if seen[2].Memory != 5<<30 {
		t.Errorf("the first run has %d bytes", seen[2].Memory)
	}
	stopSecond() // Then the small one fits next to the first.
	if result := <-two; result.Status != Canceled || len(big.started) != 0 {
		t.Errorf("%s: %s", result.Status, result.Reason)
	}
	least := (2 * waitEvery).Milliseconds()
	if result := <-three; result.Status != Passed || len(small.started) != 1 {
		t.Errorf("%s: %s", result.Status, result.Reason)
	} else if result.Waited < least || result.Milliseconds >= least || result.Milliseconds < 0 {
		t.Errorf("waited %d ms and ran for %d ms", result.Waited, result.Milliseconds)
	}
	if len(one) != 0 {
		t.Error("the first run ended too early")
	}
	stopFirst()
	if result := <-one; result.Waited != 0 {
		t.Errorf("the first run waited %d ms", result.Waited)
	}
}

func TestWrongRunNumber(t *testing.T) {
	for _, id := range []string{"../../x", "20260101-000000-abcdef/..", "x"} {
		data := t.TempDir()
		result := Run(t.Context(), Options{ID: id, Folder: project(t, "steps: [{run: a}]"), Data: data, Engine: &fake{}})
		if left, _ := os.ReadDir(data); result.Status != Invalid || len(left) != 0 {
			t.Errorf("%q: %s, left %v", id, result.Status, left)
		}
	}
}
