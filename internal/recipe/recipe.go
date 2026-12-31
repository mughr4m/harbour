// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package recipe reads harbour.yml. A recipe is untrusted input that is read
// outside the virtual machine, so its size is limited and every unknown or
// unusual part is an error.
package recipe

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// FileName is the recipe's name in the root folder of a project.
const FileName = "harbour.yml"

// Format is the only version of the recipe format that this program reads.
const Format = 1

// Recipe is the resolved form: every default is filled in, and the runner uses
// nothing else.
type Recipe struct {
	Version int    `json:"version"`
	Name    string `json:"name,omitempty"`
	Image   string `json:"image,omitempty"`

	// MoreImages are the images of the other tools. Only their tools are used, and
	// Image gives the rest of the system.
	MoreImages []string `json:"more_images,omitempty"`

	// Locked holds the checksums from the lock file, by the name of the image.
	Locked map[string]string `json:"locked,omitempty"`

	Limits  Limits `json:"limits"`
	History bool   `json:"history,omitempty"` // Copy the Git history as well.
	Steps   []Step `json:"steps"`

	// Schedule is only a suggestion. Nothing starts until the owner accepts it.
	Schedule string `json:"schedule,omitempty"`

	// Versions are the combinations to run the steps with. Each one has its own
	// image. A recipe without lists has none, and an image instead.
	Versions []Version `json:"versions,omitempty"`
	FailFast bool      `json:"fail_fast,omitempty"` // After a failure, no waiting version starts.
}

// Limits are the most that one run may use.
type Limits struct {
	CPUs   int           `json:"cpus"`
	Memory int64         `json:"memory_bytes"`
	Disk   int64         `json:"disk_bytes"`
	Time   time.Duration `json:"time_ns"`
}

// DefaultLimits apply when a recipe does not set its own.
var DefaultLimits = Limits{CPUs: 4, Memory: 4 << 30, Disk: 10 << 30, Time: 30 * time.Minute}

// Step is one command.
type Step struct {
	Name    string            `json:"name"`
	Run     string            `json:"run"`
	Dir     string            `json:"dir"`
	Network []Site            `json:"network"`
	Env     map[string]string `json:"env"`
	Root    bool              `json:"root"`
	Time    time.Duration     `json:"time_ns,omitempty"`
	Needs   []string          `json:"needs"`                 // The steps above it that must pass first.
	Named   bool              `json:"named_needs,omitempty"` // The recipe itself lists what the step needs.
	If      *Condition        `json:"if,omitempty"`
	Outputs []Output          `json:"outputs,omitempty"`
	Values  map[string]Value  `json:"values,omitempty"` // Variables with the output of an earlier step.
	Part    string            `json:"part,omitempty"`   // The file of the part that it comes from.

	// Keep and Reports are patterns, relative to the project's root folder.
	Keep    []string `json:"keep,omitempty"`
	Reports []string `json:"reports,omitempty"`
}

// Condition says when a step runs. All parts of it must be true.
type Condition struct {
	Changed []string `json:"changed,omitempty"` // Patterns of files. One of them has changed since the step passed.
	Branch  []string `json:"branch,omitempty"`  // Patterns of names.
}

// Site is an internet address that a step may reach. A host that starts with
// "*." covers every name below it. Port 0 stands for the usual ports 80 and 443.
type Site struct {
	Host string `json:"host"`
	Port int    `json:"port,omitempty"`
}

func (s Site) String() string {
	if s.Port == 0 {
		return s.Host
	}
	return fmt.Sprintf("%s:%d", s.Host, s.Port)
}

// Allows reports whether the site covers a host and port.
func (s Site) Allows(host string, port int) bool {
	if s.Port == 0 && port != 80 && port != 443 || s.Port != 0 && s.Port != port {
		return false
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if below, ok := strings.CutPrefix(s.Host, "*"); ok {
		return len(host) > len(below) && strings.HasSuffix(host, below)
	}
	return host == s.Host
}

// Checksum identifies the resolved form. The same recipe always gives the same
// value.
func (r *Recipe) Checksum() string {
	data, err := json.Marshal(r)
	if err != nil {
		panic(err) // The form holds only plain values.
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Problem is one mistake in a recipe.
type Problem struct {
	File    string `json:"file,omitempty"` // The file of a part. Empty for the recipe.
	Code    string `json:"code"`
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Message string `json:"message"`
	Fix     string `json:"fix,omitempty"`
}

func (p Problem) String() string {
	text := fmt.Sprintf("%s:%d:%d: %s [%s]", cmp.Or(p.File, FileName), p.Line, p.Column, p.Message, p.Code)
	if p.Fix != "" {
		text += "\n    " + p.Fix
	}
	return text
}

// Missing means that a recipe has no mistake so far, but uses parts that have to
// be downloaded.
type Missing struct {
	Parts    []Origin
	Problems Problems
}

func (m *Missing) Error() string { return m.Problems.Error() }

// Unwrap lets a caller treat it like any other problem.
func (m *Missing) Unwrap() error { return m.Problems }

// Problems is every mistake found in one reading.
type Problems []Problem

func (p Problems) Error() string {
	lines := make([]string, len(p))
	for i, problem := range p {
		lines[i] = problem.String()
	}
	return strings.Join(lines, "\n")
}
