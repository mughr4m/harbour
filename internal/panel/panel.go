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
	Data    string // Harbour's own folder.
	Folder  string // A project that the menu offers to run. Empty for none.
	Version string
	Launch  func(folder string) (*Launched, error)
	First   *Launched // A run that was just started. Empty to look around.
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

type pane int

const (
	paneRuns pane = iota
	paneSteps
	paneText
	panes
)

type view int

const (
	viewBest view = iota // The failed tests of the chosen step, or else its output.
	viewOutput
	viewTests
	viewFiles
)

type model struct {
	Options
	watcher *run.Watcher
	runs    []*run.Overview
	chosen  string // The number of the run on screen.
	log     *log
	failure error

	pane   pane
	view   view
	action string // The chosen entry of the menu.
	step   int    // The chosen step, or follow.
	scroll int    // Lines from the end of the output, or from the top of a list.
	inMenu bool   // The last key moved in the menu, so its entry is explained.
	help   bool
	ask    *question
	note   string
	ending string // The run that was asked to stop.

	touched bool      // The user pressed a key, so the panel stays open.
	closes  time.Time // When it closes by itself.

	now           time.Time
	disk          disk
	few           bool // The terminal has only sixteen colors.
	width, height int
}

const follow = -1

// question replaces the menu until it is answered.
type question struct {
	text, more string
	answers    []action
	chosen     int
}

// disk is the one that holds Harbour's folder.
type disk struct{ free, size int64 }

func diskOf(folder string) disk {
	var stat syscall.Statfs_t
	if syscall.Statfs(folder, &stat) != nil {
		return disk{}
	}
	block := int64(stat.Bsize)
	return disk{int64(stat.Bavail) * block, int64(stat.Blocks) * block}
}

type action struct {
	id, label string
	do        func() tea.Cmd
}

