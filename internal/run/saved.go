// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	idPattern = regexp.MustCompile(`^[0-9a-f-]+$`)
	wholeID   = regexp.MustCompile(`^\d{8}-\d{6}-[0-9a-f]{6}$`)
)

// Find reads the result of a saved run. An empty ID means the latest run, and
// the start of an ID is enough if only one run has it.
func Find(data, id string) (*Result, error) {
	if id != "" && !idPattern.MatchString(id) {
		return nil, fmt.Errorf("%q is not the number of a run", id)
	}
	finished, err := finishedRuns(filepath.Join(data, "runs"))
	if err != nil {
		return nil, err
	}
	var found []string
	for _, folder := range finished {
		if strings.HasPrefix(filepath.Base(folder), id) {
			found = append(found, folder)
		}
	}
	switch {
	case len(finished) == 0:
		return nil, errors.New("there is no saved run yet")
	case len(found) == 0:
		return nil, fmt.Errorf("there is no saved run %s", id)
	case len(found) > 1 && id != "":
		return nil, fmt.Errorf("%d runs start with %s", len(found), id)
	}
	folder := found[len(found)-1]
	text, err := os.ReadFile(filepath.Join(folder, "result.json"))
	if err != nil {
		return nil, err
	}
	result := &Result{}
	if err := json.Unmarshal(text, result); err != nil {
		return nil, fmt.Errorf("the saved result is damaged: %w", err)
	}
	result.Folder = folder
	return result, nil
}

// Export copies the kept files of a run into a new or empty folder. It tests
// every checksum and never replaces a file.
func Export(result *Result, target string) error {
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
	for _, file := range result.Files {
		if problem := wrongName(file.Path); problem != "" {
			return fmt.Errorf("%q was not copied: %s", file.Path, problem)
		}
		if err := export(root, filepath.Join(result.Folder, "files"), file); err != nil {
			return fmt.Errorf("%s was not copied: %w", file.Path, err)
		}
	}
	return nil
}

func export(root *os.Root, store string, file File) error {
	if sum, err := hex.DecodeString(file.SHA256); err != nil || len(sum) != sha256.Size {
		return errors.New("its checksum is damaged")
	}
	in, err := os.Open(filepath.Join(store, file.SHA256))
	if err != nil {
		return err
	}
	defer in.Close()
	if err := root.MkdirAll(path.Dir(file.Path), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if file.Executable {
		mode = 0o755
	}
	out, err := root.OpenFile(file.Path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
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
		_ = root.Remove(file.Path)
	}
	return err
}
