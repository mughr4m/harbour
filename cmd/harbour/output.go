// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/mughr4m/harbour/internal/logsafe"
	"github.com/mughr4m/harbour/internal/phrase"
	"github.com/mughr4m/harbour/internal/run"
)

// printer shows a run to a person or, as one JSON object per line, to a program.
type printer struct {
	out    io.Writer
	asJSON bool
	color  bool

	running map[string]int // For each version, the steps that run now.
}

func newPrinter(out io.Writer, asJSON bool) *printer {
	p := &printer{out: out, asJSON: asJSON, running: map[string]int{}}
	if file, ok := out.(*os.File); ok && !asJSON && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" {
		if info, err := file.Stat(); err == nil {
			p.color = info.Mode()&os.ModeCharDevice != 0
		}
	}
	return p
}

func (p *printer) paint(code, text string) string {
	if !p.color {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (p *printer) encode(kind string, value any) {
	_ = json.NewEncoder(p.out).Encode(map[string]any{"version": 1, "type": kind, kind: value})
}

// event prints one line. Output of the project is always indented behind a bar,
// so it cannot pass for a message of Harbour.
func (p *printer) event(event run.Event) {
	if p.asJSON {
		p.encode("log", event)
		return
	}
	text := event.Text
	if !p.color {
		text = logsafe.Plain(text)
	}
	// Lines of versions and steps that run at the same time are mixed, so each
	// has a name.
	name := event.VersionName
	if event.Step != "" && p.running[event.VersionName] > 1 {
		name = joined(name, event.Step)
	}
	switch event.Source {
	case run.Begin:
		p.running[event.VersionName]++
		fmt.Fprintf(p.out, "\n%s\n", p.paint("1", "● "+joined(event.VersionName, text)))
	case run.End:
		if event.Result == nil || event.Result.Status != run.Skipped {
			p.running[event.VersionName]--
		}
		if event.Result != nil {
			step := *event.Result
			step.Name = joined(event.VersionName, step.Name)
			fmt.Fprintln(p.out, p.stepLine(&step))
		}
	case run.Harbour:
		fmt.Fprintln(p.out, p.paint("36", "harbour: "+strings.TrimPrefix(name+": ", ": ")+text))
	default:
		fmt.Fprintln(p.out, p.paint("2", "  "+strings.TrimPrefix(name+" ", " ")+"│ ")+text)
	}
}

// joined puts a version before the name of its step.
func joined(version, step string) string {
	if version == "" {
		return step
	}
	return version + ": " + step
}

func (p *printer) result(result *run.Result) {
	switch {
	case p.asJSON:
		p.encode("result", result)
	case len(result.Versions) > 0:
		p.versions(result)
	default:
		p.one(result)
	}
}

// versions shows the details of the versions that did not pass, and then a line
// for each one.
func (p *printer) versions(result *run.Result) {
	for _, one := range result.Versions {
		if one.Status != run.Passed && !one.Halted() {
			fmt.Fprintf(p.out, "\n%s\n", p.paint("1", "● "+one.VersionName))
			p.one(one)
		}
	}
	fmt.Fprintln(p.out)
	kept := 0
	for _, one := range result.Versions {
		if one.Halted() {
			fmt.Fprintln(p.out, p.paint("2", "- "+one.VersionName+" (not started)"))
			continue
		}
		line := one.VersionName + " " + seconds(one.Milliseconds)
		if one.Tests != nil {
			line += fmt.Sprintf(", %s, %d failed", phrase.Count(one.Tests.Passed+one.Tests.Failed+one.Tests.Skipped, "test"), one.Tests.Failed)
		}
		if one.Status == run.Passed {
			line = p.paint("32", "✓ "+line)
		} else {
			line = p.paint("31", "✗ "+line)
		}
		fmt.Fprintln(p.out, line)
		kept += len(one.Left())
	}
	for _, name := range result.NotRun {
		why := "not run"
		if at := slices.IndexFunc(result.Earlier, func(e run.Earlier) bool { return e.VersionName == name }); at >= 0 {
			why = "passed before with other files, in " + result.Earlier[at].Run
			if result.Source != nil && result.Source.Checksum == result.Earlier[at].Checksum {
				why = "passed before with the same files, in " + result.Earlier[at].Run
			}
		}
		fmt.Fprintln(p.out, p.paint("2", "- "+name+" ("+why+")"))
	}
	fmt.Fprintln(p.out)
	if kept > 0 {
		fmt.Fprintf(p.out, "Kept %s. To copy them: harbour files --to <folder> %s\n\n", phrase.Count(kept, "file"), result.ID)
	}
	p.outcome(result)
	example := max(slices.IndexFunc(result.Versions, func(one *run.Result) bool { return one.Status != run.Passed }), 0)
	fmt.Fprintln(p.out, p.paint("2", "To see one version: harbour show --log "+result.Versions[example].ID))
}

// maxShown is how much of an output a person sees.
const maxShown = 200

func (p *printer) one(result *run.Result) {
	for _, problem := range result.Problems {
		fmt.Fprintln(p.out, problem)
	}
	fmt.Fprintln(p.out)
	for _, step := range result.Steps {
		fmt.Fprintln(p.out, p.stepLine(&step))
		const most = 10
		for i, site := range step.Sites {
			if i == most {
				fmt.Fprintf(p.out, "  and %s\n", phrase.Count(len(step.Sites)-most, "other site"))
				break
			}
			fmt.Fprintf(p.out, "  %s: %s received, %s sent\n", site.Site, phrase.Size(site.Received), phrase.Size(site.Sent))
		}
		for _, name := range slices.Sorted(maps.Keys(step.Outputs)) {
			value := step.Outputs[name]
			if len(value) > maxShown {
				value = strings.ToValidUTF8(value[:maxShown], "") + "…"
			}
			fmt.Fprintf(p.out, "  output %s: %s\n", name, logsafe.Plain(value))
		}
		if len(step.Blocked) > 0 {
			sites := make([]string, len(step.Blocked))
			for i, blocked := range step.Blocked {
				sites[i] = blocked.Site
			}
			fmt.Fprintf(p.out, "  blocked sites: %s\n", strings.Join(sites, ", "))
		}
	}
	if len(result.Steps) > 0 {
		fmt.Fprintln(p.out)
	}
	p.tests(result.Tests)
	if left := result.Left(); len(left) == 0 && len(result.Files) > 0 {
		fmt.Fprint(p.out, "The kept files expired or were deleted.\n\n")
	} else if len(left) > 0 {
		var size int64
		for _, file := range left {
			size += file.Bytes
		}
		fmt.Fprintf(p.out, "Kept %s (%s). To copy them: harbour files --to <folder> %s\n\n", phrase.Count(len(left), "file"), phrase.Size(size), result.ID)
	}
	p.outcome(result)
	if result.Environment != nil {
		fmt.Fprintln(p.out, p.paint("2", "Environment: "+environment(result)))
	}
	if result.Folder != "" {
		fmt.Fprintln(p.out, p.paint("2", "Log: "+result.Folder+"/log.jsonl"))
	}
}

// environment names the tools of a run, or its image if they are not known.
func environment(result *run.Result) string {
	var names []string
	for _, tool := range result.Environment.Tools {
		names = append(names, tool.Name+" "+tool.Version)
	}
	if len(names) == 0 {
		names = []string{result.Image}
	}
	text := strings.Join(names, ", ") + " on " + result.Environment.Processor
	if result.Environment.Fixed {
		text += ", with images fixed by their checksums"
	}
	return text
}

// outcome is the last word on a run.
func (p *printer) outcome(result *run.Result) {
	total := seconds(result.Milliseconds)
	if result.Waited > 0 {
		total += ", after waiting " + seconds(result.Waited)
	}
	if result.Status == run.Passed {
		word := "Passed"
		if len(result.NotRun) > 0 {
			word = fmt.Sprintf("Passed for %d of %d versions", len(result.Versions), len(result.Versions)+len(result.NotRun))
		}
		if result.Partial {
			word += ", only for the step " + result.Step + " and those that it needs,"
		}
		fmt.Fprintln(p.out, p.paint("1;32", word)+" in "+total)
	} else {
		word := map[run.Status]string{
			run.Failed: "Failed", run.Invalid: "Not started", run.Refused: "Not started",
			run.Exceeded: "Stopped", run.Canceled: "Canceled", run.Interrupted: "Interrupted", run.Broken: "Harbour had a problem",
		}[result.Status]
		fmt.Fprintf(p.out, "%s: %s (%s)\n", p.paint("1;31", word), logsafe.Plain(logsafe.Clean(result.Reason)), total)
	}
}

func (p *printer) stepLine(step *run.StepResult) string {
	switch step.Status {
	case run.Passed:
		return p.paint("32", "✓ "+step.Name+" "+seconds(step.Milliseconds))
	case run.Skipped:
		why := "not run"
		if step.Reason != "" {
			why = "left out: " + logsafe.Plain(logsafe.Clean(step.Reason))
		}
		return p.paint("2", "- "+step.Name+" ("+why+")")
	}
	return p.paint("31", "✗ "+step.Name+" "+seconds(step.Milliseconds))
}

// tests shows the failed tests first, because they are what the reader needs.
func (p *printer) tests(tests *run.Tests) {
	const most = 10
	if tests == nil {
		return
	}
	for i, test := range tests.Failures {
		if i == most {
			fmt.Fprintf(p.out, "and %s that are not shown. The file tests.json next to the log has all tests.\n", phrase.Count(tests.Failed-most, "failed test"))
			break
		}
		name := test.Name
		if test.Group != "" {
			name = test.Group + " › " + name
		}
		fmt.Fprintln(p.out, p.paint("31", "✗ "+name))
		place := test.File
		if place != "" && test.Line > 0 {
			place = fmt.Sprintf("%s:%d", place, test.Line)
		}
		switch {
		case place != "" && test.Message != "":
			fmt.Fprintf(p.out, "  %s: %s\n", place, test.Message)
		case place != "" || test.Message != "":
			fmt.Fprintf(p.out, "  %s\n", place+test.Message)
		}
	}
	fmt.Fprintf(p.out, "%s: %d passed, %d failed, %d skipped\n\n", phrase.Count(tests.Passed+tests.Failed+tests.Skipped, "test"), tests.Passed, tests.Failed, tests.Skipped)
}

// problem reports an error from before the run.
func (p *printer) problem(stderr io.Writer, err error) int {
	if p.asJSON {
		p.encode("result", &run.Result{Status: run.Broken, Reason: err.Error(), Started: time.Now().UTC()})
	} else {
		fmt.Fprintln(stderr, "harbour:", err)
	}
	return exitProblem
}

func seconds(milliseconds int64) string {
	return (time.Duration(milliseconds) * time.Millisecond).Round(100 * time.Millisecond).String()
}
