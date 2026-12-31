// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package panel

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mughr4m/harbour/internal/junit"
	"github.com/mughr4m/harbour/internal/logsafe"
	"github.com/mughr4m/harbour/internal/phrase"
	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/source"
)

const (
	smallWidth  = 60
	smallHeight = 16
	twoPanes    = 76
	lowDisk     = 10 << 30
	strong      = "1"
)

func paint(style, text string) string { return "\x1b[" + style + "m" + text + "\x1b[0m" }

// clean makes a name from a project safe to draw.
func clean(text string) string { return ansi.Strip(colored(text)) }

// colored does the same and keeps colors.
func colored(text string) string { return strings.ReplaceAll(logsafe.Clean(text), "\t", "    ") }

// fit gives a text an exact width.
func fit(text string, width int) string {
	if width <= 0 {
		return ""
	}
	text = ansi.Truncate(text, width, "…")
	return text + strings.Repeat(" ", max(width-ansi.StringWidth(text), 0))
}

// spread puts one text on the left and one on the right.
func spread(left, right string, width int) string {
	space := width - ansi.StringWidth(right)
	if right == "" || space < 8 {
		return fit(left, width)
	}
	return fit(left, space-1) + " " + right
}

// cut breaks the output of a program exactly at the edge.
func cut(text string, width int) []string {
	return strings.Split(ansi.Hardwrap(text, max(width, 1), true), "\n")
}

// wrap breaks a sentence between words.
func wrap(text string, width int) []string {
	return strings.Split(ansi.Wrap(text, max(width, 1), " /"), "\n")
}

func (m *model) View() tea.View {
	view := tea.NewView(m.draw())
	view.AltScreen = true
	view.WindowTitle = "Harbour"
	if running, _ := m.count(); running > 0 {
		view.WindowTitle = fmt.Sprintf("Harbour: %d running", running)
	}
	return view
}

// draw puts the screen together like the setup of a BIOS: the title, the menus,
// a frame with the items and the help for the chosen one, and the keys.
func (m *model) draw() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	c := newCanvas(m.width, m.height, m.theme.page)
	if m.width < smallWidth || m.height < smallHeight {
		c.text(0, 0, m.width, m.theme.page, "Make this window larger.")
		return c.String()
	}
	m.drawTitle(c)
	m.drawMenus(c)
	frame := area{0, 2, m.width, m.height - 4}
	c.box(frame, m.theme.lines)
	list := area{1, 3, m.width - 2, m.height - 6}
	switch m.menu {
	case menuRuns, menuSteps, menuControl:
		var side area
		if m.width >= twoPanes {
			right := min(max(m.width*3/10, 28), 46)
			at := m.width - right - 2
			c.down(at, 2, m.height-3, m.theme.lines)
			list.width, side = at-1, area{at + 1, 3, right, list.height}
			c.text(side.x, side.y, side.width, m.theme.page, center(paint(m.theme.label, "Item Help"), side.width))
			c.across(at, side.y+1, m.width-1, m.theme.lines)
			side.y, side.height = side.y+2, side.height-2
		} else {
			below := min(list.height/3, 7)
			at := list.y + list.height - below - 1
			c.across(0, at, m.width-1, m.theme.lines)
			list.height, side = at-list.y, area{1, at + 1, list.width, below}
		}
		m.drawHelp(c, side, m.drawItems(c, list))
	default:
		m.drawText(c, list)
	}
	m.drawKeys(c)
	if m.ask != nil {
		m.drawQuestion(c)
	}
	return c.String()
}

func center(text string, width int) string {
	return strings.Repeat(" ", max(width-ansi.StringWidth(text), 0)/2) + text
}

func (m *model) count() (running, waiting int) {
	for _, o := range m.runs {
		if o.Waiting {
			waiting++
		} else if o.State == run.Running {
			running++
		}
	}
	return running, waiting
}

func (m *model) drawTitle(c *canvas) {
	left, right := "", ""
	if m.free > 0 && m.free < lowDisk {
		left = " Disk almost full: " + phrase.Size(m.free) + " left"
	}
	running, waiting := m.count()
	if running+waiting > 0 {
		right = fmt.Sprintf("%d running", running)
	}
	if waiting > 0 {
		right += fmt.Sprintf(", %d waiting", waiting)
	}
	c.text(0, 0, c.width, m.theme.bar, spread(left, right+" ", c.width))
	title := "Harbour CI/CD Utility"
	if at := (c.width - len(title)) / 2; at > len(left) && at+len(title)+len(right)+2 < c.width {
		c.text(at, 0, len(title), m.theme.bar, paint(m.theme.key, title))
	}
}

// drawMenus draws the names of the menus, and the chosen run on the right.
func (m *model) drawMenus(c *canvas) {
	c.fill(area{0, 1, c.width, 1}, m.theme.menus)
	x := 1
	for i, name := range []string{"Runs", "Steps", "Output", "Tests", "Files", "Control"} {
		s, text := m.theme.menus, " "+name+" "
		if menu(i) == m.menu {
			s = m.theme.menu
		} else if m.why(menu(i)) != "" {
			text = " " + paint(m.theme.faint, name) + " "
		}
		c.text(x, 1, len(name)+2, s, text)
		x += len(name) + 3
	}
	if o := m.current(); o != nil {
		right := shorten(clean(o.Name), o, 32) + " [" + stateOf(o.Now()) + "] "
		if at := c.width - ansi.StringWidth(right); at > x {
			c.text(at, 1, c.width-at, m.theme.menus, right)
		}
	}
}

