// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"
)

// A virtual machine has no network card, so programs inside it use a proxy on
// 127.0.0.1. The relay is that proxy's front door. The host opens connections
// into the relay's socket ahead of time and leaves them idle. When a program
// connects, the relay takes an idle connection, sends one start byte and copies
// data in both directions. All decisions are made by the gate on the host.
const (
	startByte     = 'S'
	maxIdle       = 64
	waitForHost   = 15 * time.Second
	halfCloseWait = 30 * time.Second
)

// relay can first do two things for the step that comes next, which saves two more
// starts of a program in the machine: end what earlier steps left behind, and
// remove old reports. Nothing listens until both are done.
func relay(args []string) error {
	flags := flag.NewFlagSet("relay", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	alone := flags.Bool("sweep", false, "")
	folder := flags.String("discard", "", "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	args = flags.Args()
	if len(args) < 2 || (*folder == "") != (len(args) == 2) {
		return errors.New("usage: relay [-sweep] [-discard <folder>] <socket> <address> [patterns]")
	}
	if *alone {
		if err := sweep(nil); err != nil {
			return err
		}
	}
	if *folder != "" {
		if err := discard(*folder, args[2:]); err != nil {
			return err
		}
	}
	socket, address := args[0], args[1]
	fromHost, err := listen(socket)
	if err != nil {
		return err
	}
	fromPrograms, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	fmt.Println("ready", killed())

	idle := make(chan net.Conn, maxIdle)
	go func() {
		for {
			conn, err := fromHost.Accept()
			if err != nil {
				return
			}
			select {
			case idle <- conn:
			default:
				conn.Close()
			}
		}
	}()
	for {
		program, err := fromPrograms.Accept()
		if err != nil {
			return err
		}
		go serve(program, idle)
	}
}

func serve(program net.Conn, idle <-chan net.Conn) {
	defer program.Close()
	deadline := time.After(waitForHost)
	for {
		select {
		case host := <-idle:
			if _, err := host.Write([]byte{startByte}); err != nil {
				host.Close()
				continue
			}
			join(program, host)
			return
		case <-deadline:
			return
		}
	}
}

// join copies in both directions. When one side ends, the other gets a short
// time to finish, because not every channel passes on a half-closed connection.
func join(a, b net.Conn) {
	defer a.Close()
	defer b.Close()
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if half, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite()
		}
		done <- struct{}{}
	}
	go pipe(a, b)
	go pipe(b, a)
	<-done
	select {
	case <-done:
	case <-time.After(halfCloseWait):
	}
}

// listen opens the socket for the host. Small images such as busybox do not have
// the folder /run.
func listen(socket string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(socket), 0o755); err != nil {
		return nil, err
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		listener.Close()
		return nil, err
	}
	return listener, nil
}
