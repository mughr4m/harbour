// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"

	"github.com/mughr4m/harbour/internal/nearby"
)

// unpack writes a tar stream into a new folder and gives it to the user of the
// steps. It also makes this user, with a home folder.
func unpack(args []string, in io.Reader) error {
	if len(args) != 3 {
		return errors.New("usage: unpack <folder> <uid> <home>")
	}
	folder := args[0]
	uid, err := strconv.Atoi(args[1])
	if err != nil {
		return err
	}
	if err := addUser(uid, args[2]); err != nil {
		return err
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	if err := os.Chown(folder, uid, uid); err != nil {
		return err
	}
	return extract(folder, in, func(root *os.Root, name string) error { return root.Lchown(name, uid, uid) })
}

// extract writes the files below a folder and calls own for each of them.
func extract(folder string, in io.Reader, own func(root *os.Root, name string) error) error {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()

	near := nearby.In(root)
	defer near.Close()

	made := map[string]bool{".": true}
	var makeParents func(dir string) error
	makeParents = func(dir string) error {
		if made[dir] {
			return nil
		}
		if err := makeParents(path.Dir(dir)); err != nil {
			return err
		}
		above, err := near.At(path.Dir(dir))
		if err != nil {
			return err
		}
		if err := above.Mkdir(path.Base(dir), 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		made[dir] = true
		return own(above, path.Base(dir))
	}

	reader := tar.NewReader(in)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(header.Name)
		if !filepath.IsLocal(name) {
			return fmt.Errorf("the name %q leads outside the folder", header.Name)
		}
		if header.Typeflag == tar.TypeDir {
			if err := makeParents(name); err != nil {
				return err
			}
			continue
		}
		if err := makeParents(path.Dir(name)); err != nil {
			return err
		}
		at, err := near.At(path.Dir(name))
		if err != nil {
			return err
		}
		base := path.Base(name)
		switch header.Typeflag {
		case tar.TypeReg:
			err = writeFile(at, base, header, reader)
		case tar.TypeSymlink:
			err = at.Symlink(header.Linkname, base)
		default:
			err = fmt.Errorf("unexpected entry %q", name)
		}
		if err != nil {
			return err
		}
		if err := own(at, base); err != nil {
			return err
		}
	}
}

func writeFile(root *os.Root, name string, header *tar.Header, in io.Reader) error {
	mode := os.FileMode(0o644)
	if header.Mode&0o100 != 0 {
		mode = 0o755
	}
	file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, in); err != nil {
		file.Close()
		return err
	}
	if err := file.Chmod(mode); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return root.Chtimes(name, header.ModTime, header.ModTime)
}