// stateOf is one word for what became of a run or a step.
func stateOf(state run.Status) string {
	if state == "" {
		return "PENDING"
	}
	if word := map[run.Status]string{
		run.Waiting: "WAITING", run.Running: "RUNNING", run.Stopping: "ENDING", run.Invalid: "INVALID", run.Refused: "REFUSED", run.Passed: "PASSED", run.Failed: "FAILED", run.Canceled: "STOPPED",
		run.Exceeded: "LIMIT", run.Interrupted: "LOST", run.Skipped: "NOT RUN",
	}[state]; word != "" {
		return word
	}
	return "ERROR"
}

func (m *model) colorOf(state run.Status) string {
	switch {
	case state == run.Waiting || state == run.Stopping:
		return m.theme.notice
	case state == run.Running:
		return m.theme.busy
	case state == run.Passed:
		return m.theme.good
	case state == "" || state == run.Skipped:
		return m.theme.faint
	case state == run.Canceled || state == run.Interrupted || state == run.Exceeded:
		return m.theme.notice
	}
	return m.theme.bad
}

// entry is a line of a list. Dots lead from its name to its state, as in the
// self test of a computer. While it goes on, a bar fills their place.
type entry struct {
	name  string
	state run.Status
	done  float64 // Negative if it is not known.
	note  string  // Takes the first dots, if there is room for it.
	time  string
	timed bool // It has a column for the time.
}

const (
	stateWidth = 9
	timeWidth  = 7
)

func (m *model) line(e entry, names, width int) string {
	name := middle(e.name, names)
	end := " "
	if e.timed {
		end = fmt.Sprintf(" %*s ", timeWidth, e.time)
	}
	// All bars and notes start at the same place.
	before := names - ansi.StringWidth(name)
	space := max(width-3-names-1-1-stateWidth-len(end), 0)
	lead := paint(m.theme.faint, strings.Repeat(".", before+space))
	switch {
	case e.state == run.Running && e.done >= 0:
		lead = strings.Repeat(" ", before) + m.gauge(e.done, space)
	case e.note != "" && space >= 14:
		note := ansi.Truncate(e.note, space, "…") + " "
		dots := max(space-ansi.StringWidth(note), 0)
		lead = strings.Repeat(" ", before) + fit(note+paint(m.theme.faint, strings.Repeat(".", dots)), space)
	}
	state := stateOf(e.state)
	return "   " + name + " " + lead + " " + fit("["+paint(m.colorOf(e.state), state)+"]", stateWidth) + end
}

// columns is the first line of a list.
func (m *model) columns(name string, width int, timed bool) string {
	right := fit("State", stateWidth) + " "
	if timed {
		right += fmt.Sprintf("%*s ", timeWidth, "Time")
	}
	return paint(m.theme.label, spread("   "+name, right, width))
}

// gauge is full to a part between 0 and 1.
func (m *model) gauge(part float64, width int) string {
	width = max(width, 0)
	full := int(min(max(part, 0), 1)*float64(width) + 0.5)
	return paint(m.theme.busy, strings.Repeat("█", full)) + paint(m.theme.faint, strings.Repeat("░", width-full))
}

// put draws a line of a list. The chosen one has another background and a sign.
func (m *model) put(c *canvas, x, y, width int, line string, chosen bool) {
	if chosen {
		// A full block here would have the color of the page and look like a gap.
		line = strings.ReplaceAll(ansi.Strip(line), "█", "▓")
		c.text(x, y, width, m.theme.chosen, " ►"+strings.TrimPrefix(line, "  "))
		return
	}
	c.text(x, y, width, m.theme.page, line)
}

func longest(names []string, width int) int {
	most := 0
	for _, name := range names {
		most = max(most, ansi.StringWidth(name))
	}
	return min(most, max(width/3, 14))
}

// drawItems draws the list of a menu, and returns the help for its chosen item.
func (m *model) drawItems(c *canvas, a area) help {
	switch m.menu {
	case menuControl:
		return m.drawControl(c, a)
	case menuSteps:
		return m.drawSteps(c, a)
	}
	if len(m.home) == 0 {
		c.text(a.x, a.y+1, a.width, m.theme.page, "   "+paint(m.theme.value, "No runs yet."))
		return help{{text: "Type"}, {text: paint(m.theme.value, "harbour run")}, {text: "in a folder that has a harbour.yml file."}}
	}
	timed := a.width >= 60 // A narrow list needs the room for what failed.
	c.text(a.x, a.y, a.width, m.theme.page, m.columns("Project", a.width, timed))
	a.y, a.height = a.y+1, a.height-1
	if below := max(a.height-len(m.home), a.height/3); below >= 5 && m.current() != nil {
		a.height -= below
		m.drawBelow(c, area{a.x, a.y + a.height, a.width, below})
	}
	names, most := make([]string, len(m.home)), 0
	for i, o := range m.home {
		width := a.width / 3
		if o.VersionName != "" {
			width = a.width / 2
		}
		names[i] = m.called(o, max(width, 14))
		most = max(most, ansi.StringWidth(names[i]))
	}
	at := m.place()
	from := min(max(at-a.height/2, 0), max(len(m.home)-a.height, 0))
	for i, o := range m.home[from:min(from+a.height, len(m.home))] {
		if from+i == at && m.current() != nil {
			o = m.current()
		}
		e := entry{name: names[from+i], state: o.Now(), done: -1, time: m.time(o), timed: timed}
		if o.State != run.Passed {
			e.note = m.outcome(o)
		}
		if l := m.logs[o.ID]; l != nil && o.State == run.Running {
			e.done = m.progress(o, l).done
		}
		m.put(c, a.x, a.y+i, a.width, m.line(e, most, a.width), from+i == at)
	}
	if total := len(m.home); total > a.height { // The frame says how much is out of sight.
		text := fmt.Sprintf(" %d to %d of %d ", from+1, from+a.height, total)
		c.text(a.x+a.width-len(text)-1, a.y+a.height, len(text), m.theme.page, paint(m.theme.label, text))
	}
	return m.aboutRun(m.current())
}

