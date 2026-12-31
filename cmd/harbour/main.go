// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Command harbour tests projects in throwaway virtual machines.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mughr4m/harbour/internal/awake"
	"github.com/mughr4m/harbour/internal/engine"
	"github.com/mughr4m/harbour/internal/phrase"
	"github.com/mughr4m/harbour/internal/recipe"
	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/source"
)

var version = "unknown" // Set by the build.

const usage = `Harbour tests a project in a throwaway virtual machine.

Usage:
  harbour                                  Open the live panel with all runs
  harbour run [--json] [--plain] [--only version] [folder]
                                           Run the recipe of a project
  harbour run --failed [folder]            Run only the versions that did not pass last time
  harbour run --step <name> [folder]       Run one step and those that it needs
  harbour run --all [folder]               Run also the steps without changes
  harbour run --offline [folder]           Open no connection, and list what is missing
  harbour run --staged or --commit <name>  Run only the staged changes, or a commit
  harbour init [--print] [--replace] [folder]
                                           Draft a recipe from the files of a project
  harbour check [--json] [--plan] [folder] Check the recipe without running it
  harbour fetch [folder]                   Download what a run of the project needs
  harbour lock [folder]                    Fix the images of a recipe by their checksums
  harbour parts [--json] [folder]          Show the parts of a recipe and what they need
  harbour show [--json] [--log] [run]      Show a finished run, or its whole log
  harbour wait [--json] [run]              Wait for a run, show it and end with its exit code
  harbour cancel [--json] [--reason text] [--all] [run]
                                           Stop a run and remove its virtual machine
  harbour files [--json] [--to folder] [run]
                                           List or copy the files that a run kept
  harbour files --pin, --unpin or --delete <files> [run]
                                           Protect kept files from expiry, or delete them
  harbour start                            Install and start the background service
  harbour stop [--wait time]               End the background service and all runs
  harbour status [--json]                  Show the service and the active runs
  harbour connections [--json] [folder]    List every site that Harbour can contact, and why
  harbour connections --runs [--json]      List the sites that the steps of saved runs reached
  harbour export <new folder>              Copy all runs, logs, files and settings, in open formats
  harbour awake [on or off]                Show or change whether runs keep the computer awake
  harbour trigger                          List all triggers
  harbour trigger add [--schedule times] [options] [folder]
                                           Add a schedule for a project
  harbour trigger test [--json] [number]   Show the next times
  harbour trigger log [--json] [number]    Show every start and every skipped time
  harbour trigger remove <number>          Remove a trigger
  harbour trigger pause, resume            Pause or resume all automatic starts
  harbour version                          Show the version

The recipe is the file harbour.yml in the project's root folder. A run is named
by its number, or by the start of it. Without one, the latest run is used.
harbour cancel needs the number if more than one run is active, or --all. The
number of a version, such as 20261230-101500-a1b2c3-02, stops only this version.

harbour init reads files such as package.json and go.mod, and writes harbour.yml
in the folder. It starts nothing from the project and needs no network. With
--print, it only shows the draft. With --replace, it replaces a recipe.

harbour lock writes harbour.lock next to the recipe, with the present checksum of
each image. Later runs use exactly these images, until harbour lock runs again.

harbour fetch downloads the images and the shared parts of a recipe. A run with
--offline then opens no connection. It lists what is missing before it starts, and
its steps reach no site.

A run tests the files of the project as they are, with uncommitted changes. With
--staged it leaves out changes that are not staged, and with --commit it tests a
commit, a branch or a tag. The recipe then comes from there as well.

A recipe can list several versions of a tool, and then runs once for each. With
--only, it runs just for the versions with that name or value, such as 3.13. With
--failed, it runs those again that did not pass in the last run of the project.

A step with "if" runs only after a change of its files, or on some branches. With
--all, every step runs. With --step, only one step and those that it needs run,
and the result is marked as partial.

A recipe can use steps from other files, which are called parts. harbour parts
downloads those of Git repositories, and so does harbour run. Later runs use the
saved copy.

Kept files expire 30 days after the start of their run, and pinned files stay.
The options take a path or a pattern, such as dist, "*.log" or . for all files.

In a terminal, harbour run opens the live panel. A run goes on when the panel is
closed. With --plain, or when a program reads the output, it prints lines.

The computer does not go to sleep on its own while a run is active or waits for its
turn. The display can still turn off, and closing the lid still causes sleep. A run
that does not pass because of that ends as interrupted. harbour awake off allows
sleep during runs.

harbour start sets up a service that starts when you sign in, and lists what it
added. A run does not need it. harbour stop removes all of that. It gives active
runs one minute to finish, or the time after --wait, such as 10m or 0s.

The times of a trigger are "every 6h", or the five fields of cron, such as
"0 2 * * *" for 02:00 every day. Without --schedule, the suggestion in the recipe
is accepted. Triggers need the background service. The options are:
  --zone Europe/Berlin  use this time zone, and not the one of the computer
  --missed skip         leave out times that passed during sleep. Without it,
                        one run makes up for all of them
  --most 4              start at most this many runs in an hour
  --only 3.13           run only these versions

Exit codes:
  0  passed
  1  a step failed
  2  the command or the recipe has a mistake
  3  the recipe asks for more than this computer allows, or the disk is too full
  4  the run went over its time, memory or disk limit
  5  Harbour or the virtual machine had a problem
  130  the run or the command was stopped, or the panel was closed before the run ended
`

