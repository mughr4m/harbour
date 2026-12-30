// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"errors"
	"os"
	"os/exec"
	ossignal "os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mughr4m/harbour/internal/engine"
)

// TestRunInProcess is a run in a process of its own, for the test below.
func TestRunInProcess(t *testing.T) {
	folder := os.Getenv("HARBOUR_TEST_PROJECT")
	if folder == "" {
		t.Skip("only for other tests")
	}
	ctx, end := context.WithCancelCause(context.Background())
	defer end(nil)
	signals := make(chan os.Signal, 1)
	ossignal.Notify(signals, syscall.SIGTERM)
	if os.Getenv("HARBOUR_TEST_DEAF") == "" {
		go func() { <-signals; end(ErrInterrupted) }()
	}
	data := os.Getenv("HARBOUR_TEST_DATA")
	var with engine.Engine = &fake{}
	if os.Getenv("HARBOUR_TEST_VM") != "" {
		apple, err := engine.NewApple(data)
		if err != nil {
			t.Fatal(err)
		}
		with = apple
	}
	Run(ctx, Options{ID: os.Getenv("HARBOUR_TEST_ID"), Folder: folder, Data: data, Engine: with})
}

func TestHalt(t *testing.T) {
	data := t.TempDir()
	var group sync.WaitGroup
	defer group.Wait()
	start := func(second int, recipe string, env ...string) string {
		id := NewID(time.Date(2026, 1, 1, 0, 0, second, 0, time.UTC))
		command := exec.Command(os.Args[0], "-test.run", "^TestRunInProcess$")
		command.Env = append(os.Environ(), append(env, "HARBOUR_TEST_PROJECT="+project(t, recipe), "HARBOUR_TEST_DATA="+data, "HARBOUR_TEST_ID="+id)...)
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
		group.Go(func() { _ = command.Wait() })
		until(t, "run "+id+" is visible", func() bool { return look(filepath.Join(data, "runs", id)) != nil })
		return id
	}
	begun := func(id string) {
		t.Helper()
		until(t, "a step of "+id+" runs", func() bool {
			text, _ := os.ReadFile(filepath.Join(data, "runs", id, "log.jsonl"))
			return strings.Contains(string(text), `"begin"`)
		})
	}
	// The fake computer has 8 GB for all runs together.
	short := start(1, "limits: {memory: 2GB}\nsteps: [{run: slow}, {run: slow}, {run: slow}]")
	endless := start(2, "limits: {memory: 2GB}\nsteps: [{run: wait}]")
	deaf := start(3, "limits: {memory: 2GB}\nsteps: [{run: wait}]", "HARBOUR_TEST_DEAF=1")
	begun(endless)
	begun(deaf)
	waiting := start(4, "limits: {memory: 6GB}\nsteps: [{run: wait}]")

	stopped, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := Halt(stopped, data, time.Hour); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a stopped command: %v", err)
	}
	if o := look(filepath.Join(data, "runs", endless)); o.State != Running {
		t.Errorf("a run did not go on: %s", o.State)
	}
	if err := halt(t.Context(), data, 1500*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	if active, err := Active(data); err != nil || len(active) != 0 {
		t.Errorf("%d runs are left, %v", len(active), err)
	}
	for id, want := range map[string]struct {
		state  Status
		result bool
	}{short: {Passed, true}, endless: {Interrupted, true}, waiting: {Interrupted, true}, deaf: {Interrupted, false}} {
		o := look(filepath.Join(data, "runs", id))
		if o.State != want.state || (o.Result != nil) != want.result {
			t.Errorf("%s is %s, want %s", id, o.State, want.state)
		}
		if want.result && want.state == Interrupted && o.Result.Reason != ErrInterrupted.Error() {
			t.Errorf("%s: %s", id, o.Result.Reason)
		}
	}
	if o := look(filepath.Join(data, "runs", endless)); o.Result.Steps[0].Status != Interrupted {
		t.Errorf("the step is %s", o.Result.Steps[0].Status)
	}
}

func TestInterruptedVersions(t *testing.T) {
	ctx, end := context.WithCancelCause(t.Context())
	time.AfterFunc(300*time.Millisecond, func() { end(ErrInterrupted) })
	result := Run(ctx, Options{Folder: project(t, "env: {V: [a, b]}\nsteps: [{run: wait}]"), Data: t.TempDir(), Engine: &fake{}})
	if result.Status != Interrupted || result.Reason != ErrInterrupted.Error() || len(result.Versions) != 2 {
		t.Errorf("%s: %s", result.Status, result.Reason)
	}
}

// cleaner notices when two processes remove machines at the same time.
type cleaner struct {
	fake
	mu sync.Mutex
}

func (c *cleaner) Clean(context.Context, func(string) bool) (int, error) {
	if !c.mu.TryLock() {
		return 0, errors.New("two at once")
	}
	defer c.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	return 1, nil
}

func TestCleanOneAtATime(t *testing.T) {
	data, c := t.TempDir(), &cleaner{}
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			if removed, err := Clean(t.Context(), data, c); removed != 1 || err != nil {
				t.Errorf("%d %v", removed, err)
			}
		})
	}
	group.Wait()
}