// drawBelow draws the steps of the chosen run under the projects.
func (m *model) drawBelow(c *canvas, a area) {
	o, l := m.current(), m.log()
	c.across(a.x-1, a.y, a.x+a.width, m.theme.lines)
	c.text(a.x, a.y+1, a.width, m.theme.page, m.columns("Steps of "+m.called(o, max(a.width-31, 14)), a.width, true))
	a.y, a.height = a.y+2, a.height-2
	if l == nil {
		return
	}
	names := make([]string, len(l.rows))
	for i, r := range l.rows {
		names[i] = r.name
	}
	from := min(max(l.latest()-a.height/2, 0), max(len(l.rows)-a.height, 0))
	for i := range min(len(l.rows), a.height) {
		c.text(a.x, a.y+i, a.width, m.theme.page, m.line(m.stepEntry(o, l, from+i), longest(names, a.width), a.width))
	}
}

// time is how long a run took, or how long it goes on.
func (m *model) time(o *run.Overview) string {
	switch {
	case o.State == run.Running:
		return lasting(m.now.Sub(o.Started))
	case o.Result != nil:
		return short(time.Duration(o.Result.Milliseconds) * time.Millisecond)
	}
	return "-"
}

// called is the name of a run. It has the folder too if two projects have the
// same name.
func (m *model) called(o *run.Overview, width int) string {
	name := clean(o.Name)
	if slices.ContainsFunc(m.home, func(other *run.Overview) bool { return other.Name == o.Name && other.Project != o.Project }) {
		name += " in " + clean(filepath.Base(filepath.Dir(o.Project)))
	}
	return shorten(name, o, width)
}

// shorten adds the version to the name of a run. If both are too long, the name
// is cut first, because the version makes the difference between two lines. A
// long version loses its middle, because versions often differ only at the end.
func shorten(name string, o *run.Overview, width int) string {
	if o.VersionName == "" {
		return ansi.Truncate(name, width, "…")
	}
	version := clean(o.VersionName)
	name = ansi.Truncate(name, max(width-ansi.StringWidth(version)-2, 6), "…") + ": "
	return ansi.Truncate(name+middle(version, width-ansi.StringWidth(name)), width, "…")
}

// middle shortens a text and keeps both ends, because similar names often
// differ only at the end.
func middle(text string, width int) string {
	long := ansi.StringWidth(text)
	if long <= width || width <= 4 {
		return ansi.Truncate(text, width, "…")
	}
	return ansi.Truncate(text, width/2, "") + "…" + ansi.TruncateLeft(text, long-(width-width/2-1), "")
}

func testName(test junit.Test) string {
	name := clean(test.Name)
	if test.Group != "" && test.Group != "test" { // Node calls every group so.
		name = clean(test.Group) + " › " + name
	}
	return name
}

