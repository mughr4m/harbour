// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// keepFiles saves a run that kept files with these contents.
func keepFiles(t *testing.T, data string, started time.Time, version string, files map[string]string) *Result {
	t.Helper()
	result := &Result{ID: started.UTC().Format("20060102-150405-") + "abcdef", Status: Passed, Started: started.UTC()}
	if version != "" {
		result.Member = Member{Set: result.ID, VersionName: "v" + version, SetSize: 2, AllVersions: []string{"v01", "v02"}}
		result.ID += "-" + version
	}
	result.Folder = filepath.Join(data, "runs", result.ID)
	if err := os.MkdirAll(filepath.Join(result.Folder, "files"), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, text := range files {
		sum := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
		result.Files = append(result.Files, File{Path: path, Step: "Build", Bytes: int64(len(text)), SHA256: sum})
		if err := os.WriteFile(filepath.Join(result.Folder, "files", sum), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := WriteJSON(filepath.Join(result.Folder, resultFile), result); err != nil {
		t.Fatal(err)
	}
	return result
}

func find(t *testing.T, data, id string) *Result {
	t.Helper()
	result, err := Find(data, id)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// paths lists the files that are left, and marks the pinned ones.
func paths(result *Result) string {
	var all []string
	for _, file := range result.Left() {
		if file.Pinned {
			file.Path += "!"
		}
		all = append(all, file.Path)
	}
	slices.Sort(all)
	return strings.Join(all, " ")
}

func TestExpiry(t *testing.T) {
	data, began := t.TempDir(), time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	files := map[string]string{"dist/app": "app", "dist/app.sig": "sig", "copy": "app", "log": "log"}
	old := keepFiles(t, data, began, "", files)
	young := keepFiles(t, data, began.Add(time.Hour), "", files)
	limit := began.AddDate(0, 0, KeepDays)

	for _, file := range find(t, data, old.ID).Files {
		if file.Expires == nil || !file.Expires.Equal(limit) || file.Pinned || file.Removed {
			t.Errorf("%+v", file)
		}
	}
	if n, err := Pin(data, find(t, data, old.ID), "dist/app", true); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := Expire(data, limit.Add(-time.Second)); n != 0 || err != nil {
		t.Errorf("removed %d files too early: %v", n, err)
	}
	if n, err := Expire(data, limit); n != 2 || err != nil {
		t.Errorf("removed %d files: %v", n, err)
	}
	// The copy has the same content as the pinned file, so nothing is won by removing it.
	if got := paths(find(t, data, old.ID)); got != "copy dist/app!" {
		t.Errorf("left: %s", got)
	}
	if got := paths(find(t, data, young.ID)); got != "copy dist/app dist/app.sig log" {
		t.Errorf("the younger run has: %s", got)
	}
	target := filepath.Join(t.TempDir(), "out")
	if err := Export(find(t, data, old.ID), target); err != nil {
		t.Error(err)
	}
	if text, err := os.ReadFile(filepath.Join(target, "dist/app")); string(text) != "app" {
		t.Errorf("%q %v", text, err)
	}
	if _, err := os.Stat(filepath.Join(target, "log")); err == nil {
		t.Error("an expired file was copied")
	}

	// Without its pin, the file is removed at the next opportunity.
	if n, err := Pin(data, find(t, data, old.ID), ".", false); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := Expire(data, limit); n != 1 || err != nil {
		t.Errorf("removed %d files: %v", n, err)
	}
	if got := paths(find(t, data, old.ID)); got != "" {
		t.Errorf("left: %s", got)
	}
	if n, err := Expire(data, limit); n != 0 || err != nil {
		t.Errorf("the second time: %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(old.Folder, resultFile)); err != nil {
		t.Error(err)
	}
}

func TestDamagedPinsProtectAllFiles(t *testing.T) {
	data, began := t.TempDir(), time.Now().AddDate(-1, 0, 0)
	result := keepFiles(t, data, began, "", map[string]string{"a": "a"})
	other := keepFiles(t, data, began.Add(time.Hour), "", map[string]string{"b": "b"})
	if err := os.WriteFile(filepath.Join(result.Folder, pinsFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := Expire(data, time.Now()); n != 1 || err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("%d %v", n, err)
	}
	if left, gone := paths(find(t, data, result.ID)), paths(find(t, data, other.ID)); left != "a" || gone != "" {
		t.Errorf("left %q and %q", left, gone)
	}
	if _, err := Pin(data, find(t, data, result.ID), "a", true); err == nil {
		t.Error("a damaged list was replaced")
	}
}

func TestPinnedRunsStay(t *testing.T) {
	data, began := t.TempDir(), time.Now().Add(-time.Hour)
	var all []*Result
	for i := range 5 {
		all = append(all, keepFiles(t, data, began.Add(time.Duration(i)*time.Minute), "", map[string]string{"a": strings.Repeat("a", 1000)}))
	}
	if _, err := Pin(data, find(t, data, all[0].ID), "a", true); err != nil {
		t.Fatal(err)
	}
	if err := prune(filepath.Join(data, "runs"), 2, 1<<30); err != nil {
		t.Fatal(err)
	}
	var left []string
	entries, _ := os.ReadDir(filepath.Join(data, "runs"))
	for _, entry := range entries {
		left = append(left, entry.Name())
	}
	if want := []string{all[0].ID, all[3].ID, all[4].ID}; !slices.Equal(left, want) {
		t.Errorf("left %v, want %v", left, want)
	}
	// The pinned run does not use up the space of the others.
	if err := prune(filepath.Join(data, "runs"), 9, int64(2*size(all[4].Folder))); err != nil {
		t.Fatal(err)
	}
	if entries, _ = os.ReadDir(filepath.Join(data, "runs")); len(entries) != 3 {
		t.Errorf("left %v", entries)
	}
}

func TestDelete(t *testing.T) {
	data := t.TempDir()
	result := keepFiles(t, data, time.Now(), "", map[string]string{"dist/a": "a", "dist/b": "b", "same": "a", "log": "log"})
	for _, test := range []struct{ pattern, problem, left string }{
		{"missing", "has no kept file missing", "dist/a dist/b log same"},
		{"../log", "leads outside", "dist/a dist/b log same"},
		{"dist", "the same content", "dist/a dist/b log same"},
		{"dist/b", "", "dist/a log same"},
		{"dist/b", "has no kept file", "dist/a log same"},
		{"*", "", "dist/a log same"},
	} {
		if test.pattern == "*" {
			if _, err := Pin(data, result, "log", true); err != nil {
				t.Fatal(err)
			}
			test.problem, test.left = "log is pinned", "dist/a log! same"
		}
		_, err := Delete(data, result, test.pattern)
		if (err == nil) != (test.problem == "") || err != nil && !strings.Contains(err.Error(), test.problem) {
			t.Errorf("%s: %v", test.pattern, err)
		}
		if got := paths(find(t, data, result.ID)); got != test.left || got != paths(result) {
			t.Errorf("%s: left %q and %q", test.pattern, got, paths(result))
		}
	}
	if _, err := Pin(data, result, ".", false); err != nil {
		t.Fatal(err)
	}
	if n, err := Delete(data, result, "."); n != 3 || err != nil || paths(find(t, data, result.ID)) != "" {
		t.Errorf("%d %v", n, err)
	}
}

func TestPinsOfVersions(t *testing.T) {
	data, began := t.TempDir(), time.Now().AddDate(0, 0, -KeepDays-1)
	first := keepFiles(t, data, began, "01", map[string]string{"app": "1", "log": "1l"})
	keepFiles(t, data, began, "02", map[string]string{"app": "2"})
	if n, err := Pin(data, find(t, data, first.Set), "app", true); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := Pin(data, find(t, data, first.Set+"-02"), "app", false); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := Expire(data, time.Now()); n != 2 || err != nil {
		t.Errorf("%d %v", n, err)
	}
	whole := find(t, data, first.Set)
	if one, two := paths(whole.Versions[0]), paths(whole.Versions[1]); one != "app!" || two != "" {
		t.Errorf("left %q and %q", one, two)
	}
}

// A pin and the removal can happen in the same moment, in different processes.
func TestPinDuringExpiry(t *testing.T) {
	for range 50 {
		data := t.TempDir()
		result := keepFiles(t, data, time.Now().AddDate(-1, 0, 0), "", map[string]string{"a": "a"})
		var pinned error
		var group sync.WaitGroup
		group.Go(func() { _, pinned = Pin(data, result, "a", true) })
		group.Go(func() { _, _ = Expire(data, time.Now()) })
		group.Wait()
		if got := paths(find(t, data, result.ID)); (got == "a!") != (pinned == nil) {
			t.Fatalf("left %q, and the pin said %v", got, pinned)
		}
	}
}
