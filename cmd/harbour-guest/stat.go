// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"os"
	"slices"
	"strconv"
	"strings"
)

// killed returns how many programs the kernel has ended because the memory of
// the machine was full.
func killed() int {
	text, err := os.ReadFile("/proc/vmstat")
	if err != nil {
		return 0
	}
	return killedIn(string(text))
}

func killedIn(vmstat string) int {
	for line := range strings.Lines(vmstat) {
		if number, ok := strings.CutPrefix(line, "oom_kill "); ok {
			count, _ := strconv.Atoi(strings.TrimSpace(number))
			return count
		}
	}
	return 0
}

// inactive reports whether a line from /proc/<pid>/stat belongs to a finished
// process or a kernel thread. The process name is in parentheses and may itself
// contain spaces and parentheses, so the fields are read after the last one.
func inactive(stat string) bool {
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return false
	}
	fields := strings.Fields(stat[end+1:])
	if len(fields) < 2 {
		return false
	}
	state, parent := fields[0], fields[1]
	return state == "Z" || state == "X" || parent == "2"
}

// hasID reports whether a file such as /etc/passwd already names an ID, which
// is the third field of a line.
func hasID(text, id string) bool {
	for line := range strings.Lines(text) {
		if fields := strings.Split(strings.TrimSpace(line), ":"); len(fields) > 2 && fields[2] == id {
			return true
		}
	}
	return false
}

// marked reports whether a process has one of the variables. The text is from
// /proc/<pid>/environ, where a zero byte ends each variable.
func marked(environment string, marks []string) bool {
	for variable := range strings.SplitSeq(environment, "\x00") {
		if slices.Contains(marks, variable) {
			return true
		}
	}
	return false
}

// lastValues reads the variables of a process. The last one of a name counts.
func lastValues(environment string) map[string]string {
	values := map[string]string{}
	for variable := range strings.SplitSeq(environment, "\x00") {
		if name, value, found := strings.Cut(variable, "="); found && name != "" {
			values[name] = value
		}
	}
	return values
}
