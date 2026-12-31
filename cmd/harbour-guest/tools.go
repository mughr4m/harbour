// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"archive/tar"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/mughr4m/harbour/internal/nearby"
)

// toolFolders are the places where the official images install their tool.
var toolFolders = []string{"usr/local", "opt", "go"}

// pack writes the tool of an image as a tar stream, with the libraries of the
// system that it needs.
func pack(args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: pack <root folder>")
	}
	p := &packer{root: args[0], out: tar.NewWriter(out), sent: map[string]bool{}, links: map[[2]uint64]string{}}
	for _, folder := range toolFolders {
		err := filepath.WalkDir(filepath.Join(p.root, folder), func(file string, _ fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			name, err := filepath.Rel(p.root, file)
			if err != nil {
				return err
			}
			return p.send(name)
		})
		if err != nil {
			return err
		}
	}
	if err := p.libraries(); err != nil {
		return err
	}
	return p.out.Close()
}

type packer struct {
	root   string
	out    *tar.Writer
	sent   map[string]bool
	links  map[[2]uint64]string // The first name of a file that has several.
	needed []string             // Names of libraries, some of them more than once.
}

func (p *packer) send(name string) error {
	if p.sent[name] {
		return nil
	}
	p.sent[name] = true
	file := filepath.Join(p.root, name)
	info, err := os.Lstat(file)
	if err != nil {
		return err
	}
	target := ""
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		if target, err = os.Readlink(file); err != nil {
			return err
		}
	case !info.IsDir() && !info.Mode().IsRegular():
		return nil
	}
	header, err := tar.FileInfoHeader(info, target)
	if err != nil {
		return err
	}
	header.Name, header.Uname, header.Gname = name, "", ""
	if !info.Mode().IsRegular() {
		return p.out.WriteHeader(header)
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Nlink > 1 {
		id := [2]uint64{uint64(stat.Dev), stat.Ino}
		if first := p.links[id]; first != "" {
			header.Typeflag, header.Linkname, header.Size = tar.TypeLink, first, 0
			return p.out.WriteHeader(header)
		}
		p.links[id] = name
	}
	if err := p.out.WriteHeader(header); err != nil {
		return err
	}
	in, err := os.Open(file)
	if err != nil {
		return err
	}
	defer in.Close()
	if info.Mode()&0o111 != 0 || strings.Contains(path.Base(name), ".so") {
		// Scripts and damaged files need no library.
		if program, err := elf.NewFile(in); err == nil {
			names, _ := program.ImportedLibraries()
			p.needed = append(p.needed, names...)
		}
	}
	_, err = io.Copy(p.out, io.NewSectionReader(in, 0, info.Size()))
	return err
}

// libraries sends what the programs need from the system, and what those
// libraries need themselves.
func (p *packer) libraries() error {
	folders, err := filepath.Glob(filepath.Join(p.root, "usr/lib/*-linux-gnu"))
	if err != nil {
		return err
	}
	for len(p.needed) > 0 {
		library := p.needed[0]
		p.needed = p.needed[1:]
		for _, folder := range folders {
			// The usual name is a link to the file with the full version.
			for name := library; name != "" && path.Base(name) == name; {
				file := filepath.Join(folder, name)
				if _, err := os.Lstat(file); err != nil {
					break // It is a part of the tool, and has been sent.
				}
				place, err := filepath.Rel(p.root, file)
				if err != nil {
					return err
				}
				if err := p.send(place); err != nil {
					return err
				}
				name, _ = os.Readlink(file)
			}
		}
	}
	return nil
}

// add puts a packed tool into this machine. A file that is already there stays.
func add(args []string, in io.Reader) error {
	if len(args) != 1 {
		return errors.New("usage: add <root folder>")
	}
	if err := merge(args[0], in, (*os.Root).Lchown); err != nil {
		return err
	}
	// Without this, programs do not find libraries in new places.
	if out, err := exec.Command("/sbin/ldconfig").CombinedOutput(); err != nil {
		return fmt.Errorf("ldconfig: %w: %s", err, out)
	}
	return nil
}

func merge(folder string, in io.Reader, own func(root *os.Root, name string, uid, gid int) error) error {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	near := nearby.In(root)
	defer near.Close()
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
		at, err := near.At(path.Dir(name))
		if errors.Is(err, fs.ErrNotExist) {
			if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
				return err
			}
			at, err = near.At(path.Dir(name))
		}
		if err != nil {
			return err
		}
		base := path.Base(name)
		if _, err := at.Lstat(base); err == nil {
			continue
		}
		switch header.Typeflag {
		case tar.TypeDir:
			err = at.Mkdir(base, 0o755)
		case tar.TypeReg:
			err = writeFile(at, base, header, reader)
		case tar.TypeSymlink:
			err = at.Symlink(header.Linkname, base)
		case tar.TypeLink:
			err = root.Link(header.Linkname, name)
		default:
			err = fmt.Errorf("unexpected entry %q", name)
		}
		if err != nil {
			return err
		}
		if err := own(at, base, header.Uid, header.Gid); err != nil {
			return err
		}
		if header.Typeflag == tar.TypeDir || header.Typeflag == tar.TypeReg {
			// After the change of the owner, which removes some of these bits.
			if err := at.Chmod(base, header.FileInfo().Mode()&(fs.ModePerm|fs.ModeSticky|fs.ModeSetgid|fs.ModeSetuid)); err != nil {
				return err
			}
		}
	}
}
