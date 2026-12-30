// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// journal is a log that several goroutines can use.
type journal struct {
	mu   sync.Mutex
	text strings.Builder
}

func (j *journal) Write(data []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.text.Write(data)
}

func (j *journal) String() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.text.String()
}

func until(t *testing.T, what string, done func() bool) {
	t.Helper()
	for range 400 {
		if done() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("not in time: %s", what)
}

func nothing(context.Context) (int, error) { return 0, nil }

// launchd plays the part of the system. It runs the service in this process.
type launchd struct {
	t      *testing.T
	agent  *Agent
	refuse bool // It does not accept the service.
	broken bool // The service never gets ready.
	end    func()
	starts int
}

func (l *launchd) control(_ context.Context, args ...string) (string, error) {
	switch args[0] {
	case "print":
		if l.end == nil {
			return "Could not find service", errors.New("exit status 113")
		}
	case "bootstrap":
		if l.refuse {
			return "Bootstrap failed: 5: Input/output error", errors.New("exit status 5")
		}
		if _, err := os.Stat(args[2]); err != nil {
			l.t.Error(err)
		}
		l.starts++
		if l.broken {
			l.end = func() {}
			break
		}
		ctx, cancel := context.WithCancel(context.Background())
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			if err := (Work{Data: l.agent.Data, Version: "1", Log: io.Discard, Clean: nothing}).Serve(ctx); err != nil {
				l.t.Error(err)
			}
		}()
		l.end = func() { cancel(); <-ended }
	case "bootout":
		l.end()
		l.end = nil
	}
	return "", nil
}

func testAgent(t *testing.T) (*Agent, *launchd) {
	root := t.TempDir()
	a := &Agent{Data: filepath.Join(root, `data <&"`), Folder: filepath.Join(root, "agents"), Label: "test.harbour", custom: true, patient: 2 * time.Second}
	l := &launchd{t: t, agent: a}
	a.control = l.control
	if err := os.MkdirAll(filepath.Join(a.Data, "runs"), 0o700); err != nil {
		t.Fatal(err)
	}
	return a, l
}

// tree lists the files under the folder that holds everything of a test.
func tree(t *testing.T, a *Agent) (names []string) {
	t.Helper()
	root := filepath.Dir(a.Folder)
	err := filepath.WalkDir(root, func(name string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			names = append(names, strings.TrimPrefix(name, root+"/"))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func program(t *testing.T, text string) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "harbour")
	if err := os.WriteFile(name, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestStartAndStop(t *testing.T) {
	a, l := testAgent(t)
	first := program(t, "one")
	added, already, err := a.Start(t.Context(), first)
	if err != nil || already {
		t.Fatal(already, err)
	}
	for _, name := range tree(t, a) {
		full := filepath.Join(filepath.Dir(a.Folder), name)
		if !slices.ContainsFunc(added, func(item Item) bool { return full == item.Name || strings.HasPrefix(full, item.Name+"/") }) {
			t.Errorf("%s was added and is not listed", name)
		}
	}
	for _, item := range added[:2] {
		if _, err := os.Stat(item.Name); err != nil {
			t.Error(err)
		}
	}
	if info, err := os.Stat(filepath.Join(folder(a.Data), programFile)); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("%v %v", info, err)
	}
	status, err := a.Status(t.Context())
	if err != nil || !status.Installed || status.Running == nil || status.Running.Process != os.Getpid() || status.Running.Version != "1" {
		t.Errorf("%+v %v", status, err)
	}

	if _, already, err = a.Start(t.Context(), first); err != nil || !already || l.starts != 1 {
		t.Errorf("a second start: %v %v, %d starts", already, err, l.starts)
	}
	if _, already, err = a.Start(t.Context(), program(t, "two")); err != nil || already || l.starts != 2 {
		t.Errorf("a new version: %v %v, %d starts", already, err, l.starts)
	}
	if !same(filepath.Join(folder(a.Data), programFile), []byte("two")) {
		t.Error("the service keeps the old program")
	}

	removed, err := a.Stop(t.Context())
	if err != nil || !slices.Equal(removed, added) {
		t.Errorf("removed %v, %v", removed, err)
	}
	if left := tree(t, a); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if _, err := os.Stat(filepath.Join(a.Data, "runs")); err != nil {
		t.Error("the saved runs are gone")
	}
	if removed, err := a.Stop(t.Context()); err != nil || len(removed) != 0 {
		t.Errorf("a second stop: %v %v", removed, err)
	}
	if status, err := a.Status(t.Context()); err != nil || status.Installed || status.Running != nil {
		t.Errorf("%+v %v", status, err)
	}
}

// A service holds its lock before it has saved its state. An older state must
// not count as the state of the new service.
func TestUpdateForgetsTheOldState(t *testing.T) {
	a, l := testAgent(t)
	if _, _, err := a.Start(t.Context(), program(t, "first")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.end() })
	a.control = func(ctx context.Context, args ...string) (string, error) {
		if args[0] == "bootstrap" {
			if _, err := os.Stat(filepath.Join(folder(a.Data), stateFile)); err == nil {
				t.Error("the old state is still there when the new service starts")
			}
		}
		return l.control(ctx, args...)
	}
	if _, already, err := a.Start(t.Context(), program(t, "second")); err != nil || already {
		t.Errorf("%v %v", already, err)
	}
}

func TestStartThatFailsLeavesNothing(t *testing.T) {
	for name, test := range map[string]struct {
		change func(*launchd)
		want   string
	}{
		"refused":   {func(l *launchd) { l.refuse = true }, "Login Items"},
		"not ready": {func(l *launchd) { l.broken = true }, "did not get ready"},
	} {
		a, l := testAgent(t)
		a.patient = 200 * time.Millisecond
		test.change(l)
		if _, _, err := a.Start(t.Context(), program(t, "one")); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", name, err)
		}
		if left := tree(t, a); len(left) != 0 || l.end != nil {
			t.Errorf("%s: left behind: %v", name, left)
		}
	}
}

