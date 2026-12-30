// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package service keeps Harbour ready in the background. It listens on no
// socket and no port, and a run never depends on it.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/mughr4m/harbour/internal/run"
)

// The service gives up after this many starts in this time, because the system
// itself would start it again without an end.
const (
	MostStarts  = 5
	StartWindow = 10 * time.Minute
)

const (
	cleanEvery = 10 * time.Minute
	cleanTime  = 2 * time.Minute // For one removal of leftovers.
	hangTime   = cleanEvery + 2*cleanTime
	lockTime   = 3 * time.Second
	maxLog     = 1 << 20
)

// The files in the service's own folder.
const (
	folderName  = "service"
	programFile = "harbour"
	logFile     = "log.txt"
	lockFile    = "lock" // Held while the service lives.
	stateFile   = "state.json"
	startsFile  = "starts.json"
)

func folder(data string) string { return filepath.Join(data, folderName) }

// State describes the service that runs now.
type State struct {
	Process int       `json:"process"`
	Version string    `json:"version"`
	Started time.Time `json:"started"`
}

// starts remembers the starts that did not end in order.
type starts struct {
	Times  []time.Time `json:"times,omitempty"`
	Reason string      `json:"reason,omitempty"` // Of the last end, if it is known.
	GaveUp *time.Time  `json:"gave_up,omitempty"`
}

// Work is what the service does.
type Work struct {
	Data    string // Harbour's own folder.
	Version string
	Log     io.Writer
	Clean   func(context.Context) (removed int, err error) // Removes leftover machines.

	every, hang time.Duration // Only tests change these.
	quit        func()
}

// Serve is the service itself. The system starts it again after an error, so it
// returns none when it was asked to end, when it gives up, and when it cannot
// even count its starts.
func (w Work) Serve(ctx context.Context) error {
	lock, past, err := w.begin(ctx)
	if lock != nil {
		defer lock.Close()
	}
	switch {
	case err != nil:
		w.say("The service cannot start and stays stopped: %v", err)
		return nil
	case lock == nil:
		w.say("Another Harbour service is already running.")
		return nil
	case past.GaveUp != nil:
		w.say("Harbour started %d times within %d minutes and stays stopped. The last reason: %s", MostStarts, int(StartWindow.Minutes()), past.why())
		return nil
	}
	list := filepath.Join(folder(w.Data), startsFile)
	if err := w.serve(ctx); err != nil {
		w.say("The service ended: %v", err)
		past.Reason = err.Error()
		return errors.Join(err, save(list, past))
	}
	w.say("The service was asked to end.")
	return remove(list)
}

// begin takes the lock and counts the start.
func (w Work) begin(ctx context.Context) (lock *os.File, past *starts, err error) {
	own := folder(w.Data)
	if err := os.MkdirAll(own, 0o700); err != nil {
		return nil, nil, err
	}
	if lock, err = hold(ctx, filepath.Join(own, lockFile)); err != nil || lock == nil {
		return nil, nil, err
	}
	trimLog(filepath.Join(own, logFile))
	past, err = w.count(time.Now())
	return lock, past, err
}

// count adds this start to those of the last minutes, or gives up.
func (w Work) count(now time.Time) (*starts, error) {
	name := filepath.Join(folder(w.Data), startsFile)
	before, err := readStarts(name)
	if err != nil {
		w.say("The list of starts is damaged and begins again: %v", err)
		before = &starts{}
	}
	if before.GaveUp != nil {
		// After it gave up, only a sign-in or the owner starts it again.
		before = &starts{}
	}
	past := &starts{Reason: before.Reason}
	for _, start := range before.Times {
		// A start in the future comes from a clock that was changed.
		if age := now.Sub(start); age >= 0 && age < StartWindow {
			past.Times = append(past.Times, start)
		}
	}
	if len(past.Times) >= MostStarts {
		past.GaveUp = &now
	} else {
		past.Times = append(past.Times, now)
	}
	return past, save(name, past)
}

func (s *starts) why() string {
	if s.Reason == "" {
		return "it ended without giving one"
	}
	return s.Reason
}

func (w Work) serve(ctx context.Context) error {
	if w.every == 0 {
		w.every, w.hang, w.quit = cleanEvery, hangTime, func() { os.Exit(1) }
	}
	state := State{Process: os.Getpid(), Version: w.Version, Started: time.Now().UTC()}
	if err := save(filepath.Join(folder(w.Data), stateFile), state); err != nil {
		return err
	}
	w.say("Harbour %s is ready.", w.Version)

	// The system notices only a service that has ended, so one that hangs ends
	// itself. These clocks stand still while the computer sleeps.
	watchdog := time.AfterFunc(w.hang, func() {
		w.say("The service did not answer for %s and ends itself.", w.hang)
		w.quit()
	})
	defer watchdog.Stop()
	last := ""
	for {
		watchdog.Reset(w.hang)
		if problem := w.clean(ctx); problem != last && ctx.Err() == nil {
			if last = problem; problem != "" {
				w.say("Leftover virtual machines could not be removed: %s", problem)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(w.every):
		}
	}
}

// clean returns a problem as text. It is no reason to end the service.
func (w Work) clean(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, cleanTime)
	defer cancel()
	removed, err := w.Clean(ctx)
	if removed > 0 {
		w.say("Removed %d virtual machines that an interrupted run left behind.", removed)
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func (w Work) say(format string, args ...any) {
	fmt.Fprintf(w.Log, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...))
}

// hold takes the lock of the service. It returns nothing if another process
// keeps it. Someone who only looks has it for a moment, so it tries for a while.
func hold(ctx context.Context, name string) (*os.File, error) {
	file, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for began := time.Now(); ctx.Err() == nil && time.Since(began) < lockTime; time.Sleep(20 * time.Millisecond) {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return file, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			file.Close()
			return nil, err
		}
	}
	return nil, file.Close()
}

// alive returns the state of the service that runs now, or nothing.
func alive(data string) *State {
	file, err := os.Open(filepath.Join(folder(data), lockFile))
	if err != nil {
		return nil
	}
	defer file.Close()
	if !errors.Is(syscall.Flock(int(file.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK) {
		return nil
	}
	state := &State{}
	text, err := os.ReadFile(filepath.Join(folder(data), stateFile))
	if err != nil || json.Unmarshal(text, state) != nil {
		return nil // It has only just started.
	}
	return state
}

func readStarts(name string) (*starts, error) {
	past := &starts{}
	text, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return past, nil
	}
	if err == nil {
		err = json.Unmarshal(text, past)
	}
	return past, err
}

func save(name string, value any) error {
	text, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return run.WriteWhole(name, append(text, '\n'))
}

func remove(name string) error {
	if err := os.Remove(name); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// trimLog empties a log that has become too long. The system adds to its end.
func trimLog(name string) {
	if info, err := os.Stat(name); err == nil && info.Size() > maxLog {
		_ = os.Truncate(name, 0)
	}
}