// outcome says what became of a run, or what it does.
func (m *model) outcome(o *run.Overview) string {
	result := o.Result
	switch {
	case o.Ending:
		return paint(m.theme.notice, "Stopping.") + " The virtual machine is removed first."
	case o.Waiting:
		first, rest, _ := strings.Cut(clean(o.Why.Text), ". ")
		if rest == "" {
			return paint(m.theme.notice, "Waiting.") + " It starts when it fits beside the other runs."
		}
		return paint(m.theme.notice, first+".") + " " + rest
	case o.State == run.Running:
		text := paint(m.theme.busy, "Running")
		if l := m.logs[o.ID]; l != nil {
			switch names := l.names(run.Running); {
			case len(names) > 1:
				text += fmt.Sprintf(" %d of %d steps: %s", len(names), len(l.rows)-1, strings.Join(names, ", "))
			case len(names) == 1:
				at := slices.IndexFunc(l.rows, func(r *row) bool { return r.name == names[0] })
				text += fmt.Sprintf(" step %d of %d: %s", at, len(l.rows)-1, names[0])
			case l.rows[0].state == run.Running:
				text = paint(m.theme.busy, "Preparing") + " the virtual machine"
			}
			if failed := l.failed(); len(failed) > 0 {
				text = paint(m.theme.bad, "Problem in "+strings.Join(failed, ", ")+".") + " " + text
			}
		}
		return text
	case o.State == run.Interrupted && result != nil:
		if result.Slept {
			return paint(m.theme.notice, "Cut off.") + " The computer went to sleep during the run."
		}
		return paint(m.theme.notice, "Cut off.") + " Harbour or the computer was stopped before the run ended."
	case result == nil:
		return paint(m.theme.notice, "Lost.") + " Harbour ended before the run did."
	case o.State == run.Passed:
		if result.Partial {
			return paint(m.theme.good, "Passed") + ", only for " + clean(result.Step)
		}
		if result.Tests != nil {
			return paint(m.theme.good, "Passed") + " with " + phrase.Count(result.Tests.Passed, "test")
		}
		return paint(m.theme.good, "Passed")
	case o.State == run.Canceled:
		if result.Canceled != nil && result.Canceled.Reason != "" {
			return paint(m.theme.notice, "Stopped:") + " " + clean(result.Canceled.Reason)
		}
		if result.Halted() {
			return paint(m.theme.notice, "Not started,") + " because another version did not pass"
		}
		return paint(m.theme.notice, "Stopped") + " before its end"
	case o.State == run.Exceeded:
		return paint(m.theme.notice, "Over the limit:") + " " + clean(result.Reason)
	case o.State == run.Failed:
		if result.Tests != nil && result.Tests.Failed > 0 {
			text := paint(m.theme.bad, phrase.Count(result.Tests.Failed, "test")+" failed")
			if len(result.Tests.Failures) > 0 {
				text += ": " + testName(result.Tests.Failures[0])
			}
			return text
		}
		var failed []string
		code := 0
		for _, step := range result.Steps {
			if step.Status == run.Failed || step.Status == run.Exceeded {
				failed, code = append(failed, clean(step.Name)), step.ExitCode
			}
		}
		switch len(failed) {
		case 0:
		case 1:
			return paint(m.theme.bad, failed[0]+" failed") + fmt.Sprintf(" with exit code %d", code)
		default:
			return paint(m.theme.bad, phrase.Count(len(failed), "step")+" failed") + ": " + strings.Join(failed, ", ")
		}
		return paint(m.theme.bad, "Failed:") + " " + clean(result.Reason)
	}
	return paint(m.theme.bad, "Harbour had a problem:") + " " + clean(result.Reason)
}

// about is one part of the help: a text, a named value or a bar.
type about struct {
	name, text string
	bar        bool // It has no text.
	done       float64
}

type help []about

func (h *help) say(text string) { *h = append(*h, about{text: text}) }

func (h *help) gauge(done float64) { *h = append(*h, about{bar: true, done: done}) }

// fact leaves out what is not known.
func (h *help) fact(name, value string) {
	if value != "" {
		*h = append(*h, about{name: name, text: value})
	}
}

func (m *model) aboutRun(o *run.Overview) (a help) {
	if o == nil {
		return nil
	}
	a.say(m.outcome(o))
	if l := m.logs[o.ID]; l != nil && o.State == run.Running && !o.Waiting {
		if p := m.progress(o, l); p.done >= 0 {
			a.gauge(p.done)
			if p.left > 0 {
				a.fact("Left", "about "+lasting(p.left.Round(time.Second)))
			} else {
				a.say("It takes longer than last time.")
			}
		}
	}
	a.say("")
	started := o.Started.Local()
	when := started.Format("15:04:05")
	if y, d := started.Year(), started.YearDay(); y != m.now.Year() || d != m.now.YearDay() {
		when = started.Format("2 Jan 15:04")
	}
	a.fact("Started", when)
	if o.Result != nil && o.Result.Waited > 0 {
		a.fact("Waited", short(time.Duration(o.Result.Waited)*time.Millisecond))
	}
	if o.Memory > 0 {
		a.fact("Machine", phrase.Count(o.CPUs, "CPU")+", "+phrase.Size(o.Memory))
	}
	images := shortImage(o.Image)
	for _, other := range o.MoreImages {
		images += " + " + shortImage(other.Image)
	}
	a.fact("Image", images)
	if o.Result != nil && o.Result.Source != nil && o.Result.Source.Commit != "" {
		a.fact("Commit", commitText(o.Result.Source))
	}
	number, total, letters := m.history(o)
	a.fact("Run", fmt.Sprintf("%d of %d", number, total))
	a.fact("History", letters)
	project := clean(o.Project)
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(project, home+string(filepath.Separator)) {
		project = "~" + project[len(home):]
	}
	a.fact("Folder", project)
	return a
}

// history says which run of its project this is. The letters are the results of
// the last ones, with the newest on the right.
func (m *model) history(o *run.Overview) (number, total int, letters string) {
	const most = 12
	for _, other := range m.runs { // The newest is first.
		if !alike(other, o) {
			continue
		}
		total++
		if other.ID <= o.ID {
			number++
		}
		if total <= most && other.State != run.Running {
			letters = paint(m.colorOf(other.State), stateOf(other.State)[:1]) + letters
		}
	}
	return number, total, letters
}

