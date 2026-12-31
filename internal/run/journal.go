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
	"slices"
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

	VersionName string `json:"version_name,omitempty"` // Not in the saved log, because each version has its own.
}

const (
	maxLog     = 50 << 20
	flushEvery = 100 * time.Millisecond // How far a saved log can be behind.
	logBuffer  = 64 << 10
)

// journal gives the lines of all sources one order, and shows and saves them.
type journal struct {
	mu     sync.Mutex
	emit   func(Event)
	hidden *logsafe.Secrets // The known secrets, from the copy of the project on.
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
	j.file, j.out = file, bufio.NewWriterSize(file, logBuffer)
	return nil
}

// say writes a message of Harbour itself. File names and site names come from
// the project, so the text is cleaned like any other.
func (j *journal) say(step, format string, args ...any) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.add(Event{Step: step, Source: Harbour, Text: j.hidden.Hide(logsafe.Plain(logsafe.Clean(fmt.Sprintf(format, args...))))})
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

func (j *journal) hide(secrets *logsafe.Secrets) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.hidden = secrets
}

// without hides the known secrets in a text.
func (j *journal) without(text string) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.hidden.Hide(text)
}

// line writes a line of a program, in which the known secrets are already
// hidden. After the limit, the rest is dropped.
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

// save writes the result next to the log and removes the oldest runs. The result
// is saved even if the rest is not, and then it says so.
func (r *runner) save() error {
	err := r.log.close()
	if r.result.Folder == "" {
		return err
	}
	if len(r.tests) > 0 {
		tests, problem := json.Marshal(r.tests)
		if problem == nil {
			problem = WriteWhole(filepath.Join(r.result.Folder, "tests.json"), append(tests, '\n'))
		}
		err = errors.Join(err, problem)
	}
	if err != nil && r.result.Status == Passed {
		r.result.Status, r.result.Reason = Broken, "the log could not be saved: "+err.Error()
	}
	if err := WriteJSON(filepath.Join(r.result.Folder, resultFile), r.result); err != nil {
		return err
	}
	r.result.describe()
	// What cannot be removed now is tried again by the next run.
	_, _ = Expire(r.Data, time.Now())
	if release, err := lockFiles(r.Data); err == nil {
		_ = prune(filepath.Dir(r.result.Folder), keepRuns, keepBytes)
		release()
	}
	return nil
}

// prune removes the oldest ended runs until both limits are met. The newest one
// always stays. The versions of a set are one run, and stay until all have ended.
// Runs with a pinned file stay and do not count.
func prune(folder string, most int, bytes int64) error {
	sets, err := endedSets(folder)
	if err != nil {
		return err
	}
	sets = slices.DeleteFunc(sets, func(set []string) bool {
		return slices.ContainsFunc(set, func(folder string) bool {
			_, err := os.Stat(filepath.Join(folder, pinsFile))
			return err == nil
		})
	})
	sizes := make([]int64, len(sets))
	var total int64
	for i, set := range sets {
		for _, run := range set {
			sizes[i] += size(run)
		}
		total += sizes[i]
	}
	for i := 0; i < len(sets)-1 && (len(sets)-i > most || total > bytes); i++ {
		for _, run := range sets[i] {
			if err := os.RemoveAll(run); err != nil {
				return err
			}
		}
		total -= sizes[i]
	}
	return nil
}

// endedSets lists the folders of runs that have ended, oldest first, also of
// those without a result. Names start with the time, so their order is the order
// of the runs. The versions of a set are together, and left out while one of
// them goes on.
func endedSets(folder string) ([][]string, error) {
	entries, err := os.ReadDir(folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var sets [][]string
	last, alive := "", false
	for _, entry := range entries {
		name := entry.Name()
		full := filepath.Join(folder, name)
		_, unfinished := os.Stat(filepath.Join(full, resultFile))
		_, unknown := os.Stat(filepath.Join(full, planFile))
		if !entry.IsDir() || unfinished != nil && unknown != nil {
			continue
		}
		if set := name[:min(len(name), setLength)]; set != last || len(sets) == 0 {
			if alive {
				sets = sets[:len(sets)-1]
			}
			sets, last, alive = append(sets, nil), set, false
		}
		sets[len(sets)-1] = append(sets[len(sets)-1], full)
		alive = alive || unfinished != nil && locked(full)
	}
	if alive {
		sets = sets[:len(sets)-1]
	}
	return sets, nil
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
