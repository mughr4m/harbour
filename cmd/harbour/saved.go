// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/mughr4m/harbour/internal/run"
)

// saved reads the arguments of a command about a finished run and finds the run.
func saved(flags *flag.FlagSet, args []string, stdout, stderr io.Writer) (result *run.Result, code int) {
	id, code, ok := argument(flags, args, stdout, stderr)
	if !ok {
		return nil, code
	}
	data, err := dataFolder()
	if err == nil {
		result, err = run.Find(data, id)
	}
	if err != nil {
		fmt.Fprintln(stderr, "harbour:", err)
		return nil, exitMistake
	}
	return result, exitPassed
}

func showCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("show", flag.ContinueOnError)
	asJSON := flags.Bool("json", false, "")
	withLog := flags.Bool("log", false, "")
	result, code := saved(flags, args, stdout, stderr)
	if result == nil {
		return code
	}
	show := newPrinter(stdout, *asJSON)
	if *withLog {
		if err := printLog(show, filepath.Join(result.Folder, "log.jsonl")); err != nil {
			fmt.Fprintln(stderr, "harbour:", err)
			return exitProblem
		}
	}
	if !*asJSON {
		fmt.Fprintf(stdout, "Run %s, started %s\n%s\n", result.ID, result.Started.Local().Format("2006-01-02 15:04:05"), result.Project)
	}
	show.result(result)
	return exitPassed
}

func printLog(show *printer, name string) error {
	file, err := os.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := json.NewDecoder(bufio.NewReader(file))
	for {
		var event run.Event
		if err := decoder.Decode(&event); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("the saved log is damaged: %w", err)
		}
		show.event(event)
	}
}

func filesCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("files", flag.ContinueOnError)
	asJSON := flags.Bool("json", false, "")
	target := flags.String("to", "", "")
	result, code := saved(flags, args, stdout, stderr)
	if result == nil {
		return code
	}
	if *target != "" {
		if len(result.Files) == 0 {
			fmt.Fprintf(stderr, "harbour: run %s kept no files\n", result.ID)
			return exitMistake
		}
		if err := run.Export(result, *target); err != nil {
			fmt.Fprintln(stderr, "harbour:", err)
			return exitProblem
		}
	}
	switch {
	case *asJSON:
		files := result.Files
		if files == nil {
			files = []run.File{}
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{"version": 1, "run": result.ID, "files": files})
	case *target != "":
		fmt.Fprintf(stdout, "Copied %s to %s. Every checksum is correct.\n", count(len(result.Files), "file"), *target)
	case len(result.Files) == 0:
		fmt.Fprintf(stdout, "Run %s kept no files.\n", result.ID)
	default:
		for _, file := range result.Files {
			fmt.Fprintf(stdout, "%s  %9s  %s\n", file.SHA256[:min(12, len(file.SHA256))], sizeText(file.Bytes), file.Path)
		}
	}
	return exitPassed
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func sizeText(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