func TestDefinition(t *testing.T) {
	a, _ := testAgent(t)
	text := a.definition()
	var parsed struct {
		Values []string `xml:"dict>array>string"`
		Env    []string `xml:"dict>dict>string"`
	}
	if err := xml.Unmarshal(text, &parsed); err != nil {
		t.Fatal(err)
	}
	if want := []string{filepath.Join(a.Data, "service", "harbour"), "service"}; !slices.Equal(parsed.Values, want) {
		t.Errorf("starts %q, want %q", parsed.Values, want)
	}
	if want := []string{searchPath, a.Data}; !slices.Equal(parsed.Env, want) {
		t.Errorf("environment %q, want %q", parsed.Env, want)
	}
	a.custom = false
	if bytes.Contains(a.definition(), []byte("HARBOUR_DATA")) {
		t.Error("the usual folder needs no variable")
	}
	if _, err := os.Stat("/usr/bin/plutil"); err == nil {
		command := exec.Command("/usr/bin/plutil", "-lint", "-")
		command.Stdin = bytes.NewReader(text)
		if out, err := command.CombinedOutput(); err != nil {
			t.Errorf("%v: %s", err, out)
		}
	}
}

func TestServiceThatAlwaysFailsGivesUp(t *testing.T) {
	a, l := testAgent(t)
	log := &journal{}
	work := Work{Data: a.Data, Version: "1", Log: log, Clean: nothing}
	// The state cannot be saved over a folder.
	if err := os.MkdirAll(filepath.Join(folder(a.Data), stateFile, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range MostStarts {
		if err := work.Serve(t.Context()); err == nil {
			t.Fatalf("start %d ended without an error", i+1)
		}
	}
	// Without an error, the system leaves it alone.
	if err := work.Serve(t.Context()); err != nil {
		t.Fatal(err)
	}
	if text := log.String(); !strings.Contains(text, "5 times within 10 minutes and stays stopped") {
		t.Error(text)
	}
	if err := os.MkdirAll(a.Folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.plist(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l.end = func() {}
	status, err := a.Status(t.Context())
	if err != nil || status.GaveUp == nil || !strings.Contains(status.Reason, stateFile) {
		t.Errorf("%+v %v", status, err)
	}
	// The next sign-in is a new chance, and so is another start by hand.
	if past, err := work.count(time.Now()); err != nil || past.GaveUp != nil || len(past.Times) != 1 {
		t.Errorf("%+v %v", past, err)
	}
}

func TestKilledServiceIsCounted(t *testing.T) {
	work := Work{Data: t.TempDir(), Log: io.Discard}
	if err := os.MkdirAll(folder(work.Data), 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i := range MostStarts {
		if past, err := work.count(now.Add(time.Duration(i) * time.Minute)); err != nil || past.GaveUp != nil {
			t.Fatalf("start %d: %+v %v", i+1, past, err)
		}
	}
	list := filepath.Join(folder(work.Data), startsFile)
	full, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		at     time.Time
		gaveUp bool
	}{
		"soon after":        {now.Add(5 * time.Minute), true},
		"much later":        {now.Add(4*time.Minute + StartWindow), false},
		"clock turned back": {now.Add(-time.Hour), false},
	} {
		if err := os.WriteFile(list, full, 0o600); err != nil {
			t.Fatal(err)
		}
		past, err := work.count(test.at)
		if err != nil || (past.GaveUp != nil) != test.gaveUp || past.why() == "" || !test.gaveUp && len(past.Times) != 1 {
			t.Errorf("%s: %+v %v", name, past, err)
		}
	}
	if err := os.WriteFile(list, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if past, err := work.count(now); err != nil || len(past.Times) != 1 {
		t.Errorf("a damaged list: %+v %v", past, err)
	}
}

func TestServiceEndsInOrder(t *testing.T) {
	log := &journal{}
	work := Work{Data: t.TempDir(), Version: "1", Log: log, Clean: nothing}
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- work.Serve(ctx) }()
	until(t, "the service is alive", func() bool { return alive(work.Data) != nil })
	second := work
	if err := second.Serve(t.Context()); err != nil || !strings.Contains(log.String(), "already running") {
		t.Errorf("a second service: %v, %s", err, log)
	}
	cancel()
	if err := <-ended; err != nil {
		t.Error(err)
	}
	if alive(work.Data) != nil {
		t.Error("an ended service looks alive")
	}
	if _, err := os.Stat(filepath.Join(folder(work.Data), startsFile)); err == nil {
		t.Error("an end in order counts as a failure")
	}
}

func TestProblemsWithLeftovers(t *testing.T) {
	log := &journal{}
	var mu sync.Mutex
	calls := 0
	work := Work{Data: t.TempDir(), Log: log, every: time.Millisecond, look: time.Millisecond, hang: time.Minute, quit: func() {}}
	work.Clean = func(context.Context) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		if calls++; calls == 1 {
			return 2, nil
		}
		return 0, errors.New("the engine is broken")
	}
	expired := 0
	work.Expire = func() (int, error) {
		if expired++; expired == 1 {
			return 1, nil
		}
		return 0, errors.New("the folder is locked")
	}
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- work.Serve(ctx) }()
	until(t, "several rounds", func() bool { mu.Lock(); defer mu.Unlock(); return calls > 5 })
	cancel()
	if err := <-ended; err != nil {
		t.Error("a problem with leftovers ended the service")
	}
	if text := log.String(); !strings.Contains(text, "Removed 2 virtual machines") || strings.Count(text, "the engine is broken") != 1 ||
		!strings.Contains(text, "Removed 1 kept file that expired.") || strings.Count(text, "the folder is locked") != 1 {
		t.Error(text)
	}
}

func TestRunsThatWereCutOff(t *testing.T) {
	log := &journal{}
	var mu sync.Mutex
	looks, cleans := 0, 0
	work := Work{Data: t.TempDir(), Log: log, every: time.Hour, look: time.Millisecond, hang: time.Minute, quit: func() {}}
	work.Clean = func(context.Context) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		cleans++
		return 0, nil
	}
	work.Recover = func() (int, error) {
		mu.Lock()
		defer mu.Unlock()
		if looks++; looks == 3 {
			return 1, nil
		}
		if looks > 4 {
			return 0, errors.New("the disk is full")
		}
		return 0, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- work.Serve(ctx) }()
	until(t, "several looks", func() bool { mu.Lock(); defer mu.Unlock(); return looks > 8 })
	cancel()
	if err := <-ended; err != nil {
		t.Error(err)
	}
	if cleans != 2 { // At the start, and at once after a run was cut off.
		t.Errorf("%d cleanups", cleans)
	}
	if text := log.String(); !strings.Contains(text, "result of 1 run that was cut off") || strings.Count(text, "the disk is full") != 1 {
		t.Error(text)
	}
}

func TestServiceThatHangsEndsItself(t *testing.T) {
	quit, free := make(chan struct{}), make(chan struct{})
	log := &journal{}
	work := Work{Data: t.TempDir(), Log: log, every: time.Millisecond, look: time.Millisecond, hang: 50 * time.Millisecond, quit: func() { close(quit) }}
	work.Clean = func(context.Context) (int, error) { <-free; return 0, nil } // It ignores its time limit.
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() { ended <- work.Serve(ctx) }()
	select {
	case <-quit:
	case <-time.After(5 * time.Second):
		t.Error("the service hangs")
	}
	cancel()
	close(free)
	<-ended
	if !strings.Contains(log.String(), "did not answer") {
		t.Error(log)
	}
}

func TestLongLogIsEmptied(t *testing.T) {
	name := filepath.Join(t.TempDir(), "log")
	for size, want := range map[int64]int64{maxLog: maxLog, maxLog + 1: 0} {
		if err := os.WriteFile(name, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		trimLog(name)
		if info, err := os.Stat(name); err != nil || info.Size() != want {
			t.Errorf("%d bytes became %v, %v", size, info.Size(), err)
		}
	}
}
