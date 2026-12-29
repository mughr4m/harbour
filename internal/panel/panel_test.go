// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package panel

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mughr4m/harbour/internal/junit"
	"github.com/mughr4m/harbour/internal/run"
)

const hostile = "a\x1b[2J\x1b]0;title\a\u202e\tb\r\n\x07世界🙂e\u0301 \x1b[31mred"

// save writes a run as Harbour does. A run without a result is alive until the
// test ends.
func save(t *testing.T, data string, number int, name string, events []run.Event, result *run.Result) *run.Overview {
	t.Helper()
	started := time.Now().Add(-time.Hour).Truncate(time.Second).Add(time.Duration(number) * time.Second)
	id := fmt.Sprintf("20260101-0000%02d-abcdef", number)
	folder := filepath.Join(data, "runs", id)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(file string, value any) {
		text, err := json.Marshal(value)
		if err == nil {
			err = os.WriteFile(filepath.Join(folder, file), append(text, '\n'), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	plan := run.Plan{ID: id, Project: "/p/" + name, Name: name, Started: started, Process: 1, Steps: []string{"Build", "Tests " + name}}
	write("run.json", plan)
	var log strings.Builder
	for _, event := range events {
		text, _ := json.Marshal(event)
		log.Write(append(text, '\n'))
	}
	if err := os.WriteFile(filepath.Join(folder, "log.jsonl"), []byte(log.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if result != nil {
		result.ID, result.Project, result.Started = id, plan.Project, started
		write("result.json", result)
	} else {
		write("room", 1<<30)
		file, err := os.Open(filepath.Join(folder, "run.json"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { file.Close() })
		if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
			t.Fatal(err)
		}
	}
	return &run.Overview{Plan: plan, Folder: folder}
}

// refresh does what the timers do.
func refresh(t *testing.T, m *model) {
	t.Helper()
	runs, err := m.watcher.Runs()
	m.Update(listMsg{runs, diskOf(m.Data), err})
	for range 5 {
		m.now = time.Now()
		if command := m.read(); command != nil {
			m.Update(command())
		}
	}
}

func press(m *model, keys ...string) tea.Cmd {
	var last tea.Cmd
	for _, key := range keys {
		m.touched = true
		last = m.key(key)
	}
	return last
}

func quits(command tea.Cmd) bool {
	if command == nil {
		return false
	}
	_, quit := command().(tea.QuitMsg)
	return quit
}

func screen(m *model) string { return ansi.Strip(m.draw()) }

func failedRun() *run.Result {
	tests := &run.Tests{Passed: 4, Failed: 1, Failures: []junit.Test{{Group: "shop" + hostile, Name: "rounds" + hostile, File: "a.js", Line: 7, Message: "expected " + hostile, Details: strings.Repeat("long detail ", 40) + "\n" + hostile}}}
	return &run.Result{
		Status: run.Failed, Reason: "it failed because of " + hostile, Milliseconds: 9000, Tests: tests,
		Steps: []run.StepResult{{Name: "Build", Status: run.Passed, Milliseconds: 5000}, {Name: "Tests " + hostile, Status: run.Failed, Milliseconds: 1000, Tests: tests}},
		Files: []run.File{{Path: "dist/app", Bytes: 5 << 20, SHA256: "00"}},
	}
}

func full(t *testing.T) *model {
	data := t.TempDir()
	step := "Tests " + hostile
	save(t, data, 1, hostile, []run.Event{
		{Source: run.Harbour, Text: "Copied"}, {Step: "Build", Source: run.Begin, Text: "Build"}, {Step: "Build", Source: run.Stdout, Text: hostile},
		{Step: step, Source: run.Begin, Text: step}, {Step: step, Source: run.Stderr, Text: strings.Repeat("世界", 300)}, {Step: step, Source: run.Harbour, Text: "Blocked x"},
	}, failedRun())
	save(t, data, 2, "live", []run.Event{{Step: "Build", Source: run.Begin, Text: "Build", Time: time.Now()}, {Step: "Build", Source: run.Stdout, Text: "compiling"}}, nil)
	m := newModel(Options{Data: data, Folder: "/p/other"})
	m.width, m.height, m.now = 120, 34, time.Now()
	refresh(t, m)
	return m
}

var colors = regexp.MustCompile(`\x1b\[[0-9;:]*m`)

// Every size and view must fill the window exactly. Otherwise the terminal
// scrolls or wraps, and hostile text could draw outside its pane.
func TestDrawingFitsTheWindow(t *testing.T) {
	for at := range 4 {
		t.Run(fmt.Sprint(at), func(t *testing.T) {
			t.Parallel()
			m := full(t)
			drawAll(t, m, []string{m.runs[0].ID, m.runs[1].ID, "missing", ""}[at])
		})
	}
	m := full(t)
	m.width, m.height = 30, 5
	if text := screen(m); !strings.Contains(text, "larger") {
		t.Errorf("small window: %q", text)
	}
}

func drawAll(t *testing.T, m *model, id string) {
	m.choose(id)
	refresh(t, m)
	for _, size := range [][2]int{{50, 14}, {60, 20}, {75, 24}, {76, 24}, {80, 24}, {120, 40}, {250, 70}} {
		m.width, m.height = size[0], size[1]
		for m.pane = range panes {
			for _, m.view = range []view{viewBest, viewOutput, viewTests, viewFiles} {
				for _, m.scroll = range []int{0, 3, 100000} {
					for i, ask := range []*question{nil, nil, {text: "Sure?", more: "Nothing is lost.", answers: []action{{"a", "Answer one", nil}, {"b", "Better not", nil}, {"c", "Close and let it run", nil}}, chosen: 1}} {
						m.ask, m.help = ask, i == 1
						text := m.draw()
						lines := strings.Split(text, "\n")
						if len(lines) != m.height {
							t.Fatalf("%v pane %d view %d ask %d: %d lines", size, m.pane, m.view, i, len(lines))
						}
						for n, line := range lines {
							if width := ansi.StringWidth(line); width != m.width {
								t.Fatalf("%v pane %d view %d: line %d has width %d: %q", size, m.pane, m.view, n, width, line)
							}
						}
						rest := colors.ReplaceAllString(text, "")
						if strings.ContainsAny(rest, "\x1b\a\r\t\u202e") {
							t.Fatalf("a control code is on the screen: %q", rest)
						}
						if strings.Contains(rest, "╳") {
							t.Fatalf("%v pane %d ask %d: two lines meet without a sign:\n%s", size, m.pane, i, rest)
						}
					}
				}
			}
		}
	}
}

func TestViews(t *testing.T) {
	m := full(t)
	if text := screen(m); !strings.Contains(text, "1 running, 0 waiting") || !strings.Contains(text, "0 passed, 1 others") || !strings.Contains(text, "╡ RUNNING ╞") || !strings.Contains(text, "│ compiling") || !strings.Contains(text, "live") {
		t.Errorf("the running run is not shown first:\n%s", text)
	}
	press(m, "down")
	refresh(t, m)
	if text := screen(m); !strings.Contains(text, "4 passed, 1 failed") || !strings.Contains(text, "a.js:7") {
		t.Errorf("the failed test is not shown at once:\n%s", text)
	}
	if text := screen(m); !strings.Contains(text, "╡ FAILED ╞") || !strings.Contains(text, "► ") {
		t.Errorf("the result is not named:\n%s", text)
	}
	press(m, "o")
	if text := screen(m); !strings.Contains(text, "● Blocked x") || strings.Contains(text, "a.js:7") {
		t.Errorf("no output:\n%s", text)
	}
	press(m, "f")
	if text := screen(m); !strings.Contains(text, "dist/app") || !strings.Contains(text, "5.0 MB") {
		t.Errorf("no files:\n%s", text)
	}
	m.pane = paneSteps
	press(m, "home")
	if text := screen(m); !strings.Contains(text, "Output of Prepare") || !strings.Contains(text, "● Copied") {
		t.Errorf("no output of an earlier step:\n%s", text)
	}
}

func TestMessagesOfHarbourStandOut(t *testing.T) {
	m := full(t)
	r := &row{lines: []line{{text: "● Blocked nothing"}, {text: "Waiting for another run to end", harbour: true}}}
	want := "│ ● Blocked nothing\n● Waiting for another\n  run to end"
	if got := ansi.Strip(strings.Join(m.output(r, 23, 10), "\n")); got != want {
		t.Errorf("%q", got)
	}
}

func TestHelp(t *testing.T) {
	m := full(t)
	press(m, "right")
	if text := screen(m); !strings.Contains(text, "Ends this run and removes its virtual machine.") {
		t.Errorf("the chosen entry is not explained:\n%s", text)
	}
	press(m, "?")
	if text := screen(m); !strings.Contains(text, "╡ Help ╞") && !strings.Contains(text, "═╡ Help") || !strings.Contains(text, "go to the next pane") {
		t.Errorf("no help:\n%s", text)
	}
	if quits(press(m, "q")) || m.help {
		t.Error("a key must only close the help")
	}
	press(m, "?")
	if !quits(press(m, "ctrl+c")) {
		t.Error("Ctrl+C does not work in the help")
	}
}

func TestExplanations(t *testing.T) {
	m := full(t)
	m.Folder = "/p/other"
	for _, o := range m.runs {
		m.choose(o.ID)
		refresh(t, m)
		m.inMenu = true
		for _, action := range m.actions() {
			if m.action = action.id; len(ansi.Strip(m.explain())) < 20 {
				t.Errorf("the entry %s is not explained", action.id)
			}
		}
	}
}

func TestChart(t *testing.T) {
	begin := time.Now()
	at := func(second int) time.Time { return begin.Add(time.Duration(second) * time.Second) }
	m := &model{now: at(8)}
	o := &run.Overview{Plan: run.Plan{Started: begin, Project: "/p", Steps: []string{"A", "B", "C"}}, State: run.Running}
	m.log = &log{rows: []*row{
		{state: run.Passed, begin: begin, took: 2 * time.Second},
		{state: run.Failed, begin: at(2), took: 3 * time.Second},
		{state: run.Running, begin: at(5)},
		{},
	}}
	want := []string{" ██······", " ··███···", " ·····███", " ········"}
	if got := m.chart(o, 8); ansi.Strip(strings.Join(got, "|")) != strings.Join(want, "|") {
		t.Errorf("%q", ansi.Strip(strings.Join(got, "|")))
	}
	// An earlier run that passed says how long the rest takes.
	old := &run.Result{Status: run.Passed, Milliseconds: 16000, Steps: []run.StepResult{{Milliseconds: 3000}, {Milliseconds: 7000}, {Milliseconds: 4000}}}
	m.runs = []*run.Overview{{Plan: o.Plan, State: run.Passed, Result: old}}
	want = []string{" █·······", " ·█▌·····", " ··▐█····", " ······░░"}
	if got := m.chart(o, 8); ansi.Strip(strings.Join(got, "|")) != strings.Join(want, "|") {
		t.Errorf("%q", ansi.Strip(strings.Join(got, "|")))
	}
}

func TestStopNeedsAnAnswer(t *testing.T) {
	m := full(t)
	press(m, "s")
	if m.ask == nil || !strings.Contains(screen(m), "Stop this run?") {
		t.Fatal("there was no question")
	}
	press(m, "enter") // The first answer is No.
	if m.ask != nil || m.ending != "" {
		t.Error("the run was stopped by the first answer")
	}
	press(m, "s", "esc", "s", "y")
	if m.ending != m.chosen {
		t.Error("the run was not stopped")
	}
}

func TestMenu(t *testing.T) {
	m := full(t)
	labels := func() (out []string) {
		letters := map[string]bool{}
		for _, action := range m.actions() {
			letter := strings.ToLower(action.label[:1])
			if letters[letter] || strings.Contains("hjklg", letter) {
				t.Errorf("the key %s has two meanings", letter)
			}
			letters[letter] = true
			out = append(out, action.id)
		}
		return out
	}
	if got := fmt.Sprint(labels()); got != "[output stop new quit]" {
		t.Error(got)
	}
	press(m, "right")
	if m.action != "stop" {
		t.Error(m.action)
	}
	press(m, "down") // The other run has ended, so it has no Stop.
	refresh(t, m)
	if got := fmt.Sprint(labels()); got != "[output tests files copy again new quit]" {
		t.Error(got)
	}
	if actions := m.actions(); actions[m.at(actions)].id != "output" {
		t.Error("a missing entry was replaced by one that does something")
	}
	var folder string
	m.Launch = func(name string) (*Launched, error) {
		folder = name
		return &Launched{ID: "20260101-000099-abcdef"}, nil
	}
	m.Update(press(m, "n")())
	if folder != "/p/other" || m.chosen != "20260101-000099-abcdef" || !strings.Contains(screen(m), "Starting") {
		t.Errorf("%q %q", folder, m.chosen)
	}
	press(m, "left", "left", "left", "left", "left", "left", "left", "right", "right", "right", "right", "right", "right", "right", "right")
	if !quits(press(m, "enter")) {
		t.Error("the last entry does not quit")
	}
}

func TestLeaving(t *testing.T) {
	m := full(t)
	if !quits(press(m, "q")) {
		t.Error("looking around needs no question")
	}
	m.First = &Launched{ID: m.runs[0].ID}
	if quits(press(m, "ctrl+c")) || m.ask == nil {
		t.Fatal("the panel closed without a question")
	}
	press(m, "enter")
	if m.ask != nil {
		t.Error("the first answer goes back to the run")
	}
	if press(m, "ctrl+c"); !quits(press(m, "ctrl+c")) {
		t.Error("the second Ctrl+C does not close the panel")
	}
	m.ask, m.First = nil, &Launched{ID: m.runs[1].ID}
	if !quits(press(m, "q")) {
		t.Error("an ended run needs no question")
	}
}

func TestClosingByItself(t *testing.T) {
	m := full(t)
	m.First = &Launched{ID: m.runs[0].ID}
	refresh(t, m)
	if !m.closes.IsZero() {
		t.Error("the panel would close during the run")
	}
	m.First = &Launched{ID: m.runs[1].ID}
	refresh(t, m)
	if !strings.Contains(screen(m), "closes in 10s") {
		t.Errorf("no warning:\n%s", screen(m))
	}
	late := frameMsg(time.Now().Add(closeTime + time.Second))
	if _, command := m.Update(late); !quits(command) {
		t.Error("the panel stayed open")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if _, command := m.Update(late); command == nil || m.touched == false {
		t.Error("a key did not keep the panel open")
	} else if _, quit := command().(tea.QuitMsg); quit {
		t.Error("a key did not keep the panel open")
	}
}

func TestRunThatNeverStarted(t *testing.T) {
	m := newModel(Options{Data: t.TempDir(), First: &Launched{ID: "20260101-000001-abcdef"}})
	if _, command := m.Update(goneMsg(m.First.ID)); !quits(command) {
		t.Error("the panel waits for a run that has ended")
	}
}

func TestLongLog(t *testing.T) {
	l := newLog(&run.Overview{Plan: run.Plan{Steps: []string{"A"}}, State: run.Running})
	var events []run.Event
	for i := range 3 * maxLines {
		events = append(events, run.Event{Step: "A", Source: run.Stdout, Text: fmt.Sprint(i)})
	}
	l.add(events)
	r := l.rows[1]
	if len(r.lines) > maxLines+maxLines/4 || len(r.lines)+r.missed != len(events) || r.lines[len(r.lines)-1].text != fmt.Sprint(len(events)-1) {
		t.Errorf("%d lines, %d missed", len(r.lines), r.missed)
	}
}

func TestProgress(t *testing.T) {
	data := t.TempDir()
	save(t, data, 1, "x", nil, &run.Result{Status: run.Passed, Milliseconds: 10000, Steps: []run.StepResult{{Name: "Build", Status: run.Passed, Milliseconds: 4000}, {Name: "Tests x", Status: run.Passed, Milliseconds: 4000}}})
	now := time.Now()
	build := run.StepResult{Name: "Build", Status: run.Passed, Milliseconds: 4000}
	save(t, data, 2, "x", []run.Event{
		{Step: "Build", Source: run.Begin, Text: "Build", Time: now.Add(-6 * time.Second)}, {Step: "Build", Source: run.End, Result: &build},
		{Step: "Tests x", Source: run.Begin, Text: "Tests x", Time: now.Add(-2 * time.Second)},
	}, nil)
	m := newModel(Options{Data: data})
	refresh(t, m)
	m.now = now
	if done, left := m.progress(m.current()); left != 2*time.Second || done < 0.79 || done > 0.81 {
		t.Errorf("%v done, %v left", done, left)
	}
	for after, want := range map[time.Duration]string{1500 * time.Millisecond: "about 0.5s left", 3 * time.Second: "longer than last time"} {
		m.now = now.Add(after)
		if got := m.headline(m.current(), 80)[0]; !strings.Contains(got, want) {
			t.Errorf("after %v: %q", after, got)
		}
	}
}
