// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// inProcess starts a run in a process of its own.
func inProcess(t *testing.T, data, id, folder string, env ...string) *exec.Cmd {
	t.Helper()
	command := exec.Command(os.Args[0], "-test.run", "^TestRunInProcess$")
	command.Env = append(os.Environ(), append(env, "HARBOUR_TEST_PROJECT="+folder, "HARBOUR_TEST_DATA="+data, "HARBOUR_TEST_ID="+id)...)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	return command
}

func recovered(t *testing.T, data string, want int) {
	t.Helper()
	if got, err := Recover(data); err != nil || got != want {
		t.Fatalf("recovered %d, want %d: %v", got, want, err)
	}
}

func TestRecoverSavesAResult(t *testing.T) {
	data := t.TempDir()
	recovered(t, data, 0) // No run was ever started.
	id := NewID(time.Now())
	folder := filepath.Join(data, "runs", id)
	command := inProcess(t, data, id, project(t, "steps: [{name: A, run: hello}, {name: B, run: wait}, {name: C, run: a}]"))
	until(t, "the second step runs", func() bool {
		text, _ := os.ReadFile(filepath.Join(folder, logFile))
		return strings.Contains(string(text), `"text":"B"`)
	})
	recovered(t, data, 0) // It is alive.
	_ = command.Process.Kill()
	_ = command.Wait()
	for _, name := range []string{"source-1.tar", ".new-1", "files/abc"} {
		if err := os.MkdirAll(filepath.Join(folder, filepath.Dir(name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A crash can cut the last line off.
	log, err := os.OpenFile(filepath.Join(folder, logFile), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = log.WriteString(`{"number":99,"te`)
	log.Close()

	recovered(t, data, 1)
	result, err := Find(data, "")
	if err != nil {
		t.Fatal(err)
	}
	if result.ID != id || result.Status != Interrupted || !strings.Contains(result.Reason, "ended early") || result.Recipe == "" || result.Milliseconds <= 0 {
		t.Errorf("%+v", result)
	}
	var steps []Status
	for _, step := range result.Steps {
		steps = append(steps, step.Status)
	}
	if !slices.Equal(steps, []Status{Passed, Interrupted, Skipped}) {
		t.Errorf("the steps are %v", steps)
	}
	entries, _ := os.ReadDir(folder)
	var left []string
	for _, entry := range entries {
		left = append(left, entry.Name())
	}
	if want := []string{logFile, resultFile, roomFile, diskFile, planFile}; !slices.Equal(left, slices.Sorted(slices.Values(want))) {
		t.Errorf("left in the folder: %v", left)
	}
	before, _ := os.ReadFile(filepath.Join(folder, resultFile))
	recovered(t, data, 0)
	if after, _ := os.ReadFile(filepath.Join(folder, resultFile)); string(after) != string(before) {
		t.Error("a result was changed")
	}
}

func TestStrayFolders(t *testing.T) {
	data := t.TempDir()
	add := func(second int, old bool, files map[string]string) string {
		id := NewID(time.Date(2026, 1, 1, 0, 0, second, 0, time.UTC))
		folder := filepath.Join(data, "runs", id)
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, text := range files {
			if err := os.WriteFile(filepath.Join(folder, name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if old {
			before := time.Now().Add(-2 * strayAge)
			if err := os.Chtimes(folder, before, before); err != nil {
				t.Fatal(err)
			}
		}
		return folder
	}
	gone := add(1, true, map[string]string{logFile: "", ".run-1": "x"})
	stay := []string{
		add(2, false, map[string]string{logFile: ""}), // It may just begin.
		add(3, true, map[string]string{logFile: "text"}),
		add(4, true, map[string]string{resultFile: "{}"}),
		filepath.Join(data, "runs", "other"),
	}
	if err := os.Mkdir(stay[3], 0o700); err != nil {
		t.Fatal(err)
	}
	recovered(t, data, 0)
	if _, err := os.Stat(gone); err == nil {
		t.Error("a stray folder is still there")
	}
	for _, folder := range stay {
		if _, err := os.Stat(folder); err != nil {
			t.Error(err)
		}
	}
}

// Every run that was seen must have a result after a crash at any moment, and
// one that had already ended must keep its own.
func TestCrashAtAnyMoment(t *testing.T) {
	data := t.TempDir()
	const runs = 40
	commands := make([]*exec.Cmd, runs)
	for i := range runs {
		id := NewID(time.Date(2026, 1, 1, 0, 0, i, 0, time.UTC))
		// Some wait for memory, because the fake computer has 8 GB for all runs.
		commands[i] = inProcess(t, data, id, project(t, "limits: {memory: 2GB}\nenv: {V: [a, b]}\nsteps: [{run: slow}, {run: hello}]"))
		delay := time.Duration(rand.IntN(1200)) * time.Millisecond
		time.AfterFunc(delay, func() { _ = commands[i].Process.Signal(syscall.SIGKILL) })
		time.Sleep(10 * time.Millisecond)
	}
	for _, command := range commands {
		_ = command.Wait()
	}
	seen, err := NewWatcher(data).Runs()
	if err != nil {
		t.Fatal(err)
	}
	lost := 0
	states := map[string]Status{}
	for _, o := range seen {
		states[o.ID] = o.State
		if o.State == Running {
			t.Errorf("%s still runs", o.ID)
		}
		if o.Result == nil {
			lost++
		}
	}
	recovered(t, data, lost)
	again, err := NewWatcher(data).Runs()
	if err != nil || len(again) != len(seen) {
		t.Fatalf("%d runs became %d: %v", len(seen), len(again), err)
	}
	count := map[Status]int{}
	for _, o := range again {
		count[o.State]++
		if o.Result == nil || o.State != states[o.ID] {
			t.Errorf("%s was %s and is %s, with the result %v", o.ID, states[o.ID], o.State, o.Result)
		}
	}
	fmt.Fprintln(t.Output(), len(seen), "runs, without a result:", lost, count)
}
