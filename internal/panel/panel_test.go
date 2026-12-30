// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package panel

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mughr4m/harbour/internal/gate"
	"github.com/mughr4m/harbour/internal/junit"
	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/source"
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
		if err := os.MkdirAll(filepath.Join(folder, "files"), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, file := range result.Files {
			write(filepath.Join("files", file.SHA256), "a file")
		}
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
		m.touched, m.note = true, ""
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
	sites := []gate.Traffic{{Site: "pypi.org", Received: 3 << 20}, {Site: hostile, Sent: 1}, {}, {}, {}, {}, {}}
	tests := &run.Tests{Passed: 4, Failed: 1, Failures: []junit.Test{{Group: "shop" + hostile, Name: "rounds" + hostile, File: "a.js", Line: 7, Message: "expected " + hostile, Details: strings.Repeat("long detail ", 40) + "\n" + hostile}}}
	return &run.Result{
		Status: run.Failed, Reason: "it failed because of " + hostile, Milliseconds: 9000, Tests: tests,
		Steps: []run.StepResult{{Name: "Build", Status: run.Passed, Milliseconds: 5000}, {Name: "Tests " + hostile, Status: run.Failed, Milliseconds: 1000, Tests: tests, Received: 3 << 20, Sites: sites}},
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

func TestStepShowsItsSites(t *testing.T) {
	m := newModel(Options{})
	step := failedRun().Steps[1]
	o := &run.Overview{State: run.Failed}
	var all string
	for _, line := range m.aboutStep(o, &log{id: o.ID, rows: []*row{{}, {name: step.Name, state: step.Status, result: &step}}}) {
		all += line.name + ": " + line.text + "\n"
	}
	for _, want := range []string{"Sites: 3.0 MB pypi.org\n", "and 2 more\n"} {
		if !strings.Contains(all, want) {
			t.Errorf("%q is missing from:\n%s", want, all)
		}
	}
}

// Every size and menu must fill the window exactly. Otherwise the terminal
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
	m.menu = menuSteps // The first menu would choose a run that is there.
	m.choose(id)
	refresh(t, m)
	sure := &question{text: "Sure?", more: "Nothing is lost.", answers: []answer{{"Answer one", nil}, {"Better not", nil}, {"Close and let it run", nil}}, chosen: 1}
	text, ground := rgb(0xd6d8dc), rgb(0x16181c)
	looks := []theme{blue, gray, simple, ownColors(text, ground)}
	for _, size := range [][2]int{{40, 10}, {59, 20}, {60, 16}, {75, 24}, {76, 24}, {80, 24}, {110, 30}, {250, 70}} {
		m.width, m.height = size[0], size[1]
		for look := range looks {
			m.theme = looks[look]
			for m.menu = range menus {
				for _, m.scroll = range []int{0, 3, 100000} {
					for _, m.ask = range []*question{nil, sure} {
						text := m.draw()
						lines := strings.Split(text, "\n")
						if len(lines) != m.height {
							t.Fatalf("%v menu %d: %d lines", size, m.menu, len(lines))
						}
						for n, line := range lines {
							if width := ansi.StringWidth(line); width != m.width {
								t.Fatalf("%v menu %d: line %d has width %d: %q", size, m.menu, n, width, line)
							}
						}
						rest := colors.ReplaceAllString(text, "")
						if strings.ContainsAny(rest, "\x1b\a\r\t\x00\u202e") {
							t.Fatalf("a control code is on the screen: %q", rest)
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

func TestMenus(t *testing.T) {
	m := full(t)
	has(t, m, "Harbour CI/CD Utility", "1 running", "live", "[RUNNING]", "[FAILED]", "1 test failed", "Item Help", "Steps of live", "Enter Open", "S Stop Run")
	press(m, "down", "enter")
	refresh(t, m)
	has(t, m, "[FAILED]", "Failed Tests", "a.js:7", "4 passed", "1 failed", "Step     2 of 2", "R Run Again")
	press(m, "enter") // The failed tests come first.
	has(t, m, "1 failed, 4 passed, 0 skipped")
	press(m, "left")
	has(t, m, "> Blocked x")
	press(m, "right", "right")
	has(t, m, "dist/app", "5.0 MB", "1 file, 5.0 MB", "C Copy Files")
	m.current().Result.Files[0].Pinned = true
	has(t, m, "[pinned] dist/app")
	m.current().Result.Files[0].Pinned, m.current().Result.Files[0].Removed = false, true
	has(t, m, "removed", "0 files, 0 B")
	press(m, "esc", "home")
	has(t, m, "Output of Prepare", "> Copied")
	press(m, "right", "esc", "esc")
	if m.menu != menuRuns || m.ask != nil {
		t.Error("not in the first menu")
	}
	press(m, "esc") // This asks, because Esc is also pressed too often.
	if m.ask == nil || !strings.Contains(screen(m), "Exit Harbour?") {
		t.Error("no question")
	}
	press(m, "esc")
	press(m, "esc")
	if !quits(press(m, "enter")) {
		t.Error("the answer Yes does not leave")
	}
}

// The left and right keys never stop at a menu that has nothing to show.
func TestTurning(t *testing.T) {
	m := full(t)
	path := func(key string) (out []menu) {
		for range 5 {
			press(m, key)
			out = append(out, m.menu)
		}
		return out
	}
	if got := fmt.Sprint(path("right"), path("left")); got != fmt.Sprint([]menu{1, 2, 5, 0, 1}, []menu{0, 5, 2, 1, 0}) {
		t.Error(got)
	}
	press(m, "4")
	if m.menu != menuRuns || m.note != "This run has no test reports." {
		t.Errorf("menu %d, %q", m.menu, m.note)
	}
	press(m, "3")
	if m.menu != menuOutput || m.note != "" {
		t.Error("the number did not open its menu")
	}
	press(m, "?", "esc")
	if m.menu != menuOutput {
		t.Error("the help does not go back to where it was opened")
	}
	press(m, "1", "down", "5", "1", "up")
	press(m, "2", "1", "down", "5")
	m.choose(m.runs[0].ID) // This run has no files.
	if m.menu != menuSteps {
		t.Errorf("menu %d", m.menu)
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
	press(m, "end", "enter", "-")
	if m.chosen[14:15] != "1" {
		t.Error("not the earlier run")
	}
	if m.beside(1) != nil || m.beside(-1) == nil {
		t.Error("the oldest run has a newer one only")
	}
	press(m, "esc") // The older run stays chosen, in the line of its project.
	if m.chosen[14:15] != "1" || m.place() != 2 || !strings.Contains(screen(m), "1 of 2") {
		t.Errorf("%s is chosen in line %d", m.chosen, m.place())
	}
	press(m, "+")
	if m.chosen[14:15] != "2" {
		t.Error("not the newer run")
	}
	press(m, "+")
	if m.chosen[14:15] != "2" || m.note != "This is the newest run of this project." {
		t.Error(m.note)
	}
	// Without such a choice, a newer run takes the place of the one before.
	save(t, data, 6, "x", nil, &run.Result{Status: run.Passed})
	refresh(t, m)
	if m.chosen[14:15] != "6" {
		t.Errorf("%s is chosen", m.chosen)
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
	if lines := func(s string) []string { return strings.Split(s, "\n")[5:28] }; strings.Join(lines(before), "") != strings.Join(lines(screen(m)), "") {
		t.Error("the text moved while it was read")
	}
	press(m, "end")
	has(t, m, " new ", "live")
	press(m, "up")
	has(t, m, "1 line below")
}

func TestMessagesOfHarbourStandOut(t *testing.T) {
	m := full(t)
	r := &row{lines: []line{{text: "> Blocked nothing"}, {text: "Waiting for another run to end", harbour: true}}}
	want := "  > Blocked nothing\n> Waiting for another\n> run to end"
	lines, _ := m.output(&log{}, r, 22, 10, 0)
	if got := ansi.Strip(strings.Join(lines, "\n")); got != want {
		t.Errorf("%q", got)
	}
}

func TestLines(t *testing.T) {
	m := newModel(Options{Data: t.TempDir()})
	for want, e := range map[string]entry{
		"   ab ......................... [PASSED]":  {name: "ab", state: run.Passed, done: -1},
		"   ab ................. [PASSED]      5s":  {name: "ab", state: run.Passed, done: -1, time: "5s", timed: true},
		"   ab    ███████████░░░░░░░░░░░ [RUNNING]": {name: "ab", state: run.Running, done: 0.5},
		"   ab    ██████████████████████ [RUNNING]": {name: "ab", state: run.Running, done: 9},
		"   ab ......................... [RUNNING]": {name: "ab", state: run.Running, done: -1},
		"   ab ......................... [WAITING]": {name: "ab", state: run.Waiting, done: 0.5},
		"   ab    Lint failed .......... [FAILED]":  {name: "ab", state: run.Failed, done: -1, note: "Lint failed"},
		"   ab    Something much longer… [FAILED]":  {name: "ab", state: run.Failed, done: -1, note: "Something much longer than this"},
		"   ab…fg ...................... [NOT RUN]": {name: "abcdefg", state: run.Skipped, done: -1},
		"   世界 ....................... [PENDING]":   {name: "世界", done: -1},
	} {
		got := ansi.Strip(m.line(e, 5, 42))
		if ansi.StringWidth(got) != 42 {
			t.Errorf("width %d: %q", ansi.StringWidth(got), got)
		}
		if strings.Join(strings.Fields(got), " ") != strings.Join(strings.Fields(want), " ") {
			t.Errorf("%q", got)
		}
	}
}

func TestHelpKeepsItsColumns(t *testing.T) {
	m := newModel(Options{Data: t.TempDir()})
	m.width, m.height = 20, 7
	var a help
	a.say(paint(m.theme.notice, "Waiting.") + " It starts soon enough.")
	a.gauge(0)
	a.fact("Image", "a long name")
	a.fact(" ", "more")
	a.fact("Commit", "") // It is not known.
	c := newCanvas(20, 7, m.theme.page)
	m.drawHelp(c, area{0, 0, 20, 7}, a)
	want := []string{" Waiting. It starts", " soon enough.", " ░░░░░░░░░░░░░   0%", " Image    a long", "          name", "          more", ""}
	for i, line := range strings.Split(ansi.Strip(c.String()), "\n") {
		if strings.TrimRight(line, " ") != want[i] {
			t.Errorf("%q", line)
		}
	}
}

func TestColors(t *testing.T) {
	data := t.TempDir()
	m := newModel(Options{Data: data})
	if m.theme != blue {
		t.Error("the first colors are not blue")
	}
	press(m, "v")
	if m.theme != gray || newModel(Options{Data: data}).theme != gray {
		t.Error("the choice was not saved")
	}
	press(m, "V")
	if m.theme != simple {
		t.Error("the terminal has not told its colors")
	}
	m.Update(tea.ForegroundColorMsg{Color: ansi.RGBColor{R: 0xd6, G: 0xd8, B: 0xdc}})
	if m.theme != simple {
		t.Error("one color is not enough")
	}
	m.Update(tea.BackgroundColorMsg{Color: ansi.RGBColor{R: 0x16, G: 0x18, B: 0x1c}})
	if m.theme != ownColors(0xd6d8dc, 0x16181c) {
		t.Error("the colors of the terminal were not used")
	}
	press(m, "f2")
	if m.theme != blue {
		t.Error("the colors do not start again")
	}
	m.few = true
	m.paintUp()
	if m.theme != simple {
		t.Error("the terminal has only sixteen colors")
	}
	press(m, "v")
	if m.colors != blue.name || m.note == "" {
		t.Error("the choice changed where nobody can see it")
	}
	if err := os.WriteFile(filepath.Join(data, colorsFile), []byte("\x1b[31mPink"), 0o600); err != nil {
		t.Fatal(err)
	}
	if newModel(Options{Data: data}).theme != blue {
		t.Error("an unknown name was used")
	}
}

func TestStopNeedsAnAnswer(t *testing.T) {
	m := full(t)
	press(m, "s")
	if m.ask == nil || !strings.Contains(screen(m), "Stop live?") {
		t.Fatal("there was no question")
	}
	press(m, "enter") // The chosen answer is No.
	if m.ask != nil || m.ending != "" {
		t.Error("the run was stopped by the first answer")
	}
	press(m, "s", "esc", "s", "y")
	if m.ending != m.chosen {
		t.Error("the run was not stopped")
	}
}

// A key has one meaning, in every menu. The legend shows it when it works.
func TestKeys(t *testing.T) {
	m := full(t)
	keys := func() (possible, all string) {
		for _, action := range m.actions() {
			if strings.Contains(all, action.key) || strings.Contains("HJKLG123456?", action.key) {
				t.Errorf("the key %s has two meanings", action.key)
			}
			all += action.key
			if action.not == "" {
				possible += action.key
			} else if action.help == "" {
				t.Errorf("%s has no help", action.label)
			}
		}
		return possible, all
	}
	for m.menu = range menus {
		if possible, all := keys(); possible != "SNVQ" || all != "RSNC-+VQ" {
			t.Errorf("menu %d: %s of %s", m.menu, possible, all)
		}
	}
	press(m, "1", "down")
	if possible, _ := keys(); possible != "RNCVQ" {
		t.Error(possible)
	}
	press(m, "s")
	if m.ask != nil || m.note != "This run has already ended." {
		t.Errorf("%q", m.note)
	}
	press(m, "?")
	has(t, m, "Run Again", "[R]", "[Q]", "Stop This Run", "Starts a new run of this project")
	press(m, "down", "down")
	has(t, m, "► Copy Files to Downloads", "compares their")
	press(m, "end")
	m.height = smallHeight
	has(t, m, "► Exit Harbour")
	m.height = 34
	if !quits(press(m, "enter")) {
		t.Error("Enter does not do the chosen action")
	}
	if !quits(press(m, "f10")) || !quits(press(m, "Q")) {
		t.Error("the keys do not leave")
	}
	var folder string
	m.Launch = func(name, _ string, _ source.Input) (*Launched, error) {
		folder = name
		return &Launched{ID: "20260101-000099-abcdef"}, nil
	}
	m.Update(press(m, "n")())
	if folder != "/p/other" || m.chosen != "20260101-000099-abcdef" || m.menu != menuSteps || !strings.Contains(screen(m), "Starting") {
		t.Errorf("%q %q", folder, m.chosen)
	}
}

// Opening the control menu must not leave an old choice for Enter.
func TestControlStartsAtItsFirstAction(t *testing.T) {
	m := full(t)
	press(m, "down", "6", "end", "esc", "6")
	if actions := m.actions(); actions[m.at(actions)].key != "R" {
		t.Errorf("%s is chosen", actions[m.at(actions)].key)
	}
}

func TestNothingYet(t *testing.T) {
	m := newModel(Options{Data: t.TempDir()})
	m.width, m.height = 80, 24
	refresh(t, m)
	has(t, m, "No runs yet.", "harbour run")
	press(m, "down", "enter", "right", "end", "home", "-", "+", "r", "s", "c", "n")
	has(t, m, "The folder where Harbour was opened has no harbour.yml file.")
	if m.menu != menuControl || m.ask != nil {
		t.Errorf("menu %d", m.menu)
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

func TestRunThatWasCutOff(t *testing.T) {
	data := t.TempDir()
	save(t, data, 1, "x", nil, &run.Result{Status: run.Interrupted, Reason: run.ErrInterrupted.Error(), Steps: []run.StepResult{{Name: "Build", Status: run.Interrupted}}})
	m := newModel(Options{Data: data})
	refresh(t, m)
	m.width, m.height = 100, 30
	has(t, m, "LOST", "Cut off.", "computer was stopped before")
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
	if p := m.progress(m.current(), m.logs[m.chosen]); p.left != 2*time.Second || p.done < 0.79 || p.done > 0.81 {
		t.Errorf("%v done, %v left", p.done, p.left)
	}
	m.width, m.height = 80, 24
	for after, want := range map[time.Duration]string{0: "about 2s", 5 * time.Second: "It takes longer than last"} {
		m.now, m.menu = now.Add(after), menuRuns
		has(t, m, "Running step 2 of 2", want, "█")
	}
	m.now, m.menu = now, menuSteps
	has(t, m, "Previous 4.0s", "50%", "█")
}

func TestGaugeOfTheChosenItem(t *testing.T) {
	m := &model{theme: blue}
	for chosen, want := range map[bool]string{true: "▓▓░░", false: "██░░"} {
		c := newCanvas(10, 1, m.theme.page)
		m.put(c, 0, 0, 10, "   "+m.gauge(0.5, 4), chosen)
		if got := ansi.Strip(c.String()); !strings.Contains(got, want) {
			t.Errorf("chosen %v: got %q, want %q", chosen, got, want)
		}
	}
}

// together is a run with two steps that go on at the same time.
func together(o *run.Overview, lint, test run.Status, now time.Time) *log {
	l := newLog(o)
	l.rows[0].state = run.Passed
	for i, state := range map[int]run.Status{1: run.Passed, 2: lint, 3: test} {
		l.rows[i].state, l.rows[i].begin = state, now.Add(-2*time.Second)
	}
	return l
}

func TestStepsAtTheSameTime(t *testing.T) {
	steps := []string{"Install", "Lint", "Test", "Build"}
	needs := [][]int{{}, {0}, {0}, {1, 2}}
	old := &run.Overview{Plan: run.Plan{ID: "1", Project: "/p", Name: "x", Steps: steps, Needs: needs}, State: run.Passed, Result: &run.Result{Milliseconds: 21000, Steps: []run.StepResult{
		{Name: "Install", Status: run.Passed, Began: 1000, Milliseconds: 5000},
		{Name: "Lint", Status: run.Passed, Began: 6000, Milliseconds: 4000},
		{Name: "Test", Status: run.Passed, Began: 6000, Milliseconds: 10000},
		{Name: "Build", Status: run.Passed, Began: 16000, Milliseconds: 5000},
	}}}
	now := time.Now()
	o := &run.Overview{Plan: run.Plan{ID: "2", Project: "/p", Name: "x", Steps: steps, Needs: needs, Started: now}, State: run.Running}
	m := newModel(Options{Data: t.TempDir()})
	m.width, m.height, m.now, m.menu = 100, 30, now, menuSteps
	m.runs, m.home, m.chosen = []*run.Overview{o, old}, []*run.Overview{o}, "2"
	m.logs["2"] = together(o, run.Running, run.Running, now)

	if got := m.expected(o)[0]; got != time.Second {
		t.Errorf("the first step began after %v", got)
	}
	// Test needs 8 more seconds and Build 5, of 21 in all. Lint does not count.
	if p := m.progress(o, m.logs["2"]); p.left != 13*time.Second || p.done < 0.38 || p.done > 0.39 {
		t.Errorf("%v done, %v left", p.done, p.left)
	}
	if got := ansi.Strip(m.outcome(o)); got != "Running 2 of 4 steps: Lint, Test" {
		t.Error(got)
	}
	m.step = 4
	has(t, m, "Waits for Lint, Test.")
	m.logs["2"] = together(o, run.Passed, run.Running, now)
	has(t, m, "Waits for Test.")

	m.logs["2"] = together(o, run.Failed, run.Running, now)
	has(t, m, "Does not start, because of a", "problem in Lint.")
	if p := m.progress(o, m.logs["2"]); p.left != 8*time.Second {
		t.Errorf("after a failure, only the step that runs is left: %v", p.left)
	}
	m.step = follow
	if got := ansi.Strip(m.outcome(o)); got != "Problem in Lint. Running step 3 of 4: Test" || m.shown(m.logs["2"]) != 2 {
		t.Errorf("%q, step %d", got, m.shown(m.logs["2"]))
	}
	o.State, o.Result = run.Failed, &run.Result{Steps: []run.StepResult{{Name: "Lint", Status: run.Failed}, {Name: "Test", Status: run.Failed}}}
	if got := ansi.Strip(m.outcome(o)); got != "2 steps failed: Lint, Test" {
		t.Error(got)
	}
}

// set saves the versions of one start. A version without a result goes on.
func set(t *testing.T, data string, number int, all []string, results map[string]*run.Result) string {
	t.Helper()
	id := fmt.Sprintf("20260101-0000%02d-abcdef", number)
	at := 0
	for _, name := range all {
		result, started := results[name]
		if !started {
			continue
		}
		at++
		o := save(t, data, number, "shop", nil, result)
		member := run.Member{Set: id, VersionName: name, SetSize: len(results), AllVersions: all}
		o.Plan.Member, o.Plan.ID = member, fmt.Sprintf("%s-%02d", id, at)
		write := func(file string, value any) {
			text, err := json.Marshal(value)
			if err == nil {
				err = os.WriteFile(filepath.Join(o.Folder, file), text, 0o600) // The lock stays.
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		write("run.json", o.Plan)
		if result != nil {
			result.Member, result.ID = member, o.Plan.ID
			write("result.json", result)
		}
		if err := os.Rename(o.Folder, filepath.Join(filepath.Dir(o.Folder), o.Plan.ID)); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func TestVersionsInThePanel(t *testing.T) {
	data := t.TempDir()
	passed := func() *run.Result { return &run.Result{Status: run.Passed, Milliseconds: 1000} }
	set(t, data, 1, []string{"python 3.11", "python 3.12"}, map[string]*run.Result{"python 3.11": passed(), "python 3.12": passed()})
	all := []string{"python 3.12", "python 3.13", "python 3.14"}
	set(t, data, 2, all, map[string]*run.Result{"python 3.12": passed(), "python 3.13": failedRun(), "python 3.14": passed()})
	third := set(t, data, 3, all, map[string]*run.Result{"python 3.13": nil})
	m := newModel(Options{Data: data})
	m.width, m.height = 110, 34
	refresh(t, m)

	// The newest run of each version that the recipe has now, in its order.
	if len(m.home) != 3 || m.home[0].VersionName != "python 3.12" || m.home[1].Set != third || m.home[2].VersionName != "python 3.14" {
		t.Fatalf("%d lines", len(m.home))
	}
	has(t, m, "shop: python 3.12", "shop: python 3.13", "shop: python 3.14", "RUNNING")

	press(m, "home")
	if number, total, _ := m.history(m.current()); number != 2 || total != 2 {
		t.Errorf("run %d of %d, but the first version ran twice", number, total)
	}
	var folder, only string
	var input source.Input
	m.Launch = func(name, version string, of source.Input) (*Launched, error) {
		folder, only, input = name, version, of
		return nil, errors.New("not now")
	}
	press(m, "o")()
	if folder != "/p/shop" || only != "python 3.12" {
		t.Errorf("%q %q", folder, only)
	}
	m.current().Input = source.Input{Commit: "v1.0"}
	press(m, "r")()
	if only != "" || input.Commit != "v1.0" {
		t.Errorf("run again must take all versions of the same commit, not %q and %+v", only, input)
	}
	m.current().Input = source.Input{}
	press(m, "down", "6")
	has(t, m, "Run All Versions Again", "Run Only This Version")
	press(m, "s")
	has(t, m, "Stop shop?")

	if m.over(third) || !m.over("20260101-000002-abcdef") {
		t.Error("a set is over when all of its versions are")
	}
}

func TestPanelOpensWithAllVersions(t *testing.T) {
	data := t.TempDir()
	id := set(t, data, 1, []string{"a", "b"}, map[string]*run.Result{"a": nil, "b": nil})
	m := newModel(Options{Data: data, First: &Launched{ID: id}})
	m.width, m.height = 110, 34
	refresh(t, m)
	if m.menu != menuRuns || m.current() == nil || m.current().VersionName != "a" {
		t.Errorf("menu %d, chosen %q", m.menu, m.chosen)
	}
	press(m, "s")
	has(t, m, "All 2 versions stop.")
	press(m, "esc", "ctrl+c")
	has(t, m, "The run is not finished.", "Stop the Run")
}

func TestVersionThatDidNotStart(t *testing.T) {
	data := t.TempDir()
	set(t, data, 1, []string{"b"}, map[string]*run.Result{"b": {Status: run.Canceled, Reason: "x"}})
	m := newModel(Options{Data: data})
	m.width, m.height = 110, 34
	refresh(t, m)
	press(m, "enter")
	has(t, m, "Not started, because another", "version did not pass")
}

func TestShortNamesKeepTheVersion(t *testing.T) {
	o := &run.Overview{Plan: run.Plan{Member: run.Member{VersionName: "python 3.13"}}}
	if got := shorten("a very long project name", o, 24); got != "a very lon…: python 3.13" {
		t.Errorf("%q", got)
	}
	for width := 1; width < 40; width++ {
		if got := shorten("a long project", o, width); ansi.StringWidth(got) > width {
			t.Errorf("%q is wider than %d", got, width)
		}
	}
	// Two long versions that differ only at the end stay different.
	o.VersionName = "debian:13-slim, DATABASE=postgres"
	first := shorten("shop", o, 28)
	o.VersionName = "debian:13-slim, DATABASE=sqlite"
	if second := shorten("shop", o, 28); first == second || !strings.HasPrefix(second, "shop: debian") || !strings.HasSuffix(second, "sqlite") {
		t.Errorf("%q and %q", first, second)
	}
}

// Two versions with long names must not look the same in the smallest window.
func TestLongVersionsInASmallWindow(t *testing.T) {
	data := t.TempDir()
	all := []string{"debian:13-slim, DATABASE=postgres", "debian:13-slim, DATABASE=sqlite"}
	set(t, data, 1, all, map[string]*run.Result{all[0]: {Status: run.Passed}, all[1]: failedRun()})
	m := newModel(Options{Data: data})
	m.width, m.height = smallWidth, smallHeight
	refresh(t, m)
	for _, end := range []string{"postgres ", "sqlite "} {
		if !slices.ContainsFunc(strings.Split(screen(m), "\n"), func(line string) bool {
			return strings.Contains(line, "shop: debian") && strings.Contains(line, end)
		}) {
			t.Errorf("%q is missing:\n%s", end, screen(m))
		}
	}
}

// The steps of a part start with the same words, so the end must stay visible.
func TestLongStepNames(t *testing.T) {
	o := &run.Overview{Plan: run.Plan{ID: "1", Project: "/p", Name: "x", Steps: []string{"packages/server: Install", "packages/server: Unit tests"}}, State: run.Running}
	m := newModel(Options{Data: t.TempDir()})
	m.width, m.height, m.now, m.menu = 80, 24, time.Now(), menuSteps
	m.runs, m.home, m.chosen = []*run.Overview{o}, []*run.Overview{o}, "1"
	m.logs["1"] = newLog(o)
	has(t, m, "Install .", "tests .")
	for width := range 30 {
		if got := middle("世界packages/server: Install", width); ansi.StringWidth(got) > width {
			t.Errorf("%q is wider than %d", got, width)
		}
	}
}
