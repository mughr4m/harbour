// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package panel shows the runs of this computer live in a terminal. It only
// reads what the runs save, so closing it never affects them.
package panel

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/mughr4m/harbour/internal/run"
)

// Options say what the panel shows.
type Options struct {
	Data   string // Harbour's own folder.
	Folder string // A project that the menu offers to run. Empty for none.
	Launch func(folder string) (*Launched, error)
	First  *Launched // A run that was just started. Empty to look around.
}

// Launched is a run in a process of its own.
type Launched struct {
	ID    string
	Ended <-chan struct{} // Closed when the process has ended.
}

const (
	frameTime = 100 * time.Millisecond
	listTime  = 500 * time.Millisecond
	closeTime = 10 * time.Second
	maxLines  = 5000 // Lines kept in memory for each step.
)

// Open shows the panel until the user closes it, and returns the last known
// state of the first run. It is empty if that run never got as far as a folder.
func Open(o Options) (*run.Overview, error) {
	end, err := tea.NewProgram(newModel(o)).Run()
	if err != nil {
		return nil, err
	}
	return end.(*model).first(), nil
}

// level is how deep the user has gone. Every level has one list or text, which
// the up and down keys move, and one menu, which the left and right keys move.
type level int

const (
	levelRuns level = iota // The projects with their newest runs.
	levelRun               // The steps of one run.
	levelText              // One text over the whole window.
)

type view int

const (
	viewOutput view = iota
	viewTests
	viewFiles
)

type model struct {
	Options
	watcher *run.Watcher
	runs    []*run.Overview
	home    []*run.Overview // The runs on the first level.
	chosen  string          // The number of the chosen run.
	logs    map[string]*log // The runs that go on, and the one that is open.
	failure error

	level  level
	view   view   // What the last level shows.
	action string // The chosen entry of the menu. Empty for the first.
	step   int    // The chosen step, or follow.
	scroll int    // Lines from the end of the output, or from the top of a list.
	most   int    // The limit of scroll in the last drawing.
	page   int    // The lines of the text that fit on the screen.
	ask    *question
	note   string
	ending string // The run that was asked to stop.

	touched bool      // The user pressed a key, so the panel stays open.
	closes  time.Time // When it closes by itself.

	now          time.Time
	free         int64 // Bytes on the disk that holds Harbour's folder.
	text, ground *rgb  // The colors of the terminal, if it tells them.
	few          bool  // The terminal has only sixteen colors.
	theme        theme

	width, height int
}

const follow = -1

// question replaces the menu until it is answered.
type question struct {
	text, more string
	answers    []action
	chosen     int
}

func freeDisk(folder string) int64 {
	var stat syscall.Statfs_t
	if syscall.Statfs(folder, &stat) != nil {
		return 0
	}
	return int64(stat.Bavail) * int64(stat.Bsize)
}

type action struct {
	id, label string
	do        func() tea.Cmd
}

type (
	frameMsg time.Time
	listMsg  struct {
		runs []*run.Overview
		free int64
		err  error
	}
	logMsg struct {
		log    *log
		events []run.Event
		last   bool // The run had ended before this was read.
		err    error
	}
	launchedMsg struct {
		run *Launched
		err error
	}
	goneMsg string // The process of this run has ended.
	noteMsg string
)

func newModel(o Options) *model {
	m := &model{Options: o, watcher: run.NewWatcher(o.Data), logs: map[string]*log{}, step: follow, now: time.Now(), theme: simple}
	if o.First != nil {
		m.chosen, m.level = o.First.ID, levelRun
	}
	return m
}

func (m *model) Init() tea.Cmd {
	commands := []tea.Cmd{m.list(0), m.frame(), tea.RequestForegroundColor, tea.RequestBackgroundColor}
	if m.First != nil {
		commands = append(commands, gone(m.First))
	}
	return tea.Batch(commands...)
}

// frame reads often only while something can be read.
func (m *model) frame() tea.Cmd {
	after := listTime
	if slices.ContainsFunc(m.runs, func(o *run.Overview) bool { return o.State == run.Running }) {
		after = frameTime
	}
	return tea.Tick(after, func(t time.Time) tea.Msg { return frameMsg(t) })
}

func (m *model) list(after time.Duration) tea.Cmd {
	return tea.Tick(after, func(time.Time) tea.Msg {
		runs, err := m.watcher.Runs()
		return listMsg{runs, freeDisk(m.Data), err}
	})
}

func gone(launched *Launched) tea.Cmd {
	return func() tea.Msg {
		<-launched.Ended
		return goneMsg(launched.ID)
	}
}

