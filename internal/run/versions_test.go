// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const abc = "env: {V: [a, b, c]}\n"

func TestVersions(t *testing.T) {
	data, f := t.TempDir(), &fake{}
	lines := map[string]int{}
	result := Run(t.Context(), Options{Folder: project(t, abc+"steps: [{run: hello}, {name: Test, run: fail on b}]"), Data: data, Engine: f, Emit: func(e Event) {
		if e.Source == Stdout {
			lines[e.VersionName]++
		}
	}})
	if result.Status != Failed || result.Reason != "1 of 3 versions did not pass: V=b" || len(result.Versions) != 3 || result.Folder != "" {
		t.Fatalf("%s: %s, %d versions", result.Status, result.Reason, len(result.Versions))
	}
	for i, want := range []Status{Passed, Failed, Passed} {
		one := result.Versions[i]
		if one.Status != want || one.VersionName != "V="+string("abc"[i]) || one.Set != result.ID || !strings.HasPrefix(one.ID, result.ID+"-0") || lines[one.VersionName] != 1 {
			t.Errorf("%+v, %d lines", one, lines[one.VersionName])
		}
		if text, err := os.ReadFile(filepath.Join(one.Folder, "log.jsonl")); err != nil || strings.Count(string(text), `"stdout"`) != 1 {
			t.Errorf("each version needs its own log: %v %s", err, text)
		}
	}
	if len(f.unpacked) != 3 || f.unpacked[0] == 0 || f.unpacked[0] != f.unpacked[1] || f.unpacked[1] != f.unpacked[2] || f.destroyed != 3 {
		t.Errorf("copies %v, %d machines removed", f.unpacked, f.destroyed)
	}

	for _, id := range []string{"", result.ID, result.ID[:10]} {
		if found, err := Find(data, id); err != nil || found.ID != result.ID || found.Reason != result.Reason || len(found.Versions) != 3 || found.Milliseconds != result.Milliseconds {
			t.Errorf("%q: %+v %v", id, found, err)
		}
	}
	if found, err := Find(data, result.ID+"-02"); err != nil || found.VersionName != "V=b" || found.Status != Failed {
		t.Errorf("%+v %v", found, err)
	}
	if _, err := Find(data, result.ID+"-0"); err == nil || !strings.Contains(err.Error(), "3 versions") {
		t.Errorf("one of several versions was picked: %v", err)
	}
	// A lost result is never a pass.
	if err := os.Remove(filepath.Join(result.Versions[1].Folder, "result.json")); err != nil {
		t.Fatal(err)
	}
	if found, err := Find(data, ""); err != nil || found.Status != Broken || !strings.Contains(found.Reason, "1 of 3 versions have no result") {
		t.Errorf("%+v %v", found, err)
	}
}

func TestVersionsOverlapIfMemoryAllows(t *testing.T) {
	// The fake computer has 16 GB, and all runs together may use half of it.
	for memory, want := range map[string]Status{"4GB": Passed, "8GB": Failed} {
		t.Run(memory, func(t *testing.T) {
			t.Parallel()
			result := Run(t.Context(), Options{Folder: project(t, "env: {V: [a, b]}\nlimits: {memory: "+memory+"}\nsteps: [{run: meet}]"), Data: t.TempDir(), Engine: &fake{}})
			if result.Status != want {
				t.Errorf("%s: %s", result.Status, result.Reason)
			}
			if waited := result.Versions[1].Waited > 0; waited != (want == Failed) {
				t.Errorf("waited: %v", waited)
			}
		})
	}
}

func TestSomeVersions(t *testing.T) {
	folder := project(t, abc+"steps: [{run: fail on b}]")
	for only, want := range map[string]string{"b": "V=b", "V=c": "V=c"} {
		result := Run(t.Context(), Options{Folder: folder, Data: t.TempDir(), Engine: &fake{}, Only: only})
		if len(result.Versions) != 1 || result.Versions[0].VersionName != want || len(result.NotRun) != 2 || slices.Contains(result.NotRun, want) {
			t.Errorf("%s: %+v", only, result)
		}
	}
	for text, reason := range map[string]string{abc: `no version "d". It has: V=a; V=b; V=c`, "": "has no versions"} {
		result := Run(t.Context(), Options{Folder: project(t, text+"steps: [{run: a}]"), Data: t.TempDir(), Engine: &fake{}, Only: "d"})
		if result.Status != Invalid || !strings.Contains(result.Reason, reason) {
			t.Errorf("%s: %s", result.Status, result.Reason)
		}
	}
}

