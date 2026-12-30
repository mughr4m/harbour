// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package trigger starts runs without a person. The owner keeps the list of
// triggers with commands, and the background service carries it out. A schedule
// is the only kind so far.
package trigger

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/schedule"
)

const (
	listFile    = "triggers.json"
	lockFile    = "triggers.lock"
	mostEntries = 50
)

// What happens with times that passed while the computer was asleep or off.
const (
	Once = "once" // One run for all of them.
	Skip = "skip"
)

// Trigger starts runs of one project.
type Trigger struct {
	ID        int       `json:"id"`     // Never used again after a removal.
	Folder    string    `json:"folder"` // The root folder of the project.
	Schedule  string    `json:"schedule"`
	Suggested bool      `json:"suggested,omitempty"` // The schedule was accepted from the recipe.
	Zone      string    `json:"zone,omitempty"`      // Empty for the one of this computer.
	Missed    string    `json:"missed"`
	Most      int       `json:"most_per_hour"`
	Only      string    `json:"only,omitempty"` // The versions to run. Empty for all.
	Since     time.Time `json:"since"`          // Earlier times do not count, and "every" counts from here.
}

// Next is the first time after the given one.
func (t *Trigger) Next(after time.Time) (time.Time, error) {
	times, zone, err := t.times()
	if err != nil {
		return time.Time{}, err
	}
	return times.Next(after, t.Since, zone).In(zone), nil
}

func (t *Trigger) times() (*schedule.Schedule, *time.Location, error) {
	times, err := schedule.Parse(t.Schedule)
	if err != nil {
		return nil, nil, err
	}
	zone, err := schedule.Zone(t.Zone)
	return times, zone, err
}

// Crowded reports whether the schedule has more times in an hour than the limit
// allows.
func (t *Trigger) Crowded(now time.Time) bool {
	times, zone, err := t.times()
	if err != nil {
		return false
	}
	last := make([]time.Time, 0, 500)
	for at := now; len(last) < cap(last); {
		if at = times.Next(at, t.Since, zone); at.IsZero() {
			return false
		}
		if n := len(last); n >= t.Most && at.Sub(last[n-t.Most]) < time.Hour {
			return true
		}
		last = append(last, at)
	}
	return false
}

// List is what the owner has set up.
type List struct {
	Version  int        `json:"version"`
	Paused   bool       `json:"paused"`
	Resumed  time.Time  `json:"resumed,omitzero"` // Times during a pause are not made up for.
	LastID   int        `json:"last_id"`
	Triggers []*Trigger `json:"triggers"`
}

// Find returns the trigger with a number, or nothing.
func (l *List) Find(id int) *Trigger {
	if at := slices.IndexFunc(l.Triggers, func(t *Trigger) bool { return t.ID == id }); at >= 0 {
		return l.Triggers[at]
	}
	return nil
}

// Add gives a trigger its number. One that takes its schedule from the recipe
// replaces the earlier one of the same project and versions.
func (l *List) Add(t *Trigger) (replaced bool, err error) {
	for i, other := range l.Triggers {
		if other.Folder != t.Folder || other.Only != t.Only {
			continue
		}
		if t.Suggested && other.Suggested {
			t.ID = other.ID
			l.Triggers[i] = t
			return true, nil
		}
		if other.Schedule == t.Schedule && other.Zone == t.Zone {
			return false, fmt.Errorf("trigger %d is already the same. To change it: harbour trigger remove %d", other.ID, other.ID)
		}
	}
	if len(l.Triggers) >= mostEntries {
		return false, fmt.Errorf("there are already %d triggers, which is the most", mostEntries)
	}
	l.LastID++
	t.ID = l.LastID
	l.Triggers = append(l.Triggers, t)
	return false, nil
}

// Read returns the list of the owner. Without a file it is empty.
func Read(data string) (*List, error) {
	list := &List{Version: 1}
	text, err := os.ReadFile(filepath.Join(data, listFile))
	if errors.Is(err, fs.ErrNotExist) {
		return list, nil
	}
	if err == nil {
		err = json.Unmarshal(text, list)
	}
	if err == nil && (list.Version != 1 || slices.Contains(list.Triggers, nil)) {
		err = errors.New("it was not written by this version of Harbour")
	}
	if err != nil {
		return nil, fmt.Errorf("the list of triggers cannot be read: %w", err)
	}
	return list, nil
}

// Change lets one command at a time change the list. After an error, nothing is
// saved.
func Change(data string, change func(*List) error) error {
	if err := os.MkdirAll(data, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(data, lockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	list, err := Read(data)
	if err != nil {
		return err
	}
	if err := change(list); err != nil {
		return err
	}
	return save(filepath.Join(data, listFile), list)
}

func save(name string, value any) error {
	text, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return run.WriteWhole(name, append(text, '\n'))
}
