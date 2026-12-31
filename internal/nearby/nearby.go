// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package nearby works with many files below one folder. An os.Root opens every
// part of a path again for each call, which takes most of the time when there are
// many small files. Files that follow each other are often in the same folder, so
// this package keeps the last one open.
package nearby

import "os"

// Folder finds the folders below a root. Only one goroutine may use it.
type Folder struct {
	root *os.Root
	name string
	last *os.Root
}

// In returns a Folder for a root, which stays open after Close.
func In(root *os.Root) *Folder { return &Folder{root: root} }

// At returns a folder below the root, with forward slashes in its name and "." for
// the root itself. It is opened through the root, so it cannot be outside. It
// stays open until the next call.
func (f *Folder) At(name string) (*os.Root, error) {
	if name == "." {
		return f.root, nil
	}
	if f.last != nil && f.name == name {
		return f.last, nil
	}
	f.Close()
	last, err := f.root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	f.name, f.last = name, last
	return last, nil
}

// Close closes the last folder.
func (f *Folder) Close() {
	if f.last != nil {
		f.last.Close()
		f.last = nil
	}
}
