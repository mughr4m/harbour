// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package pick matches the names of files against the patterns of a recipe. The
// helper inside a machine uses it to find files, and the host uses it again to
// judge what arrived.
package pick

import (
	"errors"
	"path"
	"strings"
)

// anyFolders stands for any number of folders in a pattern.
const anyFolders = "**"

// maxAnyFolders keeps matching fast.
const maxAnyFolders = 2

// Check reports what is wrong with a pattern. A pattern is a path with forward
// slashes, in which "*" and "?" stand for parts of one name.
func Check(pattern string) error {
	clean := path.Clean(pattern)
	switch {
	case pattern == "":
		return errors.New("it is empty")
	case path.IsAbs(pattern), clean == "..", strings.HasPrefix(clean, "../"), strings.Contains(pattern, `\`):
		return errors.New("it leads outside the project")
	case strings.Count(pattern, anyFolders) > maxAnyFolders:
		return errors.New("it has \"**\" more than twice")
	}
	for part := range strings.SplitSeq(clean, "/") {
		if part != anyFolders && strings.Contains(part, anyFolders) {
			return errors.New("\"**\" must stand alone between slashes")
		}
		if _, err := path.Match(part, ""); err != nil {
			return errors.New("it has an open bracket")
		}
	}
	return nil
}

// Match reports whether a pattern covers a file. A pattern that covers a folder
// covers everything in it.
func Match(pattern, name string) bool {
	if pattern == "." {
		return true
	}
	return match(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func match(pattern, name []string) bool {
	for i, part := range pattern {
		if part == anyFolders {
			for skip := i; skip <= len(name); skip++ {
				if match(pattern[i+1:], name[skip:]) {
					return true
				}
			}
			return false
		}
		if i >= len(name) {
			return false
		}
		if ok, err := path.Match(part, name[i]); !ok || err != nil {
			return false
		}
	}
	return true
}

// Start returns the folder or file at which a search for a pattern can begin.
func Start(pattern string) string {
	parts := strings.Split(pattern, "/")
	for i, part := range parts {
		if strings.ContainsAny(part, "*?[") {
			return path.Join(append([]string{"."}, parts[:i]...)...)
		}
	}
	return pattern
}
