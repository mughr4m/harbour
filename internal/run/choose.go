// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mughr4m/harbour/internal/pick"
	"github.com/mughr4m/harbour/internal/recipe"
)

// choose fills in the results of all steps, and gives a reason to each one that
// this run leaves out. It reports whether any step is left to run.
func (r *runner) choose() (any bool, err error) {
	steps := r.recipe.Steps
	r.result.Steps = make([]StepResult, len(steps))
	for i, step := range steps {
		r.result.Steps[i] = StepResult{Name: step.Name, Status: Skipped}
	}
	order := r.recipe.Order()
	switch {
	case r.Step != "":
		wanted := needed(order, slices.IndexFunc(steps, func(step recipe.Step) bool { return step.Name == r.Step }))
		for i := range steps {
			if !wanted[i] {
				r.result.Steps[i].Reason = fmt.Sprintf("%q does not need it", r.Step)
			}
		}
	default:
		if err := r.conditions(); err != nil {
			return false, err
		}
		// The files of a step do not show whether a value from an earlier step is
		// the same, so it only counts as unchanged together with that step.
		for i := range steps {
			if result := &r.result.Steps[i]; result.Since != "" && slices.ContainsFunc(r.sources(i), func(at int) bool { return r.result.Steps[at].Since == "" }) {
				result.Reason, result.Since = "", ""
			}
		}
		// A step that runs gets everything that it names. Needs only point to
		// steps above, so one pass from the end is enough.
		for i := len(steps) - 1; i >= 0; i-- {
			if r.leftOut(i) {
				continue
			}
			before := r.sources(i)
			if steps[i].Named {
				before = append(before, order[i]...)
			}
			for _, at := range before {
				r.result.Steps[at].Reason, r.result.Steps[at].Since = "", ""
			}
		}
	}
	for i := range steps {
		if r.leftOut(i) {
			r.log.end(r.result.Steps[i])
		} else {
			any = true
		}
	}
	return any, nil
}

// sources lists the steps whose outputs a step gets.
func (r *runner) sources(at int) (from []int) {
	for _, value := range r.recipe.Steps[at].Values {
		from = append(from, slices.IndexFunc(r.recipe.Steps, func(step recipe.Step) bool { return step.Name == value.Step }))
	}
	return from
}

// leftOut reports whether this run skips a step on purpose.
func (r *runner) leftOut(at int) bool { return r.result.Steps[at].Reason != "" }

// needed marks a step and all steps that must pass before it.
func needed(order [][]int, at int) []bool {
	wanted := make([]bool, len(order))
	if at < 0 {
		return wanted
	}
	wanted[at] = true
	for i := at; i >= 0; i-- {
		if wanted[i] {
			for _, before := range order[i] {
				wanted[before] = true
			}
		}
	}
	return wanted
}

// everyStep reports whether the conditions about files do not count. A schedule
// looks for changes outside the project, so its runs are complete.
func (r *runner) everyStep() bool { return r.All || r.Trigger != 0 }

// conditions compares the conditions of the steps with the project. With an
// unchanged step, the reason names the run in which it passed.
func (r *runner) conditions() error {
	var files []fileSum
	inputs := map[string]int{}
	for i, step := range r.recipe.Steps {
		result := &r.result.Steps[i]
		if step.If == nil || r.All {
			continue
		}
		if branch := r.result.Source.Branch; len(step.If.Branch) > 0 && !matches(step.If.Branch, branch) {
			result.Reason = fmt.Sprintf("the branch %q does not match", branch)
			if branch == "" {
				result.Reason = "the files belong to no branch"
			}
			continue
		}
		if len(step.If.Changed) == 0 {
			continue
		}
		if files == nil {
			var err error
			if files, err = r.sums(); err != nil {
				return err
			}
		}
		sum, unknown := r.inputs(step, files)
		if len(unknown) > 0 {
			r.log.say("", "%q always runs, because no file matches %s in its \"if\".", step.Name, strings.Join(unknown, ", "))
			continue
		}
		result.Inputs = sum
		if !r.everyStep() {
			inputs[sum] = i
		}
	}
	if len(inputs) == 0 {
		return nil
	}
	sets, err := endedSets(filepath.Join(r.Data, "runs"))
	if err != nil {
		return err
	}
	for _, set := range slices.Backward(sets) {
		for _, folder := range set {
			earlier := &Result{}
			if err := readJSON(filepath.Join(folder, resultFile), earlier); err != nil || earlier.Project != r.result.Project {
				continue // A run without a readable result proves nothing.
			}
			for _, step := range earlier.Steps {
				if at, wanted := inputs[step.Inputs]; wanted && step.Status == Passed {
					r.result.Steps[at].Reason, r.result.Steps[at].Since = "no change since the run "+earlier.ID, earlier.ID
					delete(inputs, step.Inputs)
				}
			}
		}
		if len(inputs) == 0 {
			break
		}
	}
	return nil
}

func matches(patterns []string, name string) bool {
	return name != "" && slices.ContainsFunc(patterns, func(pattern string) bool { return pick.Match(pattern, name) })
}

// fileSum describes one file of the project's copy.
type fileSum struct{ name, sum string }

// sums reads the copy of the project. The Git history is not a part of it.
func (r *runner) sums() ([]fileSum, error) {
	in, err := r.common.open()
	if err != nil {
		return nil, err
	}
	files := []fileSum{}
	for archive := tar.NewReader(in); ; {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			slices.SortFunc(files, func(a, b fileSum) int { return strings.Compare(a.name, b.name) })
			return files, nil
		}
		if err != nil {
			return nil, err
		}
		if header.Typeflag == tar.TypeDir || strings.HasPrefix(header.Name, ".git/") {
			continue
		}
		sum := sha256.New()
		fmt.Fprintf(sum, "%c %o %q\n", header.Typeflag, header.Mode, header.Linkname)
		if _, err := io.Copy(sum, archive); err != nil {
			return nil, err
		}
		files = append(files, fileSum{header.Name, hex.EncodeToString(sum.Sum(nil))})
	}
}

// inputs is a checksum of everything that decides about a step, as far as the
// recipe names it: the recipe itself, the images and the files. It also returns
// the patterns that no file matches.
func (r *runner) inputs(step recipe.Step, files []fileSum) (checksum string, unknown []string) {
	sum := sha256.New()
	fmt.Fprintf(sum, "%q %q %q\n", step.Name, r.result.Recipe, r.result.ImageChecksum)
	for _, image := range r.result.MoreImages {
		fmt.Fprintf(sum, "%q\n", image.Checksum)
	}
	used := make([]bool, len(step.If.Changed))
	for _, file := range files {
		found := false
		for i, pattern := range step.If.Changed {
			if pick.Match(pattern, file.name) {
				used[i], found = true, true
			}
		}
		if found {
			fmt.Fprintf(sum, "%q %s\n", file.name, file.sum)
		}
	}
	for i, pattern := range step.If.Changed {
		if !used[i] {
			unknown = append(unknown, fmt.Sprintf("%q", pattern))
		}
	}
	return "sha256:" + hex.EncodeToString(sum.Sum(nil)), unknown
}
