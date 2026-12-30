// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/mughr4m/harbour/internal/run"
)

func cancelCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("cancel", flag.ContinueOnError)
	asJSON := flags.Bool("json", false, "")
	all := flags.Bool("all", false, "")
	reason := flags.String("reason", "", "")
	id, code, ok := argument(flags, args, stdout, stderr)
	if !ok {
		return code
	}
	if *all && id != "" {
		fmt.Fprintln(stderr, "harbour: --all takes no number of a run. Try: harbour help")
		return exitMistake
	}
	data, err := dataFolder()
	if err != nil {
		return problem(stderr, err)
	}
	var runs []*run.Overview
	if *all {
		runs, err = run.Active(data)
	} else {
		runs, err = run.Match(data, id)
	}
	switch {
	case err != nil:
		fmt.Fprintln(stderr, "harbour:", err)
		return exitMistake
	case len(runs) == 0 && *all:
		if !*asJSON {
			fmt.Fprintln(stdout, "No run is active.")
		}
		return exitPassed
	case len(runs) == 0 && id == "":
		fmt.Fprintln(stderr, "harbour: no run is active")
		return exitMistake
	case len(runs) == 0:
		_, _ = run.Recover(data)
		result, err := run.Find(data, id)
		if err == nil {
			err = fmt.Errorf("run %s has already ended: %s", result.ID, result.Status)
		}
		fmt.Fprintln(stderr, "harbour:", err)
		return exitMistake
	}
	ctx, release := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer release()
	err = run.Cancel(ctx, data, runs, run.Request{By: run.ByCommand, Reason: *reason})
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "harbour: this command no longer waits. The runs were asked to end, and still do so.")
		return exitCanceled
	}
	if err != nil {
		return problem(stderr, err)
	}
	// A run removes its own machine, so this is for one that was killed.
	if _, err := leftovers(data)(ctx); err != nil {
		return problem(stderr, fmt.Errorf("the runs have ended, but a virtual machine could not be removed: %w", err))
	}
	show := newPrinter(stdout, *asJSON)
	for _, o := range runs {
		result, err := run.Find(data, o.ID)
		if err != nil {
			return problem(stderr, err)
		}
		if *asJSON {
			show.result(result)
		} else {
			fmt.Fprintf(stdout, "%s  %s: %s\n", o.ID, names([]*run.Overview{o}), result.Status)
		}
	}
	if !*asJSON {
		fmt.Fprintln(stdout, "No virtual machine of these runs is left.")
	}
	return exitPassed
}

func waitCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("wait", flag.ContinueOnError)
	asJSON := flags.Bool("json", false, "")
	id, code, ok := argument(flags, args, stdout, stderr)
	if !ok {
		return code
	}
	data, err := dataFolder()
	if err != nil {
		return problem(stderr, err)
	}
	if id == "" {
		// The latest run, like in the other commands.
		active, err := run.Active(data)
		if err != nil {
			return problem(stderr, err)
		}
		if len(active) > 0 {
			latest := active[len(active)-1]
			if id = latest.ID; latest.Set != "" {
				id = latest.Set
			}
		}
	}
	ctx, release := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer release()
	result, err := run.Await(ctx, data, id)
	if ctx.Err() != nil {
		fmt.Fprintln(stderr, "harbour: this command no longer waits. The run goes on.")
		return exitCanceled
	}
	if err != nil {
		fmt.Fprintln(stderr, "harbour:", err)
		return exitMistake
	}
	newPrinter(stdout, *asJSON).result(result)
	return exitCodes[result.Status]
}
