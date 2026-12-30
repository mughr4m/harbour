// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func toolRecipe(t *testing.T, recipe string) string {
	t.Helper()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "harbour.yml"), []byte("version: 1\n"+recipe), 0o644); err != nil {
		t.Fatal(err)
	}
	return folder
}

func TestSeveralTools(t *testing.T) {
	data := t.TempDir()
	folder := toolRecipe(t, "tools: {python: '3.13', go: '1.27'}\nsteps: [{run: a, env: {GOPATH: /mine}}, {run: b}]")
	for number, machines := range []int{2, 1} { // The tool is prepared once.
		f := &fake{}
		result := Run(t.Context(), Options{Folder: folder, Data: data, Engine: f})
		if result.Status != Passed || len(f.started) != machines || f.destroyed != machines || !slices.Equal(f.added, []string{"a tool"}) {
			t.Fatalf("run %d: %s %s, %d machines, %d removed, added %q", number, result.Status, result.Reason, len(f.started), f.destroyed, f.added)
		}
		if last := f.started[machines-1]; last.Image != "docker.io/library/python:3.13-trixie" || machines == 2 && (f.started[0].Image != "docker.io/library/golang:1.27-trixie" || f.started[0].Doors != 0) {
			t.Errorf("%+v", f.started)
		}
		want := []UsedImage{{"docker.io/library/golang:1.27-trixie", "sha256:go"}}
		if !slices.Equal(result.MoreImages, want) || result.ImageChecksum != "sha256:test" {
			t.Errorf("%+v", result)
		}
		if f.env["PATH"] != "/go/bin:/usr/local/bin:/bin" || f.env["GOPATH"] != "/go" || f.env["LANG"] != "" {
			t.Errorf("the variables of the first image stay, and new ones are added: %v", f.env)
		}
		if saved, err := Find(data, ""); err != nil || !slices.Equal(saved.MoreImages, want) {
			t.Errorf("%+v %v", saved, err)
		}
	}
	f := &fake{}
	if result := Run(t.Context(), Options{Folder: project(t, "steps: [{run: a}]"), Data: data, Engine: f}); result.Status != Passed || f.added != nil || f.env["PATH"] != "" {
		t.Errorf("a recipe with one tool is unchanged: %s %v", result.Status, f.env)
	}
}

func TestToolThatDoesNotStart(t *testing.T) {
	data := t.TempDir()
	result := Run(t.Context(), Options{Folder: toolRecipe(t, "tools: {python: '3.13', go: '1.27'}\nsteps: [{run: a}]"), Data: data, Engine: &fake{startErr: errors.New("broken")}})
	if result.Status != Broken || !strings.Contains(result.Reason, "golang:1.27-trixie could not be prepared: broken") {
		t.Errorf("%s: %s", result.Status, result.Reason)
	}
	if left, err := os.ReadDir(filepath.Join(data, toolsFolder)); err != nil || len(left) != 0 {
		t.Errorf("an unfinished file stayed: %v %v", left, err)
	}
}

func TestToolsExpire(t *testing.T) {
	data, now := t.TempDir(), time.Now()
	folder := filepath.Join(data, toolsFolder)
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, age := range map[string]time.Duration{
		"old.tar": 31 * 24 * time.Hour, "new.tar": 29 * 24 * time.Hour, ".tool-1": 25 * time.Hour, ".tool-2": time.Hour,
	} {
		file := filepath.Join(folder, name)
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Expire(data, now); err != nil {
		t.Fatal(err)
	}
	var left []string
	entries, _ := os.ReadDir(folder)
	for _, entry := range entries {
		left = append(left, entry.Name())
	}
	if !slices.Equal(left, []string{".tool-2", "new.tar"}) {
		t.Errorf("%v", left)
	}
}
