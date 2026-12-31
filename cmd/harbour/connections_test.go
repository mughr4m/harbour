// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mughr4m/harbour/internal/gate"
	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/trigger"
)

func TestConnections(t *testing.T) {
	data := t.TempDir()
	t.Setenv("HARBOUR_DATA", data)
	commit := strings.Repeat("a", 40)
	project := write(t, `version: 1
image: quay.io/owner/name:1
steps:
  - {name: Get, run: ls, network: [pypi.org, "*.example.org:8443"]}
  - {name: Test, run: ls}
`)
	scheduled := write(t, "version: 1\nimage: debian:13\nparts: {far: {git: https://git.example.com/a/b, commit: "+commit+", file: go.yml}}\nsteps: [{use: far}]\n")
	broken := write(t, "version: 1\nstep: []\n")
	list := &trigger.List{Version: 1, LastID: 3, Triggers: []*trigger.Trigger{{ID: 1, Folder: scheduled}, {ID: 2, Folder: project}, {ID: 3, Folder: scheduled}}}
	save := func() {
		t.Helper()
		if err := run.WriteJSON(filepath.Join(data, "triggers.json"), list); err != nil {
			t.Fatal(err)
		}
	}
	save()
	call := func(args ...string) (string, int) {
		var out, errors bytes.Buffer
		code := command(append([]string{"connections"}, args...), &out, &errors)
		return out.String() + errors.String(), code
	}
	out, code := call("--json", project)
	var found struct{ Projects []projectSites }
	if err := json.Unmarshal([]byte(out), &found); err != nil || code != exitPassed || len(found.Projects) != 2 {
		t.Fatalf("%v %d %s", err, code, out)
	}
	first, second := found.Projects[0], found.Projects[1]
	if !first.Complete || !slices.Equal(first.Triggers, []int{2}) || len(first.Connections) != 2 {
		t.Fatalf("%+v", first)
	}
	if image := first.Connections[0]; image.Purpose != run.ForImage || !image.More || !slices.Equal(image.Sites, []string{"quay.io"}) {
		t.Errorf("%+v", image)
	}
	if step := first.Connections[1]; step.Name != "Get" || !slices.Equal(step.Sites, []string{"pypi.org", "*.example.org:8443"}) {
		t.Errorf("%+v", step)
	}
	// Nothing is downloaded to complete the list, and the list says so.
	if second.Complete || !slices.Equal(second.Triggers, []int{1, 3}) || len(second.Connections) != 1 || second.Connections[0].Sites[0] != "git.example.com" {
		t.Errorf("%+v", second)
	}
	out, code = call(project)
	for _, text := range []string{"quay.io, and the download server", "*.example.org:8443", "started by 2 triggers", "not complete", "release-assets.githubusercontent.com"} {
		if code != exitPassed || !strings.Contains(out, text) {
			t.Errorf("%q is missing: %d %s", text, code, out)
		}
	}

	list.Triggers[0].Folder = broken
	save()
	if out, code := call(project); code != exitMistake || !strings.Contains(out, "sites are unknown") || !strings.Contains(out, "pypi.org") {
		t.Errorf("%d %s", code, out)
	}
	for _, args := range [][]string{{filepath.Join(data, "missing")}, {"--runs", project}} {
		if out, code := call(args...); code != exitMistake {
			t.Errorf("%v: %d %s", args, code, out)
		}
	}
}

func TestConnectionsOfRuns(t *testing.T) {
	data := t.TempDir()
	t.Setenv("HARBOUR_DATA", data)
	call := func(args ...string) (string, int) {
		var out, errors bytes.Buffer
		code := command(append([]string{"connections", "--runs"}, args...), &out, &errors)
		return out.String() + errors.String(), code
	}
	if out, code := call(); code != exitPassed || !strings.Contains(out, "No step") {
		t.Errorf("%d %s", code, out)
	}
	began := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	for id, step := range map[string]run.StepResult{
		"20261231-100000-aaaaaa": {Name: "Get", Began: 1000, Sites: []gate.Traffic{{Site: "pypi.org", Connections: 2, Sent: 10, Received: 20}}},
		"20261231-110000-aaaaaa": {Name: "Test"},
	} {
		folder := filepath.Join(data, "runs", id)
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := run.WriteJSON(filepath.Join(folder, "result.json"), &run.Result{ID: id, Project: "/a", Started: began, Waited: 5000, Steps: []run.StepResult{step}}); err != nil {
			t.Fatal(err)
		}
	}
	out, code := call("--json")
	var found struct{ Reached []reached }
	if err := json.Unmarshal([]byte(out), &found); err != nil || code != exitPassed {
		t.Fatalf("%v %d %s", err, code, out)
	}
	want := reached{"20261231-100000-aaaaaa", "/a", "Get", began.Add(6 * time.Second), "pypi.org", 2, 10, 20}
	if !slices.Equal(found.Reached, []reached{want}) {
		t.Errorf("%+v", found.Reached)
	}
	if out, _ := call(); !strings.Contains(out, "Get: pypi.org, 2 connections") || strings.Contains(out, "110000") {
		t.Error(out)
	}
	if err := os.WriteFile(filepath.Join(data, "runs", "20261231-110000-aaaaaa", "result.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, code := call(); code != exitProblem || !strings.Contains(out, "1 damaged result") || !strings.Contains(out, "pypi.org") {
		t.Errorf("%d %s", code, out)
	}
}