// Exit codes. Scripts depend on them, so a number never changes its meaning.
const (
	exitPassed   = 0
	exitFailed   = 1
	exitMistake  = 2
	exitRefused  = 3
	exitExceeded = 4
	exitProblem  = 5
	exitCanceled = 130
)

var exitCodes = map[run.Status]int{
	run.Passed: exitPassed, run.Failed: exitFailed, run.Invalid: exitMistake, run.Refused: exitRefused,
	run.Exceeded: exitExceeded, run.Broken: exitProblem, run.Canceled: exitCanceled, run.Interrupted: exitCanceled,
}

func main() { os.Exit(command(os.Args[1:], os.Stdout, os.Stderr)) }

func command(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		if interactive(stdout) {
			return openPanel("", choice{}, source.Input{}, stdout, stderr)
		}
		fmt.Fprint(stderr, usage)
		return exitMistake
	}
	switch args[0] {
	case "run":
		return runCommand(args[1:], stdout, stderr)
	case "init":
		return initCommand(args[1:], stdout, stderr)
	case "check":
		return checkCommand(args[1:], stdout, stderr)
	case "connections":
		return connectionsCommand(args[1:], stdout, stderr)
	case "export":
		return exportCommand(args[1:], stdout, stderr)
	case "fetch":
		return fetchCommand(args[1:], stdout, stderr)
	case "lock":
		return lockCommand(args[1:], stdout, stderr)
	case "parts":
		return partsCommand(args[1:], stdout, stderr)
	case "show":
		return showCommand(args[1:], stdout, stderr)
	case "wait":
		return waitCommand(args[1:], stdout, stderr)
	case "cancel":
		return cancelCommand(args[1:], stdout, stderr)
	case "files":
		return filesCommand(args[1:], stdout, stderr)
	case "start":
		return startCommand(args[1:], stdout, stderr)
	case "stop":
		return stopCommand(args[1:], stdout, stderr)
	case "status":
		return statusCommand(args[1:], stdout, stderr)
	case "awake":
		return awakeCommand(args[1:], stdout, stderr)
	case "trigger":
		return triggerCommand(args[1:], stdout, stderr)
	case "service": // Used by the system, for the background service itself.
		return serviceCommand(stderr)
	case "version", "--version":
		fmt.Fprintln(stdout, "harbour", version)
		return exitPassed
	case "help", "--help", "-h":
		fmt.Fprint(stdout, usage)
		return exitPassed
	}
	fmt.Fprintf(stderr, "harbour: there is no command %q. Try: harbour help\n", args[0])
	return exitMistake
}

// argument reads the options and the one optional argument of a command.
func argument(flags *flag.FlagSet, args []string, stdout, stderr io.Writer) (name string, code int, ok bool) {
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	err := flags.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, usage)
		return "", exitPassed, false
	case err != nil:
		fmt.Fprintf(stderr, "harbour: %v. Try: harbour help\n", err)
		return "", exitMistake, false
	case flags.NArg() > 1:
		fmt.Fprintln(stderr, "harbour: this command takes one name, after the options. Try: harbour help")
		return "", exitMistake, false
	case flags.NArg() == 1:
		return flags.Arg(0), 0, true
	}
	return "", 0, true
}

func runCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	asJSON := flags.Bool("json", false, "")
	plain := flags.Bool("plain", false, "")
	background := flags.String("background", "", "") // Used by the panel.
	only := flags.String("only", "", "")
	failed := flags.Bool("failed", false, "")
	step := flags.String("step", "", "")
	all := flags.Bool("all", false, "")
	offline := flags.Bool("offline", false, "")
	staged := flags.Bool("staged", false, "")
	commit := flags.String("commit", "", "")
	trigger := flags.Int("trigger", 0, "") // Used by the background service.
	project, code, ok := argument(flags, args, stdout, stderr)
	if !ok {
		return code
	}
	if *failed && *only != "" {
		fmt.Fprintln(stderr, "harbour: --failed chooses the versions itself, so it cannot be used with --only")
		return exitMistake
	}
	input := source.Input{Staged: *staged, Commit: *commit}
	if *background == "" && !*asJSON && !*plain && input == (source.Input{}) && interactive(stdout) {
		if _, err := source.FindRoot(project, recipe.FileName); errors.Is(err, fs.ErrNotExist) {
			if code, ok := offer(project, os.Stdin, stdout, stderr); !ok {
				return code
			}
		}
	}
	if *background == "" && !*asJSON && !*plain && interactive(stdout) {
		// A mistake is easier to read as plain lines.
		if root, err := source.FindRoot(project, recipe.FileName); err == nil {
			read, err := prepare(root, input, *offline, stdout)
			var problems recipe.Problems
			switch {
			case errors.Is(err, context.Canceled):
				return exitCanceled
			case err == nil:
				if _, err = run.Pick(read, *only); err == nil && *failed {
					err = canRepeat(root, read)
				}
				if err == nil && *step != "" {
					err = run.HasStep(read, *step)
				}
				if err == nil {
					return openPanel(root, choice{*only, *step, *failed, *all, *offline}, input, stdout, stderr)
				}
			case errors.Is(err, source.ErrInput):
				fmt.Fprintln(stderr, "harbour:", err)
				return exitMistake
			case *offline:
				// The run says what is missing.
			case !errors.As(err, &problems):
				return problem(stderr, err)
			}
		}
	}
	ctx, release := stoppable()
	defer release()

	show := newPrinter(stdout, *asJSON)
	data, err := dataFolder()
	if err != nil {
		return show.problem(stderr, err)
	}
	sockets := filepath.Join(data, "sockets")
	if err := os.MkdirAll(sockets, 0o700); err != nil {
		return show.problem(stderr, err)
	}
	apple, err := engine.NewApple(sockets)
	if err != nil {
		return show.problem(stderr, err)
	}
	apple.Offline = *offline
	emit := show.event
	if *background != "" {
		emit = nil
	}
	result := run.Run(ctx, run.Options{ID: *background, Folder: project, Input: input, Only: *only, Failed: *failed, Step: *step, All: *all, Offline: *offline, Trigger: *trigger, Data: data, Version: version, Engine: apple, Emit: emit,
		Awake: func() (func(), error) { return keepAwake(data) }, Slept: awake.Slept})
	if *background == "" || result.Folder == "" && len(result.Versions) == 0 {
		show.result(result)
	}
	return exitCodes[result.Status]
}

// canRepeat tells whether a version failed the last time.
func canRepeat(project string, read *recipe.Recipe) error {
	data, err := dataFolder()
	if err == nil {
		_, _, err = run.FailedVersions(data, project, read)
	}
	return err
}

// prepare reads a recipe, and downloads its missing parts before the panel opens.
func prepare(project string, input source.Input, offline bool, stdout io.Writer) (*recipe.Recipe, error) {
	data, err := dataFolder()
	if err != nil {
		return nil, err
	}
	ctx, release := stoppable()
	defer release()
	return run.Prepare(ctx, project, data, input, offline, sayTo(stdout))
}

func sayTo(out io.Writer) func(string, ...any) {
	return func(format string, args ...any) { fmt.Fprintf(out, format+"\n", args...) }
}