func TestVersionsThatCannotStart(t *testing.T) {
	result := Run(t.Context(), Options{Folder: project(t, abc+"limits: {memory: 12GB}\nsteps: [{run: a}]"), Data: t.TempDir(), Engine: &fake{}})
	if result.Status != Refused || len(result.Versions) != 0 || result.Set != "" {
		t.Errorf("one answer is enough: %+v", result)
	}
}

func TestStoppedVersions(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	data, f := t.TempDir(), &fake{}
	ended := make(chan *Result)
	go func() {
		ended <- Run(ctx, Options{Folder: project(t, abc+"steps: [{run: wait}]"), Data: data, Engine: f})
	}()
	w := NewWatcher(data)
	until(t, "two versions run and one waits", func() bool {
		runs, err := w.Runs()
		if err != nil || len(runs) != 3 {
			return false
		}
		waiting := 0
		for _, o := range runs {
			if o.Waiting {
				waiting++
			}
		}
		return waiting == 1 && runs[0].Waiting && runs[0].VersionName == "V=c" && runs[0].SetSize == 3
	})
	if _, err := Find(data, ""); err == nil {
		t.Error("a set was found before its end")
	}
	cancel()
	select {
	case result := <-ended:
		if result.Status != Canceled || result.Reason != "the run was stopped" || len(result.Versions) != 3 {
			t.Errorf("%+v", result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the versions did not end")
	}
	if f.destroyed != len(f.started) {
		t.Errorf("%d machines were started and %d removed", len(f.started), f.destroyed)
	}
}

func TestPruneKeepsSetsWhole(t *testing.T) {
	folder := t.TempDir()
	for _, id := range []string{"20260101-000000-aaaaaa-01", "20260101-000000-aaaaaa-02", "20260102-000000-bbbbbb-01", "20260102-000000-bbbbbb-02", "20260103-000000-cccccc"} {
		if err := os.MkdirAll(filepath.Join(folder, id), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, id, "result.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := prune(folder, 2, 1<<30); err != nil {
		t.Fatal(err)
	}
	sets, err := endedSets(folder)
	if err != nil || len(sets) != 2 || len(sets[0]) != 2 || filepath.Base(sets[0][0]) != "20260102-000000-bbbbbb-01" {
		t.Errorf("%v %v", sets, err)
	}
}

func TestFailFast(t *testing.T) {
	// Each version needs all of the memory, so they run one after another.
	const head = "env: {V: [a, b, c]}\nlimits: {memory: 8GB}\n"
	for text, want := range map[string]struct {
		statuses []Status
		reason   string
	}{
		"fail_fast: true\nsteps: [{run: fail}]":      {[]Status{Failed, Canceled, Canceled}, "1 of 3 versions did not pass: V=a. 2 did not start"},
		"fail_fast: true\nsteps: [{run: fail on b}]": {[]Status{Passed, Failed, Canceled}, "1 of 3 versions did not pass: V=b. 1 did not start"},
		"fail_fast: true\nsteps: [{run: a}]":         {[]Status{Passed, Passed, Passed}, ""},
		"steps: [{run: fail}]":                       {[]Status{Failed, Failed, Failed}, "3 of 3 versions did not pass: V=a; V=b; V=c"},
	} {
		t.Run(text, func(t *testing.T) {
			t.Parallel()
			data, f := t.TempDir(), &fake{}
			result := Run(t.Context(), Options{Folder: project(t, head+text), Data: data, Engine: f})
			if result.Reason != want.reason {
				t.Errorf("%s: %s", result.Status, result.Reason)
			}
			machines := 0
			for i, one := range result.Versions {
				if one.Status != want.statuses[i] {
					t.Errorf("%s: %s %s", one.VersionName, one.Status, one.Reason)
				}
				if one.Status != Canceled {
					machines++
				} else if !strings.Contains(one.Reason, "did not pass, and the recipe starts no other version") {
					t.Errorf("%s: %s", one.VersionName, one.Reason)
				}
			}
			if len(f.started) != machines {
				t.Errorf("%d machines started, want %d", len(f.started), machines)
			}
			if saved, err := Find(data, ""); err != nil || saved.Reason != want.reason {
				t.Errorf("%+v %v", saved, err)
			}
		})
	}
}

// Versions that already run may finish.
func TestFailFastLeavesRunningVersions(t *testing.T) {
	result := Run(t.Context(), Options{Folder: project(t, "env: {V: [b, c]}\nfail_fast: true\nsteps: [{run: slow}, {run: fail on b}, {run: slow}]"), Data: t.TempDir(), Engine: &fake{}})
	if result.Reason != "1 of 2 versions did not pass: V=b" || result.Versions[1].Status != Passed {
		t.Errorf("%s, and the other: %+v", result.Reason, result.Versions[1])
	}
}

func TestOnlyFailedVersions(t *testing.T) {
	folder, data := project(t, abc+"steps: [{run: fail on b}]"), t.TempDir()
	start := func(failed bool, folder string) *Result {
		time.Sleep(1100 * time.Millisecond) // The numbers sort by second.
		return Run(t.Context(), Options{Folder: folder, Failed: failed, Data: data, Engine: &fake{}})
	}
	if result := start(true, folder); result.Status != Invalid || !strings.Contains(result.Reason, "no saved run of several versions") {
		t.Errorf("%s: %s", result.Status, result.Reason)
	}
	first := start(false, folder)
	saved, err := os.ReadFile(filepath.Join(first.Versions[0].Folder, resultFile))
	if err != nil {
		t.Fatal(err)
	}
	if other := start(false, project(t, abc+"steps: [{run: a}]")); other.Status != Passed {
		t.Fatal(other.Reason)
	}

	again := start(true, folder)
	if again.Status != Failed || len(again.Versions) != 1 || again.Versions[0].VersionName != "V=b" || !slices.Equal(again.NotRun, []string{"V=a", "V=c"}) {
		t.Fatalf("%+v", again)
	}
	want := []Earlier{{"V=a", first.Versions[0].ID, first.Source.Checksum}, {"V=c", first.Versions[2].ID, first.Source.Checksum}}
	if !slices.Equal(again.Earlier, want) || again.Source.Checksum != first.Source.Checksum {
		t.Errorf("%+v, want %+v", again.Earlier, want)
	}
	if found, err := Find(data, ""); err != nil || !slices.Equal(found.Earlier, want) {
		t.Errorf("saved: %+v %v", found, err)
	}
	if now, err := os.ReadFile(filepath.Join(first.Versions[0].Folder, resultFile)); err != nil || string(now) != string(saved) {
		t.Errorf("the earlier result changed: %v", err)
	}

	// A fix. The passes stay known over several runs, with their own files.
	text, _ := os.ReadFile(filepath.Join(folder, "harbour.yml"))
	if err := os.WriteFile(filepath.Join(folder, "harbour.yml"), []byte(strings.Replace(string(text), "fail on b", "a", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	fixed := start(true, folder)
	if fixed.Status != Passed || len(fixed.Versions) != 1 || !slices.Equal(fixed.Earlier, want) || fixed.Source.Checksum == want[0].Checksum {
		t.Errorf("%s %+v", fixed.Status, fixed.Earlier)
	}
	if result := start(true, folder); result.Status != Invalid || !strings.Contains(result.Reason, "no version of the recipe failed in the run "+fixed.ID) {
		t.Errorf("%s: %s", result.Status, result.Reason)
	}
	if result := start(true, project(t, "steps: [{run: a}]")); result.Status != Invalid || !strings.Contains(result.Reason, "has no versions") {
		t.Errorf("%s: %s", result.Status, result.Reason)
	}
}
