// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

//go:build unix

package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestOnlyOwnStartsAreEnded(t *testing.T) {
	a := &Apple{program: "/opt/container", sockets: "/Users/a/My Data/sockets"}
	const start = "/opt/container run --detach --rm --name harbour-20260101-000000-abcdef-01 --cpus 4 "
	for command, want := range map[string]string{
		start + "--label harbour.home=/Users/a/My Data/sockets --label harbour.process=1 image":                                 "20260101-000000-abcdef-01",
		start + "--label harbour.home=/Users/a/My Data/sockets2 --label harbour.process=1 image":                                "",
		start + "--label harbour.process=1 image":                                                                               "",
		"/opt/container run --detach --rm --name other --label harbour.home=/Users/a/My Data/sockets --label x=1":               "",
		"vi " + start + "--label harbour.home=/Users/a/My Data/sockets --label x=1":                                             "",
		"/opt/container exec harbour-20260101-000000-abcdef-01 --label harbour.home=/Users/a/My Data/sockets --label process=1": "",
	} {
		if id, mine := a.starts(command); id != want || mine != (want != "") {
			t.Errorf("%s: %q %v", command, id, mine)
		}
	}
}

func TestChannelsOfEndedRuns(t *testing.T) {
	a := &Apple{sockets: t.TempDir()}
	for _, name := range []string{"alive-0.sock", "alive-1.sock", "ended-0.sock", "ended-12.sock", "note-1.txt", "x.sock"} {
		if err := os.WriteFile(filepath.Join(a.sockets, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.closeChannels(func(id string) bool { return id == "alive" }); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(a.sockets)
	var left []string
	for _, entry := range entries {
		left = append(left, entry.Name())
	}
	if want := []string{"alive-0.sock", "alive-1.sock", "note-1.txt", "x.sock"}; !slices.Equal(left, want) {
		t.Errorf("left: %v", left)
	}
	if err := (&Apple{sockets: filepath.Join(a.sockets, "none")}).closeChannels(nil); err != nil {
		t.Error(err)
	}
}

// A start that is canceled must finish, because the engine would go on without it.
func TestCanceledStartFinishes(t *testing.T) {
	folder := t.TempDir()
	program := filepath.Join(folder, "container")
	script := "#!/bin/sh\necho begun > " + folder + "/begun\nsleep 1\necho created > " + folder + "/created\n"
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	a := &Apple{program: program, sockets: folder}
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		for {
			if _, err := os.Stat(filepath.Join(folder, "begun")); err == nil || t.Context().Err() != nil {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if err := a.create(ctx, "run"); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
	if _, err := os.Stat(filepath.Join(folder, "created")); err != nil {
		t.Errorf("the start was cut off: %v", err)
	}
	if err := os.Remove(filepath.Join(folder, "created")); err != nil {
		t.Fatal(err)
	}
	if err := a.create(ctx, "run"); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
	if _, err := os.Stat(filepath.Join(folder, "created")); err == nil {
		t.Error("a machine was started after the cancel")
	}
}
