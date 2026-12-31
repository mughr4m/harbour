// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/mughr4m/harbour/internal/panel"
	"github.com/mughr4m/harbour/internal/recipe"
	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/source"
)

// interactive reports whether a person can see and use the panel. Programs that
// call Harbour get plain lines.
func interactive(stdout io.Writer) bool {
	out, ok := stdout.(*os.File)
	return ok && os.Getenv("TERM") != "dumb" && term.IsTerminal(out.Fd()) && term.IsTerminal(os.Stdin.Fd())
}

// background is a run in a process of its own, which goes on when the panel or
// the terminal is closed.
type background struct {
	panel.Launched
	command *exec.Cmd
	reason  *os.File // Its only output, which says why it could not start.
}

// choice says which versions and steps of a recipe run.
type choice struct {
	only, step  string
	failed, all bool
	offline     bool
}

func launch(folder string, chosen choice, input source.Input) (*background, error) {
	id, ended := run.NewID(time.Now()), make(chan struct{})
	command, reason, err := detach("run", "--background", id, "--only", chosen.only, "--step", chosen.step, fmt.Sprintf("--failed=%t", chosen.failed), fmt.Sprintf("--all=%t", chosen.all), fmt.Sprintf("--offline=%t", chosen.offline), "--commit", input.Commit, fmt.Sprintf("--staged=%t", input.Staged), folder)
	if err != nil {
		return nil, err
	}
	go func() {
		_ = command.Wait()
		close(ended)
	}()
	return &background{panel.Launched{ID: id, Ended: ended}, command, reason}, nil
}

// detach starts this program again in a session of its own. The file has all of
// its output.
func detach(args ...string) (*exec.Cmd, *os.File, error) {
	program, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	output, err := os.CreateTemp("", "harbour-*")
	if err != nil {
		return nil, nil, err
	}
	_ = os.Remove(output.Name()) // Both processes keep the open file.
	command := exec.Command(program, args...)
	command.Stdout, command.Stderr = output, output
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		output.Close()
		return nil, nil, err
	}
	return command, output, nil
}

// explain prints why a run that has ended could not start.
func (b *background) explain(stdout, stderr io.Writer) int {
	if _, err := b.reason.Seek(0, io.SeekStart); err != nil {
		return exitProblem
	}
	if _, err := io.Copy(stdout, b.reason); err != nil {
		return exitProblem
	}
	if code := b.command.ProcessState.ExitCode(); code > 0 {
		return code
	}
	fmt.Fprintln(stderr, "harbour: the run ended without a result") // Something ended the process.
	return exitProblem
}

// openPanel shows the panel, for a new run of a project or to look around.
func openPanel(project string, chosen choice, input source.Input, stdout, stderr io.Writer) int {
	data, err := dataFolder()
	if err != nil {
		fmt.Fprintln(stderr, "harbour:", err)
		return exitProblem
	}
	_, _ = run.Recover(data) // The panel also shows runs that have no result.
	options := panel.Options{Data: data, Launch: func(folder, only string, input source.Input) (*panel.Launched, error) {
		started, err := launch(folder, choice{only: only}, input)
		if err != nil {
			return nil, err
		}
		started.reason.Close()
		return &started.Launched, nil
	}}
	var first *background
	if project != "" {
		if first, err = launch(project, chosen, input); err != nil {
			fmt.Fprintln(stderr, "harbour:", err)
			return exitProblem
		}
		defer first.reason.Close()
		options.First = &first.Launched
	} else if here, err := source.FindRoot("", recipe.FileName); err == nil {
		options.Folder = here
	}
	if err := panel.Open(options); err != nil {
		fmt.Fprintln(stderr, "harbour: the panel ended:", err)
		if project == "" {
			return exitProblem
		}
	}
	if project == "" {
		return exitPassed
	}
	if !first.over(data) {
		fmt.Fprintf(stdout, "Run %s goes on in the background. To see it again: harbour\n", first.ID)
		return exitCanceled
	}
	if result, err := run.Find(data, first.ID); err == nil {
		newPrinter(stdout, false).result(result)
		return exitCodes[result.Status]
	}
	return first.explain(stdout, stderr)
}

// over reports whether the run has ended. Its process needs a moment after the
// last result.
func (b *background) over(data string) bool {
	if _, err := run.Find(data, b.ID); err == nil {
		select {
		case <-b.Ended:
		case <-time.After(5 * time.Second):
		}
		return true
	}
	select {
	case <-b.Ended:
		return true
	default:
		return false
	}
}
