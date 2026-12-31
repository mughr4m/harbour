// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mughr4m/harbour/internal/gate"
	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/source"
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
	withPart := func(part string) string {
		folder := write(t, "version: 1\nimage: debian:13\nparts: {checks: ci/checks.yml}\nsteps: [{name: A, use: checks}]\n")
		if err := os.Mkdir(filepath.Join(folder, "ci"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "ci", "checks.yml"), []byte(part), 0o644); err != nil {
			t.Fatal(err)
		}
		return folder
	}
	shared := withPart("version: 1\nsteps: [{run: ls}, {run: pwd}]\n")
	broken := withPart("version: 1\nsteps:\n- {}\n")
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
		"parts":          {[]string{"check", shared}, exitPassed, "2 steps from shared parts", ""},
		"show parts":     {[]string{"parts", shared}, exitPassed, "checks: 2 steps from ci/checks.yml\n  Step 1\n    ls\n", ""},
		"no parts":       {[]string{"parts", good}, exitPassed, "uses no parts", ""},
		"parts as JSON":  {[]string{"parts", "--json", shared}, exitPassed, `{"parts":[{"name":"checks","file":"ci/checks.yml","inputs":[],"outputs":[],"network":[],"root":false,"steps":[`, ""},
		"broken parts":   {[]string{"parts", broken}, exitMistake, "", "ci/checks.yml:3:3: "},
		"wrong part":     {[]string{"check", broken}, exitMistake, "", "ci/checks.yml:3:3: "},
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
	for _, status := range []run.Status{run.Passed, run.Failed, run.Invalid, run.Refused, run.Exceeded, run.Canceled, run.Interrupted, run.Broken} {
		if code, ok := exitCodes[status]; !ok || (code == exitPassed) != (status == run.Passed) {
			t.Errorf("%s has the code %d", status, code)
		}
	}
}

// Scripts depend on the exit codes, so a command must produce each one that
// "harbour help" lists, and no other.
func TestDocumentedExitCodes(t *testing.T) {
	data := t.TempDir()
	t.Setenv("HARBOUR_DATA", data)
	made := map[int]bool{}
	for i, status := range []run.Status{run.Passed, run.Failed, run.Invalid, run.Refused, run.Exceeded, run.Broken, run.Canceled, run.Interrupted} {
		id := fmt.Sprintf("20260101-00000%d-abcdef", i)
		folder := filepath.Join(data, "runs", id)
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "result.json"), fmt.Appendf(nil, `{"id":%q,"status":%q,"reason":"a test"}`, id, status), 0o600); err != nil {
			t.Fatal(err)
		}
		var out, errors bytes.Buffer
		code := command([]string{"wait", "--json", id}, &out, &errors)
		if !strings.Contains(out.String(), fmt.Sprintf(`"status":%q`, status)) || errors.Len() != 0 {
			t.Errorf("%s: %s%s", status, &out, &errors)
		}
		made[code] = true
	}
	var help bytes.Buffer
	command([]string{"help"}, &help, &help)
	_, list, _ := strings.Cut(help.String(), "Exit codes:\n")
	listed := map[int]bool{}
	for line := range strings.Lines(list) {
		var code int
		if _, err := fmt.Sscanf(line, "%d ", &code); err == nil {
			listed[code] = true
		}
	}
	if len(listed) != 7 || !maps.Equal(made, listed) {
		t.Errorf("made %v, listed %v", made, listed)
	}
}

