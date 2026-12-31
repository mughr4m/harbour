// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package engine hides the program that runs virtual machines, so it can be
// replaced.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// Engine starts virtual machines.
type Engine interface {
	// Prepare checks that the engine works and starts its service if needed.
	Prepare(ctx context.Context) error
	// Capacity returns what this computer has.
	Capacity(ctx context.Context) (Capacity, error)
	// Room returns what is free now. It is called often, so it must be quick.
	Room(ctx context.Context) (Room, error)
	// Image describes an image that is on this computer. The error is ErrNoImage if
	// it is not. If it has no part for this processor, the error is also a
	// ProcessorError. A name with a checksum stands for exactly this content.
	Image(ctx context.Context, name string) (Image, error)
	// Download gets an image from the internet.
	Download(ctx context.Context, name string) error
	// Start starts a machine without a network card.
	Start(ctx context.Context, spec Spec) (Machine, error)
	// Clean removes the machines of runs that have ended, with everything that
	// belongs to them. It leaves the machines of other programs alone.
	Clean(ctx context.Context, alive func(run string) bool) (removed int, err error)
}

// ErrNoImage means that an image has to be downloaded first.
var ErrNoImage = errors.New("the image is not on this computer")

// Image is what the engine knows about an image.
type Image struct {
	Checksum  string            // Of the whole image, which can be for several processors.
	Part      string            // The checksum of the part for this computer.
	Processor string            // The type that this part is for, such as arm64.
	Env       map[string]string // The variables of every program in it.
}

// Has reports whether a checksum belongs to the image. A name can contain the
// checksum of the whole image or of one part.
func (i Image) Has(checksum string) bool {
	return checksum != "" && (checksum == i.Checksum || checksum == i.Part)
}

// ProcessorError means that an image has no part for this computer.
type ProcessorError struct {
	Image  string
	Needed string
	Has    []string
}

func (p *ProcessorError) Error() string {
	text := fmt.Sprintf("the image %s does not support the processor of this computer, which is %s", p.Image, p.Needed)
	if len(p.Has) > 0 {
		text += ". It supports " + strings.Join(p.Has, ", ")
	}
	return text
}

// Capacity is the size of the computer.
type Capacity struct {
	CPUs   int
	Memory int64
}

// Room is what this computer has left.
type Room struct {
	Disk      int64 // Free bytes where the machines and the results are.
	LowMemory bool  // The system itself says that it is short of memory.
}

// Spec describes a machine.
type Spec struct {
	ID     string
	Image  string
	CPUs   int
	Memory int64
	Time   time.Duration // The machine ends itself after this time.
	Helper string        // Folder with the helper program.
	Doors  int           // Channels to relays, one for each step that runs at the same time.
}

// Machine is one running virtual machine.
type Machine interface {
	// Exec runs a command and returns its exit code. An error means that the
	// command's result is unknown.
	Exec(ctx context.Context, command Command) (code int, err error)
	// Dial connects to a relay inside the machine. The first door is 0.
	Dial(ctx context.Context, door int) (net.Conn, error)
	// Disk returns the bytes that the machine's disk uses on this computer.
	Disk() (int64, error)
	// Destroy removes the machine and its disk.
	Destroy(ctx context.Context) error
}

// Command is a program to run in a machine.
type Command struct {
	Args   []string
	User   int
	Env    map[string]string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// HelperPath is the helper's place inside a machine.
const HelperPath = "/harbour/harbour-guest"

// RelayPath is the place of a relay's socket inside a machine.
func RelayPath(door int) string { return fmt.Sprintf("/run/harbour-%d.sock", door) }
