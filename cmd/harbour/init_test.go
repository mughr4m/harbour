// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func fill(t *testing.T, content map[string]string) string {
	t.Helper()
	folder := t.TempDir()
	for name, text := range content {
		full := filepath.Join(folder, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return folder
}

func TestInit(t *testing.T) {
	folder := fill(t, map[string]string{"go.mod": "module a\n\ngo 1.27\n", "a_test.go": "package a\n"})
	file := filepath.Join(folder, "harbour.yml")
	harbour := func(want int, args ...string) (string, string) {
		t.Helper()
		var out, errors bytes.Buffer
		if code := command(args, &out, &errors); code != want {
			t.Fatalf("%v: code %d\n%s%s", args, code, &out, &errors)
		}
		return out.String(), errors.String()
	}
	if _, said := harbour(exitMistake, "check", folder); !strings.Contains(said, "harbour init") {
		t.Errorf("a missing recipe does not lead to the draft: %s", said)
	}
	printed, _ := harbour(exitPassed, "init", "--print", folder)
	if _, err := os.Lstat(file); err == nil {
		t.Fatal("--print wrote the file")
	}
	said, _ := harbour(exitPassed, "init", folder)
	written, err := os.ReadFile(file)
	if err != nil || string(written) != printed {
		t.Fatalf("%v: the file is not what --print showed:\n%s", err, written)
	}
	for _, text := range []string{"Wrote ", "from go.mod", "from a_test.go", "harbour run " + folder} {
		if !strings.Contains(said, text) {
			t.Errorf("the output has no %q:\n%s", text, said)
		}
	}
	harbour(exitPassed, "check", folder)

	if err := os.WriteFile(file, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, said := harbour(exitMistake, "init", folder); !strings.Contains(said, "already there") {
		t.Errorf("the reason is missing: %s", said)
	}
	if text, _ := os.ReadFile(file); string(text) != "mine" {
		t.Fatalf("the recipe was changed: %s", text)
	}
	harbour(exitPassed, "init", "--replace", folder)
	if text, _ := os.ReadFile(file); string(text) != printed {
		t.Fatalf("the recipe was not replaced: %s", text)
	}
	if left, _ := filepath.Glob(filepath.Join(folder, ".harbour-*")); len(left) != 0 {
		t.Errorf("files were left behind: %v", left)
	}

	// A link is replaced, and the file behind it stays.
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, file); err != nil {
		t.Fatal(err)
	}
	harbour(exitMistake, "init", folder)
	harbour(exitPassed, "init", "--replace", folder)
	if text, _ := os.ReadFile(outside); string(text) != "mine" {
		t.Errorf("the file behind the link was changed: %s", text)
	}

	harbour(exitMistake, "init", "--print", "--replace", folder)
	harbour(exitMistake, "init", filepath.Join(folder, "missing"))
	harbour(exitMistake, "init", file)
	t.Setenv("HOME", folder)
	if _, said := harbour(exitMistake, "init", "--print", folder); !strings.Contains(said, "home folder") {
		t.Errorf("the home folder was read: %s", said)
	}
}

func TestOffer(t *testing.T) {
	for answer, want := range map[string]struct {
		code    int
		written bool
	}{
		"y\n": {exitPassed, true}, "Yes\n": {exitPassed, true},
		"n\n": {exitCanceled, false}, "\n": {exitCanceled, false}, "": {exitCanceled, false}, "yellow\n": {exitCanceled, false},
	} {
		folder := fill(t, map[string]string{"package.json": `{"scripts": {"test": "jest"}}`})
		var out, errors bytes.Buffer
		code, ok := offer(folder, strings.NewReader(answer), &out, &errors)
		_, err := os.Lstat(filepath.Join(folder, "harbour.yml"))
		if code != want.code || ok != want.written || (err == nil) != want.written {
			t.Errorf("%q: code %d, %t, %v\n%s%s", answer, code, ok, err, &out, &errors)
		}
		if !strings.Contains(out.String(), "run: npm test") || !strings.Contains(out.String(), "registry.npmjs.org") {
			t.Errorf("the question does not show the draft:\n%s", &out)
		}
	}
}

// Nothing that belongs to the project starts on this computer.
func TestInitStartsNothing(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	script := "#!/bin/sh\necho \"$0\" >> '" + marker + "'\n"
	content := map[string]string{
		"package.json": `{"scripts": {"test": "jest", "preinstall": "touch ` + marker + `"}}`, "package-lock.json": "{}",
		"go.mod": "go 1.27\n", "go.sum": "", "a_test.go": "", "pyproject.toml": "[project]\n", "uv.lock": "", "setup.py": "open('" + marker + "', 'w')", "test_a.py": "",
		".gitattributes": "* filter=evil diff=evil\n", "hook": script,
	}
	tools := []string{"node", "npm", "npx", "pnpm", "yarn", "go", "python", "python3", "pip", "uv", "poetry"}
	for _, tool := range tools {
		content["bin/"+tool] = script
	}
	folder := fill(t, content)
	for _, name := range append(tools, "../hook") {
		if err := os.Chmod(filepath.Join(folder, "bin", name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	hook := filepath.Join(folder, "hook")
	for _, args := range [][]string{
		{"init", "-q"}, {"config", "core.fsmonitor", hook}, {"config", "core.pager", hook},
		{"config", "filter.evil.clean", hook}, {"config", "filter.evil.process", hook}, {"config", "diff.external", hook},
	} {
		run := exec.Command("git", append([]string{"-C", folder}, args...)...)
		run.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		if out, err := run.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	// A program of the project comes first in the search path.
	t.Setenv("PATH", filepath.Join(folder, "bin")+":"+os.Getenv("PATH"))
	var out, errors bytes.Buffer
	if code := command([]string{"init", folder}, &out, &errors); code != exitPassed || !strings.Contains(out.String(), "from uv.lock") {
		t.Fatalf("code %d\n%s%s", code, &out, &errors)
	}
	if started, err := os.ReadFile(marker); err == nil {
		t.Errorf("a program was started: %s", started)
	}
}
