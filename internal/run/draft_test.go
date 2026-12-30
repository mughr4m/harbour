// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The recipes that harbour init drafts for its example projects pass in real
// machines. A test in internal/draft compares them with the drafts. They download
// several hundred megabytes, so they are part of: make test-parts.
func TestDraftsInMachines(t *testing.T) {
	if os.Getenv("HARBOUR_PARTS_TESTS") == "" {
		t.Skip("set HARBOUR_PARTS_TESTS=1 to test the drafts with real downloads")
	}
	examples, err := filepath.Glob("../draft/testdata/*")
	if err != nil || len(examples) == 0 {
		t.Fatalf("no examples: %v", err)
	}
	for _, folder := range examples {
		t.Run(filepath.Base(folder), func(t *testing.T) {
			files := folderFiles(t, folder)
			text, found := strings.CutPrefix(files["harbour.yml"][strings.Index(files["harbour.yml"], "\nversion: 1\n"):], "\nversion: 1\n")
			if !found {
				t.Fatal("the recipe has no version")
			}
			result, out := inVM(t, t.Context(), text, files)
			if result.Status != Passed {
				t.Fatalf("%s: %s\n%s", result.Status, result.Reason, out)
			}
			if slices.ContainsFunc(result.Steps, func(step StepResult) bool { return len(step.Blocked) > 0 }) {
				t.Errorf("a step tried to reach a site that the draft does not name: %+v", result.Steps)
			}
			if strings.Contains(text, "reports:") && (result.Tests == nil || result.Tests.Passed == 0) {
				t.Errorf("the test report is missing or empty: %+v", result.Tests)
			}
		})
	}
}