// stoppable ends when a person or the system stops this program. The system
// sends another signal than a terminal, so the result can say which one it was.
func stoppable() (ctx context.Context, release func()) {
	ctx, end := context.WithCancelCause(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		select {
		case <-ctx.Done():
		case got := <-signals:
			// A second Ctrl+C ends Harbour at once. The machine then ends by itself,
			// and the next run removes it.
			signal.Stop(signals)
			if got == syscall.SIGTERM {
				end(run.ErrInterrupted)
			}
			by := run.ByKeyboard
			if got == syscall.SIGHUP {
				by = run.ByTerminal
			}
			end(run.Request{By: by, Time: time.Now().UTC()}.Canceled())
		}
	}()
	return ctx, func() {
		signal.Stop(signals)
		end(nil)
	}
}

func dataFolder() (string, error) {
	if name := os.Getenv("HARBOUR_DATA"); name != "" {
		return filepath.Abs(name)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "Harbour"), nil
}

type checkResult struct {
	Version  int             `json:"version"`
	Valid    bool            `json:"valid"`
	Error    string          `json:"error,omitempty"`
	Problems recipe.Problems `json:"problems,omitempty"`
	Checksum string          `json:"checksum,omitempty"`
	Plan     *recipe.Recipe  `json:"plan,omitempty"`
}

func checkCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("check", flag.ContinueOnError)
	asJSON := flags.Bool("json", false, "")
	plan := flags.Bool("plan", false, "")
	start, code, ok := argument(flags, args, stdout, stderr)
	if !ok {
		return code
	}
	checked := checkResult{Version: 1}
	project, err := source.FindRoot(start, recipe.FileName)
	var read *recipe.Recipe
	if err == nil {
		var data string
		if data, err = dataFolder(); err == nil {
			read, err = run.Load(project, data)
		}
	}
	switch {
	case errors.As(err, &checked.Problems):
	case err != nil:
		checked.Error = err.Error()
	default:
		checked.Valid, checked.Checksum = true, read.Checksum()
		if *plan {
			checked.Plan = read
		}
	}
	switch {
	case *asJSON:
		_ = json.NewEncoder(stdout).Encode(checked)
	case !checked.Valid:
		fmt.Fprintln(stderr, err)
	case *plan:
		encoder := json.NewEncoder(stdout)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "  ")
		_ = encoder.Encode(read)
	default:
		if len(read.Versions) == 0 {
			fmt.Fprintf(stdout, "The recipe is valid. It has %s and uses %s.\n", phrase.Count(len(read.Steps), "step"), strings.Join(append([]string{read.Image}, read.MoreImages...), " and "))
		} else {
			fmt.Fprintf(stdout, "The recipe is valid. It runs %s for each of %s:\n", phrase.Count(len(read.Steps), "step"), phrase.Count(len(read.Versions), "version"))
			for _, version := range read.Versions {
				fmt.Fprintf(stdout, "  %s, with %s\n", version.Name, strings.Join(append([]string{version.Image}, version.MoreImages...), " and "))
			}
		}
		shared := 0
		for _, step := range read.Steps {
			if step.Part != "" {
				shared++
			}
		}
		if shared > 0 {
			fmt.Fprintf(stdout, "%s from shared parts. To see them: harbour check --plan\n", phrase.Count(shared, "step"))
		}
		open := slices.DeleteFunc(read.Images(), func(name string) bool { return recipe.HasChecksum(read.Exact(name)) })
		if len(open) == 0 {
			fmt.Fprintln(stdout, "Every image is fixed by its checksum.")
		} else {
			fmt.Fprintf(stdout, "The content of %s can change later. To fix it: harbour lock\n", phrase.Count(len(open), "image"))
		}
		if read.Schedule != "" {
			fmt.Fprintf(stdout, "It suggests the schedule %q, which starts nothing by itself. To accept it: harbour trigger add\n", read.Schedule)
		}
		if most := min(read.Width(), read.Limits.CPUs); most > 1 {
			fmt.Fprintf(stdout, "Up to %d steps can run at the same time.\n", most)
		}
	}
	if !checked.Valid {
		return exitMistake
	}
	return exitPassed
}
