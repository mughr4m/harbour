// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/mughr4m/harbour/internal/logsafe"
	"github.com/mughr4m/harbour/internal/run"
)

// printer shows a run to a person or, as one JSON object per line, to a program.
type printer struct {
	out    io.Writer
	asJSON bool
	color  bool

	running map[string]bool // The steps that run now.
}

func newPrinter(out io.Writer, asJSON bool) *printer {
	p := &printer{out: out, asJSON: asJSON, running: map[string]bool{}}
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
	// Lines of steps that run at the same time are mixed, so each has a name.
	name := ""
	if event.Step != "" && len(p.running) > 1 {
		name = event.Step
	}
	switch event.Source {
	case run.Begin:
		p.running[event.Step] = true
		fmt.Fprintf(p.out, "\n%s\n", p.paint("1", "● "+text))
	case run.End:
		delete(p.running, event.Step)
		if event.Result != nil {
			fmt.Fprintln(p.out, p.stepLine(event.Result))
		}
	case run.Harbour:
		fmt.Fprintln(p.out, p.paint("36", "harbour: "+strings.TrimPrefix(name+": ", ": ")+text))
	default:
		fmt.Fprintln(p.out, p.paint("2", "  "+strings.TrimPrefix(name+" ", " ")+"│ ")+text)
	}
}

func (p *printer) result(result *run.Result) {
	if p.asJSON {
		p.encode("result", result)
		return
	}
	for _, problem := range result.Problems {
		fmt.Fprintln(p.out, problem)
	}
	fmt.Fprintln(p.out)
	for _, step := range result.Steps {
		fmt.Fprintln(p.out, p.stepLine(&step))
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
	if len(result.Files) > 0 {
		var size int64
		for _, file := range result.Files {
			size += file.Bytes
		}
		fmt.Fprintf(p.out, "Kept %s (%s). To copy them: harbour files --to <folder> %s\n\n", count(len(result.Files), "file"), sizeText(size), result.ID)
	}
	total := seconds(result.Milliseconds)
	if result.Waited > 0 {
		total += ", after waiting " + seconds(result.Waited)
	}
	if result.Status == run.Passed {
		fmt.Fprintln(p.out, p.paint("1;32", "Passed")+" in "+total)
	} else {
		word := map[run.Status]string{
			run.Failed: "Failed", run.Invalid: "Not started", run.Refused: "Not started",
			run.Exceeded: "Stopped", run.Canceled: "Canceled", run.Broken: "Harbour had a problem",
		}[result.Status]
		fmt.Fprintf(p.out, "%s: %s (%s)\n", p.paint("1;31", word), logsafe.Plain(logsafe.Clean(result.Reason)), total)
	}
	if result.Folder != "" {
		fmt.Fprintln(p.out, p.paint("2", "Log: "+result.Folder+"/log.jsonl"))
	}
}

func (p *printer) stepLine(step *run.StepResult) string {
	switch step.Status {
	case run.Passed:
		return p.paint("32", "✓ "+step.Name+" "+seconds(step.Milliseconds))
	case run.Skipped:
		return p.paint("2", "- "+step.Name+" (not run)")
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
			fmt.Fprintf(p.out, "and %s that are not shown. The file tests.json next to the log has all tests.\n", count(tests.Failed-most, "failed test"))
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
	fmt.Fprintf(p.out, "%s: %d passed, %d failed, %d skipped\n\n", count(tests.Passed+tests.Failed+tests.Skipped, "test"), tests.Passed, tests.Failed, tests.Skipped)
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
