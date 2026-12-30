// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mughr4m/harbour/internal/engine"
	"github.com/mughr4m/harbour/internal/source"
)

func begun(t *testing.T, folder string) {
	t.Helper()
	until(t, "a step of "+filepath.Base(folder)+" runs", func() bool {
		text, _ := os.ReadFile(filepath.Join(folder, logFile))
		return strings.Contains(string(text), `"begin"`)
	})
}

func TestCancelOneVersion(t *testing.T) {
	data, id := t.TempDir(), NewID(time.Now())
	ended := make(chan *Result, 1)
	folder := project(t, "limits: {memory: 1GB}\nenv: {V: [a, b, c]}\nsteps: [{run: wait}]")
	go func() { ended <- Run(t.Context(), Options{ID: id, Folder: folder, Data: data, Engine: &fake{}}) }()
	for _, version := range []string{"-01", "-02", "-03"} {
		begun(t, filepath.Join(data, "runs", id+version))
	}
	one, err := Match(data, id+"-02")
	if err != nil || len(one) != 1 {
		t.Fatalf("%v %v", one, err)
	}
	if err := Cancel(t.Context(), data, one, Request{By: ByCommand}); err != nil {
		t.Fatal(err)
	}
	if left, err := Match(data, id); err != nil || len(left) != 2 {
		t.Fatalf("%d versions go on, %v", len(left), err)
	}
	awaited := make(chan *Result, 1)
	go func() {
		result, err := Await(t.Context(), data, id)
		if err != nil {
			t.Error(err)
		}
		awaited <- result
	}()
	rest, _ := Match(data, id[:10])
	if err := Cancel(t.Context(), data, rest, Request{By: ByPanel, Reason: "enough"}); err != nil {
		t.Fatal(err)
	}
	for _, result := range []*Result{<-ended, <-awaited} {
		if result == nil || result.Status != Canceled || len(result.Versions) != 3 || result.Versions[1].Canceled.By != ByCommand || result.Versions[2].Reason != "the run was stopped in the panel: enough" {
			t.Errorf("%+v", result)
		}
	}
}

func TestOneCanceledVersionAmongOthers(t *testing.T) {
	stopped := &Result{Status: Canceled, Reason: "x", Canceled: &Request{}, Member: Member{SetSize: 2, VersionName: "b"}}
	passed := &Result{Status: Passed, Member: Member{SetSize: 2, VersionName: "a"}}
	if whole := join([]*Result{passed, stopped}); whole.Status != Canceled || whole.Canceled != nil || whole.Reason != "1 of 2 versions did not pass: b" {
		t.Errorf("%s: %s", whole.Status, whole.Reason)
	}
}

func TestCancelAWaitingRun(t *testing.T) {
	data := t.TempDir()
	first := queue(t, data, 1, engine.Room{}, "limits: {memory: 6GB}\nsteps: [{run: wait}]")
	first.runs(t)
	second := queue(t, data, 2, engine.Room{}, "limits: {memory: 6GB}\nsteps: [{run: wait}]")
	second.waitsFor(t, ForMemory)
	if _, err := Match(data, ""); err == nil || !strings.Contains(err.Error(), "2 runs are active") {
		t.Errorf("two runs without a number: %v", err)
	}
	if _, err := Match(data, "20260101"); err == nil {
		t.Error("two runs start with it")
	}
	if _, err := Match(data, "../x"); err == nil {
		t.Error("this is no number")
	}
	runs, err := Match(data, filepath.Base(second.folder))
	if err != nil {
		t.Fatal(err)
	}
	if err := Cancel(t.Context(), data, runs, Request{By: ByCommand}); err != nil {
		t.Fatal(err)
	}
	if result := <-second.result; result.Status != Canceled || len(second.started) != 0 || result.Waited == 0 {
		t.Errorf("%s, %d machines, waited %d", result.Status, len(second.started), result.Waited)
	}
	first.end()
	<-first.result
}

