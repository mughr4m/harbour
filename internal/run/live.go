// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/mughr4m/harbour/internal/source"
)

// States of a run that has no result. An interrupted run can have one. All states
// are described in docs/runs.md.
const (
	Waiting     Status = "waiting" // Overview.State has only Running for these three.
	Running     Status = "running"
	Stopping    Status = "stopping"
	Interrupted Status = "interrupted" // It was cut off, and nobody asked for the end of this run.
)

// The reasons to end a run from outside. The context of the run ends with one of
// them. A process that ended without a result also leaves an interrupted run.
var (
	canceled = &stopped{Canceled, "the run was stopped", nil}

	ErrInterrupted error = &stopped{Interrupted, "the run was cut off, because Harbour or the computer was stopped", nil}
)

// Plan describes a run from its start, so that other programs can show it.
type Plan struct {
	Member
	ID      string    `json:"id"`
	Project string    `json:"project"`
	Name    string    `json:"name"`
	Image   string    `json:"image"`
	Started time.Time `json:"started"`
	Process int       `json:"process"`
	Steps   []string  `json:"steps"`

	// These are missing in older runs.
	Needs  [][]int `json:"needs,omitempty"` // For each step, the places of those it waits for.
	CPUs   int     `json:"cpus,omitempty"`
	Memory int64   `json:"memory_bytes,omitempty"`
	Share  int64   `json:"share_bytes,omitempty"` // The memory for all runs together.

	Recipe     string      `json:"recipe_checksum,omitempty"`
	MoreImages []UsedImage `json:"more_images,omitempty"`
	Trigger    int         `json:"trigger,omitempty"`
	Step       string      `json:"only_step,omitempty"`

	Input source.Input `json:"input,omitzero"` // What the owner chose to test.
}

const (
	planFile   = "run.json"
	resultFile = "result.json"
	logFile    = "log.jsonl"
)

// announce saves the plan. The process holds a lock on the file until the run
// has a result, and the lock disappears with the process.
func (r *runner) announce() error {
	plan := Plan{
		Member: r.result.Member, ID: r.result.ID, Project: r.result.Project, Name: r.recipe.Name, Image: r.recipe.Image, MoreImages: r.result.MoreImages,
		Started: r.result.Started, Process: os.Getpid(),
		CPUs: r.recipe.Limits.CPUs, Memory: r.recipe.Limits.Memory, Share: r.most,
		Recipe: r.result.Recipe, Trigger: r.result.Trigger, Step: r.Step, Input: r.Input,
	}
	if plan.Name == "" {
		plan.Name = filepath.Base(plan.Project)
	}
	for _, step := range r.recipe.Steps {
		plan.Steps = append(plan.Steps, step.Name)
	}
	plan.Needs = r.recipe.Order()
	data, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(r.result.Folder, ".run-*")
	if err != nil {
		return err
	}
	r.lock = file
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	if _, err := file.Write(append(data, '\n')); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(r.result.Folder, planFile))
}

