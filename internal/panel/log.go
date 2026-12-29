// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package panel

import (
	"slices"
	"time"

	"github.com/mughr4m/harbour/internal/run"
)

// log is the output of one run, sorted by step.
type log struct {
	id      string
	tail    *run.Tail
	reading bool // Only one command at a time uses the tail.
	closed  bool
	known   bool // It was read at least once.
	rows    []*row
	tests   *run.Tests
}

// row is a step. The first row is the time before the first step.
type row struct {
	name   string
	state  run.Status // Empty while the step waits.
	begin  time.Time
	took   time.Duration
	tests  *run.Tests
	result *run.StepResult
	lines  []line
	missed int // Lines that are no longer in memory.
}

type line struct {
	text    string
	harbour bool
}

func newLog(o *run.Overview) *log {
	l := &log{id: o.ID, rows: []*row{{name: "Prepare", state: run.Running, begin: o.Started}}}
	for _, step := range o.Steps {
		l.rows = append(l.rows, &row{name: clean(step)})
	}
	if o.Result == nil {
		if o.State != run.Running {
			l.rows[0].state = o.State
		}
		return l
	}
	// The result is complete, also for runs whose log has no results of steps.
	l.rows[0].state, l.rows[0].begin = run.Passed, o.Started
	l.rows[0].took = time.Duration(o.Result.Milliseconds) * time.Millisecond
	for i, step := range o.Result.Steps {
		if i+1 < len(l.rows) {
			l.rows[i+1].finish(&step)
			l.rows[0].took -= l.rows[i+1].took
		}
	}
	if len(o.Result.Steps) == 0 || o.Result.Steps[0].Status == run.Skipped {
		l.rows[0].state = o.Result.Status
	}
	return l
}

func (r *row) finish(step *run.StepResult) {
	r.state, r.tests, r.result = step.Status, step.Tests, step
	r.took = time.Duration(step.Milliseconds) * time.Millisecond
}

func (r *row) failed() bool { return r.tests != nil && r.tests.Failed > 0 }

func (l *log) add(events []run.Event) {
	for _, event := range events {
		at := l.row(event.Step)
		switch event.Source {
		case run.Begin:
			if l.rows[0].state == run.Running {
				l.rows[0].state, l.rows[0].took = run.Passed, event.Time.Sub(l.rows[0].begin)
			}
			at.begin = event.Time
			if at.state == "" {
				at.state = run.Running
			}
		case run.End:
			if event.Result != nil {
				at.finish(event.Result)
				l.join(event.Result.Tests)
			}
		default:
			at.lines = append(at.lines, line{colored(event.Text), event.Source == run.Harbour})
			if len(at.lines) > maxLines+maxLines/4 {
				at.missed += len(at.lines) - maxLines
				at.lines = slices.Clone(at.lines[len(at.lines)-maxLines:])
			}
		}
	}
}

func (l *log) row(step string) *row {
	if step != "" {
		name := clean(step)
		for _, r := range l.rows[1:] {
			if r.name == name {
				return r
			}
		}
	}
	return l.rows[0]
}

func (l *log) join(tests *run.Tests) {
	if tests == nil {
		return
	}
	if l.tests == nil {
		l.tests = &run.Tests{}
	}
	l.tests.Passed += tests.Passed
	l.tests.Failed += tests.Failed
	l.tests.Skipped += tests.Skipped
	l.tests.Failures = append(l.tests.Failures, tests.Failures...)
}

// latest is the step that a viewer wants to see: the one that runs now, the one
// that ended the run, or the last one.
func (l *log) latest() int {
	latest := 0
	for i, r := range l.rows {
		if r.state != "" && r.state != run.Skipped {
			latest = i
		}
	}
	return latest
}

func (l *log) close() {
	l.closed = true
	if l.tail != nil {
		l.tail.Close()
		l.tail = nil
	}
}
