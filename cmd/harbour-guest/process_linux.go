// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

// hold is the first process of the machine. It collects finished processes and
// ends after a fixed time, so a machine cannot outlive its run by much even if
// Harbour was killed on the host.
func hold(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: hold <seconds>")
	}
	seconds, err := strconv.Atoi(args[0])
	if err != nil || seconds <= 0 {
		return fmt.Errorf("invalid time %q", args[0])
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	children := make(chan os.Signal, 16)
	signal.Notify(children, syscall.SIGCHLD)
	end := time.After(time.Duration(seconds) * time.Second)
	for {
		select {
		case <-stop:
			return nil
		case <-end:
			return nil
		case <-children:
			for {
				pid, err := syscall.Wait4(-1, nil, syscall.WNOHANG, nil)
				if pid <= 0 || err != nil {
					break
				}
			}
		}
	}
}

// user gives the steps' user a home folder and a name, because some programs
// refuse to run for a user without them.
func user(args []string) error {
	if len(args) != 2 {
		return errors.New("usage: user <uid> <home>")
	}
	uid, err := strconv.Atoi(args[0])
	if err != nil {
		return err
	}
	home := args[1]
	if err := os.MkdirAll(home, 0o755); err != nil {
		return err
	}
	if err := os.Chown(home, uid, uid); err != nil {
		return err
	}
	for name, line := range map[string]string{
		"/etc/passwd": fmt.Sprintf("harbour:x:%d:%d::%s:/bin/sh\n", uid, uid, home),
		"/etc/group":  fmt.Sprintf("harbour:x:%d:\n", uid),
	} {
		present, err := os.ReadFile(name)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if hasID(string(present), args[0]) {
			continue
		}
		if len(present) > 0 && present[len(present)-1] != '\n' {
			line = "\n" + line
		}
		if err := os.WriteFile(name, append(present, line...), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// step replaces itself with the shell that runs one step. The shell stops at
// the first error, also inside a pipe where the shell supports it.
func step(args []string) error {
	if len(args) != 2 && len(args) != 3 {
		return errors.New("usage: step <folder> <script> [file for outputs]")
	}
	if err := os.Chdir(args[0]); err != nil {
		return fmt.Errorf("the folder of this step does not exist: %w", err)
	}
	script := args[1]
	// The engine puts the variables of the step behind those of the image, and
	// programs use the first one of a name.
	given, err := os.ReadFile("/proc/self/environ")
	if err != nil {
		return err
	}
	for name, value := range lastValues(string(given)) {
		if err := os.Setenv(name, value); err != nil {
			return err
		}
	}
	// Tools such as pip place programs here when they do not run as root.
	if home := os.Getenv("HOME"); home != "" {
		_ = os.Setenv("PATH", home+"/.local/bin:"+os.Getenv("PATH"))
	}
	if len(args) == 3 {
		if err := createOutput(args[2]); err != nil {
			return err
		}
	}
	if bash, err := exec.LookPath("bash"); err == nil {
		return syscall.Exec(bash, []string{"bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", script}, os.Environ())
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		return errors.New("the image has no shell")
	}
	options := "-e"
	if exec.Command(sh, "-c", "set -o pipefail").Run() == nil {
		script = "set -o pipefail\n" + script
	}
	return syscall.Exec(sh, []string{"sh", options, "-c", script}, os.Environ())
}

// sweep ends every process except the first one and itself, so a process that a
// step left behind cannot use the network access of the next step. With marks,
// it ends only the processes that have one of them.
func sweep(marks []string) error {
	self := os.Getpid()
	if len(marks) > 0 {
		return sweepMarked(self, marks)
	}
	for range 200 {
		pids, err := others(self)
		if err != nil {
			return err
		}
		if len(pids) == 0 {
			return nil
		}
		// The kernel sends this to every process except the first one and this
		// one in a single pass, so a process cannot escape by starting others.
		_ = syscall.Kill(-1, syscall.SIGKILL)
		time.Sleep(10 * time.Millisecond)
	}
	return errors.New("a process of the last step could not be stopped")
}

// sweepMarked tidies up after one step while others go on. A process can remove
// its mark, so this is no protection. The steps that run at the same time have
// the same network access, and before that changes, sweep ends everything.
func sweepMarked(self int, marks []string) error {
	ending := map[int]bool{}
	for range 200 {
		pids, err := others(self)
		if err != nil {
			return err
		}
		left := 0
		for _, pid := range pids {
			// The kernel lets only the same user read this. A process that ends
			// loses its variables before it closes its files.
			if !ending[pid] {
				environment, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
				if err != nil || !marked(string(environment), marks) {
					continue
				}
				ending[pid] = true
			}
			left++
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		if left == 0 {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

func others(self int) ([]int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var pids []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == 1 || pid == self {
			continue
		}
		// Kernel threads have no command line and cannot be ended. A finished
		// process that nobody collected yet can do nothing.
		stat, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil || inactive(string(stat)) {
			continue
		}
		pids = append(pids, pid)
	}
	return pids, nil
}
