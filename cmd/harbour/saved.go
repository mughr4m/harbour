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
		// Without the background service, nobody else may have noticed a crash. If
		// it does not work, the results that exist can still be shown.
		_, _ = run.Recover(data)
		result, err = run.Find(data, id)
	}
	if err != nil {
		if active, _ := run.Match(data, id); id != "" && len(active) > 0 {
			err = fmt.Errorf("run %s has no result yet. To wait for it: harbour wait %s", id, id)
		}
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
		for _, one := range each(result) {
			if err := printLog(show, one); err != nil {
				fmt.Fprintln(stderr, "harbour:", err)
				return exitProblem
			}
		}
	}
	if !*asJSON {
		fmt.Fprintf(stdout, "Run %s, started %s\n%s\n", result.ID, result.Started.Local().Format("2006-01-02 15:04:05"), result.Project)
		if result.Trigger != 0 {
			fmt.Fprintf(stdout, "Started by trigger %d\n", result.Trigger)
		}
	}
	show.result(result)
	return exitPassed
}

// each lists the versions of a run, or the run itself if it has none.
func each(result *run.Result) []*run.Result {
	if len(result.Versions) > 0 {
		return result.Versions
	}
	return []*run.Result{result}
}

func printLog(show *printer, result *run.Result) error {
	if result.Folder == "" {
		return nil
	}
	file, err := os.Open(filepath.Join(result.Folder, "log.jsonl"))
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
		event.VersionName = result.VersionName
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
	total := 0
	for _, one := range each(result) {
		total += len(one.Files)
	}
	if *target != "" {
		if total == 0 {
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
		list := func(one *run.Result) map[string]any {
			return map[string]any{"run": one.ID, "files": append([]run.File{}, one.Files...)}
		}
		all := list(result)
		all["version"] = 1
		if len(result.Versions) > 0 {
			delete(all, "files")
			versions := []map[string]any{}
			for _, one := range result.Versions {
				version := list(one)
				version["version_name"] = one.VersionName
				versions = append(versions, version)
			}
			all["versions"] = versions
		}
		_ = json.NewEncoder(stdout).Encode(all)
	case *target != "":
		fmt.Fprintf(stdout, "Copied %s to %s. Every checksum is correct.\n", count(total, "file"), *target)
	case total == 0:
		fmt.Fprintf(stdout, "Run %s kept no files.\n", result.ID)
	default:
		for _, one := range each(result) {
			if one.VersionName != "" && len(one.Files) > 0 {
				fmt.Fprintln(stdout, one.VersionName)
			}
			for _, file := range one.Files {
				fmt.Fprintf(stdout, "%s  %9s  %s\n", file.SHA256[:min(12, len(file.SHA256))], sizeText(file.Bytes), file.Path)
			}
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
