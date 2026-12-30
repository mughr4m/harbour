// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mughr4m/harbour/internal/engine"
	"github.com/mughr4m/harbour/internal/junit"
	"github.com/mughr4m/harbour/internal/logsafe"
	"github.com/mughr4m/harbour/internal/phrase"
	"github.com/mughr4m/harbour/internal/pick"
	"github.com/mughr4m/harbour/internal/recipe"
)

// The most that one run may keep.
const (
	maxKeptFiles = 1000
	maxKeptBytes = 1 << 30
	maxReports   = 200 // For one step.
	maxLinks     = 1000
	maxFailures  = 50 // Failed tests in the result. The file of all tests has every one.
	maxNameBytes = 1000
)

// File is a file that a run kept. The checksum is calculated on the host.
type File struct {
	Path       string `json:"path"`
	Step       string `json:"step"`
	Bytes      int64  `json:"bytes"`
	SHA256     string `json:"sha256"`
	Executable bool   `json:"executable,omitempty"`

	// These can change after the run, so they are worked out when a result is read.
	Pinned  bool       `json:"pinned,omitempty"`
	Expires *time.Time `json:"expires,omitempty"`
	Removed bool       `json:"removed,omitempty"`
}

// Tests sums up the test reports.
type Tests struct {
	Passed   int          `json:"passed"`
	Failed   int          `json:"failed"`
	Skipped  int          `json:"skipped"`
	Failures []junit.Test `json:"failures,omitempty"`
}

func (t *Tests) add(tests []junit.Test) {
	for _, test := range tests {
		switch test.Outcome {
		case junit.Passed:
			t.Passed++
		case junit.Skipped:
			t.Skipped++
		case junit.Failed:
			t.Failed++
			if len(t.Failures) < maxFailures {
				t.Failures = append(t.Failures, test)
			}
		}
	}
}

// delivery is what a step handed over.
type delivery struct {
	step  recipe.Step
	names map[string]bool
	tests []junit.Test
}

// collect copies the kept files and the reports of a step out of the machine,
// for one step at a time.
func (r *runner) collect(ctx context.Context, machine engine.Machine, step recipe.Step, shared bool) (*delivery, error) {
	r.collecting.Lock()
	defer r.collecting.Unlock()
	if !shared {
		// Nothing may change the files while they are read. If other steps go
		// on, that is up to the project.
		if err := r.inside(ctx, machine, nil, "sweep"); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	from, to := io.Pipe()
	var problems strings.Builder
	ended := make(chan error, 1)
	go func() {
		code, err := machine.Exec(ctx, engine.Command{
			Args:   append([]string{engine.HelperPath, "collect", work}, slices.Concat(step.Keep, step.Reports)...),
			Stdout: to,
			Stderr: &limitedWriter{to: &problems, left: 4 << 10},
		})
		if err == nil && code != 0 {
			err = fmt.Errorf("the files could not be read: %s", logsafe.Plain(logsafe.Clean(strings.TrimSpace(problems.String()))))
		}
		to.CloseWithError(err) // Without an error, this is the end of the stream.
		ended <- err
	}()
	d := &delivery{step: step, names: map[string]bool{}}
	err := r.receive(d, from)
	if err != nil {
		cancel()
	}
	from.CloseWithError(errors.New("the stream is closed"))
	if sent := <-ended; err == nil && sent != nil {
		err = cause(ctx, sent)
	}
	if len(d.tests) > 0 {
		if r.result.Tests == nil {
			r.result.Tests = &Tests{}
		}
		r.result.Tests.add(d.tests)
		r.tests = append(r.tests, d.tests...)
	}
	return d, err
}

// receive reads the stream from the machine. Every part of it is untrusted.
func (r *runner) receive(d *delivery, in io.Reader) error {
	archive := tar.NewReader(in)
	reports := 0
	var links []string
	defer func() {
		if len(links) > 0 {
			r.log.say(d.step.Name, "Left out %d %s: %s", len(links), phrase.Plural(len(links), "link", "links"), some(links))
		}
	}()
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			_, _ = io.CopyN(io.Discard, in, 64<<10) // The padding at the end.
			return nil
		}
		if err != nil {
			return err
		}
		name := header.Name
		shown := logsafe.Plain(logsafe.Clean(name[:min(len(name), maxNameBytes)]))
		if problem := wrongName(name); problem != "" {
			return stop(Failed, "%q cannot keep %q: %s", d.step.Name, shown, problem)
		}
		covers := func(pattern string) bool { return pick.Match(pattern, name) }
		keep, report := slices.ContainsFunc(d.step.Keep, covers), slices.ContainsFunc(d.step.Reports, covers)
		if d.names[name] || !keep && !report {
			return fmt.Errorf("the virtual machine sent %q, which was not asked for", shown)
		}
		if header.Typeflag == tar.TypeSymlink {
			if links = append(links, shown); len(links) > maxLinks {
				return stop(Failed, "%q has more than %d links in the files to keep", d.step.Name, maxLinks)
			}
			continue
		}
		if header.Typeflag != tar.TypeReg {
			return fmt.Errorf("the virtual machine sent %q, which is not a file", shown)
		}
		d.names[name] = true
		if report {
			if reports++; reports > maxReports {
				return stop(Failed, "%q wrote more than %d test reports", d.step.Name, maxReports)
			}
			if header.Size > junit.MaxSize {
				return stop(Failed, "the test report %s is larger than %d MB", shown, junit.MaxSize>>20)
			}
		}
		if keep {
			r.keptFiles++
			r.keptBytes += header.Size
			if r.keptFiles > maxKeptFiles || r.keptBytes > maxKeptBytes || r.keptBytes < 0 {
				return stop(Failed, "the files to keep are more than %d files or %d MB. The limit was reached at %s", maxKeptFiles, maxKeptBytes>>20, shown)
			}
		}
		if err := r.store(d, header, archive, keep, report); err != nil {
			return err
		}
	}
}

