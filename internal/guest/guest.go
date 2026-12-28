// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package guest holds the helper program that Harbour places in each virtual
// machine.
package guest

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

//go:embed bin
var files embed.FS

const name = "harbour-guest"

// Install writes the helper to a folder of its own and returns the folder. The
// folder's name depends on the content, so two versions never mix.
func Install(base string) (string, error) {
	program, err := files.ReadFile("bin/" + name + "-linux-" + runtime.GOARCH)
	if err != nil {
		return "", errors.New("this copy of Harbour was built without its helper program. Build it with \"make\"")
	}
	sum := sha256.Sum256(program)
	folder := filepath.Join(base, hex.EncodeToString(sum[:8]))
	target := filepath.Join(folder, name)
	if present, err := os.ReadFile(target); err == nil && bytes.Equal(present, program) {
		return folder, nil
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	temporary, err := os.CreateTemp(base, name+"-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(temporary.Name())
	if _, err := temporary.Write(program); err != nil {
		temporary.Close()
		return "", err
	}
	if err := temporary.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(temporary.Name(), 0o755); err != nil {
		return "", err
	}
	return folder, os.Rename(temporary.Name(), target)
}
