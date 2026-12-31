// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/mughr4m/harbour/internal/phrase"
	"github.com/mughr4m/harbour/internal/run"
)

// exportCommand copies everything that Harbour has saved into a folder.
func exportCommand(args []string, stdout, stderr io.Writer) int {
	target, code, ok := argument(flag.NewFlagSet("export", flag.ContinueOnError), args, stdout, stderr)
	if !ok {
		return code
	}
	if target == "" {
		fmt.Fprintln(stderr, "harbour: name a new folder for the export, such as: harbour export ~/harbour-export")
		return exitMistake
	}
	data, err := dataFolder()
	if err != nil {
		return problem(stderr, err)
	}
	// An export inside Harbour's own folder would be removed with it.
	if inside(data, target) {
		fmt.Fprintln(stderr, "harbour: the export cannot be in Harbour's own folder. Name another one")
		return exitMistake
	}
	fmt.Fprintln(stdout, "The export can contain private code and text from logs. Look at it before you share it.")
	_, _ = run.Recover(data) // A run that was cut off gets its result first.
	done, err := run.ExportAll(data, target)
	if err != nil {
		fmt.Fprintln(stderr, "harbour: the export is not complete:", err)
		return exitProblem
	}
	fmt.Fprintf(stdout, "Copied %s and %s to %s. README.txt there explains the files.\n", phrase.Count(done.Runs, "run"), phrase.Count(done.Files, "kept file"), target)
	if done.Active > 0 {
		fmt.Fprintf(stdout, "Left out %s without a result, because it is still active.\n", phrase.Count(done.Active, "run"))
	}
	for _, one := range done.Problems {
		fmt.Fprintln(stderr, "harbour: not copied:", one)
	}
	if len(done.Problems) > 0 {
		return exitProblem
	}
	return exitPassed
}

// inside reports whether a path is a folder or something in it. Links are
// followed as far as the path exists, and names are compared by the system,
// because it can ignore upper and lower case.
func inside(folder, name string) bool {
	own, err := os.Stat(folder)
	if err != nil {
		return false
	}
	at, err := filepath.Abs(name)
	if err != nil {
		return false
	}
	for {
		if found, err := filepath.EvalSymlinks(at); err == nil {
			at = found
			break
		}
		at = filepath.Dir(at)
	}
	for {
		if info, err := os.Stat(at); err == nil && os.SameFile(info, own) {
			return true
		}
		if at == filepath.Dir(at) {
			return false
		}
		at = filepath.Dir(at)
	}
}
