// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package awake

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test program plays both parts: the one that Hold starts, and a run that
// holds a block until it is killed.
func TestMain(m *testing.M) {
	switch os.Getenv("AWAKE_TEST") {
	case "hold":
		Wait()
		return
	case "run":
		program, _ := os.Executable()
		os.Setenv("AWAKE_TEST", "hold")
		if _, err := Hold(program); err != nil {
			fmt.Println(err)
			return
		}
		fmt.Println("ready")
		select {}
	}
	os.Exit(m.Run())
}

// blocks returns the sleep blocks of the system that the test program caused.
func blocks(t *testing.T) (found []string) {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/usr/bin/pmset", "-g", "assertions").Output()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(out), "\n")
	for i, line := range lines {
		if i > 0 && strings.Contains(line, program) {
			found = append(found, lines[i-1]+line)
		}
	}
	return found
}

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !check(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not in time: %s", what)
		}
	}
}

func needsMac(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS has a block for sleep so far")
	}
}

func TestHold(t *testing.T) {
	needsMac(t)
	t.Setenv("AWAKE_TEST", "hold")
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	release, err := Hold(program)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	eventually(t, "the system lists the block", func() bool { return len(blocks(t)) == 1 })
	if block := blocks(t)[0]; !strings.Contains(block, "PreventUserIdleSystemSleep") || strings.Contains(block, "Display") {
		t.Errorf("a different block: %s", block)
	}
	release()
	release() // Twice does no harm.
	eventually(t, "the block is gone", func() bool { return len(blocks(t)) == 0 })
}

// A killed run cannot clean up, and the block still ends.
func TestKilledHolder(t *testing.T) {
	needsMac(t)
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := exec.Command(program)
	run.Env = append(os.Environ(), "AWAKE_TEST=run")
	out, err := run.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	if line != "ready\n" {
		t.Fatalf("the run said %q", line)
	}
	eventually(t, "the system lists the block", func() bool { return len(blocks(t)) == 1 })
	if err := run.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = run.Wait()
	eventually(t, "the block is gone", func() bool { return len(blocks(t)) == 0 })
}

func TestMissingProgram(t *testing.T) {
	needsMac(t)
	release, err := Hold("/nowhere/harbour")
	if err == nil {
		release() // The system's tool ends by itself.
	}
}

func TestSlept(t *testing.T) {
	needsMac(t)
	if Slept(time.Now()) {
		t.Error("the computer has not slept since now")
	}
	out, err := exec.Command("/usr/sbin/sysctl", "-n", "kern.sleeptime").Output()
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(out)) // { sec = 1798713796, usec = 995883 } ...
	last, err := strconv.ParseInt(strings.TrimSuffix(fields[3], ","), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if last > 0 && !Slept(time.Unix(last-1, 0)) {
		t.Error("the last sleep was not noticed")
	}
}
