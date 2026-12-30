// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOutputsReachLaterSteps(t *testing.T) {
	t.Parallel()
	folder := project(t, `steps:
  - {name: Version, run: version, outputs: {VERSION: , LEVEL: {type: number}, KEY: }}
  - {name: Pack, run: pack, env: {TAG: {from: Version, output: VERSION}, KEY: {from: Version}}}
  - {name: Other, run: other}
`)
	const secret = "only-a-made-up-value"
	if err := os.WriteFile(filepath.Join(folder, ".env"), []byte("TOKEN="+secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const value = `1.0; $(touch /tmp/x) "=' && b`
	f := &fake{written: map[string]string{"version": "VERSION=old\nLEVEL=3\n\nVERSION=" + value + "\nKEY=" + secret}}
	data := t.TempDir()
	result := Run(t.Context(), Options{Folder: folder, Data: data, Engine: f})
	if result.Status != Passed {
		t.Fatalf("%s: %s", result.Status, result.Reason)
	}
	if got := f.envs["pack"]; got["TAG"] != value || got["KEY"] != secret || got["HARBOUR_OUTPUT"] != "" {
		t.Errorf("%q", got)
	}
	if got, set := f.envs["other"]["TAG"]; set {
		t.Errorf("a step that did not ask got %q", got)
	}
	for _, command := range f.commands {
		if command[1] == "step" && strings.Contains(strings.Join(command, " "), "touch") {
			t.Errorf("a value is in a command: %q", command)
		}
	}
	saved, err := Find(data, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := saved.Steps[0].Outputs; got["VERSION"] != value || got["LEVEL"] != "3" || strings.Contains(got["KEY"], secret) || got["KEY"] == "" {
		t.Errorf("%q", got)
	}
}

func TestWrongOutputsFailTheStep(t *testing.T) {
	t.Parallel()
	for written, reason := range map[string]string{
		"":                 "it did not write its output A",
		"A=1":              "it did not write its output B",
		"A=1\nB=x":         "its output B does not fit: it is not a whole number",
		"A=1\nB=1\nC=1":    `it wrote the output "C", which the recipe does not list`,
		"A=1\nB=1\nsecond": "a line in its file of outputs is not NAME=value",
		"A=\xff\nB=1":      "its output A does not fit: it is not text",
	} {
		f := &fake{written: map[string]string{"one": written}}
		result := Run(t.Context(), Options{Folder: project(t, "steps: [{name: One, run: one, outputs: {A: , B: {type: number}}}, {run: two}]"), Data: t.TempDir(), Engine: f})
		if result.Status != Failed || result.Steps[0].Status != Failed || !strings.Contains(result.Reason, reason) || result.Steps[1].Status != Skipped {
			t.Errorf("%q: %s: %s", written, result.Status, result.Reason)
		}
	}
	// A failed command matters more than a missing output.
	result := Run(t.Context(), Options{Folder: project(t, "steps: [{name: One, run: fail, outputs: {A: }}]"), Data: t.TempDir(), Engine: &fake{}})
	if result.Reason != `"One" ended with exit code 7` {
		t.Error(result.Reason)
	}
}

// The files of a step cannot show that the value from another step is the same.
func TestOutputsAndConditions(t *testing.T) {
	t.Parallel()
	c := newChooser(t, `steps:
  - {name: Always, run: a, outputs: {A: }}
  - {name: Code, run: b, if: {changed: [src]}, outputs: {A: }}
  - {name: One, run: c, if: {changed: [docs]}, env: {A: {from: Always}}}
  - {name: Two, run: d, if: {changed: [docs]}, env: {A: {from: Code}}}
`)
	c.written = map[string]string{"a": "A=1", "b": "A=2"}
	for _, step := range []struct{ change, want string }{
		{"", "Always Code One Two"},
		{"", "Always One"},
		{"docs/b.txt", "Always Code One Two"}, // Two needs the value again.
		{"src/a.txt", "Always Code One Two"},  // The value can be another one.
	} {
		if step.change != "" {
			c.write(step.change, "new")
		}
		if result, ran := c.run(Options{}); ran != step.want || result.Status != Passed {
			t.Errorf("change of %q: %s ran %q, want %q: %s", step.change, result.Status, ran, step.want, result.Reason)
		}
	}
	if result, ran := c.run(Options{Step: "Two"}); ran != "Always Code One Two" || result.Status != Passed {
		t.Errorf("--step: %s ran %q", result.Status, ran)
	}
}