// drawSteps draws the steps, and below them the failed tests or the newest
// output of the chosen one.
func (m *model) drawSteps(c *canvas, a area) help {
	o, l := m.current(), m.log()
	if o == nil || l == nil {
		c.text(a.x, a.y+1, a.width, m.theme.page, "   Starting…")
		return nil
	}
	c.text(a.x, a.y, a.width, m.theme.page, m.columns("Step", a.width, true))
	a.y, a.height = a.y+1, a.height-1
	names := make([]string, len(l.rows))
	for i, r := range l.rows {
		names[i] = r.name
	}
	most, at := longest(names, a.width), m.shown(l)
	height := min(len(l.rows), max(a.height/2, 3))
	from := min(max(at-height/2, 0), len(l.rows)-height)
	for i := range height {
		m.put(c, a.x, a.y+i, a.width, m.line(m.stepEntry(o, l, from+i), most, a.width), from+i == at)
	}
	m.drawPreview(c, area{a.x, a.y + height, a.width, a.height - height}, o, l)
	return m.aboutStep(o, l)
}

func (m *model) stepEntry(o *run.Overview, l *log, at int) entry {
	r := l.rows[at]
	e := entry{name: r.name, state: r.state, done: -1, timed: true}
	if r.failed() {
		e.note = paint(m.theme.bad, phrase.Count(r.tests.Failed, "test")+" failed")
	} else if r.result != nil && r.state == run.Failed {
		e.note = paint(m.theme.bad, fmt.Sprintf("exit code %d", r.result.ExitCode))
	}
	if o.State != run.Running {
		switch r.state {
		case run.Running:
			e.state = o.State // Its process ended before it could say so.
		case "":
			e.state = run.Skipped
		}
	}
	switch e.state {
	case "", run.Skipped:
	case run.Running:
		if !o.Waiting {
			took := m.now.Sub(r.begin)
			e.time = lasting(took)
			if expected := m.expected(o); expected != nil && expected[at] > 0 {
				e.done = float64(took) / float64(expected[at])
			}
		}
	default:
		e.time = short(r.took)
	}
	return e
}

func (m *model) aboutStep(o *run.Overview, l *log) (a help) {
	r := l.rows[m.shown(l)]
	e := m.stepEntry(o, l, m.shown(l))
	color := m.colorOf(e.state)
	switch e.state {
	case "":
		var names []string
		for _, at := range waits(o, m.shown(l)) {
			if state := l.rows[at].state; state != run.Passed && state != run.Skipped {
				names = append(names, l.rows[at].name)
			}
		}
		if failed := l.failed(); len(failed) > 0 {
			a.say("Does not start, because of a problem in " + strings.Join(failed, ", ") + ".")
		} else if len(names) == 0 {
			a.say("Waits for a free processor.")
		} else {
			a.say("Waits for " + strings.Join(names, ", ") + ".")
		}
	case run.Skipped:
		if r.result != nil && r.result.Reason != "" {
			a.say("Left out: " + clean(r.result.Reason) + ".")
		} else {
			a.say("Not run, because the run ended before it.")
		}
	case run.Running:
		if o.Waiting {
			a.say(m.outcome(o))
			break
		}
		a.say(paint(color, "Running") + " for " + e.time)
		if e.done >= 0 {
			a.gauge(e.done)
		}
	case run.Passed:
		a.say(paint(color, "Passed") + " in " + e.time)
	case run.Failed:
		text := paint(color, "Failed")
		if r.result != nil {
			text += fmt.Sprintf(" with exit code %d", r.result.ExitCode)
		}
		a.say(text + " after " + e.time)
	default:
		a.say(m.outcome(o))
	}
	a.say("")
	if m.shown(l) == 0 {
		a.say("Copies the project and starts its virtual machine.")
		a.say("")
	} else {
		a.fact("Step", fmt.Sprintf("%d of %d", m.shown(l), len(l.rows)-1))
	}
	if !r.begin.IsZero() {
		a.fact("Started", r.begin.Local().Format("15:04:05"))
	}
	if expected := m.expected(o); expected != nil && expected[m.shown(l)] > 0 {
		a.fact("Previous", short(expected[m.shown(l)]))
	}
	if r.tests != nil {
		a.fact("Tests", fmt.Sprintf("%d passed", r.tests.Passed))
		if r.tests.Failed > 0 {
			a.fact(" ", paint(m.theme.bad, fmt.Sprintf("%d failed", r.tests.Failed)))
		}
		if r.tests.Skipped > 0 {
			a.fact(" ", fmt.Sprintf("%d skipped", r.tests.Skipped))
		}
	}
	if r.result != nil {
		for _, name := range slices.Sorted(maps.Keys(r.result.Outputs)) {
			a.fact("Output", clean(name+"="+r.result.Outputs[name]))
		}
		if r.result.Received > 0 || r.result.Sent > 0 {
			a.fact("Received", phrase.Size(r.result.Received))
			a.fact("Sent", phrase.Size(r.result.Sent))
		}
		const most = 5
		for i, site := range r.result.Sites[:min(len(r.result.Sites), most)] {
			a.fact(map[bool]string{true: "Sites", false: " "}[i == 0], phrase.Size(site.Received+site.Sent)+" "+clean(site.Site))
		}
		if more := len(r.result.Sites) - most; more > 0 {
			a.fact(" ", fmt.Sprintf("and %d more", more))
		}
		for i, blocked := range r.result.Blocked {
			a.fact(map[bool]string{true: "Blocked", false: " "}[i == 0], clean(blocked.Site))
		}
	}
	return a
}