func (m *model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = message.Width, message.Height
	case tea.ColorProfileMsg:
		m.few = message.String() == "ANSI"
		m.color()
	case tea.ForegroundColorMsg:
		if message.Color != nil {
			text := rgbOf(message.Color)
			m.text = &text
			m.color()
		}
	case tea.BackgroundColorMsg:
		if message.Color != nil {
			ground := rgbOf(message.Color)
			m.ground = &ground
			m.color()
		}
	case frameMsg:
		m.now = time.Time(message)
		if !m.closes.IsZero() && !m.touched && m.now.After(m.closes) {
			return m, tea.Quit
		}
		return m, tea.Batch(m.frame(), m.read())
	case listMsg:
		m.runs, m.home, m.free, m.failure = message.runs, newest(message.runs), message.free, message.err
		m.settle()
		if o := m.find(m.ending); o != nil && o.State != run.Running {
			m.ending, m.note = "", ""
		}
		if first := m.first(); first != nil && first.State != run.Running && m.closes.IsZero() {
			m.closes = time.Now().Add(closeTime)
		}
		return m, m.list(listTime)
	case logMsg:
		l := message.log
		l.reading, l.known = false, true
		if m.level == levelText && m.view == viewOutput && m.scroll > 0 && l == m.log() {
			// The text on screen stays where it is when more is printed.
			r := l.rows[m.shown(l)]
			before := len(r.lines) + r.missed
			l.add(message.events)
			m.scroll += len(r.lines) + r.missed - before
		} else {
			l.add(message.events)
		}
		if message.err != nil && l.id == m.chosen {
			m.note = clean(message.err.Error())
		}
		if message.err != nil || message.last && len(message.events) == 0 || m.logs[l.id] != l {
			l.close()
		} else if len(message.events) > 0 {
			return m, m.read() // There can be more.
		}
	case goneMsg:
		// A run that ends before it has a folder explains itself in the terminal.
		if m.known(string(message)) {
			return m, nil
		}
		if m.First != nil && string(message) == m.First.ID {
			return m, tea.Quit
		}
		m.note = "The run did not start. Type harbour run in the project's folder to see why."
	case launchedMsg:
		if message.err != nil {
			m.note = clean(message.err.Error())
			return m, nil
		}
		m.choose(message.run.ID)
		m.enter(levelRun)
		m.note = ""
		return m, gone(message.run)
	case noteMsg:
		m.note = clean(string(message))
	case tea.KeyPressMsg:
		m.touched, m.note = true, ""
		return m, tea.Batch(m.key(message.String()), m.read())
	}
	return m, nil
}

// known looks at the disk, because the list can be half a second old.
func (m *model) known(id string) bool {
	_, err := os.Stat(filepath.Join(m.Data, "runs", id, "run.json"))
	return err == nil
}

func (m *model) find(id string) *run.Overview {
	for _, o := range m.runs {
		if o.ID == id {
			return o
		}
	}
	return nil
}

func (m *model) current() *run.Overview { return m.find(m.chosen) }

func (m *model) first() *run.Overview {
	if m.First == nil {
		return nil
	}
	return m.find(m.First.ID)
}

// newest has each project once, with its newest run, and every run that goes on.
func newest(runs []*run.Overview) []*run.Overview {
	var home []*run.Overview
	seen := map[string]bool{}
	for _, o := range runs {
		if o.State == run.Running || !seen[o.Project] {
			home = append(home, o)
		}
		seen[o.Project] = true
	}
	return home
}

// settle keeps the choice on the first level on something that is there. The
// newest run of the same project takes the place of an older one.
func (m *model) settle() {
	if m.level != levelRuns || len(m.home) == 0 || slices.Contains(m.home, m.current()) {
		return
	}
	at := 0
	if old := m.current(); old != nil {
		at = max(slices.IndexFunc(m.home, func(o *run.Overview) bool { return o.Project == old.Project }), 0)
	}
	m.choose(m.home[at].ID)
}

func (m *model) choose(id string) {
	if id != m.chosen {
		m.chosen, m.step, m.scroll, m.action = id, follow, 0, ""
	}
}

// enter goes to another level.
func (m *model) enter(to level) {
	m.level, m.scroll, m.action = to, 0, ""
	m.settle()
}

func (m *model) color() {
	m.theme = simple
	if m.text != nil && m.ground != nil && !m.few {
		m.theme = newTheme(*m.text, *m.ground)
	}
}

// read continues with the logs of the runs that go on, and of the open one.
func (m *model) read() tea.Cmd {
	var commands []tea.Cmd
	wanted := map[string]bool{}
	for _, o := range m.runs {
		if o.State == run.Running || o.ID == m.chosen && m.level != levelRuns {
			wanted[o.ID] = true
			commands = append(commands, m.readLog(o))
		}
	}
	for id, l := range m.logs {
		if !wanted[id] {
			if !l.reading {
				l.close()
			}
			delete(m.logs, id)
		}
	}
	return tea.Batch(commands...)
}

