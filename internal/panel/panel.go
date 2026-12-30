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
	"github.com/mughr4m/harbour/internal/source"
)

// Options say what the panel shows.
type Options struct {
	Data   string                                                           // Harbour's own folder.
	Folder string                                                           // A project that the menu offers to run. Empty for none.
	Launch func(folder, only string, input source.Input) (*Launched, error) // With the name of a version, or all.
	First  *Launched                                                        // A run that was just started. Empty to look around.
}

// Launched is a run in a process of its own.
type Launched struct {
	ID    string          // Of the run, or of the set if the recipe has versions.
	Ended <-chan struct{} // Closed when the process has ended.
}

const (
	frameTime = 250 * time.Millisecond // More often costs much and shows nothing new.
	maxFrames = 20                     // A second. Keys are answered at the next one.
	listTime  = 500 * time.Millisecond
	closeTime = 10 * time.Second
	maxLines  = 5000 // Lines kept in memory for each step.
)

// Open shows the panel until the user closes it.
func Open(o Options) error {
	_, err := tea.NewProgram(newModel(o), tea.WithFPS(maxFrames)).Run()
	return err
}

// menu is one of the menus at the top. The left and right keys go from one to
// the next, and the up and down keys move inside it.
type menu int

const (
	menuRuns    menu = iota // Each project with its newest run.
	menuSteps               // The steps of the chosen run.
	menuOutput              // What the chosen step printed.
	menuTests               // The failed tests of the chosen run.
	menuFiles               // The files that it kept.
	menuControl             // Everything that can be done, with its key.
	menus
)

type model struct {
	Options
	watcher *run.Watcher
	runs    []*run.Overview
	home    []*run.Overview // The runs in the first menu.
	chosen  string          // The number of the chosen run.
	pinned  bool            // It was chosen instead of a newer one.
	logs    map[string]*log // The runs that go on, and the chosen one.
	failure error

	menu    menu
	before  menu   // Where the user was before the last menu.
	step    int    // The chosen step, or follow.
	control string // The key of the chosen action.
	scroll  int    // Lines from the end of the output, or from the top of a list.
	most    int    // The limit of scroll in the last drawing.
	page    int    // The lines of the text that fit on the screen.
	ask     *question
	note    string
	ending  string          // The run that was asked to stop.
	gone    map[string]bool // The runs of this panel whose process has ended.

	touched bool      // The user pressed a key, so the panel stays open.
	closes  time.Time // When it closes by itself.

	now          time.Time
	free         int64  // Bytes on the disk that holds Harbour's folder.
	colors       string // The name of the chosen theme.
	text, ground *rgb   // The colors of the terminal, if it tells them.
	few          bool   // The terminal has only sixteen colors.
	theme        theme

	width, height int
}

const follow = -1

// question is shown in a window until it is answered.
type question struct {
	text, more string
	answers    []answer
	chosen     int
}

func freeDisk(folder string) int64 {
	var stat syscall.Statfs_t
	if syscall.Statfs(folder, &stat) != nil {
		return 0
	}
	return int64(stat.Bavail) * int64(stat.Bsize)
}

type answer struct {
	label string // Its first letter is its key.
	do    func() tea.Cmd
}

