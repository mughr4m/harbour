// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/mughr4m/harbour/internal/phrase"
)

const (
	roomFile  = "room"                 // The memory that a run has taken, in bytes.
	diskFile  = "disk"                 // The disk space that its machine may still fill, in bytes.
	waitFile  = "waiting.json"         // Why a run waits.
	waitFirst = 10 * time.Millisecond  // Until a run looks again. Each time takes twice as long,
	waitEvery = 500 * time.Millisecond // up to this one.

	reserve  = 2 << 30   // Disk space that no run may count on, so that results can always be saved.
	lowest   = 1 << 30   // Runs end when less is left, whoever used it.
	diskNote = 256 << 20 // A run notes its use of the disk in steps of this size.
)

// Wait says why a run has not begun.
type Wait struct {
	For  string `json:"for"`  // One of the values below.
	Text string `json:"text"` // For people.
}

// What a run can wait for.
const (
	ForTurn     = "turn"     // Runs that were started earlier go first.
	ForMemory   = "memory"   // The runs together would use too much.
	ForDisk     = "disk"     // The runs together could fill the disk.
	ForPressure = "pressure" // The system itself is short of memory.
)

// wait holds a run back while it does not fit beside the others. The oldest
// waiting run goes first.
func (r *runner) wait(ctx context.Context) error {
	door, err := os.OpenFile(filepath.Join(r.Data, "room.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer door.Close()
	if r.after != nil {
		// Otherwise a version could ask first, and wait for an earlier one that is
		// about to begin.
		select {
		case <-r.after:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	started, pause := time.Now(), waitFirst
	last := Wait{}
	for {
		if err := syscall.Flock(int(door.Fd()), syscall.LOCK_EX); err != nil {
			return err
		}
		why, err := r.takeRoom(ctx)
		_ = syscall.Flock(int(door.Fd()), syscall.LOCK_UN)
		r.asked()
		if last.For != "" {
			r.result.Waited = time.Since(started).Milliseconds()
		}
		if why == nil || err != nil {
			return err
		}
		if *why != last {
			data, err := json.Marshal(why)
			if err != nil {
				return err
			}
			if err := writeState(filepath.Join(r.result.Folder, waitFile), append(data, '\n')); err != nil {
				return err
			}
			if why.For != last.For {
				r.log.say("", "%s", why.Text)
			}
			last = *why
		}
		select {
		case <-ctx.Done():
			r.result.Waited = time.Since(started).Milliseconds()
			return ctx.Err()
		case <-time.After(pause):
			pause = min(2*pause, waitEvery)
		}
	}
}

// takeRoom is called by one process at a time. It returns what the run has to
// wait for, or nothing when the run can begin.
func (r *runner) takeRoom(ctx context.Context) (*Wait, error) {
	runs := filepath.Dir(r.result.Folder)
	entries, err := os.ReadDir(runs)
	if err != nil {
		return nil, err
	}
	var used, promised int64
	active, before := 0, 0
	for _, entry := range entries {
		folder := filepath.Join(runs, entry.Name())
		if entry.Name() == r.result.ID || !locked(folder) {
			continue
		}
		memory, err := readNumber(filepath.Join(folder, roomFile))
		if errors.Is(err, fs.ErrNotExist) {
			if entry.Name() < r.result.ID {
				before++ // It waits too, and it was first.
			}
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("the saved state of run %s is damaged: %w", entry.Name(), err)
		}
		disk, err := readNumber(filepath.Join(folder, diskFile))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("the saved state of run %s is damaged: %w", entry.Name(), err)
		}
		active++
		used += memory
		promised += disk
	}
	limits := r.recipe.Limits
	if before > 0 {
		return &Wait{ForTurn, fmt.Sprintf("Waiting for its turn. %d %s started earlier.", before, phrase.Plural(before, "waiting run was", "waiting runs were"))}, nil
	}
	if used+limits.Memory > r.most {
		return &Wait{ForMemory, fmt.Sprintf("Waiting for memory. It needs %d MB, and other runs use %d of the %d MB for all runs, which is half of this computer's.", limits.Memory>>20, used>>20, r.most>>20)}, nil
	}
	room, err := r.Engine.Room(ctx)
	if err != nil {
		return nil, fmt.Errorf("the free disk space is unknown: %w", err)
	}
	if need := limits.Disk + reserve; room.Disk-promised < need {
		text := fmt.Sprintf("It can use %s, and %s must stay free. This computer has %s of free disk space", gigabytes(limits.Disk), gigabytes(reserve), gigabytes(room.Disk))
		if active == 0 {
			// Nobody knows when this changes, and the runs behind it would wait too.
			return nil, stop(Refused, "the disk is too full for this run. %s. Free some space, or lower \"disk\" in the limits of the recipe", text)
		}
		return &Wait{ForDisk, fmt.Sprintf("Waiting for disk space. %s, and other runs can still use %s of it.", text, gigabytes(promised))}, nil
	}
	if room.LowMemory && active > 0 {
		return &Wait{ForPressure, "Waiting, because this computer is very low on memory. It starts when that ends, or when no other run is active."}, nil
	}
	if err := r.promise(limits.Disk); err != nil {
		return nil, err
	}
	return nil, writeState(filepath.Join(r.result.Folder, roomFile), []byte(strconv.FormatInt(limits.Memory, 10)))
}

// promise notes how much disk space the machine may still fill.
func (r *runner) promise(bytes int64) error {
	return writeState(filepath.Join(r.result.Folder, diskFile), []byte(strconv.FormatInt(max(0, bytes), 10)))
}

func readNumber(name string) (int64, error) {
	text, err := os.ReadFile(name)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(string(text), 10, 64)
}

func gigabytes(bytes int64) string { return fmt.Sprintf("%.1f GB", float64(bytes)/(1<<30)) }

// watchRoom ends the run before the computer's disk is full, also when another
// program fills it. Otherwise the result could not be saved.
func (r *runner) watchRoom(ctx context.Context, end context.CancelCauseFunc) {
	ticker := time.NewTicker(diskEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if room, err := r.Engine.Room(ctx); err == nil && room.Disk < lowest {
				end(stop(Broken, "the disk of this computer is almost full, with less than %s left. The run was ended so that its result can be saved", gigabytes(lowest)))
				return
			}
		}
	}
}