// drawPreview is the lower half of the steps.
func (m *model) drawPreview(c *canvas, a area, o *run.Overview, l *log) {
	if a.height < 4 {
		return
	}
	r := l.rows[m.shown(l)]
	c.across(a.x-1, a.y, a.x+a.width, m.theme.lines)
	title, info := "Output of "+r.name, ""
	var lines []string
	if r.failed() {
		title = "Failed Tests"
		lines = m.testLines(r.tests, a.width-4)
	} else {
		lines, _ = m.output(l, r, a.width-4, a.height-2, 0)
		if o.State == run.Running && r.state == run.Running {
			info = "live"
		}
	}
	if len(lines) > a.height-2 {
		info = "Enter shows all"
	}
	c.text(a.x, a.y+1, a.width, m.theme.page, paint(m.theme.label, spread("   "+title, info+" ", a.width)))
	for i, line := range lines[:min(len(lines), a.height-2)] {
		c.text(a.x, a.y+2+i, a.width, m.theme.page, " "+line)
	}
}

func (m *model) drawControl(c *canvas, a area) help {
	c.text(a.x, a.y, a.width, m.theme.page, paint(m.theme.label, spread("   Action", "Key ", a.width)))
	actions := m.actions()
	at := m.at(actions)
	height := min(len(actions), a.height-1)
	from := min(max(at-height/2, 0), len(actions)-height)
	for i, action := range actions[from : from+height] {
		dots := strings.Repeat(".", max(a.width-3-ansi.StringWidth(action.label)-1-1-4, 0))
		line := "   " + action.label + " " + paint(m.theme.faint, dots) + " [" + paint(m.theme.value, action.key) + "] "
		if action.not != "" { // It has no key while it is not possible.
			line = "   " + paint(m.theme.faint, action.label)
		}
		m.put(c, a.x, a.y+1+i, a.width, line, from+i == at)
	}
	var all help
	all.say(actions[at].help)
	all.say("")
	all.say("The keys work in every menu.")
	all.say("")
	all.fact("1 to 6", "go to a menu")
	all.fact("PgUp Dn", "move faster")
	all.fact("Home End", "first, last")
	return all
}

// drawHelp wraps the texts. Values stay in their column.
func (m *model) drawHelp(c *canvas, a area, lines help) {
	y := a.y
	write := func(line string) {
		if y < a.y+a.height {
			c.text(a.x, y, a.width, m.theme.page, " "+line)
		}
		y++
	}
	for _, line := range lines {
		if line.bar {
			write(m.gauge(line.done, a.width-7) + fmt.Sprintf("%4.0f%%", min(line.done, 1)*100))
			continue
		}
		before := ""
		if line.name != "" {
			before = paint(m.theme.label, fit(line.name, 9))
		}
		for _, part := range wrap(line.text, a.width-2-ansi.StringWidth(before)) {
			write(before + part)
			before = strings.Repeat(" ", ansi.StringWidth(before))
		}
	}
}

// drawText draws a menu that has one text. It also notes how far it can move.
func (m *model) drawText(c *canvas, a area) {
	o, l := m.current(), m.log()
	if o == nil || l == nil {
		return
	}
	r := l.rows[m.shown(l)]
	head, info := "", ""
	var lines []string
	height, width := a.height-2, a.width-2
	m.page = height
	switch m.menu {
	case menuTests:
		if tests := m.tests(); tests != nil {
			head = "   " + paint(m.theme.label, fmt.Sprintf("%d failed, %d passed, %d skipped", tests.Failed, tests.Passed, tests.Skipped))
			lines = m.testLines(tests, width)
			if tests.Failed == 0 {
				lines = []string{"  No test failed."}
			}
		}
	case menuFiles:
		if o.Result != nil {
			var all int64
			for _, file := range o.Result.Files {
				size := phrase.Size(file.Bytes)
				if file.Removed {
					size = "removed"
				} else {
					all += file.Bytes
				}
				path := clean(file.Path)
				if file.Pinned {
					path = "[pinned] " + path
				}
				name := ansi.Truncate(path, width-14, "…")
				lines = append(lines, "  "+name+" "+paint(m.theme.faint, strings.Repeat(".", max(width-14-ansi.StringWidth(name), 0)))+fmt.Sprintf(" %9s", size))
			}
			head = "   " + paint(m.theme.label, phrase.Count(len(o.Result.Left()), "file")+", "+phrase.Size(all))
		}
	default:
		head = m.line(m.stepEntry(o, l, m.shown(l)), min(ansi.StringWidth(r.name), a.width/3), a.width)
		lines, m.most = m.output(l, r, width, height, m.scroll)
		m.scroll = min(m.scroll, m.most)
		if m.scroll > 0 {
			info = phrase.Count(m.scroll, "line") + " below"
		} else if o.State == run.Running && r.state == run.Running {
			info = "live"
		}
	}
	if m.menu != menuOutput {
		m.most = max(len(lines)-height, 0)
		m.scroll = min(m.scroll, m.most)
		if m.scroll < m.most {
			info = phrase.Count(m.most-m.scroll, "line") + " below"
		}
		lines = lines[m.scroll:]
	}
	c.text(a.x, a.y, a.width, m.theme.page, head)
	c.across(a.x-1, a.y+1, a.x+a.width, m.theme.lines)
	for i, line := range lines[:min(len(lines), height)] {
		c.text(a.x, a.y+2+i, a.width, m.theme.page, " "+line)
	}
	if info != "" {
		c.text(a.x+a.width-len(info)-3, m.height-3, len(info)+2, m.theme.page, paint(m.theme.label, " "+info+" "))
	}
}

