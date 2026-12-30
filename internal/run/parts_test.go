// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mughr4m/harbour/internal/recipe"
)

const partsFolder = "../../parts"

type partFiles string

func (f partFiles) File(name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(string(f), name))
}
func (partFiles) Stored(recipe.Origin) ([]byte, error) { return nil, recipe.ErrNotStored }

// Every maintained part has a description of what it needs, and a test in real
// machines.
func TestMaintainedParts(t *testing.T) {
	page, err := os.ReadFile("../../docs/parts.md")
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(partsFolder, "*.yml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no parts: %v", err)
	}
	for _, file := range files {
		name := filepath.Base(file)
		parts, err := recipe.Parts([]byte("version: 1\nimage: debian:13\nparts: {tested: "+name+"}\nsteps: [{use: tested}]"), partFiles(partsFolder))
		if err != nil {
			t.Error(err)
			continue
		}
		part := parts[0]
		_, about, found := strings.Cut(string(page), "\n## "+name+"\n")
		if !found {
			t.Errorf("docs/parts.md does not describe %s", name)
			continue
		}
		about, _, _ = strings.Cut(about, "\n## ")
		if !strings.Contains(about, "network: ["+strings.Join(part.Network, ", ")+"]") {
			t.Errorf("%s needs the sites %v, and its example does not name exactly these", name, part.Network)
		}
		if part.Root != strings.Contains(about, "root: true") {
			t.Errorf("%s: the example is wrong about root", name)
		}
		for _, in := range part.Inputs {
			if in.About == "" || !strings.Contains(about, "`"+in.Name+"`") {
				t.Errorf("%s: the input %s is not described", name, in.Name)
			}
		}
		if _, err := os.Stat(filepath.Join("testdata/parts", strings.TrimSuffix(name, ".yml"))); err != nil {
			t.Errorf("%s has no test project: %v", name, err)
		}
	}
}

// folderFiles reads a test project.
func folderFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		text, err := os.ReadFile(path)
		inside, _ := filepath.Rel(root, path)
		files[inside] = string(text)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return files
}

// These tests download several hundred megabytes, so they have a command of their
// own: make test-parts.
func TestMaintainedPartsInMachines(t *testing.T) {
	if os.Getenv("HARBOUR_PARTS_TESTS") == "" {
		t.Skip("set HARBOUR_PARTS_TESTS=1 to test the maintained parts with real downloads")
	}
	for name, test := range map[string]struct {
		part, tool, with, env string
		status                Status
		says                  []string
	}{
		"node":            {"node", `node: "24-slim"`, "", "", Passed, []string{"pass 1"}},
		"node fails":      {"node", `node: "24-slim"`, "SCRIPT: broken", "", Failed, nil},
		"python":          {"python", `python: "3.13-slim"`, "", "", Passed, []string{"2 passed"}},
		"python fails":    {"python", `python: "3.13-slim"`, "", "BROKEN: 1", Failed, []string{"1 failed, 1 passed"}},
		"go":              {"go", `go: "1.27"`, "", "", Passed, []string{"ok"}},
		"go fails":        {"go", `go: "1.27"`, "", "BROKEN: 1", Failed, []string{"FAIL"}},
		"browsers":        {"browsers", `node: "24-slim"`, "BROWSER: all", "", Passed, []string{"[chromium]", "[firefox]", "[webkit]", "3 passed"}},
		"a missing input": {"python", `python: "3.13-slim"`, "REQUIREMENTS: nothing.txt", "", Failed, nil},
	} {
		t.Run(name, func(t *testing.T) {
			text, err := os.ReadFile(filepath.Join(partsFolder, test.part+".yml"))
			if err != nil {
				t.Fatal(err)
			}
			files := folderFiles(t, filepath.Join("testdata/parts", test.part))
			files["part.yml"] = string(text)
			parts, err := recipe.Parts([]byte("version: 1\nimage: debian:13\nparts: {tested: "+test.part+".yml}\nsteps: [{use: tested}]"), partFiles(partsFolder))
			if err != nil {
				t.Fatal(err)
			}
			head := "tools: {" + test.tool + "}\nparts: {tested: part.yml}\nenv: {" + test.env + "}\n"
			use := "steps: [{name: Part, use: tested, root: true, network: [" + strings.Join(parts[0].Network, ", ") + "], with: {" + test.with + "}}]\n"
			result, out := inVM(t, t.Context(), head+use, files)
			if result.Status != test.status {
				t.Fatalf("%s: %s\n%s", result.Status, result.Reason, out)
			}
			for _, text := range test.says {
				if !strings.Contains(out, text) {
					t.Errorf("the output has no %q:\n%s", text, out)
				}
			}
			if blocked := slices.ContainsFunc(result.Steps, func(step StepResult) bool { return len(step.Blocked) > 0 }); blocked {
				t.Errorf("the part tried to reach a site that it does not name: %+v", result.Steps)
			}
		})
	}
}
