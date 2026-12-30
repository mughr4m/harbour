// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const strayAge = time.Hour // A folder without a plan belongs to a run that begins, or to one that never did.

// errLost is the reason of a run whose process ended without a result.
var errLost error = &stopped{Interrupted, "the run was cut off, because its Harbour process ended early. A crash, a restart or a loss of power can cause this", nil}

// Recover gives a result to every run whose process ended without one, and
// removes what such a run left in its folder. It never changes a result.
func Recover(data string) (recovered int, err error) {
	runs := filepath.Join(data, "runs")
	entries, err := os.ReadDir(runs)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var problems []error
	for _, entry := range entries {
		folder := filepath.Join(runs, entry.Name())
		if !entry.IsDir() || !wholeID.MatchString(entry.Name()) || hasResult(folder) {
			continue
		}
		plan := &Plan{}
		switch err := readJSON(filepath.Join(folder, planFile), plan); {
		case errors.Is(err, fs.ErrNotExist):
			if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > strayAge {
				problems = append(problems, removeStray(folder))
			}
			continue
		case err != nil:
			problems = append(problems, err)
			continue
		}
		// The result is saved before the lock ends, so it is read again after it.
		if locked(folder) || hasResult(folder) {
			continue
		}
		if err := recoverRun(folder, plan); err == nil {
			recovered++
		} else if !errors.Is(err, fs.ErrNotExist) { // Another process can remove old runs.
			problems = append(problems, err)
		}
	}
	return recovered, errors.Join(problems...)
}

// removeStray removes the folder of a run that never began. Such a run wrote
// nothing, so a folder with more in it stays.
func removeStray(folder string) error {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if unnamed, _ := filepath.Match(".run-*", entry.Name()); !unnamed && (entry.Name() != logFile || info.Size() > 0) {
			return nil
		}
	}
	return os.RemoveAll(folder)
}

func hasResult(folder string) bool {
	_, err := os.Stat(filepath.Join(folder, resultFile))
	return err == nil
}

func recoverRun(folder string, plan *Plan) error {
	// Only the result says which files were kept, so without one they are of no
	// use. They go first, because the disk can be full.
	entries, err := os.ReadDir(folder)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		switch entry.Name() {
		case planFile, roomFile, diskFile, waitFile, cancelFile, logFile:
			continue
		}
		if err := os.RemoveAll(filepath.Join(folder, entry.Name())); err != nil {
			return err
		}
	}
	return saveResult(folder, rebuild(folder, plan))
}

// rebuild works out from the plan and the log how far a run got.
func rebuild(folder string, plan *Plan) *Result {
	result := &Result{
		Member: plan.Member, ID: plan.ID, Status: Interrupted, Reason: errLost.Error(), Project: plan.Project,
		Recipe: plan.Recipe, Image: plan.Image, Started: plan.Started, Trigger: plan.Trigger,
	}
	if request := requested(folder); request != nil {
		// It was asked to end, and then its process did not get to the result.
		result.Status, result.Reason, result.Canceled = Canceled, request.Canceled().Error(), request
	}
	places := map[string]int{}
	for i, name := range plan.Steps {
		places[name] = i
		result.Steps = append(result.Steps, StepResult{Name: name, Status: Skipped})
	}
	// A run writes its plan when it begins to wait, and this file when it stops.
	room, err := os.Stat(filepath.Join(folder, roomFile))
	if err != nil {
		return result
	}
	if planned, err := os.Stat(filepath.Join(folder, planFile)); err == nil {
		if waited := room.ModTime().Sub(planned.ModTime()); waited >= waitEvery {
			result.Waited = waited.Milliseconds()
		}
	}
	since := func(at time.Time) int64 { return max(0, at.Sub(plan.Started).Milliseconds()-result.Waited) }
	last := room.ModTime()
	begun := map[int]time.Time{}
	tail, err := OpenLog(folder)
	if err != nil {
		return result
	}
	defer tail.Close()
	for {
		// The last line can be cut off, and nothing after a damaged line counts.
		events, err := tail.Next()
		for _, event := range events {
			last = event.Time
			at, known := places[event.Step]
			switch {
			case !known:
			case event.Source == Begin:
				begun[at] = event.Time
			case event.Source == End && event.Result != nil:
				result.Steps[at] = *event.Result
				delete(begun, at)
			}
		}
		if err != nil || len(events) == 0 {
			break
		}
	}
	for at, began := range begun {
		step := &result.Steps[at]
		step.Status, step.Began, step.Milliseconds = result.Status, since(began), last.Sub(began).Milliseconds()
	}
	result.Milliseconds = since(last)
	return result
}

func saveResult(folder string, result *Result) error {
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	return WriteWhole(filepath.Join(folder, resultFile), append(data, '\n'))
}
