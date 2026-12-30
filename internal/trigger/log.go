// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package trigger

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/mughr4m/harbour/internal/run"
)

const (
	logFile = "trigger-log.jsonl"
	maxLog  = 1 << 20
)

// What a trigger did.
const (
	Started = "started"
	Skipped = "skipped"
	Ended   = "ended"
)

// Entry is one line of the log. Every start and every skipped time has one.
type Entry struct {
	Time    time.Time  `json:"time"`
	Trigger int        `json:"trigger"`
	Event   string     `json:"event"`
	Run     string     `json:"run,omitempty"`
	Status  run.Status `json:"status,omitempty"` // Of the run that has ended.
	Reason  string     `json:"reason,omitempty"`
}

// Log returns the entries, oldest first. A damaged line is left out.
func Log(data string) ([]Entry, error) {
	text, err := os.ReadFile(filepath.Join(data, logFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var entries []Entry
	for line := range bytes.Lines(text) {
		var entry Entry
		if json.Unmarshal(line, &entry) == nil {
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

// note adds an entry. Only the service writes this file. When it has become too
// long, its older half is removed.
func note(data string, entry Entry) error {
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	name := filepath.Join(data, logFile)
	if info, err := os.Stat(name); err == nil && info.Size() > maxLog {
		text, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		_, text, _ = bytes.Cut(text[len(text)/2:], []byte("\n"))
		return run.WriteWhole(name, append(text, line...))
	}
	file, err := os.OpenFile(name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(line)
	return errors.Join(err, file.Close())
}
