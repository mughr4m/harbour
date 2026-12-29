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

func launch(folder string) (*background, error) {
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	reason, err := os.CreateTemp("", "harbour-*")
	if err != nil {
		return nil, err
	}
	_ = os.Remove(reason.Name()) // Both processes keep the open file.
	id, ended := run.NewID(time.Now()), make(chan struct{})
	command := exec.Command(program, "run", "--background", id, folder)
	command.Stdout, command.Stderr = reason, reason
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		reason.Close()
		return nil, err
	}
	go func() {
		_ = command.Wait()
		close(ended)
	}()
	return &background{panel.Launched{ID: id, Ended: ended}, command, reason}, nil
}

// explain prints why a run that has ended could not start.
func (b *background) explain(stdout io.Writer) int {
	if _, err := b.reason.Seek(0, io.SeekStart); err != nil {
		return exitProblem
	}
	if _, err := io.Copy(stdout, b.reason); err != nil {
		return exitProblem
	}
	if code := b.command.ProcessState.ExitCode(); code > 0 {
		return code
	}
	return exitProblem // Something ended the process.
}

// openPanel shows the panel, for a new run of a project or to look around.
func openPanel(project string, stdout, stderr io.Writer) int {
	data, err := dataFolder()
	if err != nil {
		fmt.Fprintln(stderr, "harbour:", err)
		return exitProblem
	}
	options := panel.Options{Data: data, Version: version, Launch: func(folder string) (*panel.Launched, error) {
		started, err := launch(folder)
		if err != nil {
			return nil, err
		}
		started.reason.Close()
		return &started.Launched, nil
	}}
	var first *background
	if project != "" {
		if first, err = launch(project); err != nil {
			fmt.Fprintln(stderr, "harbour:", err)
			return exitProblem
		}
		defer first.reason.Close()
		options.First = &first.Launched
	} else if here, err := source.FindRoot("", recipe.FileName); err == nil {
		options.Folder = here
	}
	last, err := panel.Open(options)
	if err != nil {
		fmt.Fprintln(stderr, "harbour: the panel ended:", err)
	}
	switch {
	case project == "" && err != nil:
		return exitProblem
	case project == "":
		return exitPassed
	case last != nil && last.Result != nil:
		newPrinter(stdout, false).result(last.Result)
		return exitCodes[last.Result.Status]
	case last != nil && last.State == run.Interrupted:
		fmt.Fprintln(stderr, "harbour: the run ended without a result")
		return exitProblem
	}
	select {
	case <-first.Ended:
		return first.explain(stdout)
	default:
	}
	fmt.Fprintf(stdout, "Run %s goes on in the background. To see it again: harbour\n", first.ID)
	return exitCanceled
}
