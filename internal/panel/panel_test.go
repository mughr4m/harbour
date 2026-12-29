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
	m.Update(listMsg{runs, freeDisk(m.Data), err})
	for range 5 {
		m.now = time.Now()
		perform(m, m.read())
	}
}

// perform does what a command asks for, once.
func perform(m *model, command tea.Cmd) {
	if command == nil {
		return
	}
	switch message := command().(type) {
	case tea.BatchMsg:
		for _, command := range message {
			perform(m, command)
		}
	case nil:
	default:
		m.Update(message)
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
	m.level = levelRun // The first level would choose a run that is there.
	m.choose(id)
	refresh(t, m)
	sure := &question{text: "Sure?", more: "Nothing is lost.", answers: []action{{"a", "Answer one", nil}, {"b", "Better not", nil}, {"c", "Close and let it run", nil}}, chosen: 1}
	for _, size := range [][2]int{{40, 10}, {50, 14}, {60, 20}, {75, 24}, {76, 24}, {80, 24}, {109, 30}, {110, 30}, {250, 70}} {
		m.width, m.height = size[0], size[1]
		for _, m.few = range []bool{true, false} {
			text, ground := rgb(0xd6d8dc), rgb(0x16181c)
			m.text, m.ground = &text, &ground
			m.color()
			for _, m.level = range []level{levelRuns, levelRun, levelText} {
				for _, m.view = range []view{viewOutput, viewTests, viewFiles} {
					for _, m.scroll = range []int{0, 3, 100000} {
						for _, m.ask = range []*question{nil, sure} {
							text := m.draw()
							lines := strings.Split(text, "\n")
							if len(lines) != m.height {
								t.Fatalf("%v level %d view %d: %d lines", size, m.level, m.view, len(lines))
							}
							for n, line := range lines {
								if width := ansi.StringWidth(line); width != m.width {
									t.Fatalf("%v level %d view %d: line %d has width %d: %q", size, m.level, m.view, n, width, line)
								}
							}
							rest := colors.ReplaceAllString(text, "")
							if strings.ContainsAny(rest, "\x1b\a\r\t\u202e") {
								t.Fatalf("a control code is on the screen: %q", rest)
							}
						}
					}
				}
			}
		}
	}
}

func has(t *testing.T, m *model, parts ...string) {
	t.Helper()
	text := screen(m)
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("%q is not on the screen:\n%s", part, text)
		}
	}
}

func TestLevels(t *testing.T) {
	m := full(t)
	has(t, m, "1 running", "live", "step 1 of 2", "1 test failed: shop", "Open")
	press(m, "down", "enter")
	refresh(t, m)
	has(t, m, "Harbour › a", "1 test failed, 4 passed", "Failed tests", "a.js:7", "Tests", "Output", "Files")
	press(m, "enter") // The failed tests come first.
	has(t, m, "› Tests", "1 failed, 4 passed, 0 skipped")
	press(m, "o")
	has(t, m, "┃  Blocked x")
	press(m, "f")
	has(t, m, "› Files", "dist/app", "5.0 MB", "Copy to Downloads")
	press(m, "esc", "home")
	has(t, m, "Output of Prepare", "┃  Copied")
	press(m, "esc", "esc", "esc") // The last one has nothing to go back to.
	if m.level != levelRuns {
		t.Error("not on the first level")
	}
	has(t, m, "Quit")
}

// Enter must never do something that was chosen before the list moved.
func TestMovingPutsTheMenuBack(t *testing.T) {
	m := full(t)
	press(m, "right")
	if actions := m.actions(); actions[m.at(actions)].id != "stop" {
		t.Fatal("the second entry is not chosen")
	}
	press(m, "down", "up", "enter")
	if m.ask != nil || m.level != levelRun {
		t.Error("Enter did not open the run")
	}
	press(m, "right", "esc", "enter")
	if m.ask != nil || m.level != levelRun {
		t.Error("another level kept the choice")
	}
}

func TestEachProjectOnce(t *testing.T) {
	data := t.TempDir()
	save(t, data, 1, "x", nil, &run.Result{Status: run.Passed})
	save(t, data, 2, "x", nil, &run.Result{Status: run.Failed})
	save(t, data, 3, "y", nil, nil)
	save(t, data, 4, "y", nil, &run.Result{Status: run.Passed})
	save(t, data, 5, "y", nil, &run.Result{Status: run.Passed})
	m := newModel(Options{Data: data})
	m.width, m.height = 80, 24
	refresh(t, m)
	numbers := func() (out string) {
		for _, o := range m.home {
			out += o.ID[14:15]
		}
		return out
	}
	if got := numbers(); got != "532" { // The newest, and one that goes on.
		t.Error(got)
	}
	press(m, "end", "enter", "e")
	if m.chosen[14:15] != "1" {
		t.Error("not the earlier run")
	}
	if m.beside(1) != nil || m.beside(-1) == nil {
		t.Error("the oldest run has a newer one only")
	}
	press(m, "esc") // The list has only the newest run of this project.
	if m.chosen[14:15] != "2" {
		t.Errorf("%s is chosen", m.chosen)
	}
	press(m, "enter", "e", "n")
	if m.chosen[14:15] != "2" {
		t.Error("not the newer run")
	}
}

