// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mughr4m/harbour/internal/logsafe"
	"github.com/mughr4m/harbour/internal/recipe"
	"github.com/mughr4m/harbour/internal/source"
)

// Member says which version of a project a run tests. The versions that were
// started together are one set. It is empty for a recipe without versions.
type Member struct {
	Set         string    `json:"set,omitempty"`            // The start of the number of each run in the set.
	VersionName string    `json:"version_name,omitempty"`   // Such as "python 3.13".
	SetSize     int       `json:"set_size,omitempty"`       // The versions that were started.
	AllVersions []string  `json:"all_versions,omitempty"`   // The versions in the recipe.
	Earlier     []Earlier `json:"passed_earlier,omitempty"` // Those that did not run again, because they had passed.
}

// Earlier is a version that passed in an earlier run. It can have tested other
// files, so it is only a help for the reader and never counts as a pass.
type Earlier struct {
	VersionName string `json:"version_name"`
	Run         string `json:"run"`
	Checksum    string `json:"checksum,omitempty"` // Of the files that it tested.
}

// setLength is the length of a number without the part for its version.
const setLength = len("20060102-150405-000000")

// versions runs the steps once for each version. All of them test the same copy
// of the project, and they overlap as far as the memory allows.
func (r *runner) versions(ctx context.Context) *Result {
	chosen, err := Pick(r.recipe, r.Only)
	var earlier []Earlier
	if err == nil && r.Failed {
		chosen, earlier, err = FailedVersions(r.Data, r.result.Project, r.recipe)
	}
	if err != nil {
		return r.end(ctx, err)
	}
	all := make([]string, len(r.recipe.Versions))
	for i, version := range r.recipe.Versions {
		all[i] = version.Name
	}
	recipes := make([]*recipe.Recipe, len(chosen))
	for i, version := range chosen {
		recipes[i] = r.recipe.For(version)
	}
	shared := &common{tree: r.common.tree, needed: r.needed(recipes...)}
	if r.recipe.FailFast {
		var halt context.CancelCauseFunc
		shared.halted, halt = context.WithCancelCause(ctx)
		defer halt(nil)
		shared.halt = halt
	}
	defer shared.close()
	var showing sync.Mutex
	var group sync.WaitGroup
	results := make([]*Result, len(chosen))
	var before <-chan struct{}
	for i, version := range chosen {
		options := r.Options
		options.ID = fmt.Sprintf("%s-%02d", r.ID, i+1)
		if r.Emit != nil {
			options.Emit = func(event Event) {
				showing.Lock()
				defer showing.Unlock()
				event.VersionName = version.Name
				r.Emit(event)
			}
		}
		one := newRunner(options)
		one.common = shared
		asked := make(chan struct{})
		one.after, one.asked, before = before, sync.OnceFunc(func() { close(asked) }), asked
		one.result.Project = r.result.Project
		one.result.Member = Member{Set: r.ID, VersionName: version.Name, SetSize: len(chosen), AllVersions: all, Earlier: earlier}
		one.use(recipes[i])
		// They start in the order of the recipe, and so they wait in this order.
		err := one.start(ctx)
		if err != nil && i == 0 {
			// The others would have the same problem.
			one.result.ID, one.result.Member = r.ID, Member{}
			return one.end(ctx, err)
		}
		group.Go(func() {
			defer one.asked()
			if err == nil {
				err = one.finish(ctx)
			}
			results[i] = one.end(ctx, err)
			if status := results[i].Status; shared.halt != nil && status != Passed && status != Canceled {
				shared.halt(stop(Canceled, "%q did not pass, and the recipe starts no other version after that", version.Name))
			}
		})
	}
	group.Wait()
	return join(results)
}

// Pick finds the versions of a recipe that have the wanted name or value. Without
// one, it returns all of them.
func Pick(from *recipe.Recipe, only string) ([]recipe.Version, error) {
	all := from.Versions
	if only == "" {
		return all, nil
	}
	if len(all) == 0 {
		return nil, stop(Invalid, "the recipe has no versions, so there is no %q", only)
	}
	var chosen []recipe.Version
	names := make([]string, len(all))
	for i, version := range all {
		if names[i] = version.Name; version.Has(only) {
			chosen = append(chosen, version)
		}
	}
	if len(chosen) == 0 {
		return nil, stop(Invalid, "the recipe has no version %q. It has: %s", only, strings.Join(names, "; "))
	}
	return chosen, nil
}

// Halted reports whether a version never started, because another one failed
// and the recipe has "fail_fast". Every other end by request names who asked.
func (r *Result) Halted() bool {
	return r.VersionName != "" && r.Status == Canceled && r.Canceled == nil
}

