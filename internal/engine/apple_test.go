// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

//go:build unix

package engine

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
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