func (m *model) readLog(o *run.Overview) tea.Cmd {
	l := m.logs[o.ID]
	if l == nil {
		l = newLog(o)
		m.logs[o.ID] = l
	}
	if l.reading || l.closed {
		return nil
	}
	l.reading = true
	last := o.State != run.Running
	return func() tea.Msg {
		if l.tail == nil {
			tail, err := run.OpenLog(o.Folder)
			if errors.Is(err, os.ErrNotExist) && !last {
				err = nil // It appears in a moment.
			}
			if err != nil || tail == nil {
				return logMsg{log: l, last: last, err: err}
			}
			l.tail = tail
		}
		events, err := l.tail.Next()
		return logMsg{l, events, last, err}
	}
}

// log is empty until the log of the chosen run is read.
func (m *model) log() *log { return m.logs[m.chosen] }

func (m *model) key(key string) tea.Cmd {
	if m.ask != nil {
		return m.answer(key)
	}
	switch key {
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup":
		m.move(-m.leap())
	case "pgdown", "space":
		m.move(m.leap())
	case "home", "g":
		m.move(-1 << 30)
	case "end", "G":
		m.move(1 << 30)
	case "left", "h", "shift+tab":
		m.turn(-1)
	case "right", "l", "tab":
		m.turn(1)
	case "enter":
		if actions := m.actions(); len(actions) > 0 {
			return actions[m.at(actions)].do()
		}
	case "esc", "backspace":
		m.back()
	case "q":
		return tea.Quit
	case "ctrl+c":
		return m.leave()
	default:
		for _, action := range m.actions() {
			if strings.EqualFold(action.label[:1], key) {
				return action.do()
			}
		}
	}
	return nil
}

func (m *model) leap() int {
	if m.level == levelText {
		return max(m.page-1, 1)
	}
	return 5
}

// move goes up or down. It also puts the menu back on its first entry, which
// only shows something, so that Enter never does what is out of sight.
func (m *model) move(by int) {
	m.action = ""
	switch m.level {
	case levelRuns:
		if at := slices.Index(m.home, m.current()); at >= 0 {
			m.choose(m.home[min(max(at+by, 0), len(m.home)-1)].ID)
		}
	case levelRun:
		if l := m.log(); l != nil {
			m.step = min(max(m.shown(l)+by, 0), len(l.rows)-1)
			if m.step == l.latest() {
				m.step = follow
			}
		}
	case levelText:
		if m.view == viewOutput {
			by = -by // The output is read from its end.
		}
		m.scroll = min(max(m.scroll+by, 0), m.most)
	}
}

// shown is the chosen step.
func (m *model) shown(l *log) int {
	if m.step == follow {
		return l.latest()
	}
	return m.step
}

// best is what a viewer wants to see of the chosen step first.
func (m *model) best() view {
	if l := m.log(); l != nil {
		if tests := l.rows[m.shown(l)].tests; tests != nil && tests.Failed > 0 {
			return viewTests
		}
	}
	return viewOutput
}

// turn goes left or right in the menu.
func (m *model) turn(by int) {
	if actions := m.actions(); len(actions) > 0 {
		m.action = actions[min(max(m.at(actions)+by, 0), len(actions)-1)].id
	}
}

func (m *model) at(actions []action) int {
	// An entry can disappear, for example when a run ends. The first one only
	// shows something, so a key pressed at that moment does no harm.
	return max(slices.IndexFunc(actions, func(a action) bool { return a.id == m.action }), 0)
}

func (m *model) back() tea.Cmd {
	if m.level > levelRuns {
		m.enter(m.level - 1)
	}
	return nil
}

func (m *model) open(at view) func() tea.Cmd {
	return func() tea.Cmd {
		m.enter(levelText)
		m.view = at
		return nil
	}
}

