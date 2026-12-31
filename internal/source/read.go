// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package source

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"runtime"
	"sync"

	"github.com/mughr4m/harbour/internal/nearby"
)

const (
	maxReaders = 4        // More were not faster on a Mac with eight cores.
	groupSize  = 64       // Files that one reader takes at a time. They are often in the same folder.
	smallFile  = 64 << 10 // Larger files are not kept in memory.
	copyFrom   = 1 << 20  // The size of the pieces in which a copy is written.
)

// found is one name of the project, as it is on the disk.
type found struct {
	name   string
	gone   bool        // Git still lists a file that was deleted.
	kind   fs.FileMode // Its type.
	header *tar.Header // Of a file.
	small  bool        // The content is in the group.
	from   int         // Where the content starts.
	sum    [sha256.Size]byte
	target string // Of a link.
	err    error
}

// group is a part of the names, in their order.
type group struct {
	files   []found
	content []byte
	done    chan struct{}
}

// inOrder reads the files of a project with several readers and hands them to
// use one after another, in the order of their names. The number of groups limits
// the memory, however large the project is.
func inOrder(ctx context.Context, root *os.Root, names []string, use func(file *found, content []byte) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	readers := min(runtime.GOMAXPROCS(0), maxReaders, (len(names)+groupSize-1)/groupSize)
	free := make(chan *group, 2*readers)
	for range cap(free) {
		free <- &group{done: make(chan struct{}, 1)}
	}
	work, order := make(chan *group, cap(free)), make(chan *group, cap(free))
	var all sync.WaitGroup
	defer all.Wait()
	defer cancel()
	all.Go(func() {
		defer close(order)
		defer close(work)
		for at := 0; at < len(names); at += groupSize {
			select {
			case <-ctx.Done():
				return
			case g := <-free:
				g.files, g.content = g.files[:0], g.content[:0]
				for _, name := range names[at:min(at+groupSize, len(names))] {
					g.files = append(g.files, found{name: name})
				}
				work <- g
				order <- g
			}
		}
	})
	for range readers {
		all.Go(func() {
			near := nearby.In(root)
			defer near.Close()
			for g := range work {
				for i := range g.files {
					if ctx.Err() != nil {
						break
					}
					g.content = read(near, &g.files[i], g.content)
				}
				g.done <- struct{}{}
			}
		})
	}
	for g := range order {
		<-g.done
		if err := ctx.Err(); err != nil {
			return err
		}
		for i := range g.files {
			file := &g.files[i]
			if file.err != nil {
				return file.err
			}
			var content []byte
			if file.small {
				content = g.content[file.from : file.from+int(file.header.Size)]
			}
			if err := use(file, content); err != nil {
				return err
			}
		}
		free <- g
	}
	return ctx.Err()
}

// read looks at one name, and adds the content of a small file to the others.
func read(near *nearby.Folder, file *found, content []byte) []byte {
	base := path.Base(file.name)
	in, err := near.At(path.Dir(file.name))
	var info fs.FileInfo
	if err == nil {
		info, err = in.Lstat(base)
	}
	if errors.Is(err, fs.ErrNotExist) {
		file.gone = true
		return content
	}
	if err != nil {
		file.err = err
		return content
	}
	switch file.kind = info.Mode().Type(); file.kind {
	case fs.ModeSymlink:
		file.target, file.err = in.Readlink(base)
	case 0:
		content, file.err = file.content(in, base, content)
	}
	return content
}

func (file *found) content(in *os.Root, base string, content []byte) ([]byte, error) {
	open, err := in.Open(base)
	if err != nil {
		return content, err
	}
	defer open.Close()
	if file.header, err = describe(open, file.name); err != nil || file.header.Size > smallFile {
		return content, err
	}
	size := int(file.header.Size)
	file.small, file.from = true, len(content)
	content = append(content, make([]byte, size)...)
	if _, err := io.ReadFull(open, content[file.from:]); err != nil {
		return content, fmt.Errorf("%s changed while it was read: %w", file.name, err)
	}
	file.sum = sha256.Sum256(content[file.from:])
	return content, nil
}

// describe makes the entry of an open file.
func describe(open *os.File, name string) (*tar.Header, error) {
	info, err := open.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s changed while it was read", name)
	}
	mode := int64(0o644)
	if info.Mode()&0o100 != 0 {
		mode = 0o755
	}
	return &tar.Header{Name: name, Mode: mode, Size: info.Size(), ModTime: info.ModTime()}, nil
}