// A frozen process cannot remove its machine or save a result.
func TestCancelAFrozenRun(t *testing.T) {
	data := t.TempDir()
	begin := func(second int, recipe string) string {
		id := NewID(time.Date(2026, 1, 1, 0, 0, second, 0, time.UTC))
		command := inProcess(t, data, id, project(t, recipe))
		done := make(chan struct{})
		go func() { _ = command.Wait(); close(done) }()
		t.Cleanup(func() { _ = command.Process.Kill(); <-done })
		version := ""
		if strings.Contains(recipe, "env") {
			version = "-02"
		}
		begun(t, filepath.Join(data, "runs", id+version))
		if err := command.Process.Signal(syscall.SIGSTOP); err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := begin(1, "steps: [{run: wait}]")
	runs, err := Match(data, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := cancelRuns(t.Context(), data, runs, Request{By: ByCommand, Reason: "stuck"}, time.Second); err != nil {
		t.Fatal(err)
	}
	result, err := Find(data, id)
	if err != nil || result.Status != Canceled || !strings.HasSuffix(result.Reason, ": stuck") || result.Canceled == nil || result.Steps[0].Status != Canceled {
		t.Errorf("%+v %v", result, err)
	}

	id = begin(2, "limits: {memory: 1GB}\nenv: {V: [a, b]}\nsteps: [{run: wait}]")
	one, _ := Match(data, id+"-01")
	if err := cancelRuns(t.Context(), data, one, Request{By: ByCommand}, time.Second); err == nil || !strings.Contains(err.Error(), "cancel all of its versions") {
		t.Errorf("another version would have been killed: %v", err)
	}
	all, _ := Match(data, id)
	if len(all) != 2 {
		t.Fatalf("%d versions are left", len(all))
	}
	if err := cancelRuns(t.Context(), data, all, Request{By: ByCommand}, time.Second); err != nil {
		t.Error(err)
	}
	if left, err := Active(data); err != nil || len(left) != 0 {
		t.Errorf("%d runs are left, %v", len(left), err)
	}
}

// Ctrl+C ends the context, and other programs then see the same request. What
// the file says is checked when it is read, because others can write it.
func TestStopWithoutAFile(t *testing.T) {
	data, id := t.TempDir(), NewID(time.Now())
	ctx, end := context.WithCancelCause(t.Context())
	ended := make(chan *Result, 1)
	folder := project(t, "steps: [{run: wait}]")
	go func() { ended <- Run(ctx, Options{ID: id, Folder: folder, Data: data, Engine: &fake{}}) }()
	begun(t, filepath.Join(data, "runs", id))
	end(Request{By: ByKeyboard, Time: time.Now()}.Canceled())
	result := <-ended
	request := requested(filepath.Join(data, "runs", id))
	if result.Status != Canceled || result.Canceled == nil || request == nil || request.By != ByKeyboard {
		t.Errorf("%+v, the file has %+v", result, request)
	}

	forged := `{"by":"someone","reason":"a\u001b[31m\nPassed ` + strings.Repeat("x", 2*maxReason) + `"}`
	if err := os.WriteFile(filepath.Join(folder, cancelFile), []byte(forged), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := requested(folder); got == nil || got.By != "" || len(got.Reason) > maxReason || strings.ContainsAny(got.Reason, "\x1b\n") {
		t.Errorf("%+v", got)
	}
}

// The versions share one copy of the project. A version that is stopped while it
// takes the copy must not end the others.
func TestStoppedVersionLeavesTheCopyToOthers(t *testing.T) {
	folder := project(t, "steps: [{run: a}]")
	tree, err := source.Open(t.Context(), folder, source.Input{})
	if err != nil {
		t.Fatal(err)
	}
	shared := &common{tree: tree}
	defer shared.close()
	one := func() *runner {
		r := newRunner(Options{Data: t.TempDir()})
		r.common, r.result.Project, r.result.Folder = shared, folder, t.TempDir()
		read, err := Load(folder, r.Data)
		if err != nil {
			t.Fatal(err)
		}
		r.use(read)
		return r
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := one().copy(ctx); err == nil {
		t.Fatal("the copy was not stopped, so this shows nothing")
	}
	if _, err := one().copy(t.Context()); err != nil {
		t.Error(err)
	}
}

func TestAwaitAnEndedRun(t *testing.T) {
	data := t.TempDir()
	if _, err := Await(t.Context(), data, ""); err == nil {
		t.Error("there is no run")
	}
	want := Run(t.Context(), Options{Folder: project(t, "steps: [{run: fail}]"), Data: data, Engine: &fake{}})
	if got, err := Await(t.Context(), data, want.ID[:12]); err != nil || got.ID != want.ID || got.Status != Failed {
		t.Errorf("%+v %v", got, err)
	}
	ctx, end := context.WithTimeout(t.Context(), time.Second)
	defer end()
	q := queue(t, data, 1, engine.Room{}, "steps: [{run: wait}]")
	if _, err := Await(ctx, data, filepath.Base(q.folder)); err == nil || ctx.Err() == nil {
		t.Errorf("it did not wait: %v", err)
	}
	q.end()
	<-q.result
	if names, _ := filepath.Glob(filepath.Join(data, "runs", "*", ".new-*")); slices.Compact(names) != nil {
		t.Errorf("left behind: %v", names)
	}
}