// actions are the entries of the menu. Every label of one level starts with a
// different letter, which is also its key.
func (m *model) actions() []action {
	o := m.current()
	var actions []action
	add := func(id, label string, do func() tea.Cmd) { actions = append(actions, action{id, label, do}) }
	if m.level == levelText {
		add("back", "Back", m.back)
	}
	if o != nil && m.level == levelRuns {
		add("open", "Open", func() tea.Cmd { m.enter(levelRun); return nil })
	}
	if o != nil && m.level != levelRuns {
		texts := []view{viewOutput}
		if tests := m.tests(); tests != nil && tests.Failed > 0 {
			texts = append(texts, viewTests)
			if m.level == levelRun && m.best() == viewTests {
				slices.Reverse(texts)
			}
		}
		if o.Result != nil && len(o.Result.Files) > 0 {
			texts = append(texts, viewFiles)
		}
		for _, text := range texts {
			switch {
			case m.level == levelText && text == m.view:
			case text == viewOutput:
				add("output", "Output", m.open(text))
			case text == viewTests:
				add("tests", "Tests", m.open(text))
			case text == viewFiles:
				add("files", "Files", m.open(text))
			}
		}
		if m.level == levelText && m.view == viewFiles && o.Result != nil {
			add("copy", "Copy to Downloads", func() tea.Cmd { return export(o.Result) })
		}
	}
	if o != nil && m.level != levelText {
		if o.State == run.Running {
			add("stop", "Stop", func() tea.Cmd { return m.confirm(o) })
		} else if o.Project != "" {
			add("again", "Run again", func() tea.Cmd { return m.launch(o.Project) })
		}
	}
	switch m.level {
	case levelRuns:
		if m.Folder != "" && (o == nil || o.Project != m.Folder) {
			add("new", "New run of "+clean(filepath.Base(m.Folder)), func() tea.Cmd { return m.launch(m.Folder) })
		}
		add("quit", "Quit", func() tea.Cmd { return tea.Quit })
	case levelRun:
		if older := m.beside(1); older != nil {
			add("earlier", "Earlier run", func() tea.Cmd { m.choose(older.ID); return nil })
		}
		if newer := m.beside(-1); newer != nil {
			add("newer", "Newer run", func() tea.Cmd { m.choose(newer.ID); return nil })
		}
		add("back", "Back", m.back)
	}
	return actions
}

// beside is the next older or newer run of the same project.
func (m *model) beside(by int) *run.Overview {
	o := m.current()
	for at := slices.Index(m.runs, o) + by; o != nil && at >= 0 && at < len(m.runs); at += by {
		if m.runs[at].Project == o.Project {
			return m.runs[at]
		}
	}
	return nil
}

func (m *model) launch(folder string) tea.Cmd {
	m.note = "Starting…"
	return func() tea.Msg {
		launched, err := m.Launch(folder)
		return launchedMsg{launched, err}
	}
}

func (m *model) stop(o *run.Overview) tea.Cmd {
	m.note, m.ending = "Stopping. The virtual machine is removed first.", o.ID
	return func() tea.Msg {
		if err := o.Stop(); err != nil {
			return noteMsg(err.Error())
		}
		return nil
	}
}

func (m *model) confirm(o *run.Overview) tea.Cmd {
	m.ask = &question{text: "Stop " + clean(o.Name) + "?", more: "Its virtual machine is removed, and the log stays.", answers: []action{
		{"no", "No", func() tea.Cmd { return nil }},
		{"yes", "Yes, stop it", func() tea.Cmd { return m.stop(o) }},
	}}
	return nil
}

// leave is for Ctrl+C, which usually ends what a command started. So it asks
// while the run that the panel was opened for goes on.
func (m *model) leave() tea.Cmd {
	o := m.first()
	if m.First == nil || o != nil && o.State != run.Running {
		return tea.Quit
	}
	m.ask = &question{text: "The run is not finished.", more: "It can go on without this panel.", answers: []action{
		{"watch", "Keep watching", func() tea.Cmd { return nil }},
		{"close", "Close and let it run", func() tea.Cmd { return tea.Quit }},
	}}
	if o != nil {
		m.ask.answers = append(m.ask.answers, action{"stop", "Stop the run", func() tea.Cmd { return m.stop(o) }})
	}
	return nil
}

func (m *model) answer(key string) tea.Cmd {
	ask := m.ask
	switch key {
	case "left", "h", "shift+tab", "up":
		ask.chosen = max(ask.chosen-1, 0)
	case "right", "l", "tab", "down":
		ask.chosen = min(ask.chosen+1, len(ask.answers)-1)
	case "enter", "space":
		m.ask = nil
		return ask.answers[ask.chosen].do()
	case "esc", "q":
		m.ask = nil
	case "ctrl+c":
		return tea.Quit // The second time. The run goes on.
	default:
		for _, answer := range ask.answers {
			if strings.EqualFold(answer.label[:1], key) {
				m.ask = nil
				return answer.do()
			}
		}
	}
	return nil
}

// tests is known after each step, and complete after the run.
func (m *model) tests() *run.Tests {
	if o := m.current(); o != nil && o.Result != nil {
		return o.Result.Tests
	}
	if l := m.log(); l != nil {
		return l.tests
	}
	return nil
}

func export(result *run.Result) tea.Cmd {
	return func() tea.Msg {
		home, err := os.UserHomeDir()
		if err != nil {
			return noteMsg(err.Error())
		}
		target := filepath.Join(home, "Downloads", "harbour-"+result.ID)
		if err := run.Export(result, target); err != nil {
			return noteMsg("Not copied: " + err.Error())
		}
		return noteMsg(fmt.Sprintf("Copied to %s. Every checksum is correct.", target))
	}
}
