// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSleepDuringARun(t *testing.T) {
	always := func(time.Time) bool { return true }
	never := func(time.Time) bool { return false }
	for name, test := range map[string]struct {
		recipe string
		slept  func(time.Time) bool
		status Status
		reason string
		noted  bool
	}{
		"a failure after sleep":    {"steps: [{name: A, run: fail}]", always, Interrupted, `went to sleep during "A"`, true},
		"a pass after sleep":       {"steps: [{name: A, run: ok}]", always, Passed, "", true},
		"a failure without sleep":  {"steps: [{name: A, run: fail}]", never, Failed, "exit code", false},
		"nobody looks for sleep":   {"steps: [{name: A, run: fail}]", nil, Failed, "exit code", false},
		"the versions after sleep": {"env: {V: [a, b]}\nsteps: [{name: A, run: fail}]", always, Interrupted, "went to sleep", true},
	} {
		t.Run(name, func(t *testing.T) {
			result := Run(t.Context(), Options{Folder: project(t, test.recipe), Data: t.TempDir(), Engine: &fake{}, Slept: test.slept})
			if result.Status != test.status || !strings.Contains(result.Reason, test.reason) || result.Slept != test.noted {
				t.Errorf("%s (slept: %t): %s", result.Status, result.Slept, result.Reason)
			}
			for _, step := range result.Steps {
				if step.Status != test.status {
					t.Errorf("the step is %s", step.Status)
				}
			}
		})
	}
}

// Sleep does not excuse a mistake that was found before it.
func TestSleepAfterAFailure(t *testing.T) {
	r := newRunner(Options{Slept: func(since time.Time) bool { return time.Now().Add(-time.Minute).After(since) }})
	r.turn = time.Now().Add(-time.Hour)
	found := stop(Failed, "a mistake")
	if cut := r.cutBySleep(time.Now(), found); cut != nil {
		t.Errorf("a step after the sleep was excused: %v", cut)
	}
	if err := r.asleep(found); !errors.Is(err, found) || !r.result.Slept {
		t.Errorf("the mistake was lost: %v", err)
	}
	var outcome *stopped
	if err := r.asleep(errors.New("the machine is gone")); !errors.As(err, &outcome) || outcome.status != Interrupted {
		t.Errorf("a problem of the machine after sleep: %v", err)
	}
	for _, status := range []Status{Canceled, Refused, Invalid} {
		if cut := r.cutBySleep(r.turn, stop(status, "x")); cut != nil {
			t.Errorf("%s was changed", status)
		}
	}
}

func TestAwake(t *testing.T) {
	for name, test := range map[string]struct {
		recipe string
		err    error
		held   int
	}{
		"a run":              {"steps: [{run: ok}]", nil, 1},
		"a failed run":       {"steps: [{run: fail}]", nil, 1},
		"several versions":   {"env: {V: [a, b]}\nsteps: [{run: ok}]", nil, 1},
		"a wrong recipe":     {"steps: 1", nil, 0},
		"it is not possible": {"steps: [{run: ok}]", errors.New("no block here"), 1},
	} {
		t.Run(name, func(t *testing.T) {
			held, released, said := 0, 0, ""
			result := Run(t.Context(), Options{Folder: project(t, test.recipe), Data: t.TempDir(), Engine: &fake{}, Emit: func(e Event) { said += e.Text }, Awake: func() (func(), error) {
				held++
				return func() { released++ }, test.err
			}})
			if want := test.held; held != want || test.err == nil && released != want {
				t.Errorf("held %d times, released %d times, %s", held, released, result.Status)
			}
			if test.err != nil && (released != 0 || result.Status != Passed || !strings.Contains(said, "no block here")) {
				t.Errorf("%s, %s", result.Status, said)
			}
		})
	}
}

// The block lasts until a stopped run has removed its machine.
func TestAwakeUntilTheEnd(t *testing.T) {
	ctx, end := context.WithCancel(t.Context())
	f := &fake{}
	left := -1
	timer := time.AfterFunc(200*time.Millisecond, end)
	defer timer.Stop()
	Run(ctx, Options{Folder: project(t, "steps: [{run: wait}]"), Data: t.TempDir(), Engine: f, Awake: func() (func(), error) {
		return func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			left = len(f.started) - f.destroyed
		}, nil
	}})
	if left != 0 {
		t.Errorf("%d machines were left when the block ended", left)
	}
}
