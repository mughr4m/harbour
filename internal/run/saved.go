// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var (
	idPattern = regexp.MustCompile(`^[0-9a-f-]+$`)
	wholeID   = regexp.MustCompile(`^\d{8}-\d{6}-[0-9a-f]{6}(-\d\d)?$`)
)

// Find reads the result of a saved run. An empty ID means the latest run, and
// the start of an ID is enough if only one run has it. The versions of a set are
// one result, unless the ID names one of them.
func Find(data, id string) (*Result, error) {
	if id != "" && !idPattern.MatchString(id) {
		return nil, fmt.Errorf("%q is not the number of a run", id)
	}
	sets, err := endedSets(filepath.Join(data, "runs"))
	if err != nil {
		return nil, err
	}
	var found [][]string
	saved := 0
	for _, set := range sets {
		set = slices.DeleteFunc(set, func(folder string) bool {
			_, err := os.Stat(filepath.Join(folder, resultFile))
			return err != nil
		})
		if len(set) > 0 {
			saved++
		}
		set = slices.DeleteFunc(set, func(folder string) bool { return !strings.HasPrefix(filepath.Base(folder), id) })
		if len(set) > 0 {
			found = append(found, set)
		}
	}
	switch {
	case saved == 0:
		return nil, errors.New("there is no saved run yet")
	case len(found) == 0:
		return nil, fmt.Errorf("there is no saved run %s", id)
	case len(found) > 1 && id != "":
		return nil, fmt.Errorf("%d runs start with %s", len(found), id)
	}
	last := found[len(found)-1]
	if len(id) > setLength && len(last) > 1 {
		return nil, fmt.Errorf("%d versions start with %s", len(last), id)
	}
	var results []*Result
	for _, folder := range last {
		result := &Result{}
		if err := readJSON(filepath.Join(folder, resultFile), result); err != nil {
			return nil, fmt.Errorf("the saved result is damaged: %w", err)
		}
		result.Folder = folder
		result.describe()
		results = append(results, result)
	}
	if results[0].Set == "" || len(id) > setLength {
		return results[0], nil
	}
	return join(results), nil
}

// Export copies the kept files of a run into a new or empty folder, where each
// version has a folder of its own. It tests every checksum and never replaces a
// file. Files that are gone are left out.
func Export(result *Result, target string) error {
	left := len(result.Left())
	for _, one := range result.Versions {
		left += len(one.Left())
	}
	if left == 0 {
		return errors.New("no kept file is left, because they expired or were deleted")
	}
	entries, err := os.ReadDir(target)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("the folder %s is not empty. Name a new one", target)
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer root.Close()
	for i, one := range result.Versions {
		if len(one.Left()) == 0 {
			continue
		}
		if err := exportAll(root, one, fmt.Sprintf("%02d-%s", i+1, unusual.ReplaceAllString(one.VersionName, "-"))); err != nil {
			return err
		}
	}
	return exportAll(root, result, "")
}

// unusual is everything that does not belong in the name of a folder.
var unusual = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func exportAll(root *os.Root, result *Result, into string) error {
	for _, file := range result.Left() {
		if problem := wrongName(file.Path); problem != "" {
			return fmt.Errorf("%q was not copied: %s", file.Path, problem)
		}
		if err := export(root, filepath.Join(result.Folder, "files"), file, path.Join(into, file.Path)); err != nil {
			return fmt.Errorf("%s was not copied: %w", file.Path, err)
		}
	}
	return nil
}

func export(root *os.Root, store string, file File, target string) error {
	if sum, err := hex.DecodeString(file.SHA256); err != nil || len(sum) != sha256.Size {
		return errors.New("its checksum is damaged")
	}
	in, err := os.Open(filepath.Join(store, file.SHA256))
	if err != nil {
		return err
	}
	defer in.Close()
	if err := root.MkdirAll(path.Dir(target), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if file.Executable {
		mode = 0o755
	}
	out, err := root.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	sum := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, sum), in)
	if closing := out.Close(); err == nil {
		err = closing
	}
	if err == nil && hex.EncodeToString(sum.Sum(nil)) != file.SHA256 {
		err = errors.New("the saved file is damaged, because its checksum has changed")
	}
	if err != nil {
		_ = root.Remove(target)
	}
	return err
}
