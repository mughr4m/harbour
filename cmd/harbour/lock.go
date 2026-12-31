// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/mughr4m/harbour/internal/engine"
	"github.com/mughr4m/harbour/internal/recipe"
	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/source"
)

// lockCommand is the only command that writes or changes a lock file.
func lockCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("lock", flag.ContinueOnError)
	start, code, ok := argument(flags, args, stdout, stderr)
	if !ok {
		return code
	}
	project, err := source.FindRoot(start, recipe.FileName)
	if err != nil {
		fmt.Fprintln(stderr, "harbour:", err)
		return exitMistake
	}
	data, err := dataFolder()
	if err != nil {
		return problem(stderr, err)
	}
	apple, err := engine.NewApple("")
	if err != nil {
		return problem(stderr, err)
	}
	ctx, release := stoppable()
	defer release()
	lock, err := run.Lock(ctx, project, data, apple, sayTo(stdout))
	var problems recipe.Problems
	var wrong *engine.ProcessorError
	switch {
	case ctx.Err() != nil:
		return exitCanceled
	case errors.As(err, &problems):
		fmt.Fprintln(stderr, err)
		return exitMistake
	case errors.As(err, &wrong):
		fmt.Fprintln(stderr, "harbour:", wrong)
		return exitRefused
	case err != nil:
		return problem(stderr, err)
	}
	return writeLock(filepath.Join(project, recipe.LockName), lock, stdout, stderr)
}

// writeLock saves the file and lists what is different from the old one.
func writeLock(file string, lock recipe.Lock, stdout, stderr io.Writer) int {
	if len(lock) == 0 {
		fmt.Fprintln(stdout, "The recipe itself has the checksum of every image, so it needs no lock file.")
		return exitPassed
	}
	var old recipe.Lock
	if content, err := os.ReadFile(file); err == nil {
		old, _ = recipe.ParseLock(content) // A damaged file is replaced.
	}
	if maps.Equal(old, lock) {
		fmt.Fprintf(stdout, "%s is up to date.\n", file)
		return exitPassed
	}
	if err := save(file, lock.Text(), true); err != nil {
		return problem(stderr, err)
	}
	for _, name := range slices.Sorted(maps.Keys(lock)) {
		switch before := old[name]; before {
		case lock[name]:
		case "":
			fmt.Fprintf(stdout, "  %s is new: %s\n", name, lock[name])
		default:
			fmt.Fprintf(stdout, "  %s changed\n    from %s\n    to   %s\n", name, before, lock[name])
		}
	}
	for _, name := range slices.Sorted(maps.Keys(old)) {
		if lock[name] == "" {
			fmt.Fprintf(stdout, "  %s is no longer used\n", name)
		}
	}
	fmt.Fprintf(stdout, "Wrote %s. Commit it together with %s.\n", file, recipe.FileName)
	return exitPassed
}
