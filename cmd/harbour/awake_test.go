// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAwakeSetting(t *testing.T) {
	data := filepath.Join(t.TempDir(), "new")
	t.Setenv("HARBOUR_DATA", data)
	for _, test := range []struct {
		args  []string
		code  int
		says  string
		sleep bool
	}{
		{[]string{"awake"}, exitPassed, "stays awake", false},
		{[]string{"awake", "off"}, exitPassed, "can go to sleep", true},
		{[]string{"awake"}, exitPassed, "can go to sleep", true},
		{[]string{"awake", "maybe"}, exitMistake, "not a choice", true},
		{[]string{"awake", "on"}, exitPassed, "stays awake", false},
	} {
		var out, errors bytes.Buffer
		if code := command(test.args, &out, &errors); code != test.code || !strings.Contains(out.String()+errors.String(), test.says) {
			t.Errorf("%v: code %d\n%s%s", test.args, code, &out, &errors)
		}
		if found, err := readSettings(data); err != nil || found.AllowSleep != test.sleep {
			t.Errorf("%v: %+v, %v", test.args, found, err)
		}
	}

	// With the option turned off, no program is started at all.
	command([]string{"awake", "off"}, &bytes.Buffer{}, &bytes.Buffer{})
	t.Setenv("PATH", "")
	release, err := keepAwake(data)
	if err != nil {
		t.Fatal(err)
	}
	release()

	// Nobody knows what a damaged file said, so sleep is not blocked, and the
	// command repairs it.
	if err := os.WriteFile(filepath.Join(data, settingsFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := keepAwake(data); err == nil {
		t.Error("the damaged settings were not reported")
	}
	if code := command([]string{"awake", "on"}, &bytes.Buffer{}, &bytes.Buffer{}); code != exitPassed {
		t.Errorf("the settings were not repaired: %d", code)
	}
}

// A run starts its own program to keep the computer awake. In a test this is the
// test program, which must then not run the tests again.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "awake" && os.Args[2] == "hold" {
		os.Exit(command(os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}