func TestReading(t *testing.T) {
	m := full(t)
	l := m.log()
	l.add([]run.Event{{Step: "Build", Source: run.Stdout, Text: "first"}})
	for i := range 100 {
		l.add([]run.Event{{Step: "Build", Source: run.Stdout, Text: fmt.Sprintf("line %d.", i)}})
	}
	press(m, "enter", "enter")
	has(t, m, "line 99.", "live")
	press(m, "home")
	has(t, m, "compiling", "first", "lines below")
	before := screen(m)
	m.Update(logMsg{log: l, events: []run.Event{{Step: "Build", Source: run.Stdout, Text: "new"}}})
	if lines := func(s string) []string { return strings.Split(s, "\n")[3:28] }; strings.Join(lines(before), "") != strings.Join(lines(screen(m)), "") {
		t.Error("the text moved while it was read")
	}
	press(m, "end")
	has(t, m, "   new", "live")
	press(m, "up")
	has(t, m, "1 line below")
}

func TestMessagesOfHarbourStandOut(t *testing.T) {
	m := full(t)
	r := &row{lines: []line{{text: "┃  Blocked nothing"}, {text: "Waiting for another run to end", harbour: true}}}
	want := "   ┃  Blocked nothing\n┃  Waiting for another\n┃  run to end"
	lines, _ := m.output(&log{}, r, 23, 10, 0)
	if got := ansi.Strip(strings.Join(lines, "\n")); got != want {
		t.Errorf("%q", got)
	}
}

func TestProgressLine(t *testing.T) {
	m := newModel(Options{})
	for part, want := range map[float64]string{-1: "──────", 0: "──────", 0.5: "━━━───", 0.6: "━━━╾──", 1: "━━━━━━", 7: "━━━━━━"} {
		if got := ansi.Strip(m.line(part, 6)); got != want {
			t.Errorf("%v: %s", part, got)
		}
	}
}

func TestColorsOfTheTerminal(t *testing.T) {
	m := newModel(Options{Data: t.TempDir()})
	m.Update(tea.ForegroundColorMsg{Color: ansi.RGBColor{R: 0xd6, G: 0xd8, B: 0xdc}})
	if m.theme != simple {
		t.Error("one color is not enough")
	}
	m.Update(tea.BackgroundColorMsg{Color: ansi.RGBColor{R: 0x16, G: 0x18, B: 0x1c}})
	if m.theme != newTheme(0xd6d8dc, 0x16181c) {
		t.Error("the colors were not used")
	}
	m.few = true
	m.color()
	if m.theme != simple {
		t.Error("the terminal has only sixteen colors")
	}
}

func TestStopNeedsAnAnswer(t *testing.T) {
	m := full(t)
	press(m, "s")
	if m.ask == nil || !strings.Contains(screen(m), "Stop live?") {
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
			if letters[letter] || strings.Contains("hjklg", letter) || letter == "q" && action.id != "quit" {
				t.Errorf("the key %s has two meanings", letter)
			}
			letters[letter] = true
			out = append(out, action.id)
		}
		return out
	}
	if got := fmt.Sprint(labels()); got != "[open stop new quit]" {
		t.Error(got)
	}
	press(m, "down")
	if got := fmt.Sprint(labels()); got != "[open again new quit]" {
		t.Error(got)
	}
	press(m, "enter")
	refresh(t, m)
	if got := fmt.Sprint(labels()); got != "[tests output files again back]" {
		t.Error(got)
	}
	press(m, "f")
	if got := fmt.Sprint(labels()); got != "[back output tests copy]" {
		t.Error(got)
	}
	m.action = "stop" // As if the run had ended a moment ago.
	if actions := m.actions(); actions[m.at(actions)].id != "back" {
		t.Error("a missing entry was replaced by one that does something")
	}
	press(m, "esc", "esc")
	var folder string
	m.Launch = func(name string) (*Launched, error) {
		folder = name
		return &Launched{ID: "20260101-000099-abcdef"}, nil
	}
	m.Update(press(m, "n")())
	if folder != "/p/other" || m.chosen != "20260101-000099-abcdef" || m.level != levelRun || !strings.Contains(screen(m), "Starting") {
		t.Errorf("%q %q", folder, m.chosen)
	}
	press(m, "esc", "right", "right", "right", "right", "right")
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
	if !quits(press(m, "q")) {
		t.Error("the run goes on, so q needs no question")
	}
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
	if !quits(press(m, "ctrl+c")) {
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
	if !strings.Contains(screen(m), "Closes in 10s") {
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
	if done, left := m.progress(m.current(), m.logs[m.chosen]); left != 2*time.Second || done < 0.79 || done > 0.81 {
		t.Errorf("%v done, %v left", done, left)
	}
	m.width, m.height = 80, 24
	for after, want := range map[time.Duration]string{1500 * time.Millisecond: "about 5s left", 3 * time.Second: "longer than last time"} {
		m.now = now.Add(after)
		m.level = levelRuns
		has(t, m, want)
		m.level = levelRun
		has(t, m, want)
	}
}
