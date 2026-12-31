// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/mughr4m/harbour/internal/pick"
)

// collect writes the files that match the patterns to a tar stream. The host
// checks everything that it receives, so the limits are not repeated here.
func collect(args []string, out io.Writer) error {
	// Nothing may change the files while they are read.
	alone := len(args) > 0 && args[0] == "-sweep"
	if alone {
		args = args[1:]
	}
	if len(args) < 2 {
		return errors.New("usage: collect [-sweep] <folder> <patterns>")
	}
	if alone {
		if err := sweep(nil); err != nil {
			return err
		}
	}
	root, err := os.OpenRoot(args[0])
	if err != nil {
		return err
	}
	defer root.Close()
	archive := tar.NewWriter(out)
	err = find(root, args[1:], func(name string, entry fs.DirEntry) error {
		if entry.Type()&fs.ModeSymlink != 0 {
			return archive.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: name, Linkname: "-", Format: tar.FormatPAX})
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		return send(root, name, archive)
	})
	if err != nil {
		return err
	}
	return archive.Close()
}

func send(root *os.Root, name string, archive *tar.Writer) error {
	file, err := root.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%q changed while it was read", name)
	}
	header := &tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: int64(info.Mode().Perm()), Size: info.Size(), Format: tar.FormatPAX}
	if err := archive.WriteHeader(header); err != nil {
		return err
	}
	_, err = io.CopyN(archive, file, info.Size())
	return err
}

// discard removes files that match the patterns, so that an old report cannot
// pass for the report of the step that starts now.
func discard(folder string, patterns []string) error {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	var names []string
	err = find(root, patterns, func(name string, _ fs.DirEntry) error {
		names = append(names, name)
		return nil
	})
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := root.Remove(name); err != nil {
			return err
		}
	}
	return nil
}

// find calls found once for each matching name that is not a folder.
func find(root *os.Root, patterns []string, found func(name string, entry fs.DirEntry) error) error {
	seen := map[string]bool{}
	for _, pattern := range patterns {
		err := fs.WalkDir(root.FS(), pick.Start(pattern), func(name string, entry fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if entry.IsDir() || seen[name] || !pick.Match(pattern, name) {
				return nil
			}
			seen[name] = true
			return found(name, entry)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
