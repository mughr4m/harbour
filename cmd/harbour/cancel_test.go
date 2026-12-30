// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCancelAndWaitWithoutAnActiveRun(t *testing.T) {
	try := func(code int, want string, args ...string) {
		t.Helper()
		var out, errors bytes.Buffer
		got := command(args, &out, &errors)
		text := out.String()
		if code == exitMistake {
			text = errors.String()
		}
		if got != code || !strings.Contains(text, want) {
			t.Errorf("%v: code %d\nout: %s\nerrors: %s", args, got, &out, &errors)
		}
	}
	t.Setenv("HARBOUR_DATA", t.TempDir())
	try(exitMistake, "no run is active", "cancel")
	try(exitMistake, "no saved run", "wait")
	try(exitPassed, "No run is active.", "cancel", "--all")
	id := saveSet(t)
	try(exitMistake, "has already ended: failed", "cancel", id)
	try(exitPassed, "No run is active.", "cancel", "--all")
	try(exitMistake, "takes no number", "cancel", "--all", id)
	try(exitMistake, "is not the number of a run", "cancel", "../"+id)
	try(exitFailed, "1 of 2 versions did not pass", "wait")
	try(exitPassed, "Passed", "wait", id+"-01")
	try(exitFailed, `"status":"failed"`, "wait", "--json", id)
}
