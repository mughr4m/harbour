// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mughr4m/harbour/internal/engine"
	"github.com/mughr4m/harbour/internal/logsafe"
	"github.com/mughr4m/harbour/internal/phrase"
	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/service"
	"github.com/mughr4m/harbour/internal/trigger"
)

// agent reads the options of a command about the service, which takes no name.
func agent(flags *flag.FlagSet, args []string, stdout, stderr io.Writer) (found *service.Agent, code int) {
	name, code, ok := argument(flags, args, stdout, stderr)
	if !ok {
		return nil, code
	}
	if name != "" {
		fmt.Fprintf(stderr, "harbour: this command takes only options, and not %q. Try: harbour help\n", name)
		return nil, exitMistake
	}
	data, err := dataFolder()
	if err == nil {
		found, err = service.NewAgent(data, os.Getenv("HARBOUR_DATA") != "")
	}
	if err != nil {
		return nil, problem(stderr, err)
	}
	return found, exitPassed
}

func problem(stderr io.Writer, err error) int {
	fmt.Fprintln(stderr, "harbour:", err)
	return exitProblem
}

func startCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("start", flag.ContinueOnError)
	found, code := agent(flags, args, stdout, stderr)
	if found == nil {
		return code
	}
	ctx, release := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer release()
	apple, err := engine.NewApple("")
	if err == nil {
		err = apple.Supported(ctx)
	}
	if err != nil {
		return problem(stderr, err)
	}
	program, err := os.Executable()
	if err != nil {
		return problem(stderr, err)
	}
	added, already, err := found.Start(ctx, program)
	if err != nil {
		return problem(stderr, err)
	}
	if already {
		fmt.Fprintln(stdout, "The background service is already running. It added this to the computer:")
	} else {
		fmt.Fprintln(stdout, "The background service is running, and starts again when you sign in. It added this to the computer:")
	}
	printItems(stdout, added)
	fmt.Fprint(stdout, "\nTo remove all of it: harbour stop\nTo test a project:   harbour run <folder>\n")
	list, err := trigger.Read(found.Data)
	if err != nil {
		return problem(stderr, err)
	}
	if len(list.Triggers) > 0 {
		fmt.Fprintf(stdout, "\nIt carries out %s. To see the next times: harbour trigger\n", phrase.Count(len(list.Triggers), "trigger"))
		awaitAccess(ctx, stdout, found.Data, list.Triggers)
	}
	return exitPassed
}

func printItems(out io.Writer, items []service.Item) {
	for _, item := range items {
		fmt.Fprintf(out, "\n  %s\n    %s\n", item.Name, item.What)
	}
}

func stopCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("stop", flag.ContinueOnError)
	wait := flags.Duration("wait", time.Minute, "")
	found, code := agent(flags, args, stdout, stderr)
	if found == nil {
		return code
	}
	if *wait < 0 {
		fmt.Fprintln(stderr, "harbour: the time after --wait cannot be negative")
		return exitMistake
	}
	ctx, release := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer release()
	// The service goes first, so that it starts nothing new.
	removed, err := found.Stop(ctx)
	if err != nil {
		return problem(stderr, err)
	}
	if len(removed) > 0 {
		fmt.Fprintln(stdout, "The background service has ended and no longer starts when you sign in. This was removed:")
		printItems(stdout, removed)
		fmt.Fprintln(stdout)
	}
	active, err := run.Active(found.Data)
	if err != nil {
		return problem(stderr, err)
	}
	if len(active) == 0 && len(removed) == 0 {
		fmt.Fprintln(stdout, "The background service was not running.")
	}
	if len(active) > 0 {
		fmt.Fprintf(stdout, "Ending %s: %s. Each has %s to finish. Ctrl+C lets them go on.\n", phrase.Count(len(active), "run"), names(active), inWords(*wait))
		if err := run.Halt(ctx, found.Data, *wait); ctx.Err() != nil {
			fmt.Fprintln(stderr, "harbour: this command was stopped. Runs that were not asked to end go on.")
			return exitCanceled
		} else if err != nil {
			return problem(stderr, err)
		}
		if _, err := run.Recover(found.Data); err != nil {
			fmt.Fprintln(stderr, "harbour: the result of a run could not be saved:", err)
		}
		for _, o := range active {
			state := run.Interrupted // Without a result.
			if result, err := run.Find(found.Data, o.ID); err == nil {
				state = result.Status
			}
			fmt.Fprintf(stdout, "  %s: %s\n", names([]*run.Overview{o}), state)
		}
	}
	if _, err := leftovers(found.Data)(ctx); err != nil {
		return problem(stderr, fmt.Errorf("a virtual machine could not be removed: %w", err))
	}
	fmt.Fprintln(stdout, "No run and no virtual machine of Harbour is left.")
	if list, err := trigger.Read(found.Data); err == nil && len(list.Triggers) > 0 {
		fmt.Fprintf(stdout, "The list of triggers is kept (%s), and starts nothing until: harbour start\n", phrase.Count(len(list.Triggers), "trigger"))
	}
	return exitPassed
}

