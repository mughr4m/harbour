// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bufio"
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mughr4m/harbour/internal/draft"
	"github.com/mughr4m/harbour/internal/recipe"
	"github.com/mughr4m/harbour/internal/source"
)

// initCommand drafts a recipe. The owner reads it before the first run.
func initCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("init", flag.ContinueOnError)
	print := flags.Bool("print", false, "")
	replace := flags.Bool("replace", false, "")
	folder, code, ok := argument(flags, args, stdout, stderr)
	if !ok {
		return code
	}
	if *print && *replace {
		fmt.Fprintln(stderr, "harbour: --print writes no file, so it cannot be used with --replace")
		return exitMistake
	}
	folder = cmp.Or(folder, ".")
	file := filepath.Join(folder, recipe.FileName)
	if _, err := os.Lstat(file); err == nil && !*print && !*replace {
		fmt.Fprintf(stderr, "harbour: %s is already there. To see a draft: harbour init --print. To replace the file: harbour init --replace\n", file)
		return exitMistake
	}
	made, code := look(folder, stderr)
	if made == nil {
		return code
	}
	if *print {
		_, _ = stdout.Write(made.Text)
		return exitPassed
	}
	if err := save(file, made.Text, *replace); err != nil {
		return problem(stderr, err)
	}
	fmt.Fprintf(stdout, "Wrote %s\n", file)
	describe(stdout, made)
	start := "harbour run"
	if folder != "." {
		start += " " + folder
	}
	fmt.Fprintln(stdout, "Read the file and change what does not fit. Then start it with:", start)
	return exitPassed
}

// look reads the project and drafts its recipe.
func look(folder string, stderr io.Writer) (*draft.Draft, int) {
	info, err := os.Stat(folder)
	if err == nil && !info.IsDir() {
		err = errors.New(folder + " is not a folder")
	}
	if err != nil {
		fmt.Fprintln(stderr, "harbour:", err)
		return nil, exitMistake
	}
	// Personal files are not a project, and macOS would ask for access to them.
	if home, err := os.UserHomeDir(); err == nil {
		if there, err := os.Stat(home); err == nil && os.SameFile(info, there) {
			fmt.Fprintln(stderr, "harbour: this is your home folder. Open the folder of a project first")
			return nil, exitMistake
		}
	}
	ctx, release := stoppable()
	defer release()
	names, err := source.Names(ctx, folder)
	if ctx.Err() != nil {
		return nil, exitCanceled
	}
	if err != nil {
		return nil, problem(stderr, err)
	}
	made, err := draft.Make(folder, names)
	if err != nil {
		return nil, problem(stderr, err)
	}
	return made, exitPassed
}

// describe says why each part of the draft is there, and what it leaves out.
func describe(out io.Writer, made *draft.Draft) {
	for _, found := range made.Found {
		fmt.Fprintf(out, "  %-18s from %s\n", found.What, found.File)
	}
	if len(made.Sites) > 0 {
		fmt.Fprintln(out, "Sites that its steps can reach:", strings.Join(made.Sites, ", "))
	}
	if len(made.Left) > 0 {
		fmt.Fprintln(out, "Not covered:")
		for _, text := range made.Left {
			fmt.Fprintln(out, "  -", text)
		}
	}
}

// save writes the recipe. Without replace, it never touches a file that is there.
func save(file string, text []byte, replace bool) error {
	if !replace {
		out, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		_, err = out.Write(text)
		return errors.Join(err, out.Close())
	}
	if info, err := os.Lstat(file); err == nil && info.IsDir() {
		return &fs.PathError{Op: "replace", Path: file, Err: errors.New("it is a folder")}
	}
	// The old recipe stays until the new one is complete.
	out, err := os.CreateTemp(filepath.Dir(file), ".harbour-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	_, err = out.Write(text)
	if err := errors.Join(err, out.Chmod(0o644), out.Close()); err != nil {
		return err
	}
	return os.Rename(out.Name(), file)
}

// offer drafts a recipe for a run without one, and asks before it is used.
func offer(folder string, in io.Reader, stdout, stderr io.Writer) (code int, ok bool) {
	folder = cmp.Or(folder, ".")
	made, code := look(folder, stderr)
	if made == nil {
		return code, false
	}
	fmt.Fprintf(stdout, "This project has no %s. Harbour can write this one:\n\n%s\n", recipe.FileName, made.Text)
	if len(made.Sites) > 0 {
		fmt.Fprintln(stdout, "Sites that its steps can reach:", strings.Join(made.Sites, ", "))
	}
	fmt.Fprintf(stdout, "Write %s and start the run? [y/N] ", recipe.FileName)
	answer, _ := bufio.NewReader(in).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
	default:
		fmt.Fprintln(stdout, "Nothing was written. To write the draft without a run: harbour init")
		return exitCanceled, false
	}
	if err := save(filepath.Join(folder, recipe.FileName), made.Text, false); err != nil {
		return problem(stderr, err), false
	}
	return exitPassed, true
}