type (
	frameMsg time.Time
	listMsg  struct {
		runs []*run.Overview
		disk disk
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
	m := &model{Options: o, watcher: run.NewWatcher(o.Data), step: follow, now: time.Now()}
	if o.First != nil {
		m.chosen, m.pane = o.First.ID, paneSteps
	}
	return m
}

func (m *model) Init() tea.Cmd {
	commands := []tea.Cmd{m.list(0), m.frame()}
	if m.First != nil {
		commands = append(commands, gone(m.First))
	}
	return tea.Batch(commands...)
}

// frame draws often only while something moves.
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
		return listMsg{runs, diskOf(m.Data), err}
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
	case frameMsg:
		m.now = time.Time(message)
		if !m.closes.IsZero() && !m.touched && m.now.After(m.closes) {
			return m, tea.Quit
		}
		return m, tea.Batch(m.frame(), m.read())
	case listMsg:
		m.runs, m.disk, m.failure = message.runs, message.disk, message.err
		if m.current() == nil && len(m.runs) > 0 && m.First == nil {
			m.choose(m.runs[0].ID)
		}
		if o := m.find(m.ending); o != nil && o.State != run.Running {
			m.ending, m.note = "", ""
		}
		if first := m.first(); first != nil && first.State != run.Running && m.closes.IsZero() {
			m.closes = time.Now().Add(closeTime)
		}
		return m, m.list(listTime)
	case logMsg:
		message.log.reading = false
		if message.log == m.log {
			m.log.add(message.events)
			if message.err != nil {
				m.note = clean(message.err.Error())
			}
			if message.err != nil || message.last && len(message.events) == 0 {
				m.log.close()
			} else if len(message.events) > 0 {
				return m, m.read() // There can be more.
			}
		} else {
			message.log.close()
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
		m.pane, m.note = paneSteps, ""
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

func (m *model) choose(id string) {
	if id != m.chosen {
		m.chosen, m.view, m.step, m.scroll = id, viewBest, follow, 0
	}
}

// read continues with the log of the chosen run.
func (m *model) read() tea.Cmd {
	o := m.current()
	if o == nil {
		return nil
	}
	if m.log == nil || m.log.id != o.ID {
		if m.log != nil && !m.log.reading {
			m.log.close()
		}
		m.log = newLog(o)
	}
	l := m.log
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

func (m *model) key(key string) tea.Cmd {
	if m.help {
		m.help = false
		if key != "ctrl+c" {
			return nil
		}
	}
	if m.ask != nil {
		return m.answer(key)
	}
	m.inMenu = key == "left" || key == "right" || key == "h" || key == "l"
	switch key {
	case "?", "f1":
		m.help = true
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup":
		m.move(-max(1, m.height/2))
	case "pgdown":
		m.move(max(1, m.height/2))
	case "home", "g":
		m.move(-1 << 30)
	case "end", "G":
		m.move(1 << 30)
	case "tab":
		m.pane = (m.pane + 1) % panes
	case "shift+tab":
		m.pane = (m.pane + panes - 1) % panes
	case "left", "h":
		m.turn(-1)
	case "right", "l":
		m.turn(1)
	case "enter", "space":
		actions := m.actions()
		return actions[m.at(actions)].do()
	case "q", "esc", "ctrl+c", "f10":
		return m.leave()
	default:
		for _, action := range m.actions() {
			if strings.EqualFold(action.label[:1], key) {
				m.action = action.id
				return action.do()
			}
		}
	}
	return nil
}

// move goes up or down in the chosen pane.
func (m *model) move(by int) {
	switch m.pane {
	case paneRuns:
		if len(m.runs) == 0 {
			return
		}
		at := slices.IndexFunc(m.runs, func(o *run.Overview) bool { return o.ID == m.chosen })
		m.choose(m.runs[min(max(at+by, 0), len(m.runs)-1)].ID)
	case paneSteps:
		if m.log == nil {
			return
		}
		m.step = min(max(m.shown()+by, 0), len(m.log.rows)-1)
		if m.step == m.log.latest() {
			m.step = follow
		}
		m.view, m.scroll = viewBest, 0
	case paneText:
		if m.seen() == viewOutput {
			by = -by // The output is read from its end.
		}
		m.scroll = max(m.scroll+by, 0) // The drawing knows the other limit.
	}
}

// shown is the step whose output is on screen.
func (m *model) shown() int {
	if m.step == follow {
		return m.log.latest()
	}
	return m.step
}

// seen is the view that is on screen.
func (m *model) seen() view {
	if m.view != viewBest {
		return m.view
	}
	if m.log != nil && m.log.id == m.chosen {
		if tests := m.log.rows[m.shown()].tests; tests != nil && tests.Failed > 0 {
			return viewTests
		}
	}
	return viewOutput
}

// turn goes left or right in the menu.
func (m *model) turn(by int) {
	actions := m.actions()
	m.action = actions[min(max(m.at(actions)+by, 0), len(actions)-1)].id
}

func (m *model) at(actions []action) int {
	// An entry can disappear, for example when a run ends. The first one only
	// changes the view, so a key pressed at that moment does no harm.
	return max(slices.IndexFunc(actions, func(a action) bool { return a.id == m.action }), 0)
}

// actions are the entries of the menu for the chosen run. Every label starts
// with a different letter, which is also its key.
func (m *model) actions() []action {
	o := m.current()
	actions := []action{{"output", "Output", m.look(viewOutput)}}
	if o != nil {
		if tests := m.tests(); tests != nil {
			label := "Tests"
			if tests.Failed > 0 {
				label = fmt.Sprintf("Tests (%d failed)", tests.Failed)
			}
			actions = append(actions, action{"tests", label, m.look(viewTests)})
		}
		if o.Result != nil && len(o.Result.Files) > 0 {
			actions = append(actions,
				action{"files", fmt.Sprintf("Files (%d)", len(o.Result.Files)), m.look(viewFiles)},
				action{"copy", "Copy files", func() tea.Cmd { return export(o.Result) }})
		}
		if o.State == run.Running {
			actions = append(actions, action{"stop", "Stop", func() tea.Cmd { return m.confirm(o) }})
		} else if o.Project != "" {
			actions = append(actions, action{"again", "Run again", func() tea.Cmd { return m.launch(o.Project) }})
		}
	}
	if m.Folder != "" && (o == nil || o.Project != m.Folder) {
		actions = append(actions, action{"new", "New run of " + clean(filepath.Base(m.Folder)), func() tea.Cmd { return m.launch(m.Folder) }})
	}
	return append(actions, action{"quit", "Quit", m.leave})
}

func (m *model) look(at view) func() tea.Cmd {
	return func() tea.Cmd {
		m.view, m.scroll, m.pane = at, 0, paneText
		return nil
	}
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
	m.ask = &question{text: "Stop this run?", more: "Its virtual machine is removed. The log stays.", answers: []action{
		{"no", "No", func() tea.Cmd { return nil }},
		{"yes", "Yes, stop it", func() tea.Cmd { return m.stop(o) }},
	}}
	return nil
}

// leave closes the panel. It asks first when the run that it was opened for is
// not finished.
func (m *model) leave() tea.Cmd {
	o := m.first()
	if m.First == nil || o != nil && o.State != run.Running {
		return tea.Quit
	}
	m.ask = &question{text: "Not finished yet.", more: "The run can go on without this panel.", answers: []action{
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
	if m.log == nil || m.log.id != m.chosen {
		return nil
	}
	return m.log.tests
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
