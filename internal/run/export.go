// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// aboutExport explains an export to somebody who has no Harbour. It is written
// last, so an export without it is not complete.
const aboutExport = `Export of Harbour, a CI/CD server that runs on its owner's computer
https://github.com/mughr4m/harbour

These files can contain private code and text from logs. Look at them before you
share them.

runs.csv               One line for each run, for a spreadsheet. Times are in UTC.
runs/<run>/            One folder for each run. The name begins with its start in UTC.
  result.json          The result: status, steps, commit, environment, kept files
  log.jsonl            The log, with one JSON object in each line
  tests.json           The test results, if the project has test reports
  files/               The files that the run kept and that are still there
triggers.json          The schedules
trigger-log.jsonl      Every start and every skipped time of the schedules
settings.json, colors  The settings

A file that does not exist here did not exist in Harbour either. All text is UTF-8.
The fields are described in
https://github.com/mughr4m/harbour/blob/main/docs/output.schema.json
`

// ownFiles are the files of all projects together.
var ownFiles = []string{"triggers.json", "trigger-log.jsonl", "settings.json", "colors"}

// Exported counts what an export holds.
type Exported struct {
	Runs, Files int
	Active      int     // Runs without a result. They are left out.
	Problems    []error // What could not be copied, while the rest was.
}

// ExportAll copies everything that Harbour has saved into a new or empty folder.
// It changes nothing in Harbour's own folder.
func ExportAll(data, target string) (*Exported, error) {
	root, err := emptyFolder(target, 0o700)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	entries, err := os.ReadDir(filepath.Join(data, "runs"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	table, err := root.OpenFile("runs.csv", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	defer table.Close()
	rows := csv.NewWriter(table)
	_ = rows.Write([]string{"run", "project", "version", "status", "reason", "started", "seconds", "commit", "branch", "tests_passed", "tests_failed", "tests_skipped"})
	done := &Exported{}
	for _, entry := range entries {
		if !entry.IsDir() || !wholeID.MatchString(entry.Name()) {
			continue
		}
		folder := filepath.Join(data, "runs", entry.Name())
		result := &Result{}
		if err := readJSON(filepath.Join(folder, resultFile), result); errors.Is(err, fs.ErrNotExist) {
			done.Active++
			continue
		} else if err != nil {
			// The files are still worth a copy.
			done.Problems = append(done.Problems, fmt.Errorf("the result of run %s is damaged: %w", entry.Name(), err))
			result = &Result{ID: entry.Name()}
		} else {
			_ = rows.Write(row(result))
		}
		result.Folder = folder
		files, problems := exportRun(root, data, entry.Name(), result)
		done.Runs, done.Files, done.Problems = done.Runs+1, done.Files+files, append(done.Problems, problems...)
	}
	rows.Flush()
	if err := errors.Join(rows.Error(), table.Close()); err != nil {
		return nil, err
	}
	for _, name := range ownFiles {
		if err := copyInto(root, filepath.Join(data, name), name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			done.Problems = append(done.Problems, fmt.Errorf("%s: %w", name, err))
		}
	}
	return done, root.WriteFile("README.txt", []byte(aboutExport), 0o600)
}

// exportRun copies the folder of one run. Kept files get their own names back.
func exportRun(root *os.Root, data, id string, result *Result) (files int, problems []error) {
	into := path.Join("runs", id)
	if err := root.MkdirAll(into, 0o700); err != nil {
		return 0, []error{err}
	}
	for _, name := range []string{resultFile, logFile, "tests.json"} {
		if err := copyInto(root, filepath.Join(result.Folder, name), path.Join(into, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, fmt.Errorf("%s of run %s: %w", name, id, err))
		}
	}
	if len(result.Files) == 0 {
		return 0, problems
	}
	release, err := lockFiles(data) // None of them may expire in the middle.
	if err != nil {
		return 0, append(problems, err)
	}
	defer release()
	result.describe()
	for _, file := range result.Left() {
		err := errors.New(wrongName(file.Path))
		if err.Error() == "" {
			err = export(root, filepath.Join(result.Folder, "files"), file, path.Join(into, "files", file.Path))
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("%q of run %s: %w", file.Path, id, err))
			continue
		}
		files++
	}
	return files, problems
}

func copyInto(root *os.Root, from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := root.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// row is the line of a run in the table.
func row(result *Result) []string {
	cells := []string{
		result.ID, result.Project, result.VersionName, string(result.Status), result.Reason,
		result.Started.UTC().Format(time.RFC3339), strconv.FormatFloat(float64(result.Milliseconds)/1000, 'f', 3, 64), "", "", "", "", "",
	}
	if result.Source != nil {
		cells[7], cells[8] = result.Source.Commit, result.Source.Branch
	}
	if tests := result.Tests; tests != nil {
		cells[9], cells[10], cells[11] = strconv.Itoa(tests.Passed), strconv.Itoa(tests.Failed), strconv.Itoa(tests.Skipped)
	}
	for i, cell := range cells {
		// A spreadsheet would run a text that begins like this, and the name of a
		// branch or a step can come from somebody else.
		if strings.ContainsAny(cell[:min(1, len(cell))], "=+-@\t\r") {
			cells[i] = "'" + cell
		}
	}
	return cells
}

// emptyFolder opens a folder that is new or empty, so that an export never mixes
// with other files.
func emptyFolder(target string, mode os.FileMode) (*os.Root, error) {
	entries, err := os.ReadDir(target)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if len(entries) > 0 {
		return nil, fmt.Errorf("the folder %s is not empty. Name a new one", target)
	}
	if err := os.MkdirAll(target, mode); err != nil {
		return nil, err
	}
	return os.OpenRoot(target)
}
