// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"fmt"
	"io"
	"os"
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
	Set         string   `json:"set,omitempty"`          // The start of the number of each run in the set.
	VersionName string   `json:"version_name,omitempty"` // Such as "python 3.13".
	SetSize     int      `json:"set_size,omitempty"`     // The versions that were started.
	AllVersions []string `json:"all_versions,omitempty"` // The versions in the recipe.
}

// setLength is the length of a number without the part for its version.
const setLength = len("20060102-150405-000000")

// versions runs the steps once for each version. All of them test the same copy
// of the project, and they overlap as far as the memory allows.
func (r *runner) versions(ctx context.Context) *Result {
	chosen, err := Pick(r.recipe, r.Only)
	if err != nil {
		return r.end(ctx, err)
	}
	all := make([]string, len(r.recipe.Versions))
	for i, version := range r.recipe.Versions {
		all[i] = version.Name
	}
	shared := &common{tree: r.common.tree}
	defer shared.close()
	var showing sync.Mutex
	var group sync.WaitGroup
	results := make([]*Result, len(chosen))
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
		one.result.Project = r.result.Project
		one.result.Member = Member{Set: r.ID, VersionName: version.Name, SetSize: len(chosen), AllVersions: all}
		one.use(r.recipe.For(version))
		// They start in the order of the recipe, and so they wait in this order.
		err := one.start(ctx)
		if err != nil && i == 0 {
			// The others would have the same problem.
			one.result.ID, one.result.Member = r.ID, Member{}
			return one.end(ctx, err)
		}
		group.Go(func() {
			if err == nil {
				err = one.finish(ctx)
			}
			results[i] = one.end(ctx, err)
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

// common is what the versions of one set share.
type common struct {
	images  sync.Mutex // One download at a time, because it is often the same image.
	copying sync.Mutex
	tree    *source.Tree // What is copied.
	archive *os.File
	source  *source.Copy
	known   *source.Known
	secrets *logsafe.Secrets // Made from the known ones.
	err     error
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
		Started: first.Started, Trigger: first.Trigger, Waited: first.Waited, Versions: results,
	}
	var ended time.Time
	var bad []string
	// The first of these statuses that a version has is the one of the set.
	order := []Status{Failed, Broken, Exceeded, Refused, Invalid, Interrupted, Canceled, Passed}
	for _, one := range results {
		whole.Waited = min(whole.Waited, one.Waited)
		if end := one.Started.Add(time.Duration(one.Waited+one.Milliseconds) * time.Millisecond); end.After(ended) {
			ended = end
		}
		if one.Status != Passed {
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
	missing := first.SetSize - len(results)
	switch {
	case whole.Status == Canceled && len(bad) == len(results):
		whole.Reason, whole.Canceled = first.Reason, first.Canceled
	case whole.Status == Interrupted:
		whole.Reason = ErrInterrupted.Error()
	case len(bad) > 0:
		whole.Reason = fmt.Sprintf("%d of %d versions did not pass: %s", len(bad), first.SetSize, strings.Join(bad, "; "))
	case missing > 0:
		whole.Status, whole.Reason = Broken, fmt.Sprintf("%d of %d versions have no result", missing, first.SetSize)
	}
	return whole
}
