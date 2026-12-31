// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// counted is a fake engine that counts every request to the engine. Each one is
// a new process of 15 to 100 milliseconds, or a machine that starts.
type counted struct {
	fake
	prepared, cleaned atomic.Int32
}

func (c *counted) Prepare(ctx context.Context) error {
	c.prepared.Add(1)
	return c.fake.Prepare(ctx)
}

func (c *counted) Clean(ctx context.Context, alive func(string) bool) (int, error) {
	c.cleaned.Add(1)
	return c.fake.Clean(ctx, alive)
}

// TestCost holds the number of requests to the engine, which decides most of the
// time that Harbour adds to a run. The numbers are exact. A change that needs a
// higher one explains it in its pull request and in docs/performance.md.
func TestCost(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		recipe   string
		machines int
		commands string // The number of each command inside the machines.
	}{
		"one step":        {"steps: [{run: a}]", 1, "relay 1, step 1, unpack 1"},
		"three steps":     {"steps: [{run: a}, {run: b}, {run: c}]", 1, "relay 3, step 3, unpack 1"},
		"reports":         {"steps: [{run: a, keep: [k]}, {run: b, reports: [r]}]", 1, "collect 1, relay 1, step 1, unpack 1"}, // The fake has no such file.
		"same time":       {"steps: [{run: a}, {run: b, needs: []}, {run: c}]", 1, "relay 3, step 3, sweep 4, unpack 1"},
		"after a fork":    {"steps: [{name: A, run: a}, {name: B, run: b, needs: [A]}, {name: C, run: c, needs: [A]}]", 1, "relay 3, step 3, sweep 5, unpack 1"},
		"two versions":    {"env: {V: [a, b]}\nsteps: [{run: a}]", 2, "relay 2, step 2, unpack 2"},
		"wrong recipe":    {"stepz: []", 0, ""},
		"nothing matches": {"steps: [{run: a, if: {branch: main}}]", 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := &counted{}
			result := Run(t.Context(), Options{Folder: project(t, test.recipe), Data: t.TempDir(), Engine: c})
			count := map[string]int{}
			for _, args := range c.commands {
				count[args[1]]++
			}
			var got []string
			for command, n := range count {
				got = append(got, command+" "+string(rune('0'+n)))
			}
			slices.Sort(got)
			if text := strings.Join(got, ", "); text != test.commands || len(c.started) != test.machines {
				t.Errorf("%d machines and %q instead of %d and %q (%s)", len(c.started), text, test.machines, test.commands, result.Reason)
			}
			if once := int32(1); result.Status != Invalid && (c.prepared.Load() != once || c.cleaned.Load() != once) {
				t.Errorf("prepared %d times and cleaned %d times", c.prepared.Load(), c.cleaned.Load())
			}
		})
	}
}

// The machine starts while the project is copied. If the copy fails, the machine
// must not stay behind.
func TestCopyFailsWhileTheMachineStarts(t *testing.T) {
	folder := project(t, "steps: [{run: a}]")
	if err := os.Symlink("/etc/hosts", filepath.Join(folder, "link")); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		f := &fake{}
		result := Run(t.Context(), Options{Folder: folder, Data: t.TempDir(), Engine: f})
		if result.Status != Broken || !strings.Contains(result.Reason, "outside the project") {
			t.Fatalf("%s: %s", result.Status, result.Reason)
		}
		if f.destroyed != len(f.started) || len(f.commands) > 0 {
			t.Fatalf("%d machines started, %d removed, with the commands %q", len(f.started), f.destroyed, f.commands)
		}
	}
}

// A machine ends itself after a fixed time, so it must not spend that time on a
// slow copy of the project.
func TestSlowCopyGetsANewMachine(t *testing.T) {
	for wait, machines := range map[time.Duration]int{maxIdle / 2: 1, 2 * maxIdle: 2} {
		folder, data := project(t, "steps: [{run: a}]"), t.TempDir()
		synctest.Test(t, func(t *testing.T) {
			f := &fake{}
			result := Run(t.Context(), Options{Folder: folder, Data: data, Engine: f, Emit: func(event Event) {
				if strings.HasPrefix(event.Text, "Copied") {
					time.Sleep(wait)
				}
			}})
			if result.Status != Passed || len(f.started) != machines || f.destroyed != machines {
				t.Errorf("%s: %s: %s, %d machines started, %d removed", wait, result.Status, result.Reason, len(f.started), f.destroyed)
			}
		})
	}
}

func TestBoth(t *testing.T) {
	bad := errors.New("bad")
	good := func(context.Context) error { return nil }
	fails := func(context.Context) error { return bad }
	waits := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	if err := both(t.Context(), good, good); err != nil {
		t.Error(err)
	}
	for _, pair := range [][2]func(context.Context) error{{good, fails}, {fails, good}, {waits, fails}, {fails, waits}} {
		if err := both(t.Context(), pair[0], pair[1]); err != bad {
			t.Errorf("the first problem is %v", err)
		}
	}
}
