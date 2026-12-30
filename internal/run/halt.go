// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/mughr4m/harbour/internal/engine"
)

const (
	haltEvery = 200 * time.Millisecond
	endTime   = removeTime + 35*time.Second // For a run to finish the start of its machine, remove it and save its result.
)

// Active lists the runs that go on, oldest first.
func Active(data string) ([]*Overview, error) {
	runs, err := NewWatcher(data).Runs()
	runs = slices.DeleteFunc(runs, func(o *Overview) bool { return o.State != Running })
	slices.Reverse(runs)
	return runs, err
}

// Halt ends every run and returns when none is left. Those that have a machine
// get some time to finish, and the others would only begin now, so they end at
// once. A run that was cut off is marked as interrupted. If the context ends
// first, the runs that were not asked to end go on.
func Halt(ctx context.Context, data string, patience time.Duration) error {
	return halt(ctx, data, patience, endTime)
}

func halt(ctx context.Context, data string, patience, ending time.Duration) error {
	began := time.Now()
	asked := map[int]time.Time{} // When each process was asked to end.
	for {
		active, err := Active(data)
		if err != nil || len(active) == 0 {
			return err
		}
		// The versions of a recipe are in one process.
		processes := map[int][]*Overview{}
		for _, o := range active {
			processes[o.Process] = append(processes[o.Process], o)
		}
		for process, runs := range processes {
			busy := slices.ContainsFunc(runs, func(o *Overview) bool { return !o.Waiting })
			// A second signal would end the process before it has removed its
			// machine, so it gets only one.
			switch at, done := asked[process]; {
			case !done && (!busy || time.Since(began) >= patience):
				asked[process] = time.Now()
				_ = runs[0].signal(syscall.SIGTERM) // It fails only if the run has just ended.
			case done && time.Since(at) >= ending:
				_ = runs[0].signal(syscall.SIGKILL)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(haltEvery):
		}
	}
}

// Clean removes the machines and channels that ended runs left behind. Only one
// process does this at a time, because two would disturb each other.
func Clean(ctx context.Context, data string, from engine.Engine) (removed int, err error) {
	lock, err := os.OpenFile(filepath.Join(data, "clean.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return 0, err
	}
	defer lock.Close()
	for {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return from.Clean(ctx, func(id string) bool { return wholeID.MatchString(id) && locked(filepath.Join(data, "runs", id)) })
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return 0, err
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
