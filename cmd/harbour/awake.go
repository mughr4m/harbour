// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/mughr4m/harbour/internal/awake"
	"github.com/mughr4m/harbour/internal/run"
)

const settingsFile = "settings.json"

// settings are the choices of the owner for all projects.
type settings struct {
	Version    int  `json:"version"`
	AllowSleep bool `json:"allow_sleep"` // Even while a run is active.
}

func readSettings(data string) (settings, error) {
	found := settings{Version: 1}
	text, err := os.ReadFile(filepath.Join(data, settingsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return found, nil
	}
	if err == nil {
		err = json.Unmarshal(text, &found)
	}
	if err != nil {
		return found, fmt.Errorf("the settings in %s cannot be read: %w", filepath.Join(data, settingsFile), err)
	}
	return found, nil
}

// awakeCommand shows or changes whether runs keep the computer awake.
func awakeCommand(args []string, stdout, stderr io.Writer) int {
	choice, code, ok := argument(flag.NewFlagSet("awake", flag.ContinueOnError), args, stdout, stderr)
	if !ok {
		return code
	}
	data, err := dataFolder()
	if err != nil {
		return problem(stderr, err)
	}
	found, err := readSettings(data)
	switch choice {
	case "hold": // Used by runs. It is the program that keeps the computer awake.
		awake.Wait()
		return exitPassed
	case "":
		if err != nil {
			return problem(stderr, err)
		}
	case "on", "off":
		// This also replaces a damaged file.
		found = settings{Version: 1, AllowSleep: choice == "off"}
		if err := os.MkdirAll(data, 0o700); err != nil {
			return problem(stderr, err)
		}
		if err := run.WriteJSON(filepath.Join(data, settingsFile), found); err != nil {
			return problem(stderr, err)
		}
	default:
		fmt.Fprintf(stderr, "harbour: %q is not a choice. Use: harbour awake on, or harbour awake off\n", choice)
		return exitMistake
	}
	if found.AllowSleep {
		fmt.Fprintln(stdout, "The computer can go to sleep during a run. To keep it awake: harbour awake on")
	} else {
		fmt.Fprintln(stdout, "The computer stays awake while a run is active or waits for its turn. The display can turn off.\nTo change this: harbour awake off")
	}
	if choice != "" {
		fmt.Fprintln(stdout, "This applies to all runs that start from now on.")
	}
	return exitPassed
}

// keepAwake blocks sleep for a run, unless the owner does not want that.
func keepAwake(data string) (release func(), err error) {
	found, err := readSettings(data)
	if err != nil || found.AllowSleep {
		return func() {}, err
	}
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return awake.Hold(program, "awake", "hold")
}
