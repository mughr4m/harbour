// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/source"
)

func TestExport(t *testing.T) {
	id := saveSet(t)
	data := os.Getenv("HARBOUR_DATA")
	put := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(data, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(data, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("triggers.json", `{"version":1}`)
	put("settings.json", `{"version":1,"allow_sleep":true}`)
	put("room.lock", "")
	put("parts/x", "can be downloaded again")
	// A branch can have a name that a spreadsheet would run.
	strange, err := json.Marshal(&run.Result{ID: "20260101-000000-aaaaaa", Status: run.Passed, Source: &source.Copy{Branch: "=cmd|x,\"y\""}, Tests: &run.Tests{Passed: 3}})
	if err != nil {
		t.Fatal(err)
	}
	put("runs/20260101-000000-aaaaaa/result.json", string(strange))
	put("runs/notes/private.txt", "not a run")
	before := listing(t, data)

	target := filepath.Join(t.TempDir(), "new", "all")
	var out, errors bytes.Buffer
	if code := command([]string{"export", target}, &out, &errors); code != exitPassed || errors.Len() > 0 {
		t.Fatalf("%d %s %s", code, &out, &errors)
	}
	if first, _, _ := strings.Cut(out.String(), "\n"); !strings.Contains(first, "private code") || !strings.Contains(out.String(), "3 runs and 2 kept files") {
		t.Error(out.String())
	}
	want := []string{
		"README.txt", "runs.csv", "runs/20260101-000000-aaaaaa/result.json",
		"runs/" + id + "-01/files/out/a.txt", "runs/" + id + "-01/log.jsonl", "runs/" + id + "-01/result.json",
		"runs/" + id + "-02/files/out/a.txt", "runs/" + id + "-02/log.jsonl", "runs/" + id + "-02/result.json",
		"settings.json", "triggers.json",
	}
	slices.Sort(want)
	if found := listing(t, target); !slices.Equal(found, want) {
		t.Errorf("%q", found)
	}
	if text, _ := os.ReadFile(filepath.Join(target, "runs", id+"-02", "files/out/a.txt")); string(text) != "made by python 3.13" {
		t.Errorf("%q", text)
	}
	text, err := os.ReadFile(filepath.Join(target, "runs.csv"))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(bytes.NewReader(text)).ReadAll()
	if err != nil || len(rows) != 4 || rows[1][8] != `'=cmd|x,"y"` || rows[1][9] != "3" || rows[3][3] != "failed" {
		t.Errorf("%v %q", err, rows)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("other accounts can read the export: %v %v", info.Mode(), err)
	}
	for _, name := range listing(t, data) {
		if !slices.Contains(before, name) && !strings.HasSuffix(name, ".lock") {
			t.Errorf("the export added %s to Harbour's folder", name)
		}
	}

	// Common tools read it, without Harbour.
	if python, err := exec.LookPath("python3"); err == nil {
		const script = `import csv, json, pathlib, sys
root = pathlib.Path(sys.argv[1])
for run in csv.DictReader(open(root / "runs.csv", newline="", encoding="utf-8")):
    folder = root / "runs" / run["run"]
    assert json.load(open(folder / "result.json"))["status"] == run["status"]
    if (folder / "log.jsonl").exists():
        assert all("text" in json.loads(line) for line in open(folder / "log.jsonl"))
`
		if out, err := exec.Command(python, "-I", "-c", script, target).CombinedOutput(); err != nil {
			t.Errorf("%v: %s", err, out)
		}
	}
}

func listing(t *testing.T, folder string) (names []string) {
	t.Helper()
	err := filepath.WalkDir(folder, func(name string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			name, err = filepath.Rel(folder, name)
			names = append(names, name)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(names)
	return names
}

func TestExportProblems(t *testing.T) {
	id := saveSet(t)
	data := os.Getenv("HARBOUR_DATA")
	export := func(target string) (int, string) {
		var out, errors bytes.Buffer
		code := command([]string{"export", target}, &out, &errors)
		return code, out.String() + errors.String()
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(data, link); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"", data, filepath.Join(data, "a", "b"), filepath.Join(link, "a")} {
		if code, out := export(target); code != exitMistake {
			t.Errorf("%q: %d %s", target, code, out)
		}
	}
	full := t.TempDir()
	if err := os.WriteFile(filepath.Join(full, "mine"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := export(full); code != exitProblem || !strings.Contains(out, "not empty") || !slices.Equal(listing(t, full), []string{"mine"}) {
		t.Errorf("%d %s", code, out)
	}

	// One damaged file does not keep the others back.
	stored, err := filepath.Glob(filepath.Join(data, "runs", id+"-01", "files", "*"))
	if err != nil || len(stored) != 1 {
		t.Fatal(stored, err)
	}
	if err := os.WriteFile(stored[0], []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "runs", id+"-02", "result.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "all")
	code, out := export(target)
	if code != exitProblem || !strings.Contains(out, "checksum has changed") || !strings.Contains(out, "is damaged") {
		t.Errorf("%d %s", code, out)
	}
	if found := listing(t, target); !slices.Contains(found, "runs/"+id+"-02/log.jsonl") || slices.Contains(found, "runs/"+id+"-01/files/out/a.txt") {
		t.Errorf("%q", found)
	}
}