// message takes the place of the first line of keys.
func (m *model) message() string {
	switch {
	case m.failure != nil:
		return "The runs could not be read: " + clean(m.failure.Error())
	case m.note != "":
		return m.note
	case !m.closes.IsZero() && !m.touched:
		return fmt.Sprintf("Closes in %ds. Press any key to stay.", int(m.closes.Sub(m.now).Seconds())+1)
	}
	return ""
}

// drawKeys draws the legend. A key has the same place in every menu, and the
// place is empty while the key does nothing.
func (m *model) drawKeys(c *canvas) {
	possible := map[string]bool{}
	for _, action := range m.actions() {
		possible[action.key] = action.not == ""
	}
	open := map[menu]string{menuRuns: "Open", menuSteps: "Open", menuControl: "Do It"}[m.menu]
	back := "Back"
	if m.menu == menuRuns {
		back = "Exit"
	}
	item := "Select Item"
	if m.menu == menuOutput || m.menu == menuTests || m.menu == menuFiles {
		item = "Scroll"
	}
	type legend struct {
		key, text string
		on        bool
	}
	columns := []struct {
		width int
		rows  [2]legend
	}{
		{16, [2]legend{{"↑↓", item, true}, {"←→", "Select Menu", true}}},
		{13, [2]legend{{"Enter", open, open != ""}, {"Esc  ", back, true}}},
		{13, [2]legend{{"R", "Run Again", possible["R"]}, {"S", "Stop Run", possible["S"]}}},
		{14, [2]legend{{"-", "Older Run", possible["-"]}, {"+", "Newer Run", possible["+"]}}},
		{14, [2]legend{{"C", "Copy Files", possible["C"]}, {"V", "Colors", true}}},
		{10, [2]legend{{"?", "Help", true}, {"Q", "Exit", true}}},
	}
	// The files are the first to go in a narrow window, then the older runs.
	for _, at := range []int{4, 3, 2} {
		total := 2
		for _, column := range columns {
			total += column.width
		}
		if total > c.width {
			columns = slices.Delete(columns, at, at+1)
		}
	}
	total := 0
	for _, column := range columns {
		total += column.width
	}
	gap := min((c.width-2-total)/len(columns), 6)
	for row := range 2 {
		line := " "
		for _, column := range columns {
			text := ""
			if l := column.rows[row]; l.on {
				text = paint(m.theme.key, l.key) + " " + l.text
			}
			line += fit(text, column.width+gap)
		}
		c.text(0, c.height-2+row, c.width, m.theme.bar, line)
	}
	if text := m.message(); text != "" {
		c.text(0, c.height-2, c.width, m.theme.bar, " "+paint(m.theme.key, fit(text, c.width-2)))
	}
}

func (m *model) drawQuestion(c *canvas) {
	buttons, width := make([]string, len(m.ask.answers)), 0
	for i, answer := range m.ask.answers {
		buttons[i] = "[" + answer.label + "]"
		width += len(buttons[i]) + 2
	}
	text := wrap(m.ask.more, c.width-12)
	for _, line := range append(text, "  "+m.ask.text) {
		width = max(width, ansi.StringWidth(line)+2)
	}
	width = min(width+6, c.width-4)
	a := area{(c.width - width) / 2, (c.height - len(text) - 6) / 2, width, len(text) + 6}
	if m.theme.window.bg != "" {
		c.shadow(area{a.x + 2, a.y + 1, a.width, a.height})
	}
	s := m.theme.window
	c.fill(a, s)
	c.box(a, s)
	title := " " + ansi.Truncate(m.ask.text, width-6, "…") + " "
	c.text(a.x+(width-ansi.StringWidth(title))/2, a.y, ansi.StringWidth(title), s, paint(strong, title))
	for i, line := range text {
		c.text(a.x+1, a.y+2+i, width-2, s, center(line, width-2))
	}
	x := a.x + (width-ansi.StringWidth(strings.Join(buttons, "  ")))/2
	for i, button := range buttons {
		look := s
		if i == m.ask.chosen {
			look = m.theme.chosen
		}
		c.text(x, a.y+len(text)+3, len(button), look, button)
		x += len(button) + 2
	}
}

// progress is how far a run is. Done is negative if nobody knows.
type progress struct {
	done float64
	left time.Duration
}

// waits lists the rows that must end before this one begins. In runs from
// before steps could overlap, each step waited for the one above it.
func waits(o *run.Overview, at int) []int {
	switch {
	case at == 0:
		return nil
	case len(o.Needs) != len(o.Steps):
		return []int{at - 1}
	case len(o.Needs[at-1]) == 0:
		return []int{0}
	}
	rows := make([]int, len(o.Needs[at-1]))
	for i, step := range o.Needs[at-1] {
		rows[i] = min(max(step+1, 0), at-1)
	}
	return rows
}