// action is something that the user can do from every menu with one key.
type action struct {
	key, label, help string
	not              string // Why it is not possible now.
	do               func() tea.Cmd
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
	m := &model{Options: o, watcher: run.NewWatcher(o.Data), logs: map[string]*log{}, gone: map[string]bool{}, step: follow, now: time.Now(), colors: savedColors(o.Data)}
	m.paintUp()
	if o.First != nil {
		m.chosen, m.menu = o.First.ID, menuSteps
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
		m.few = !slices.Contains([]string{"TrueColor", "ANSI256"}, message.String())
		m.paintUp()
	case tea.ForegroundColorMsg:
		if message.Color != nil {
			text := rgbOf(message.Color)
			m.text = &text
			m.paintUp()
		}
	case tea.BackgroundColorMsg:
		if message.Color != nil {
			ground := rgbOf(message.Color)
			m.ground = &ground
			m.paintUp()
		}
	case frameMsg:
		m.now = time.Time(message)
		if !m.closes.IsZero() && !m.touched && m.now.After(m.closes) {
			return m, tea.Quit
		}
		return m, tea.Batch(m.frame(), m.read())
	case listMsg:
		m.runs, m.home, m.free, m.failure = message.runs, newest(message.runs), message.free, message.err
		if members := m.members(m.chosen); m.current() == nil && len(members) > 0 {
			// A set was started. The first menu shows all of its versions.
			m.choose(members[0].ID)
			if !m.touched {
				m.enter(menuRuns)
			}
		}
		m.settle()
		if m.ending != "" && m.over(m.ending) {
			m.ending, m.note = "", ""
		}
		if m.First != nil && m.closes.IsZero() && m.over(m.First.ID) {
			m.closes = time.Now().Add(closeTime)
		}
		return m, m.list(listTime)
	case logMsg:
		l := message.log
		l.reading, l.known = false, true
		if m.menu == menuOutput && m.scroll > 0 && l == m.log() {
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
		m.gone[string(message)] = true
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
		m.enter(menuSteps)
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
	for _, name := range []string{id, id + "-01"} { // The first version of a set.
		if _, err := os.Stat(filepath.Join(m.Data, "runs", name, "run.json")); err == nil {
			return true
		}
	}
	return false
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

// members are the run with this number, or the versions of the set with it, in
// the order of the recipe.
func (m *model) members(id string) []*run.Overview {
	var members []*run.Overview
	for _, o := range slices.Backward(m.runs) {
		if o.ID == id || o.Set == id && id != "" {
			members = append(members, o)
		}
	}
	return members
}

// over reports whether a run has ended, with all versions that were started.
func (m *model) over(id string) bool {
	members := m.members(id)
	return m.gone[id] || len(members) > 0 && len(members) >= members[0].SetSize && !slices.ContainsFunc(members, goesOn)
}

func goesOn(o *run.Overview) bool { return o.State == run.Running }

// siblings are the versions that were started together with a run, and the run
// itself.
func (m *model) siblings(o *run.Overview) []*run.Overview {
	if o.Set == "" {
		return []*run.Overview{o}
	}
	return m.members(o.Set)
}

// alike reports whether two runs test the same version of the same project.
func alike(a, b *run.Overview) bool {
	return a.Project == b.Project && a.VersionName == b.VersionName
}

// newest has each project once, with its newest run, and every run that goes on.
// A project with versions has a line for each one in its recipe.
func newest(runs []*run.Overview) []*run.Overview {
	var projects []string
	rows := map[string][]*run.Overview{}
	for _, o := range runs {
		have := rows[o.Project]
		switch {
		case len(have) == 0:
			projects = append(projects, o.Project)
		case goesOn(o):
		case slices.ContainsFunc(have, func(other *run.Overview) bool { return alike(o, other) }):
			continue
		case !slices.Contains(have[0].AllVersions, o.VersionName):
			continue // The recipe does not have this version any more.
		}
		rows[o.Project] = append(have, o)
	}
	var home []*run.Overview
	for _, project := range projects {
		row := rows[project]
		order := row[0].AllVersions
		slices.SortStableFunc(row, func(a, b *run.Overview) int {
			return slices.Index(order, a.VersionName) - slices.Index(order, b.VersionName)
		})
		home = append(home, row...)
	}
	return home
}

// settle keeps the choice in the first menu on something that is there. The
// newest run of the same project takes the place of an older one, unless the
// user went back to that one.
func (m *model) settle() {
	if m.menu != menuRuns || len(m.home) == 0 || slices.Contains(m.home, m.current()) || m.pinned && m.current() != nil {
		return
	}
	m.choose(m.home[m.place()].ID)
}

// place is the line of the chosen run in the first menu. An older run is in the
// line of its project and version.
func (m *model) place() int {
	o := m.current()
	if at := slices.Index(m.home, o); at >= 0 || o == nil {
		return max(at, 0)
	}
	return max(slices.IndexFunc(m.home, func(other *run.Overview) bool { return alike(o, other) }), 0)
}

func (m *model) choose(id string) {
	if id != m.chosen {
		m.chosen, m.pinned, m.step, m.scroll = id, false, follow, 0
		if m.why(m.menu) != "" {
			m.enter(menuSteps)
		}
	}
}

// enter goes to another menu.
func (m *model) enter(to menu) {
	if to == menuControl && m.menu != menuControl {
		m.before = m.menu
		m.control = ""
	}
	m.menu, m.scroll = to, 0
	m.settle()
}

// why says why a menu has nothing to show. It is empty for one that has.
func (m *model) why(of menu) string {
	o := m.current()
	switch {
	case of == menuRuns || of == menuControl:
	case o == nil:
		return "There is no run yet."
	case of == menuTests && m.tests() == nil:
		return "This run has no test reports."
	case of == menuFiles && (o.Result == nil || len(o.Result.Files) == 0):
		return "This run kept no files."
	}
	return ""
}

// read continues with the logs of the runs that go on, and of the chosen one.
func (m *model) read() tea.Cmd {
	var commands []tea.Cmd
	wanted := map[string]bool{}
	for _, o := range m.runs {
		if o.State == run.Running || o.ID == m.chosen {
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
	case "1", "2", "3", "4", "5", "6":
		to := menu(key[0] - '1')
		if m.note = m.why(to); m.note == "" {
			m.enter(to)
		}
	case "enter":
		return m.open()
	case "esc", "backspace":
		m.back()
	case "?", "f1":
		m.enter(menuControl)
	case "ctrl+c":
		return m.leave()
	default:
		// These work like the letters, for people who know them from a BIOS.
		if letter := map[string]string{"=": "+", "_": "-", "f2": "v", "f10": "q"}[key]; letter != "" {
			key = letter
		}
		for _, action := range m.actions() {
			if strings.EqualFold(action.key, key) {
				if action.not != "" {
					m.note = action.not
					return nil
				}
				return action.do()
			}
		}
	}
	return nil
}

func (m *model) leap() int {
	switch m.menu {
	case menuOutput, menuTests, menuFiles:
		return max(m.page-1, 1)
	}
	return 5
}

// move goes up or down in the menu.
func (m *model) move(by int) {
	within := func(at, count int) int { return min(max(at+by, 0), count-1) }
	switch m.menu {
	case menuRuns:
		if len(m.home) > 0 {
			m.choose(m.home[within(m.place(), len(m.home))].ID)
		}
	case menuSteps:
		if l := m.log(); l != nil {
			if m.step = within(m.shown(l), len(l.rows)); m.step == l.latest() {
				m.step = follow
			}
		}
	case menuControl:
		possible := slices.DeleteFunc(m.actions(), func(a action) bool { return a.not != "" })
		m.control = possible[within(m.at(possible), len(possible))].key
	default:
		if m.menu == menuOutput {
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

// turn goes to the next menu that has something to show, and from the last one
// to the first.
func (m *model) turn(by int) {
	to := m.menu
	for {
		to = (to + menu(by) + menus) % menus
		if m.why(to) == "" {
			m.enter(to)
			return
		}
	}
}

// open goes deeper. In the last menu it does the chosen action.
func (m *model) open() tea.Cmd {
	switch m.menu {
	case menuRuns:
		if m.note = m.why(menuSteps); m.note == "" {
			m.enter(menuSteps)
		}
	case menuSteps:
		if l := m.log(); l != nil && l.rows[m.shown(l)].failed() {
			m.enter(menuTests)
		} else {
			m.enter(menuOutput)
		}
	case menuControl:
		actions := m.actions()
		return actions[m.at(actions)].do()
	}
	return nil
}

func (m *model) back() {
	switch m.menu {
	case menuRuns:
		m.ask = &question{text: "Exit Harbour?", more: "Runs go on without the panel.", answers: []answer{
			{"Yes", func() tea.Cmd { return tea.Quit }},
			{"No", func() tea.Cmd { return nil }},
		}}
	case menuSteps:
		m.enter(menuRuns)
	case menuControl:
		m.enter(m.before)
	default:
		m.enter(menuSteps)
	}
}

// at is the chosen action, or else the first one that is possible.
func (m *model) at(actions []action) int {
	at := slices.IndexFunc(actions, func(a action) bool { return a.key == m.control && a.not == "" })
	if at < 0 {
		at = slices.IndexFunc(actions, func(a action) bool { return a.not == "" })
	}
	return at
}

// actions are always in the same order, and a key never changes its meaning.
func (m *model) actions() []action {
	o := m.current()
	none := "There is no run yet."
	again := action{"R", "Run Again", "Starts a new run of this project, with its files as they are now.", none, nil}
	stop := action{"S", "Stop This Run", "Ends this run and removes its virtual machine. The log stays. It asks first.", none, nil}
	files := action{"C", "Copy Files to Downloads", "Copies the files that this run kept, and compares their checksums.", none, nil}
	older := action{"-", "Older Run", "Shows the run of this project before this one.", none, nil}
	newer := action{"+", "Newer Run", "Shows the run of this project after this one.", none, nil}
	only := action{"O", "Run Only This Version", "Starts a new run of this project for the chosen version alone.", "", nil}
	fresh := action{"N", "New Run Here", "Starts a run of the project in the folder where Harbour was opened.", "The folder where Harbour was opened has no harbour.yml file.", nil}
	if o != nil {
		again.not, stop.not, files.not = "", "This run has already ended.", m.why(menuFiles)
		again.do = func() tea.Cmd { return m.launch(o.Project, "", o.Input) }
		only.do = func() tea.Cmd { return m.launch(o.Project, o.VersionName, o.Input) }
		stop.do = func() tea.Cmd { return m.confirm(o) }
		files.do = func() tea.Cmd { return export(o.Result) }
		if slices.ContainsFunc(m.siblings(o), goesOn) {
			again.not, stop.not = "This run goes on. Stop it first.", ""
		} else if o.Project == "" {
			again.not = "The folder of this project was not saved."
		}
		files := "with its files as they are now"
		switch {
		case o.Input.Staged:
			files = "with the changes that are staged now"
		case o.Input.Commit != "":
			files = "from " + clean(o.Input.Commit)
		}
		again.help = "Starts a new run of this project, " + files + "."
		if o.VersionName != "" {
			again.label, again.help = "Run All Versions Again", "Starts a new run of this project for every version, "+files+"."
			only.not = again.not
			stop.help = "Ends this run with all its versions and removes the virtual machines. The logs stay. It asks first."
		}
		beside := func(a *action, by int, not string) {
			other := m.beside(by)
			if a.not = not; other != nil {
				a.not = ""
			}
			a.do = func() tea.Cmd {
				m.choose(other.ID)
				m.pinned = m.beside(-1) != nil
				return nil
			}
		}
		beside(&older, 1, "This is the oldest run of this project.")
		beside(&newer, -1, "This is the newest run of this project.")
	}
	if m.Folder != "" {
		fresh.label = "New Run of " + clean(filepath.Base(m.Folder))
		fresh.not, fresh.do = "", func() tea.Cmd { return m.launch(m.Folder, "", source.Input{}) }
	}
	all := []action{again, stop, fresh, files, older, newer,
		{"V", "Change Colors", "Goes to the next colors: blue, gray, or those of your terminal.", "", func() tea.Cmd { m.recolor(); return nil }},
		{"Q", "Exit Harbour", "Closes the panel. Runs go on without it.", "", func() tea.Cmd { return tea.Quit }},
	}
	if o != nil && o.VersionName != "" {
		return slices.Insert(all, 1, only)
	}
	return all
}

// beside is the next older or newer run of the same project and version.
func (m *model) beside(by int) *run.Overview {
	o := m.current()
	for at := slices.Index(m.runs, o) + by; o != nil && at >= 0 && at < len(m.runs); at += by {
		if alike(m.runs[at], o) {
			return m.runs[at]
		}
	}
	return nil
}

func (m *model) launch(folder, only string, input source.Input) tea.Cmd {
	m.note = "Starting…"
	return func() tea.Msg {
		launched, err := m.Launch(folder, only, input)
		return launchedMsg{launched, err}
	}
}

func (m *model) stop(o *run.Overview) tea.Cmd {
	m.note, m.ending = "Stopping. The virtual machine is removed first.", o.ID
	if o.Set != "" {
		m.ending = o.Set
	}
	all := m.siblings(o)
	return func() tea.Msg {
		asked := 0
		var problem error
		for _, one := range all { // Some versions can have ended.
			if err := one.Cancel(run.Request{By: run.ByPanel}); err == nil {
				asked++
			} else {
				problem = err
			}
		}
		if asked == 0 {
			return noteMsg(problem.Error())
		}
		return nil
	}
}

func (m *model) confirm(o *run.Overview) tea.Cmd {
	more := "Its virtual machine is removed. The log stays."
	if all := m.siblings(o); len(all) > 1 {
		more = fmt.Sprintf("All %d versions stop. The logs stay.", len(all))
	}
	m.ask = &question{text: "Stop " + clean(o.Name) + "?", more: more, answers: []answer{
		{"No", func() tea.Cmd { return nil }},
		{"Yes", func() tea.Cmd { return m.stop(o) }},
	}}
	return nil
}

// leave is for Ctrl+C, which usually ends what a command started. So it asks
// while the run that the panel was opened for goes on.
func (m *model) leave() tea.Cmd {
	if m.First == nil || m.over(m.First.ID) {
		return tea.Quit
	}
	m.ask = &question{text: "The run is not finished.", more: "It can go on without the panel.", answers: []answer{
		{"Keep Watching", func() tea.Cmd { return nil }},
		{"Exit, Let It Run", func() tea.Cmd { return tea.Quit }},
	}}
	members := m.members(m.First.ID)
	if at := slices.IndexFunc(members, goesOn); at >= 0 {
		m.ask.answers = append(m.ask.answers, answer{"Stop the Run", func() tea.Cmd { return m.stop(members[at]) }})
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