// FailedVersions finds the versions that did not pass in the newest run of a project with
// several versions, and lists the others that passed.
func FailedVersions(data, project string, from *recipe.Recipe) ([]recipe.Version, []Earlier, error) {
	if len(from.Versions) == 0 {
		return nil, nil, stop(Invalid, "the recipe has no versions, so no version can be run again")
	}
	last, err := lastSet(data, project)
	if err != nil {
		return nil, nil, err
	}
	if last == nil {
		return nil, nil, stop(Invalid, "there is no saved run of several versions of this project")
	}
	passed := map[string]Earlier{}
	for _, earlier := range last.Earlier {
		passed[earlier.VersionName] = earlier
	}
	started := map[string]bool{}
	for _, one := range last.Versions {
		started[one.VersionName] = true
		delete(passed, one.VersionName)
		if one.Status == Passed {
			earlier := Earlier{VersionName: one.VersionName, Run: one.ID}
			if one.Source != nil {
				earlier.Checksum = one.Source.Checksum
			}
			passed[one.VersionName] = earlier
		}
	}
	var chosen []recipe.Version
	var before []Earlier
	for _, version := range from.Versions {
		if earlier, ok := passed[version.Name]; ok {
			before = append(before, earlier)
		} else if started[version.Name] {
			chosen = append(chosen, version)
		}
	}
	if len(chosen) == 0 {
		return nil, nil, stop(Invalid, "no version of the recipe failed in the run %s", last.ID)
	}
	return chosen, before, nil
}

// lastSet reads the newest run of a project that has several versions, or nothing.
func lastSet(data, project string) (*Result, error) {
	sets, err := endedSets(filepath.Join(data, "runs"))
	if err != nil {
		return nil, err
	}
	for _, set := range slices.Backward(sets) {
		var results []*Result
		for _, folder := range set {
			result := &Result{}
			if err := readJSON(filepath.Join(folder, resultFile), result); err != nil {
				continue // It was cut off, and a run recovers it first.
			}
			if result.Project != project || result.Set == "" || result.Partial {
				break
			}
			results = append(results, result)
		}
		if len(results) > 0 {
			return join(results), nil
		}
	}
	return nil, nil
}

// common is what the versions of one set share.
type common struct {
	helper  string     // The folder of the helper program. With it, everything is prepared.
	needed  []string   // The images that must be on this computer before the start.
	images  sync.Mutex // One download at a time.
	packing sync.Mutex
	copying sync.Mutex
	tree    *source.Tree // What is copied.
	archive *os.File
	source  *source.Copy
	known   *source.Known
	secrets *logsafe.Secrets // Made from the known ones.
	err     error

	// Only for a recipe that starts no other version after a failure.
	halted context.Context
	halt   context.CancelCauseFunc
}

func (c *common) close() {
	if c.archive != nil {
		c.archive.Close()
	}
}

// open reads the copy of the project from its start.
func (c *common) open() (io.Reader, error) {
	info, err := c.archive.Stat()
	if err != nil {
		return nil, err
	}
	return io.NewSectionReader(c.archive, 0, info.Size()), nil
}

// join sums up the versions of one set. They are in the order of the recipe.
func join(results []*Result) *Result {
	first := results[0]
	whole := &Result{
		ID: first.Set, Status: Passed, Project: first.Project, Source: first.Source,
		Started: first.Started, Trigger: first.Trigger, Partial: first.Partial, Offline: first.Offline, Step: first.Step, Waited: first.Waited, Versions: results,
	}
	whole.Earlier = first.Earlier
	var ended time.Time
	var bad, halted []string
	// The first of these statuses that a version has is the one of the set.
	order := []Status{Failed, Broken, Exceeded, Refused, Invalid, Interrupted, Canceled, Passed}
	for _, one := range results {
		whole.Waited = min(whole.Waited, one.Waited)
		whole.Slept = whole.Slept || one.Slept
		if end := one.Started.Add(time.Duration(one.Waited+one.Milliseconds) * time.Millisecond); end.After(ended) {
			ended = end
		}
		if one.Halted() {
			halted = append(halted, one.VersionName)
		} else if one.Status != Passed {
			bad = append(bad, one.VersionName)
		}
		if slices.Index(order, one.Status) < slices.Index(order, whole.Status) {
			whole.Status = one.Status
		}
	}
	whole.Milliseconds = ended.Sub(first.Started).Milliseconds() - whole.Waited
	for _, name := range first.AllVersions {
		if !slices.ContainsFunc(results, func(one *Result) bool { return one.VersionName == name }) {
			whole.NotRun = append(whole.NotRun, name)
		}
	}
	if len(bad) == 0 || whole.Status == Canceled {
		bad, halted = append(bad, halted...), nil // The whole run was stopped.
	}
	missing := first.SetSize - len(results)
	switch {
	case whole.Status == Canceled && len(bad) == len(results):
		whole.Reason, whole.Canceled = first.Reason, first.Canceled
	case whole.Status == Interrupted:
		at := slices.IndexFunc(results, func(one *Result) bool { return one.Status == Interrupted })
		whole.Reason = results[at].Reason
	case len(bad) > 0:
		whole.Reason = fmt.Sprintf("%d of %d versions did not pass: %s", len(bad), first.SetSize, strings.Join(bad, "; "))
		if len(halted) > 0 {
			whole.Reason += fmt.Sprintf(". %d did not start", len(halted))
		}
	case missing > 0:
		whole.Status, whole.Reason = Broken, fmt.Sprintf("%d of %d versions have no result", missing, first.SetSize)
	}
	return whole
}
