// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// chooser runs one project several times.
type chooser struct {
	t            *testing.T
	folder, data string
	machines     int
	written      map[string]string
}

func newChooser(t *testing.T, recipe string) *chooser {
	c := &chooser{t: t, folder: project(t, recipe), data: t.TempDir()}
	c.write("src/a.txt", "a")
	c.write("docs/b.txt", "b")
	return c
}

func (c *chooser) write(name, text string) {
	c.t.Helper()
	file := filepath.Join(c.folder, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

// run returns the steps that ran, and compares them with the commands.
func (c *chooser) run(options Options) (*Result, string) {
	c.t.Helper()
	time.Sleep(1100 * time.Millisecond) // The numbers sort by second.
	f := &fake{written: c.written}
	options.Folder, options.Data, options.Engine = c.folder, c.data, f
	result := Run(c.t.Context(), options)
	var ran []string
	for _, one := range append([]*Result{result}, result.Versions...) {
		for _, step := range one.Steps {
			if step.Status != Skipped {
				ran = append(ran, step.Name)
			}
		}
	}
	commands := 0
	for _, command := range f.commands {
		if command[1] == "step" {
			commands++
		}
	}
	if commands != len(ran) {
		c.t.Errorf("%d commands for the steps %v", commands, ran)
	}
	c.machines = len(f.started)
	return result, strings.Join(ran, " ")
}

func TestStepsWithoutChanges(t *testing.T) {
	t.Parallel()
	c := newChooser(t, `steps:
  - {name: Code, run: a, if: {changed: [src]}}
  - {name: Docs, run: b, if: {changed: [docs, "*.md"]}}
  - {name: Always, run: c}
`)
	c.write("README.md", "x")
	expect := func(about, want string, options Options) *Result {
		t.Helper()
		result, ran := c.run(options)
		if ran != want || result.Status != Passed {
			t.Fatalf("%s: %s ran %q, want %q: %s", about, result.Status, ran, want, result.Reason)
		}
		return result
	}
	first := expect("the first run", "Code Docs Always", Options{})
	second := expect("no change", "Always", Options{})
	if step := second.Steps[0]; step.Status != Skipped || step.Since != first.ID || step.Reason != "no change since the run "+first.ID || step.Inputs != first.Steps[0].Inputs || step.Inputs == "" {
		t.Errorf("%+v", step)
	}
	if saved, err := Find(c.data, ""); err != nil || saved.Steps[1].Since != first.ID {
		t.Errorf("%+v %v", saved, err)
	}
	c.write("docs/b.txt", "changed")
	expect("a change in the documents", "Docs Always", Options{})
	c.write("docs/b.txt", "b")
	if again := expect("the change is taken back", "Always", Options{}); again.Steps[1].Since != first.ID {
		t.Errorf("%+v", again.Steps[1])
	}
	c.write("src/new.txt", "")
	expect("a new file", "Code Always", Options{})
	if err := os.Chmod(filepath.Join(c.folder, "src/a.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	expect("a new mode", "Code Always", Options{})
	if result, ran := c.run(Options{All: true}); ran != "Code Docs Always" || result.Status != Passed {
		t.Errorf("--all: %q", ran)
	}
	if result, ran := c.run(Options{Trigger: 3}); ran != "Code Docs Always" || result.Status != Passed {
		t.Errorf("a schedule: %q", ran)
	}
	recipe, err := os.ReadFile(filepath.Join(c.folder, "harbour.yml"))
	if err != nil {
		t.Fatal(err)
	}
	c.write("harbour.yml", strings.Replace(string(recipe), "run: c", "run: d", 1))
	expect("another recipe", "Code Docs Always", Options{})
}

func TestNothingToRun(t *testing.T) {
	t.Parallel()
	c := newChooser(t, "steps: [{name: Code, run: a, if: {changed: [src]}}]")
	if _, ran := c.run(Options{}); ran != "Code" || c.machines != 1 {
		t.Fatalf("%q, %d machines", ran, c.machines)
	}
	if result, ran := c.run(Options{}); ran != "" || c.machines != 0 || result.Status != Passed {
		t.Errorf("%s: %q, %d machines", result.Status, ran, c.machines)
	}
}

func TestFailureIsNoReasonToSkip(t *testing.T) {
	t.Parallel()
	c := newChooser(t, "steps: [{name: Code, run: fail, if: {changed: [src]}}]")
	for range 2 {
		if result, ran := c.run(Options{}); ran != "Code" || result.Status != Failed {
			t.Errorf("%s: %q", result.Status, ran)
		}
	}
}

func TestPatternWithoutFiles(t *testing.T) {
	t.Parallel()
	c := newChooser(t, "steps: [{name: Code, run: a, if: {changed: [src, sorce]}}]")
	said := ""
	for range 2 {
		if _, ran := c.run(Options{Emit: func(e Event) {
			if e.Source == Harbour {
				said += e.Text + "\n"
			}
		}}); ran != "Code" {
			t.Errorf("a misspelled name hides a step: %q", ran)
		}
	}
	if !strings.Contains(said, `"Code" always runs, because no file matches "sorce"`) {
		t.Error(said)
	}
}

// This is the behavior that the documents describe.
func TestStepsAfterOthers(t *testing.T) {
	t.Parallel()
	c := newChooser(t, `steps:
  - {name: Build, run: a, if: {changed: [src]}}
  - {name: Lint, run: b, if: {changed: [docs]}}
  - {name: Test, run: c, needs: [Build], if: {changed: [docs]}}
  - {name: After, run: d}
`)
	for _, step := range []struct{ change, want string }{
		{"", "Build Lint Test After"},
		{"", "After"},                           // The order alone does not start a step, and it does not hold one up.
		{"docs/b.txt", "Build Lint Test After"}, // Test needs what Build makes.
		{"src/a.txt", "Build After"},
	} {
		if step.change != "" {
			c.write(step.change, "new")
		}
		if result, ran := c.run(Options{}); ran != step.want || result.Status != Passed {
			t.Errorf("change of %q: %s ran %q, want %q", step.change, result.Status, ran, step.want)
		}
	}
	for script, status := range map[string]Status{"fail": Failed, "wait": Exceeded} {
		c := newChooser(t, fmt.Sprintf("steps: [{name: A, run: %s, time: 1s}, {name: B, run: b, needs: [A]}, {name: C, run: c, needs: []}, {name: D, run: d}]", script))
		result, ran := c.run(Options{})
		if ran != "A C" || result.Status != status || result.Steps[0].Status != status || result.Steps[2].Status != Passed || result.Steps[1].Reason != "" {
			t.Errorf("after a step that ends with %s: %s ran %q", status, result.Status, ran)
		}
	}
}

func TestStepsAfterACanceledOne(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	folder := project(t, "steps: [{name: A, run: wait}, {name: B, run: b, needs: [A]}, {name: C, run: c}]")
	result := Run(ctx, Options{Folder: folder, Data: t.TempDir(), Engine: &fake{}, Emit: func(e Event) {
		if e.Source == Begin {
			cancel()
		}
	}})
	if result.Status != Canceled || result.Steps[0].Status != Canceled {
		t.Errorf("%s %+v", result.Status, result.Steps)
	}
	for _, step := range result.Steps[1:] {
		if step.Status != Skipped || step.Reason != "" {
			t.Errorf("%+v", step)
		}
	}
}

func TestBranchCondition(t *testing.T) {
	t.Parallel()
	c := newChooser(t, "steps: [{name: Main, run: a, if: {branch: [main, 'release/*']}}, {name: All, run: b}]")
	if result, ran := c.run(Options{}); ran != "All" || result.Steps[0].Reason != "the files belong to no branch" {
		t.Errorf("%q %+v", ran, result.Steps)
	}
	for branch, want := range map[string]string{"main": "Main All", "release/1": "Main All", "fix": "All"} {
		if got := matches([]string{"main", "release/*"}, branch); got != (want == "Main All") {
			t.Errorf("%s: %v", branch, got)
		}
	}
	if _, ran := c.run(Options{All: true}); ran != "Main All" {
		t.Errorf("--all: %q", ran)
	}
	if _, ran := c.run(Options{Trigger: 1}); ran != "All" {
		t.Errorf("a schedule on another branch: %q", ran)
	}
}

func TestOneStep(t *testing.T) {
	t.Parallel()
	c := newChooser(t, `steps:
  - {name: Install, run: a, if: {changed: [src]}}
  - {name: Lint, run: b, needs: [Install]}
  - {name: Test, run: c, needs: [Install]}
  - {name: Pack, run: d}
`)
	for step, want := range map[string]string{"Test": "Install Test", "Pack": "Install Lint Test Pack", "Install": "Install"} {
		result, ran := c.run(Options{Step: step})
		if ran != want || result.Status != Passed || !result.Partial || result.Step != step {
			t.Errorf("%s: %s ran %q, partial %v", step, result.Status, ran, result.Partial)
		}
		if saved, err := Find(c.data, ""); err != nil || !saved.Partial || saved.Step != step {
			t.Errorf("%+v %v", saved, err)
		}
	}
	if result, _ := c.run(Options{}); result.Partial || result.Step != "" {
		t.Errorf("a full run is marked: %+v", result)
	}
	if result, ran := c.run(Options{Step: "Tset"}); ran != "" || result.Status != Invalid || result.Reason != `the recipe has no step "Tset". It has: Install; Lint; Test; Pack` {
		t.Errorf("%s: %s", result.Status, result.Reason)
	}
}

// A partial pass of a version must not count as its pass.
func TestOneStepOfSeveralVersions(t *testing.T) {
	t.Parallel()
	c := newChooser(t, "env: {V: [a, b]}\nsteps: [{name: One, run: a}, {name: Two, run: fail on b}]")
	if result, _ := c.run(Options{}); result.Status != Failed {
		t.Fatal(result.Reason)
	}
	if result, _ := c.run(Options{Step: "One"}); result.Status != Passed || !result.Partial || len(result.Versions) != 2 || !result.Versions[1].Partial {
		t.Fatalf("%+v", result)
	}
	if result, _ := c.run(Options{Failed: true}); len(result.Versions) != 1 || result.Versions[0].VersionName != "V=b" || !slices.Equal(result.NotRun, []string{"V=a"}) {
		t.Errorf("%+v", result)
	}
}