// locked reports whether the process of a run is still there.
func locked(folder string) bool {
	file, err := os.Open(filepath.Join(folder, planFile))
	if err != nil {
		return false
	}
	defer file.Close()
	return errors.Is(syscall.Flock(int(file.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

// Overview is a run as another program sees it.
type Overview struct {
	Plan
	State   Status
	Waiting bool    // It runs, but it has no machine yet.
	Why     Wait    // Only while it waits. It can be empty for a moment.
	Ending  bool    // Someone asked it to end, and it removes its machine.
	Result  *Result // Only when the run has ended.
	Folder  string
}

// Now is the exact state of the run, for people and scripts.
func (o *Overview) Now() Status {
	switch {
	case o.State != Running:
		return o.State
	case o.Ending:
		return Stopping
	case o.Waiting:
		return Waiting
	}
	return Running
}

func (o *Overview) signal(signal syscall.Signal) error {
	if o.Process <= 1 || !locked(o.Folder) {
		return errors.New("the run has already ended")
	}
	return syscall.Kill(o.Process, signal)
}

// Watcher lists the runs. It reads the result of an ended run only once.
type Watcher struct {
	folder string
	ended  map[string]*Overview
}

// NewWatcher watches the runs in Harbour's own folder.
func NewWatcher(data string) *Watcher {
	return &Watcher{folder: filepath.Join(data, "runs"), ended: map[string]*Overview{}}
}

// Runs lists the runs, newest first.
func (w *Watcher) Runs() ([]*Overview, error) {
	entries, err := os.ReadDir(w.folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	ended := make(map[string]*Overview, len(entries))
	var runs []*Overview
	for _, entry := range slices.Backward(entries) {
		id := entry.Name()
		seen := w.ended[id]
		if seen == nil {
			seen = look(filepath.Join(w.folder, id))
		}
		if seen == nil {
			continue
		}
		if seen.State != Running {
			ended[id] = seen
		}
		runs = append(runs, seen)
	}
	w.ended = ended
	return runs, nil
}

// look reads one run. A folder without a plan and without a result is left out.
func look(folder string) *Overview {
	o := &Overview{Folder: folder, State: Running}
	planned := readJSON(filepath.Join(folder, planFile), &o.Plan) == nil
	alive := planned && locked(folder)
	// The result is saved before the lock ends, so it is read after the lock.
	result := &Result{}
	switch err := readJSON(filepath.Join(folder, resultFile), result); {
	case err == nil:
		result.Folder = folder
		result.describe()
		o.Result, o.State = result, result.Status
		if !planned {
			o.Plan = Plan{Member: result.Member, ID: result.ID, Project: result.Project, Name: filepath.Base(result.Project), Image: result.Image, MoreImages: result.MoreImages, Started: result.Started}
			for _, step := range result.Steps {
				o.Steps = append(o.Steps, step.Name)
			}
		}
	case !planned:
		return nil
	case !alive:
		o.State = Interrupted
	default:
		_, err := os.Stat(filepath.Join(folder, roomFile))
		if o.Waiting = errors.Is(err, fs.ErrNotExist); o.Waiting {
			_ = readJSON(filepath.Join(folder, waitFile), &o.Why)
		}
		o.Ending = requested(folder) != nil
	}
	return o
}

func readJSON(name string, value any) error {
	data, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

// WriteJSON replaces a file with the JSON form of a value.
func WriteJSON(name string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return WriteWhole(name, append(data, '\n'))
}

// WriteWhole replaces a file in one step, so that nobody reads half of it, also
// after a loss of power.
func WriteWhole(name string, data []byte) error { return replace(name, data, true) }

// writeState is WriteWhole for a file that only counts while its run is alive.
// Such a file does not have to survive a loss of power, and waiting for the disk
// takes several milliseconds.
func writeState(name string, data []byte) error { return replace(name, data, false) }

func replace(name string, data []byte, lasting bool) error {
	file, err := os.CreateTemp(filepath.Dir(name), ".new-*")
	if err != nil {
		return err
	}
	if _, err = file.Write(data); err == nil && lasting {
		err = file.Sync()
	}
	if closing := file.Close(); err == nil {
		err = closing
	}
	if err == nil {
		err = os.Rename(file.Name(), name)
	}
	if err != nil {
		_ = os.Remove(file.Name())
	}
	return err
}

// Tail reads the log of a run while it is still being written.
type Tail struct {
	file *os.File
	rest []byte
}

// OpenLog opens the log of a run at its start.
func OpenLog(folder string) (*Tail, error) {
	file, err := os.Open(filepath.Join(folder, logFile))
	if err != nil {
		return nil, err
	}
	return &Tail{file: file}, nil
}

// Close closes the log.
func (t *Tail) Close() error { return t.file.Close() }

// Next returns the events that were added. At the end of the log it returns
// none, and more can follow later.
func (t *Tail) Next() ([]Event, error) {
	chunk := make([]byte, 1<<20)
	n, err := t.file.Read(chunk)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	data := append(t.rest, chunk[:n]...)
	var events []Event
	for {
		line, after, whole := bytes.Cut(data, []byte("\n"))
		if !whole {
			break
		}
		data = after
		var event Event
		if err := json.Unmarshal(line, &event); err != nil {
			return events, fmt.Errorf("the saved log is damaged: %w", err)
		}
		events = append(events, event)
	}
	t.rest = bytes.Clone(data)
	return events, nil
}