func inWords(length time.Duration) string {
	if length >= time.Minute && length%time.Minute == 0 {
		return phrase.Count(int(length/time.Minute), "minute")
	}
	return length.String()
}

// names lists runs in one line. The names come from the projects.
func names(runs []*run.Overview) string {
	all := make([]string, len(runs))
	for i, o := range runs {
		all[i] = o.Name
		if o.VersionName != "" {
			all[i] += " (" + o.VersionName + ")"
		}
	}
	return logsafe.Plain(logsafe.Clean(strings.Join(all, ", ")))
}

// leftovers removes machines whose run no longer exists. It does not start the
// engine, because without it there are none.
func leftovers(data string) func(context.Context) (int, error) {
	return func(ctx context.Context) (int, error) {
		apple, err := engine.NewApple(filepath.Join(data, "sockets"))
		if err != nil || !apple.Running(ctx) {
			return 0, nil
		}
		return run.Clean(ctx, data, apple)
	}
}

type activeRun struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version_name,omitempty"`
	State   string `json:"state"`
	Waiting bool   `json:"waiting"`
	Why     string `json:"waiting_for,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

func statusCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("status", flag.ContinueOnError)
	asJSON := flags.Bool("json", false, "")
	found, code := agent(flags, args, stdout, stderr)
	if found == nil {
		return code
	}
	status, err := found.Status(context.Background())
	if err != nil {
		return problem(stderr, err)
	}
	active, err := run.Active(found.Data)
	if err != nil {
		return problem(stderr, err)
	}
	if *asJSON {
		runs := make([]activeRun, len(active))
		for i, o := range active {
			runs[i] = activeRun{o.ID, o.Name, o.VersionName, string(o.Now()), o.Waiting, o.Why.For, o.Why.Text}
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{"version": 1, "service": status, "runs": runs})
		return exitPassed
	}
	switch at := status.Running; {
	case at != nil:
		fmt.Fprintf(stdout, "The background service is running since %s (Harbour %s, process %d).\n", at.Started.Local().Format("2006-01-02 15:04"), at.Version, at.Process)
		if at.Version != version {
			fmt.Fprintf(stdout, "This command is Harbour %s. To use it for the service too: harbour start\n", version)
		}
	case !status.Installed:
		fmt.Fprintln(stdout, "The background service is off. To turn it on: harbour start")
	case status.GaveUp != nil:
		fmt.Fprintf(stdout, "The background service gave up at %s, after %d starts within %s. The last reason: %s\nIts log: %s\nTo try again: harbour start\n",
			status.GaveUp.Local().Format("2006-01-02 15:04"), service.MostStarts, inWords(service.StartWindow), status.Reason, status.Log)
	default:
		fmt.Fprintf(stdout, "The background service is set up and does not run: %s\nIts log: %s\nTo try again: harbour start\n", status.Reason, status.Log)
	}
	if list, err := trigger.Read(found.Data); err != nil {
		return problem(stderr, err)
	} else if n := len(list.Triggers); n > 0 && list.Paused {
		fmt.Fprintf(stdout, "%s, paused. To go on: harbour trigger resume\n", phrase.Count(n, "trigger"))
	} else if n > 0 {
		fmt.Fprintf(stdout, "%s. To see the next times: harbour trigger\n", phrase.Count(n, "trigger"))
	}
	printActive(stdout, active)
	return exitPassed
}

// printActive lists the runs that have a machine, and then the queue in its order.
func printActive(out io.Writer, active []*run.Overview) {
	if len(active) == 0 {
		fmt.Fprintln(out, "No run is active.")
		return
	}
	titles := map[run.Status]string{run.Running: "Running:", run.Stopping: "Stopping:", run.Waiting: "Waiting, the next one first:"}
	for _, state := range []run.Status{run.Running, run.Stopping, run.Waiting} {
		title := titles[state]
		for _, o := range active {
			if o.Now() != state {
				continue
			}
			if title != "" {
				fmt.Fprintf(out, "\n%s\n", title)
				title = ""
			}
			fmt.Fprintf(out, "  %s  %s\n", o.ID, names([]*run.Overview{o}))
			if state == run.Waiting && o.Why.For != "" && o.Why.For != run.ForTurn { // Its place in the list says the same.
				fmt.Fprintf(out, "    %s\n", o.Why.Text)
			}
		}
	}
}

func serviceCommand(stderr io.Writer) int {
	data, err := dataFolder()
	if err != nil {
		return problem(stderr, err)
	}
	ctx, release := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer release()
	work := service.Work{Data: data, Version: version, Log: stderr, Clean: leftovers(data)}
	work.Recover = func() (int, error) { return run.Recover(data) }
	work.Expire = func() (int, error) { return run.Expire(data, time.Now()) }
	work.Keeper = keeper(data, func(format string, args ...any) {
		fmt.Fprintf(stderr, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...))
	})
	if err := work.Serve(ctx); err != nil {
		return exitProblem
	}
	return exitPassed
}
