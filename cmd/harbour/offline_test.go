// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

//go:build darwin

package main

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// The system kills a program with these rules when it opens a connection or asks
// for the address of a site. The same is true for every program that it starts, except
// ps, which has special rights and cannot start in a sandbox. It opens no connection.
const noConnections = `(version 1)
(allow default)
(deny network-outbound (remote ip) (with send-signal SIGKILL))
(deny network-outbound (literal "/private/var/run/mDNSResponder") (with send-signal SIGKILL))
(allow process-exec (literal "/bin/ps") (with no-sandbox))`

// offline makes a function that runs a program without a network.
func offline(t *testing.T) func(name string, args ...string) (out string, code int, killed bool) {
	t.Helper()
	return func(name string, args ...string) (string, int, bool) {
		command := exec.CommandContext(t.Context(), "/usr/bin/sandbox-exec", append([]string{"-p", noConnections, name}, args...)...)
		out, err := command.CombinedOutput()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Fatal(err)
		}
		status, _ := command.ProcessState.Sys().(syscall.WaitStatus)
		return string(out), command.ProcessState.ExitCode(), status.Signaled()
	}
}

func buildHarbour(t *testing.T) string {
	t.Helper()
	program := filepath.Join(t.TempDir(), "harbour")
	if out, err := exec.Command("go", "build", "-o", program, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return program
}

// Commands that need no machine open no connection.
func TestCommandsOpenNoConnection(t *testing.T) {
	run := offline(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	// Without this, a rule that has no effect would look like a pass.
	for _, address := range []string{"http://" + listener.Addr().String(), "http://harbour.invalid"} {
		if out, _, killed := run("/usr/bin/curl", "-s", "-m", "5", address); !killed {
			t.Fatalf("the system does not stop a connection to %s: %s", address, out)
		}
	}

	program := buildHarbour(t)
	t.Setenv("HARBOUR_DATA", t.TempDir())
	saveSet(t)
	project := write(t, twoVersions)
	if err := os.WriteFile(filepath.Join(project, "go.mod"), []byte("module a\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"version"}, {"help"}, {"check", project}, {"check", "--plan", project}, {"parts", project}, {"init", "--print", project},
		{"show"}, {"show", "--log"}, {"show", "--json"}, {"files"}, {"status"}, {"wait"}, {"trigger"}, {"awake"}, {"connections", project}, {"connections", "--runs"}, {"export", filepath.Join(t.TempDir(), "all")},
	} {
		if out, code, killed := run(program, args...); killed || code < 0 || code == exitMistake {
			t.Errorf("harbour %s: exit code %d, killed %t\n%s", strings.Join(args, " "), code, killed, out)
		}
	}
}

func TestVMOfflineRun(t *testing.T) {
	if os.Getenv("HARBOUR_VM_TESTS") == "" {
		t.Skip("set HARBOUR_VM_TESTS=1 to start real virtual machines")
	}
	data, err := os.MkdirTemp("", "hb") // Short enough for the path of a socket.
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(data)
	t.Setenv("HARBOUR_DATA", data)
	run, program := offline(t), buildHarbour(t)
	project := write(t, `version: 1
image: alpine:3.22
limits: {memory: 512MB}
steps:
  - name: Test
    network: [example.com]
    run: |
      wget -q -T 5 -O /dev/null http://example.com 2>&1 && exit 1
      echo passed without a network
`)
	// This is the only step that may use the network.
	if out, err := exec.Command(program, "fetch", project).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	out, code, killed := run(program, "run", "--plain", "--offline", project)
	if killed || code != exitPassed || !strings.Contains(out, "passed without a network") || !strings.Contains(out, "this run is offline") {
		t.Errorf("exit code %d, killed %t\n%s", code, killed, out)
	}
	if out, code, killed := run(program, "show", "--json"); killed || code != exitPassed || !strings.Contains(out, `"offline":true`) {
		t.Errorf("exit code %d, killed %t\n%s", code, killed, out)
	}

	project = write(t, "version: 1\nimage: [harbour.invalid/one:1, harbour.invalid/two:2]\nsteps: [{run: ls}]\n")
	out, code, killed = run(program, "run", "--plain", "--offline", project)
	if killed || code != exitRefused || !strings.Contains(out, "harbour.invalid/one:1, the image harbour.invalid/two:2") {
		t.Errorf("exit code %d, killed %t\n%s", code, killed, out)
	}
}