// progress compares a run with the last one of the same project that passed.
// The end of each step follows from the steps that it waits for.
func (m *model) progress(o *run.Overview, l *log) progress {
	expected := m.expected(o)
	if expected == nil {
		return progress{-1, 0}
	}
	var total, left time.Duration
	ends, lefts := make([]time.Duration, len(l.rows)), make([]time.Duration, len(l.rows))
	failed := len(l.failed()) > 0
	for i, r := range l.rows {
		for _, at := range waits(o, i) {
			ends[i], lefts[i] = max(ends[i], ends[at]), max(lefts[i], lefts[at])
		}
		ends[i] += expected[i]
		switch {
		case r.state == "" && !failed:
			lefts[i] += expected[i]
		case r.state == run.Running:
			lefts[i] = max(expected[i]-m.now.Sub(r.begin), 0)
		default:
			lefts[i] = 0
		}
		total, left = max(total, ends[i]), max(left, lefts[i])
	}
	if total <= 0 {
		return progress{-1, 0}
	}
	return progress{min(max(1-float64(left)/float64(total), 0), 1), left}
}

// expected is how long each step took in the last run of the same project that
// passed before this one. It is empty if there is none.
func (m *model) expected(o *run.Overview) []time.Duration {
	at := slices.IndexFunc(m.runs, func(old *run.Overview) bool {
		return old.ID < o.ID && old.State == run.Passed && alike(old, o) && len(old.Result.Steps) == len(o.Steps) && slices.Equal(old.Steps, o.Steps)
	})
	if at < 0 {
		return nil
	}
	old := m.runs[at].Result
	expected := []time.Duration{prepared(old)}
	for _, step := range old.Steps {
		expected = append(expected, time.Duration(step.Milliseconds)*time.Millisecond)
	}
	return expected
}

// output draws the lines of a step, up to the one that is scroll lines from the
// end. Most is the scroll that shows the first line at the top. A sign marks the
// messages of Harbour, and nothing that a project prints can be in its place.
func (m *model) output(l *log, r *row, width, height, scroll int) (out []string, most int) {
	draw := func(at line) (lines []string) {
		if at.harbour {
			for _, part := range wrap(at.text, width-2) {
				lines = append(lines, paint(m.theme.label, "> "+part))
			}
			return lines
		}
		for _, part := range cut(at.text, width-2) {
			lines = append(lines, "  "+part)
		}
		return lines
	}
	most = len(r.lines)
	for rows := 0; most > 0; most-- {
		if rows += len(draw(r.lines[len(r.lines)-most])); rows > height {
			break
		}
	}
	for i := len(r.lines) - 1 - min(scroll, most); i >= 0 && len(out) < height; i-- {
		out = append(draw(r.lines[i]), out...)
	}
	switch {
	case len(out) >= height:
		return out[len(out)-height:], most
	case r.missed > 0:
		return append([]string{paint(m.theme.faint, fmt.Sprintf("  %d earlier lines are in the log file.", r.missed))}, out...), most
	case r.state == run.Running && len(out) == 0:
		return []string{paint(m.theme.faint, "  Nothing was printed yet.")}, most
	case len(out) == 0 && l.known:
		return []string{paint(m.theme.faint, "  Nothing was printed.")}, most
	}
	return out, most
}

func (m *model) testLines(tests *run.Tests, width int) []string {
	var lines []string
	for i, test := range tests.Failures {
		if i > 0 {
			lines = append(lines, "")
		}
		for j, part := range wrap(testName(test), width-2) {
			sign := "  "
			if j == 0 {
				sign = paint(m.theme.bad, "- ")
			}
			lines = append(lines, sign+paint(m.theme.value, part))
		}
		if test.File != "" {
			place := clean(test.File)
			if test.Line > 0 {
				place += fmt.Sprintf(":%d", test.Line)
			}
			lines = append(lines, paint(m.theme.faint, "  "+place))
		}
		for _, part := range wrap(clean(strings.ReplaceAll(test.Message, "\n", " ")), width-2) {
			lines = append(lines, "  "+part)
		}
		for text := range strings.SplitSeq(test.Details, "\n") {
			for _, part := range cut(clean(text), width-2) {
				lines = append(lines, paint(m.theme.faint, "  "+part))
			}
		}
	}
	if more := tests.Failed - len(tests.Failures); more > 0 {
		lines = append(lines, "", fmt.Sprintf("  %d more failed tests are in the file tests.json of this run.", more))
	}
	return lines
}

// lasting is for a time that goes on, so it changes once a second at most.
func lasting(d time.Duration) string {
	if d < 10*time.Second {
		return fmt.Sprintf("%ds", max(int(d.Seconds()), 0))
	}
	return short(d)
}

func short(d time.Duration) string {
	d = max(d, 0)
	switch {
	case d < 10*time.Second:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
}

// commitText names the commit of a run, and what was tested besides it.
func commitText(from *source.Copy) string {
	text := fmt.Sprintf("%.7s", from.Commit)
	switch {
	case from.Branch != "":
		text += " on " + clean(from.Branch)
	case from.Tag != "":
		text += ", tag " + clean(from.Tag)
	}
	if from.Staged {
		text += ", staged"
	}
	return text
}

func shortImage(name string) string {
	return strings.TrimPrefix(strings.TrimPrefix(clean(name), "docker.io/"), "library/")
}