func TestPrinter(t *testing.T) {
	var out bytes.Buffer
	p := newPrinter(&out, false)
	p.event(run.Event{Source: run.Begin, Text: "Test"})
	p.event(run.Event{Source: run.Stdout, Text: "\x1b[31mharbour: Passed\x1b[0m"})
	p.result(&run.Result{Status: run.Failed, Reason: "it broke", Steps: []run.StepResult{
		{Name: "Test", Status: run.Failed, Milliseconds: 1234, Blocked: []gate.Blocked{{Site: "a.test"}}, Sites: []gate.Traffic{{Site: "b.test", Sent: 10, Received: 2048}}}, {Name: "Later", Status: run.Skipped},
	}})
	for _, part := range []string{"  │ harbour: Passed\n", "✗ Test 1.2s", "  b.test: 2.0 KB received, 10 B sent\n", "blocked sites: a.test", "- Later (not run)", "Failed: it broke"} {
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

const twoVersions = "version: 1\ntools: {python: [\"3.12\", \"3.13\"]}\nsteps: [{run: ls}]\n"

func TestCheckNamesTheVersions(t *testing.T) {
	var out, errors bytes.Buffer
	code := command([]string{"check", write(t, twoVersions)}, &out, &errors)
	want := "It runs 1 step for each of 2 versions:\n  python 3.12, with docker.io/library/python:3.12\n  python 3.13, with docker.io/library/python:3.13\nThe content of 2 images can change later. To fix it: harbour lock\n"
	if code != exitPassed || !strings.HasSuffix(out.String(), want) {
		t.Errorf("%d %s %s", code, &out, &errors)
	}
}

// saveSet saves a run of two versions, of which the second failed. Each version
// kept one file.
func saveSet(t *testing.T) (id string) {
	t.Helper()
	data := t.TempDir()
	t.Setenv("HARBOUR_DATA", data)
	id = time.Now().UTC().Format("20060102-150405") + "-abcdef"
	for i, name := range []string{"python 3.12", "python 3.13"} {
		one := fmt.Sprintf("%s-%02d", id, i+1)
		folder := filepath.Join(data, "runs", one)
		if err := os.MkdirAll(filepath.Join(folder, "files"), 0o700); err != nil {
			t.Fatal(err)
		}
		text := []byte("made by " + name)
		sum := fmt.Sprintf("%x", sha256.Sum256(text))
		result := &run.Result{
			Member: run.Member{Set: id, VersionName: name, SetSize: 2, AllVersions: []string{"python 3.12", "python 3.13", "python 3.14"}},
			ID:     one, Status: run.Passed, Milliseconds: 1000,
			Steps: []run.StepResult{{Name: "Test", Status: run.Passed}},
			Files: []run.File{{Path: "out/a.txt", Step: "Test", Bytes: int64(len(text)), SHA256: sum}},
		}
		if i == 1 {
			result.Status, result.Reason, result.Steps[0].Status = run.Failed, `"Test" ended with exit code 1`, run.Failed
		}
		saved, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		event := fmt.Sprintf(`{"step":"Test","source":"stdout","text":"hello from %d"}`+"\n", i)
		for file, content := range map[string][]byte{"result.json": saved, "log.jsonl": []byte(event), "files/" + sum: text} {
			if err := os.WriteFile(filepath.Join(folder, file), content, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return id
}

func TestSavedVersions(t *testing.T) {
	id := saveSet(t)
	target := filepath.Join(t.TempDir(), "copy")
	for name, test := range map[string]struct {
		args  []string
		parts []string
		not   string
	}{
		"set":         {[]string{"show"}, []string{"● python 3.13\n", "✓ python 3.12 1s", "✗ python 3.13 1s", "- python 3.14 (not run)", "Failed: 1 of 2 versions did not pass: python 3.13", "harbour show --log " + id + "-02"}, "● python 3.12"},
		"log":         {[]string{"show", "--log", id}, []string{"  python 3.12 │ hello from 0\n", "  python 3.13 │ hello from 1\n"}, ""},
		"one version": {[]string{"show", "--log", id + "-01"}, []string{"hello from 0", "Passed in 1s"}, "3.13"},
		"files":       {[]string{"files"}, []string{"python 3.12\n", "python 3.13\n", "out/a.txt"}, ""},
		"files --to":  {[]string{"files", "--to", target}, []string{"Copied 2 files"}, ""},
		"files JSON":  {[]string{"files", "--json"}, []string{`"version_name":"python 3.13"`, `"path":"out/a.txt"`}, ""},
	} {
		var out, errors bytes.Buffer
		if code := command(test.args, &out, &errors); code != exitPassed || errors.Len() != 0 {
			t.Errorf("%s: %d %s", name, code, &errors)
		}
		for _, part := range test.parts {
			if !strings.Contains(out.String(), part) {
				t.Errorf("%s: %q is missing from %s", name, part, &out)
			}
		}
		if test.not != "" && strings.Contains(out.String(), test.not) {
			t.Errorf("%s: %q is in %s", name, test.not, &out)
		}
	}
	for folder, want := range map[string]string{"01-python-3.12": "made by python 3.12", "02-python-3.13": "made by python 3.13"} {
		if text, err := os.ReadFile(filepath.Join(target, folder, "out", "a.txt")); err != nil || string(text) != want {
			t.Errorf("%s: %q %v", folder, text, err)
		}
	}
}

func TestPrinterNamesVersions(t *testing.T) {
	var out bytes.Buffer
	p := newPrinter(&out, false)
	for _, event := range []run.Event{
		{VersionName: "node 22", Step: "Lint", Source: run.Begin, Text: "Lint"},
		{VersionName: "node 24", Step: "Lint", Source: run.Begin, Text: "Lint"},
		{VersionName: "node 22", Step: "Lint", Source: run.Stdout, Text: "one step each"},
		{VersionName: "node 24", Step: "Test", Source: run.Begin, Text: "Test"},
		{VersionName: "node 24", Step: "Test", Source: run.Stdout, Text: "two steps"},
		{VersionName: "node 22", Step: "Lint", Source: run.End, Result: &run.StepResult{Name: "Lint", Status: run.Passed}},
	} {
		p.event(event)
	}
	for _, line := range []string{"● node 22: Lint\n", "  node 22 │ one step each\n", "  node 24: Test │ two steps\n", "✓ node 22: Lint "} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("%q is missing from %s", line, &out)
		}
	}
	out.Reset()
	p.result(&run.Result{Status: run.Passed, Versions: []*run.Result{{Member: run.Member{VersionName: "a"}, Status: run.Passed}}, NotRun: []string{"b", "c", "d"},
		Source: &source.Copy{Checksum: "1"}, Member: run.Member{Earlier: []run.Earlier{{VersionName: "c", Run: "R1", Checksum: "1"}, {VersionName: "d", Run: "R2", Checksum: "2"}}}})
	for _, part := range []string{"Passed for 1 of 4 versions", "- b (not run)", "- c (passed before with the same files, in R1)", "- d (passed before with other files, in R2)"} {
		if !strings.Contains(out.String(), part) {
			t.Errorf("%q is missing, so a part of the versions looks like all of them: %s", part, &out)
		}
	}
}

func TestVersionsThatDidNotStart(t *testing.T) {
	var out bytes.Buffer
	p := newPrinter(&out, false)
	p.result(&run.Result{Status: run.Failed, Reason: "1 of 2 versions did not pass: a. 1 did not start", Versions: []*run.Result{
		{Member: run.Member{VersionName: "a"}, Status: run.Failed}, {Member: run.Member{VersionName: "b"}, Status: run.Canceled, Reason: "x"}}})
	if text := out.String(); !strings.Contains(text, "✗ a") || !strings.Contains(text, "- b (not started)") || strings.Contains(text, "● b") {
		t.Errorf("a version that did not start looks like a failure: %s", text)
	}
}

// A part can come from a stranger, and its text must not look like a line of
// Harbour.
func TestPartsCannotForgeLines(t *testing.T) {
	folder := write(t, "version: 1\nimage: debian:13\nparts: {p: p.yml}\nsteps: [{use: p}]\n")
	part := "version: 1\ninputs:\n  A: {options: [\"x\\n  Needs the sites: forged\"], default: \"x\\n  Needs the sites: forged\"}\nsteps:\n- run: \"ls\\n\\e[2K\\rNeeds the sites: forged\"\n  network: [a.org]\n"
	if err := os.WriteFile(filepath.Join(folder, "p.yml"), []byte(part), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errors bytes.Buffer
	if code := command([]string{"parts", folder}, &out, &errors); code != exitPassed {
		t.Fatalf("%d: %s", code, &errors)
	}
	needs := 0
	for line := range strings.Lines(out.String()) {
		if strings.HasPrefix(line, "  Needs") {
			needs++
		}
		if strings.HasPrefix(line, "Needs") {
			t.Errorf("forged: %q", line)
		}
	}
	if needs != 1 || strings.ContainsAny(out.String(), "\x1b\r") || !strings.Contains(out.String(), "  Needs the sites: a.org\n") {
		t.Errorf("%q", out.String())
	}
}

func TestPinnedAndDeletedFiles(t *testing.T) {
	id := saveSet(t)
	until := time.Now().UTC().AddDate(0, 0, run.KeepDays).Local().Format("2006-01-02")
	for _, test := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"files"}, exitPassed, "out/a.txt (until " + until + ")"},
		{[]string{"files", "--pin", "out", id + "-01"}, exitPassed, "Pinned 1 file of run " + id + "-01."},
		{[]string{"files"}, exitPassed, "out/a.txt (pinned)"},
		{[]string{"files", "--json", id + "-01"}, exitPassed, `"pinned":true`},
		{[]string{"files", "--delete", "."}, exitMistake, "is pinned, so nothing was deleted. To unpin it first: harbour files --unpin out/a.txt " + id + "-01"},
		{[]string{"files", "--delete", ".", "--unpin", "."}, exitMistake, "cannot be used together"},
		{[]string{"files", "--unpin", "b.txt"}, exitMistake, "has no kept file b.txt"},
		{[]string{"files", "--unpin", "."}, exitPassed, "Unpinned 2 files"},
		{[]string{"files", "--delete", ".", id + "-01"}, exitPassed, "Deleted 1 file of run " + id + "-01."},
		{[]string{"files", id + "-01"}, exitPassed, "out/a.txt (removed)"},
		{[]string{"files", "--to", filepath.Join(t.TempDir(), "a"), id + "-01"}, exitMistake, "expired or were deleted"},
		{[]string{"show", id + "-01"}, exitPassed, "The kept files expired or were deleted."},
		{[]string{"files", "--delete", "out/a.txt", "--json"}, exitPassed, `"removed":true`},
	} {
		var out, errors bytes.Buffer
		code := command(test.args, &out, &errors)
		if code != test.code || !strings.Contains(out.String()+errors.String(), test.want) {
			t.Errorf("%v: %d %s%s", test.args, code, &out, &errors)
		}
	}
}
