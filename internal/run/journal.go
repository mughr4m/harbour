// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/mughr4m/harbour/internal/logsafe"
)

// Source says who wrote a line. Only Harbour can write as Harbour.
type Source string

// The sources.
const (
	Stdout  Source = "stdout"
	Stderr  Source = "stderr"
	Harbour Source = "harbour"
	Begin   Source = "begin" // A step starts.
	End     Source = "end"   // A step has ended, and the event has its result.
)

// Event is one line of the log.
type Event struct {
	Number int         `json:"number"`
	Time   time.Time   `json:"time"`
	Step   string      `json:"step,omitempty"`
	Source Source      `json:"source"`
	Text   string      `json:"text"`
	Result *StepResult `json:"result,omitempty"`
}

const (
	maxLog     = 50 << 20
	flushEvery = 100 * time.Millisecond // How far a saved log can be behind.
)

// journal gives the lines of all sources one order, and shows and saves them.
type journal struct {
	mu     sync.Mutex
	emit   func(Event)
	file   *os.File
	out    *bufio.Writer
	number int
	size   int
	full   bool
	dirty  bool // A flush is planned.
	err    error
}

func newJournal(emit func(Event)) *journal {
	if emit == nil {
		emit = func(Event) {}
	}
	return &journal{emit: emit}
}

func (j *journal) saveTo(name string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	file, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	j.file, j.out = file, bufio.NewWriter(file)
	return nil
}

// say writes a message of Harbour itself. File names and site names come from
// the project, so the text is cleaned like any other.
func (j *journal) say(step, format string, args ...any) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.add(Event{Step: step, Source: Harbour, Text: logsafe.Plain(logsafe.Clean(fmt.Sprintf(format, args...)))})
}

func (j *journal) begin(step string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.add(Event{Step: step, Source: Begin, Text: step})
}

func (j *journal) end(result StepResult) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.add(Event{Step: result.Name, Source: End, Text: string(result.Status), Result: &result})
}

// line writes a line of a program. After the limit, the rest is dropped.
func (j *journal) line(step string, from Source, text string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.full {
		return
	}
	j.size += len(text) + 1
	if j.size > maxLog {
		j.full = true
		j.add(Event{Step: step, Source: Harbour, Text: fmt.Sprintf("The log is cut here, because it reached %d MB. The run continues.", maxLog>>20)})
		return
	}
	j.add(Event{Step: step, Source: from, Text: text})
}

func (j *journal) add(event Event) {
	j.number++
	event.Number, event.Time = j.number, time.Now().UTC()
	j.emit(event)
	if j.out == nil {
		return
	}
	data, err := json.Marshal(event)
	if err == nil {
		_, err = j.out.Write(append(data, '\n'))
	}
	if err != nil && j.err == nil {
		j.err = err
	}
	if !j.dirty {
		j.dirty = true
		time.AfterFunc(flushEvery, j.flush)
	}
}

// flush lets other programs read the newest lines.
func (j *journal) flush() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.dirty = false
	if j.out == nil {
		return
	}
	if err := j.out.Flush(); err != nil && j.err == nil {
		j.err = err
	}
}

func (j *journal) close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.out == nil {
		return nil
	}
	err := j.out.Flush()
	if closing := j.file.Close(); err == nil {
		err = closing
	}
	if j.err != nil {
		err = j.err
	}
	j.out = nil
	return err
}

// save writes the result next to the log and removes the oldest runs.
func (r *runner) save() error {
	if err := r.log.close(); err != nil {
		return err
	}
	if r.result.Folder == "" {
		return nil
	}
	if len(r.tests) > 0 {
		tests, err := json.Marshal(r.tests)
		if err != nil {
			return err
		}
		if err := writeWhole(filepath.Join(r.result.Folder, "tests.json"), append(tests, '\n')); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(r.result, "", "  ")
	if err != nil {
		return err
	}
	if err := writeWhole(filepath.Join(r.result.Folder, "result.json"), append(data, '\n')); err != nil {
		return err
	}
	return prune(filepath.Dir(r.result.Folder), keepRuns, keepBytes)
}

// prune removes the oldest ended runs until both limits are met. The newest one
// always stays.
func prune(folder string, most int, bytes int64) error {
	finished, err := endedRuns(folder)
	if err != nil {
		return err
	}
	sizes := make([]int64, len(finished))
	var total int64
	for i, run := range finished {
		sizes[i] = size(run)
		total += sizes[i]
	}
	for i := 0; i < len(finished)-1 && (len(finished)-i > most || total > bytes); i++ {
		if err := os.RemoveAll(finished[i]); err != nil {
			return err
		}
		total -= sizes[i]
	}
	return nil
}

// finishedRuns lists the folders of runs that have a result, oldest first. Names
// start with the time, so their order is the order of the runs.
func finishedRuns(folder string) ([]string, error) {
	entries, err := os.ReadDir(folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var finished []string
	for _, entry := range entries {
		full := filepath.Join(folder, entry.Name())
		if _, err := os.Stat(filepath.Join(full, "result.json")); err == nil && entry.IsDir() {
			finished = append(finished, full)
		}
	}
	return finished, nil
}

// endedRuns also lists the runs whose process ended without a result.
func endedRuns(folder string) ([]string, error) {
	entries, err := os.ReadDir(folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var ended []string
	for _, entry := range entries {
		full := filepath.Join(folder, entry.Name())
		_, unfinished := os.Stat(filepath.Join(full, "result.json"))
		_, unknown := os.Stat(filepath.Join(full, planFile))
		if unfinished == nil || unknown == nil && !locked(full) {
			ended = append(ended, full)
		}
	}
	return ended, nil
}

func size(folder string) (total int64) {
	_ = filepath.WalkDir(folder, func(_ string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			if info, err := entry.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}
