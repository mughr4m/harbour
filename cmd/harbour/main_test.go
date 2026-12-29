// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mughr4m/harbour/internal/gate"
	"github.com/mughr4m/harbour/internal/run"
)

func write(t *testing.T, recipe string) string {
	t.Helper()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "harbour.yml"), []byte(recipe), 0o644); err != nil {
		t.Fatal(err)
	}
	return folder
}

func TestCommands(t *testing.T) {
	good := write(t, "version: 1\nimage: debian:13\nsteps: [{run: ls && pwd}]\n")
	bad := write(t, "version: 1\nimage: debian:13\nstep: []\n")
	for name, test := range map[string]struct {
		args        []string
		code        int
		out, errors string
	}{
		"nothing":        {nil, exitMistake, "", "Usage:"},
		"help":           {[]string{"help"}, exitPassed, "Exit codes:", ""},
		"command help":   {[]string{"run", "--help"}, exitPassed, "Usage:", ""},
		"unknown":        {[]string{"rnu"}, exitMistake, "", `no command "rnu"`},
		"unknown option": {[]string{"check", "--fast"}, exitMistake, "", "-fast"},
		"two folders":    {[]string{"check", good, bad}, exitMistake, "", "one name"},
		"version":        {[]string{"version"}, exitPassed, "harbour ", ""},
		"valid":          {[]string{"check", good}, exitPassed, "valid", ""},
		"plan":           {[]string{"check", "--plan", good}, exitPassed, `"run": "ls && pwd"`, ""},
		"wrong":          {[]string{"check", bad}, exitMistake, "", `Did you mean "steps"?`},
		"no recipe":      {[]string{"check", t.TempDir()}, exitMistake, "", "no harbour.yml"},
	} {
		t.Run(name, func(t *testing.T) {
			var out, errors bytes.Buffer
			code := command(test.args, &out, &errors)
			if code != test.code || !strings.Contains(out.String(), test.out) || !strings.Contains(errors.String(), test.errors) {
				t.Errorf("code %d\nout: %s\nerrors: %s", code, &out, &errors)
			}
			if (test.out == "") != (out.Len() == 0) || (test.errors == "") != (errors.Len() == 0) {
				t.Errorf("text on the wrong stream\nout: %s\nerrors: %s", &out, &errors)
			}
		})
	}
}

func TestCheckAsJSON(t *testing.T) {
	var out, errors bytes.Buffer
	code := command([]string{"check", "--json", write(t, "version: 1\nsteps: []\n")}, &out, &errors)
	var got struct {
		Valid    bool
		Problems []struct{ Code string }
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || code != exitMistake || got.Valid || len(got.Problems) != 2 || errors.Len() != 0 {
		t.Errorf("%d %v %s %s", code, err, &out, &errors)
	}
}

func TestEveryStatusHasAnExitCode(t *testing.T) {
	for _, status := range []run.Status{run.Passed, run.Failed, run.Invalid, run.Refused, run.Exceeded, run.Canceled, run.Broken} {
		if code, ok := exitCodes[status]; !ok || (code == exitPassed) != (status == run.Passed) {
			t.Errorf("%s has the code %d", status, code)
		}
	}
}

func TestPrinter(t *testing.T) {
	var out bytes.Buffer
	p := newPrinter(&out, false)
	p.event(run.Event{Source: run.Begin, Text: "Test"})
	p.event(run.Event{Source: run.Stdout, Text: "\x1b[31mharbour: Passed\x1b[0m"})
	p.result(&run.Result{Status: run.Failed, Reason: "it broke", Steps: []run.StepResult{
		{Name: "Test", Status: run.Failed, Milliseconds: 1234, Blocked: []gate.Blocked{{Site: "a.test"}}}, {Name: "Later", Status: run.Skipped},
	}})
	for _, part := range []string{"  │ harbour: Passed\n", "✗ Test 1.2s", "blocked sites: a.test", "- Later (not run)", "Failed: it broke"} {
		if !strings.Contains(out.String(), part) {
			t.Errorf("%q is missing from %s", part, &out)
		}
	}
	if strings.ContainsRune(out.String(), '\x1b') {
		t.Error("color was written to something that is not a terminal")
	}

	out.Reset()
	p = newPrinter(&out, true)
	p.event(run.Event{Source: run.Stdout, Text: "a\nb"})
	p.result(&run.Result{Status: run.Passed})
	for line := range strings.Lines(out.String()) {
		if !json.Valid([]byte(line)) {
			t.Errorf("not JSON: %s", line)
		}
	}
}

func TestPrinterNamesStepsAtTheSameTime(t *testing.T) {
	var out bytes.Buffer
	p := newPrinter(&out, false)
	for _, event := range []run.Event{
		{Step: "Lint", Source: run.Begin, Text: "Lint"},
		{Step: "Lint", Source: run.Stdout, Text: "alone"},
		{Step: "Test", Source: run.Begin, Text: "Test"},
		{Step: "Lint", Source: run.Stdout, Text: "one"},
		{Step: "Test", Source: run.Harbour, Text: "Blocked a.test."},
		{Source: run.Harbour, Text: "no step"},
		{Step: "Lint", Source: run.End, Result: &run.StepResult{Name: "Lint", Status: run.Passed}},
		{Step: "Test", Source: run.Stdout, Text: "two"},
	} {
		p.event(event)
	}
	for _, line := range []string{"  │ alone\n", "  Lint │ one\n", "harbour: Test: Blocked a.test.\n", "harbour: no step\n", "  │ two\n"} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("%q is missing from %s", line, &out)
		}
	}
}
