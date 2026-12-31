// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/mughr4m/harbour/internal/guest"
	"github.com/mughr4m/harbour/internal/pick"
)

// KeepDays is how long the files of a run stay, unless the owner pins them.
const KeepDays = 30

const (
	pinsFile  = "pins.json"
	filesLock = "files.lock"
)

// pins are the files of one run that never expire.
type pins struct {
	Paths []string `json:"paths"`
}

func readPins(folder string) ([]string, error) {
	var saved pins
	err := readJSON(filepath.Join(folder, pinsFile), &saved)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("the list of pinned files is damaged: %w", err)
	}
	return saved.Paths, nil
}

// expiry is the time after which the files of a run can be removed. The number
// of a run contains its start.
func expiry(id string) (time.Time, bool) {
	const form = "20060102-150405"
	started, err := time.Parse(form, id[:min(len(id), len(form))])
	return started.AddDate(0, 0, KeepDays), err == nil
}

// describe adds what can change after a run to its files: which ones are
// pinned, when the others expire and which are gone.
func (r *Result) describe() {
	if len(r.Files) == 0 || r.Folder == "" {
		return
	}
	stored := map[string]bool{}
	entries, _ := os.ReadDir(filepath.Join(r.Folder, "files"))
	for _, entry := range entries {
		stored[entry.Name()] = true
	}
	// With a damaged list nothing is removed, so a missing pin loses no file.
	pinned, _ := readPins(r.Folder)
	until, known := expiry(r.ID)
	for i := range r.Files {
		file := &r.Files[i]
		file.Removed = !stored[file.SHA256]
		file.Pinned = !file.Removed && slices.Contains(pinned, file.Path)
		file.Expires = nil
		if known && !file.Removed && !file.Pinned {
			file.Expires = &until
		}
	}
}

// Left returns the kept files that still exist.
func (r *Result) Left() []File {
	var left []File
	for _, file := range r.Files {
		if !file.Removed {
			left = append(left, file)
		}
	}
	return left
}

// lockFiles keeps other processes from changing or removing kept files.
func lockFiles(data string) (release func(), err error) {
	file, err := os.OpenFile(filepath.Join(data, filesLock), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		file.Close()
		return nil, err
	}
	return func() { file.Close() }, nil
}

// change calls the functions for each run of a result that has files under the
// pattern, and returns how many files there are. Nothing is changed if a check
// fails for any of them.
func change(data string, result *Result, pattern string, check, do func(one *Result, chosen []File) error) (int, error) {
	if err := pick.Check(pattern); err != nil {
		return 0, fmt.Errorf("%q does not name files: %w", pattern, err)
	}
	release, err := lockFiles(data)
	if err != nil {
		return 0, err
	}
	defer release()
	all := result.Versions
	if len(all) == 0 {
		all = []*Result{result}
	}
	chosen, count := make([][]File, len(all)), 0
	for i, one := range all {
		one.describe() // Another process could have changed something.
		for _, file := range one.Left() {
			if pick.Match(filepath.ToSlash(filepath.Clean(pattern)), file.Path) {
				chosen[i] = append(chosen[i], file)
				count++
			}
		}
	}
	if count == 0 {
		return 0, fmt.Errorf("run %s has no kept file %s", result.ID, pattern)
	}
	for _, step := range []func(*Result, []File) error{check, do} {
		for i, one := range all {
			if len(chosen[i]) == 0 || step == nil {
				continue
			}
			if err := step(one, chosen[i]); err != nil {
				return 0, err
			}
			one.describe()
		}
	}
	return count, nil
}

// Pin protects the files under a pattern from expiry, or ends the protection. A
// run with a pinned file stays as well, so that the origin of the file is known.
func Pin(data string, result *Result, pattern string, pinned bool) (int, error) {
	return change(data, result, pattern, nil, func(one *Result, chosen []File) error {
		paths, err := readPins(one.Folder)
		if err != nil {
			return err
		}
		for _, file := range chosen {
			paths = slices.DeleteFunc(paths, func(path string) bool { return path == file.Path })
			if pinned {
				paths = append(paths, file.Path)
			}
		}
		if len(paths) == 0 {
			err := os.Remove(filepath.Join(one.Folder, pinsFile))
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		return WriteJSON(filepath.Join(one.Folder, pinsFile), pins{paths})
	})
}

// Delete removes the files under a pattern. It removes none if one is pinned.
func Delete(data string, result *Result, pattern string) (int, error) {
	return change(data, result, pattern, func(one *Result, chosen []File) error {
		for _, file := range chosen {
			if file.Pinned {
				return fmt.Errorf("%s is pinned, so nothing was deleted. To unpin it first: harbour files --unpin %s %s", file.Path, file.Path, one.ID)
			}
			// Files with the same content are stored once.
			shared := slices.ContainsFunc(one.Files, func(other File) bool {
				return other.SHA256 == file.SHA256 && !slices.ContainsFunc(chosen, func(c File) bool { return c.Path == other.Path })
			})
			if shared {
				return fmt.Errorf("%s has the same content as another kept file, and both are stored once, so nothing was deleted. A pattern that covers both deletes them", file.Path)
			}
		}
		return nil
	}, func(one *Result, chosen []File) error {
		for _, file := range chosen {
			if err := os.Remove(filepath.Join(one.Folder, "files", file.SHA256)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		return nil
	})
}

// Expire removes the kept files that are too old and not pinned. The result and
// the log of their run stay. It also removes packed tools that are not in use.
func Expire(data string, now time.Time) (removed int, err error) {
	if err := errors.Join(expireTools(data, now), guest.Expire(filepath.Join(data, "helper"), now.Add(-toolsAge))); err != nil {
		return 0, err
	}
	runs := filepath.Join(data, "runs")
	entries, err := os.ReadDir(runs)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var old []string
	for _, entry := range entries {
		until, known := expiry(entry.Name())
		folder := filepath.Join(runs, entry.Name())
		if !known || !wholeID.MatchString(entry.Name()) || now.Before(until) || !hasResult(folder) {
			continue
		}
		if _, err := os.Stat(filepath.Join(folder, "files")); err == nil {
			old = append(old, folder)
		}
	}
	if len(old) == 0 {
		return 0, nil
	}
	release, err := lockFiles(data)
	if err != nil {
		return 0, err
	}
	defer release()
	var problems []error
	for _, folder := range old {
		n, err := expireRun(folder)
		removed += n
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", filepath.Base(folder), err))
		}
	}
	return removed, errors.Join(problems...)
}

func expireRun(folder string) (removed int, err error) {
	result := &Result{}
	if err := readJSON(filepath.Join(folder, resultFile), result); err != nil {
		return 0, err
	}
	pinned, err := readPins(folder)
	if err != nil {
		return 0, err
	}
	stays := map[string]bool{}
	for _, file := range result.Files {
		if slices.Contains(pinned, file.Path) {
			stays[file.SHA256] = true
		}
	}
	store := filepath.Join(folder, "files")
	entries, err := os.ReadDir(store)
	if err != nil {
		return 0, err
	}
	for _, entry := range entries {
		if stays[entry.Name()] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(store, entry.Name())); err != nil {
			return removed, err
		}
		removed++
	}
	if len(stays) == 0 {
		return removed, os.Remove(store)
	}
	return removed, nil
}