// wrongName explains why a name is refused. Names are shown to people and used
// when files are copied out, so only plain ones are accepted.
func wrongName(name string) string {
	switch {
	case !filepath.IsLocal(name) || path.Clean(name) != name || strings.Contains(name, `\`):
		return "the name leads outside the project"
	case len(name) > maxNameBytes:
		return "the name is too long"
	case !utf8.ValidString(name) || logsafe.Clean(name) != name || strings.ContainsRune(name, '\t'):
		return "the name has control characters"
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(part, ".git") {
			return "a .git folder can start programs"
		}
		if len(part) > 255 {
			return "the name is too long"
		}
	}
	return ""
}

// store saves one file under its checksum. No name from the machine is ever
// used as a file name here.
func (r *runner) store(d *delivery, header *tar.Header, in io.Reader, keep, report bool) error {
	folder := filepath.Join(r.result.Folder, "files")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(folder, ".incoming-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	sum := sha256.New()
	if _, err := io.CopyN(io.MultiWriter(file, sum), in, header.Size); err != nil {
		return err
	}
	if report {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		tests, err := junit.Parse(file, r.common.secrets)
		if err != nil {
			return stop(Failed, "the test report %s could not be read: %v", header.Name, err)
		}
		if len(r.tests)+len(d.tests)+len(tests) > junit.MaxTests {
			return stop(Failed, "the test reports have more than %d tests", junit.MaxTests)
		}
		for i := range tests {
			tests[i].Step = d.step.Name
		}
		d.tests = append(d.tests, tests...)
	}
	if !keep {
		return nil
	}
	if err := file.Close(); err != nil {
		return err
	}
	kept := File{Path: header.Name, Step: d.step.Name, Bytes: header.Size, SHA256: hex.EncodeToString(sum.Sum(nil)), Executable: header.Mode&0o100 != 0}
	if err := os.Rename(file.Name(), filepath.Join(folder, kept.SHA256)); err != nil {
		return err
	}
	// A later step may keep a newer version of the same file.
	r.result.Files = slices.DeleteFunc(r.result.Files, func(f File) bool { return f.Path == kept.Path })
	r.result.Files = append(r.result.Files, kept)
	return nil
}

// judge decides whether a step passed, from its exit code and what it handed
// over.
func judge(step recipe.Step, code int, d *delivery) error {
	failed := 0
	if d != nil {
		for _, test := range d.tests {
			if test.Outcome == junit.Failed {
				failed++
			}
		}
	}
	tests := fmt.Sprintf("%d failed %s", failed, phrase.Plural(failed, "test", "tests"))
	switch {
	case code != 0 && failed > 0:
		return stop(Failed, "%q ended with exit code %d and %s", step.Name, code, tests)
	case code != 0:
		return stop(Failed, "%q ended with exit code %d", step.Name, code)
	case failed > 0:
		return stop(Failed, "%q ended without an error, but its report shows %s", step.Name, tests)
	case d == nil:
		return nil
	}
	for _, pattern := range step.Reports {
		if !d.has(pattern) {
			return stop(Failed, "%q did not write its test report %s", step.Name, pattern)
		}
	}
	if len(step.Reports) > 0 && len(d.tests) == 0 {
		return stop(Failed, "the test report of %q contains no tests", step.Name)
	}
	for _, pattern := range step.Keep {
		if !d.has(pattern) {
			return stop(Failed, "%q did not create %s, which the recipe keeps", step.Name, pattern)
		}
	}
	return nil
}

func (d *delivery) has(pattern string) bool {
	for name := range d.names {
		if pick.Match(pattern, name) {
			return true
		}
	}
	return false
}
