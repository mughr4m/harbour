// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mughr4m/harbour/internal/engine"
)

// queued is a run in a queue whose computer the test controls.
type queued struct {
	*fake
	folder string
	end    context.CancelFunc
	result chan *Result
}

func queue(t *testing.T, data string, second int, room engine.Room, recipe string) *queued {
	t.Helper()
	ctx, end := context.WithCancel(t.Context())
	id := NewID(time.Date(2026, 1, 1, 0, 0, second, 0, time.UTC))
	q := &queued{&fake{room: room}, filepath.Join(data, "runs", id), end, make(chan *Result, 1)}
	folder := project(t, recipe)
	go func() { q.result <- Run(ctx, Options{ID: id, Folder: folder, Data: data, Engine: q.fake}) }()
	until(t, "run "+id+" is visible", func() bool { return len(q.result) > 0 || look(q.folder) != nil })
	return q
}

func (q *queued) set(room engine.Room) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.room = room
}

func (q *queued) waitsFor(t *testing.T, what string) {
	t.Helper()
	until(t, "it waits for "+what, func() bool { o := look(q.folder); return o.Waiting && o.Why.For == what && o.Why.Text != "" })
}

func (q *queued) runs(t *testing.T) {
	t.Helper()
	until(t, "it has room", func() bool { o := look(q.folder); return o.State == Running && !o.Waiting })
}

const small = "limits: {memory: 1GB, disk: 10GB}\nsteps: [{run: wait}]"

func TestTooFullDisk(t *testing.T) {
	data := t.TempDir()
	q := queue(t, data, 1, engine.Room{Disk: 11 << 30}, small)
	result := <-q.result
	if result.Status != Refused || !strings.Contains(result.Reason, "It can use 10.0 GB, and 2.0 GB must stay free. This computer has 11.0 GB") || len(q.started) != 0 {
		t.Errorf("%s: %s", result.Status, result.Reason)
	}
	if saved, err := Find(data, ""); err != nil || saved.Status != Refused {
		t.Errorf("%v %v", saved, err)
	}
	q = queue(t, data, 2, engine.Room{Disk: 12 << 30}, small)
	q.runs(t)
	q.end()
	<-q.result
}

func TestQueueForDisk(t *testing.T) {
	data := t.TempDir()
	first := queue(t, data, 1, engine.Room{Disk: 20 << 30}, small)
	first.runs(t)
	// The first run may still use 10 GB, so only 10 are left for this one.
	second := queue(t, data, 2, engine.Room{Disk: 20 << 30}, small)
	second.waitsFor(t, ForDisk)
	third := queue(t, data, 3, engine.Room{Disk: 20 << 30}, "limits: {memory: 1GB, disk: 1GB}\nsteps: [{run: a}]")
	third.waitsFor(t, ForTurn) // It would fit, but it was not first.

	// What the first run has used is no longer free and no longer promised.
	first.mu.Lock()
	first.disk = 4 << 30
	first.mu.Unlock()
	until(t, "the use of the disk is noted", func() bool {
		left, _ := readNumber(filepath.Join(first.folder, diskFile))
		return left == 6<<30
	})
	second.set(engine.Room{Disk: 16 << 30})
	time.Sleep(2 * waitEvery)
	second.waitsFor(t, ForDisk)
	first.end()
	<-first.result
	second.runs(t)
	if result := <-third.result; result.Status != Passed || result.Waited == 0 {
		t.Errorf("%s: %s, waited %d", result.Status, result.Reason, result.Waited)
	}
	second.end()
	<-second.result
}

func TestQueueOnABusyComputer(t *testing.T) {
	data := t.TempDir()
	busy := engine.Room{Disk: 1 << 40, LowMemory: true}
	first := queue(t, data, 1, busy, small)
	first.runs(t) // Waiting alone would help nobody.
	second := queue(t, data, 2, busy, small)
	second.waitsFor(t, ForPressure)
	second.set(engine.Room{Disk: 1 << 40})
	second.runs(t)
	first.end()
	second.end()
	<-first.result
	<-second.result
}

func TestDiskThatFillsUp(t *testing.T) {
	data := t.TempDir()
	q := queue(t, data, 1, engine.Room{}, small)
	q.runs(t)
	until(t, "the step runs", func() bool {
		log, _ := os.ReadFile(filepath.Join(q.folder, logFile))
		return strings.Contains(string(log), `"begin"`)
	})
	q.set(engine.Room{Disk: lowest - 1})
	result := <-q.result
	if result.Status != Broken || !strings.Contains(result.Reason, "almost full") || q.destroyed != 1 {
		t.Errorf("%s: %s, %d machines removed", result.Status, result.Reason, q.destroyed)
	}
}

func TestLogSaysOnceWhyARunWaits(t *testing.T) {
	data := t.TempDir()
	first := queue(t, data, 1, engine.Room{Disk: 20 << 30}, small)
	first.runs(t)
	second := queue(t, data, 2, engine.Room{Disk: 20 << 30}, small)
	second.waitsFor(t, ForDisk)
	second.set(engine.Room{Disk: 19 << 30}) // The numbers change, and the reason does not.
	until(t, "the new number is shown", func() bool { return strings.Contains(look(second.folder).Why.Text, "19.0 GB") })
	second.end()
	<-second.result
	log, _ := os.ReadFile(filepath.Join(second.folder, logFile))
	if n := strings.Count(string(log), "Waiting for disk space"); n != 1 {
		t.Errorf("the reason is %d times in the log: %s", n, log)
	}
	first.end()
	<-first.result
}
