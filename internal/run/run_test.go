// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mughr4m/harbour/internal/engine"
)

// fake is an engine without virtual machines. A step's script says what happens.
type fake struct {
	mu        sync.Mutex
	started   []engine.Spec
	commands  [][]string
	destroyed int
	disk      int64
	startErr  error
	sent      []byte // What "collect" returns.
	endless   bool
}

func (f *fake) Prepare(context.Context) error { return nil }
func (f *fake) Capacity(context.Context) (engine.Capacity, error) {
	return engine.Capacity{CPUs: 8, Memory: 16 << 30}, nil
}
func (f *fake) Image(context.Context, string, func()) (string, error) { return "sha256:test", nil }
func (f *fake) Clean(context.Context) (int, error)                    { return 0, nil }
func (f *fake) Start(_ context.Context, spec engine.Spec) (engine.Machine, error) {
	f.started = append(f.started, spec)
	if f.startErr != nil {
		return nil, f.startErr
	}
	return f, nil
}

func (f *fake) Dial(ctx context.Context) (net.Conn, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (f *fake) Disk() (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.disk, nil
}
func (f *fake) Destroy(ctx context.Context) error {
	f.destroyed++
	return ctx.Err()
}

func (f *fake) Exec(ctx context.Context, c engine.Command) (int, error) {
	f.mu.Lock()
	f.commands = append(f.commands, c.Args)
	f.mu.Unlock()
	switch c.Args[1] {
	case "relay":
		_, _ = c.Stdout.Write([]byte("ready\n"))
		<-ctx.Done()
		return 0, ctx.Err()
	case "unpack":
		_, err := io.Copy(io.Discard, c.Stdin)
		return 0, err
	case "collect":
		return 0, f.send(c.Stdout)
	case "step":
		switch script := c.Args[3]; script {
		case "fail":
			_, _ = c.Stderr.Write([]byte("bad\n"))
			return 7, nil
		case "wait":
			<-ctx.Done()
			return 0, ctx.Err()
		case "fill":
			f.mu.Lock()
			f.disk = 1 << 40
			f.mu.Unlock()
			<-ctx.Done()
			return 0, ctx.Err()
		case "crash":
			return 0, errors.New("the virtual machine stopped")
		default:
			_, _ = c.Stdout.Write([]byte("harbour: " + script + "\x1b[2J\n"))
		}
	}
	return 0, nil
}

func project(t *testing.T, recipe string) string {
	t.Helper()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "harbour.yml"), []byte("version: 1\nimage: test\n"+recipe), 0o644); err != nil {
		t.Fatal(err)
	}
	return folder
}

func TestOutcomes(t *testing.T) {
	for name, test := range map[string]struct {
		recipe string
		want   Status
		steps  []Status
		reason string
	}{
		"passes":        {"steps: [{run: a}, {run: b}]", Passed, []Status{Passed, Passed}, ""},
		"fails":         {"steps: [{run: a}, {run: fail}, {run: b}]", Failed, []Status{Passed, Failed, Skipped}, "exit code 7"},
		"run limit":     {"limits: {time: 1s}\nsteps: [{run: wait}, {run: b}]", Exceeded, []Status{Exceeded, Skipped}, "limit of 1s"},
		"step limit":    {"steps: [{name: Slow, run: wait, time: 1s}]", Exceeded, []Status{Exceeded}, `"Slow" took longer`},
		"disk limit":    {"steps: [{run: fill}]", Exceeded, []Status{Exceeded}, "disk limit"},
		"engine error":  {"steps: [{run: crash}, {run: b}]", Broken, []Status{Broken, Skipped}, "machine stopped"},
		"wrong recipe":  {"stepz: []", Invalid, nil, "2 mistakes"},
		"much memory":   {"limits: {memory: 12GB}\nsteps: [{run: a}]", Refused, nil, "at most half"},
		"many computer": {"limits: {cpus: 64}\nsteps: [{run: a}]", Refused, nil, "this computer has 8"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fake{}
			result := Run(t.Context(), Options{Folder: project(t, test.recipe), Data: t.TempDir(), Engine: f})
			if result.Status != test.want || !strings.Contains(result.Reason, test.reason) {
				t.Fatalf("%s: %s", result.Status, result.Reason)
			}
			for i, step := range result.Steps {
				if step.Status != test.steps[i] {
					t.Errorf("step %d: %s, want %s", i, step.Status, test.steps[i])
				}
			}
			if f.destroyed != len(f.started) {
				t.Errorf("%d machines started, %d removed", len(f.started), f.destroyed)
			}
			if test.steps == nil && len(f.started) != 0 {
				t.Error("a machine was started")
			}
		})
	}
}

func TestCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	f := &fake{}
	result := Run(ctx, Options{Folder: project(t, "steps: [{run: wait}, {run: b}]"), Data: t.TempDir(), Engine: f, Emit: func(event Event) {
		if event.Source == Begin {
			cancel()
		}
	}})
	if result.Status != Canceled || result.Steps[0].Status != Canceled || result.Steps[1].Status != Skipped || f.destroyed != 1 {
		t.Errorf("%+v, %d removed", result, f.destroyed)
	}
}

func TestMachineThatDoesNotStart(t *testing.T) {
	f := &fake{startErr: errors.New("no space")}
	result := Run(t.Context(), Options{Folder: project(t, "steps: [{run: a}]"), Data: t.TempDir(), Engine: f})
	if result.Status != Broken || !strings.Contains(result.Reason, "no space") {
		t.Errorf("%+v", result)
	}
}

func TestLogAndSweep(t *testing.T) {
	f := &fake{}
	var shown []Event
	result := Run(t.Context(), Options{Folder: project(t, "steps: [{run: one}, {run: two}]"), Data: t.TempDir(), Engine: f, Emit: func(e Event) { shown = append(shown, e) }})
	if result.Status != Passed {
		t.Fatal(result.Reason)
	}
	data, err := os.ReadFile(filepath.Join(result.Folder, "log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var saved []Event
	for line := range strings.Lines(string(data)) {
		var event Event
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		saved = append(saved, event)
	}
	if len(saved) != len(shown) {
		t.Fatalf("%d lines saved, %d shown", len(saved), len(shown))
	}
	found := false
	for i, event := range saved {
		if event.Number != i+1 || strings.ContainsRune(event.Text, '\x1b') {
			t.Errorf("line %d: %+v", i, event)
		}
		if event.Text == "harbour: one" {
			found = event.Source == Stdout && event.Step == "Step 1"
		}
	}
	if !found {
		t.Error("output that imitates Harbour was not marked as output")
	}
	if _, err := os.Stat(filepath.Join(result.Folder, "result.json")); err != nil {
		t.Error(err)
	}
	var order []string
	for _, args := range f.commands {
		order = append(order, args[1])
	}
	if got := strings.Join(order, " "); got != "user unpack relay step sweep relay step" {
		t.Errorf("order: %s", got)
	}
}

func TestPrune(t *testing.T) {
	folder := t.TempDir()
	for _, name := range []string{"1", "2", "3", "0-unfinished"} {
		if err := os.Mkdir(filepath.Join(folder, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if name != "0-unfinished" {
			if err := os.WriteFile(filepath.Join(folder, name, "result.json"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := prune(folder, 2, 1<<30); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(folder, "*"))
	if len(left) != 3 {
		t.Errorf("left: %v", left)
	}
	if _, err := os.Stat(filepath.Join(folder, "1")); err == nil {
		t.Error("the oldest run is still there")
	}
}

func TestLogLimit(t *testing.T) {
	lines, cuts := 0, 0
	j := newJournal(func(e Event) {
		if e.Source == Harbour {
			cuts++
		} else {
			lines++
		}
	})
	text := strings.Repeat("x", 1<<20)
	for range 100 {
		j.line("a", Stdout, text)
	}
	if lines != 49 || cuts != 1 {
		t.Errorf("%d lines and %d marks", lines, cuts)
	}
}
