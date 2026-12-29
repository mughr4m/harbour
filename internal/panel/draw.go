// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package panel

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mughr4m/harbour/internal/junit"
	"github.com/mughr4m/harbour/internal/logsafe"
	"github.com/mughr4m/harbour/internal/run"
)

const (
	smallWidth  = 40
	smallHeight = 10
	measure     = 100 // Lines longer than this are hard to follow.
	twoColumns  = 110
	oneLine     = 72 // A list this wide has room for a project in one line.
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

// draw puts the screen together: where the user is, the list or text of this
// level, and the menu.
func (m *model) draw() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	c := newCanvas(m.width, m.height)
	if m.width < smallWidth || m.height < smallHeight {
		c.text(0, 0, m.width, "Make this window larger.")
		return c.String()
	}
	a := area{2, 0, m.width - 4, m.height}
	if m.height >= 20 {
		a.y, a.height = 1, m.height-2
	}
	if m.level == levelRuns || m.level == levelRun && m.width < twoColumns {
		a.width = min(a.width, measure)
	}
	m.drawHead(c, a)
	body, info := area{a.x, a.y + 2, a.width, a.height - 4}, ""
	switch m.level {
	case levelRuns:
		info = m.drawRuns(c, body)
	case levelRun:
		m.drawRun(c, body)
	case levelText:
		info = m.drawText(c, body)
	}
	c.text(a.x, a.y+a.height-2, a.width, m.message(info, a.width))
	m.drawMenu(c, area{a.x, a.y + a.height - 1, a.width, 1})
	return c.String()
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

// drawHead says where the user is, and what goes on elsewhere.
func (m *model) drawHead(c *canvas, a area) {
	path := []string{"Harbour"}
	if o := m.current(); o != nil && m.level != levelRuns {
		path = append(path, clean(o.Name))
		if m.level == levelText {
			path = append(path, m.name())
		}
	}
	last := len(path) - 1
	left := paint(strong, path[last])
	if last > 0 {
		left = paint(m.theme.muted, strings.Join(path[:last], " › ")+" › ") + left
	}
	var facts []string
	if m.free > 0 && m.free < lowDisk {
		facts = append(facts, paint(m.theme.notice, "Only "+size(m.free)+" of disk left"))
	}
	running, waiting := m.count()
	if running > 0 {
		facts = append(facts, paint(m.theme.muted, fmt.Sprintf("%d running", running)))
	}
	if waiting > 0 {
		facts = append(facts, paint(m.theme.muted, fmt.Sprintf("%d waiting", waiting)))
	}
	c.text(a.x, a.y, a.width, spread(left, strings.Join(facts, paint(m.theme.muted, ", ")), a.width))
}

// name says what the last level shows.
func (m *model) name() string {
	switch l := m.log(); {
	case m.view == viewTests:
		return "Tests"
	case m.view == viewFiles:
		return "Files"
	case l != nil:
		return l.rows[m.shown(l)].name
	}
	return "Output"
}

// item draws an entry of a list. A bar marks the chosen one, also without
// colors.
func (m *model) item(c *canvas, a area, lines []string, chosen bool) {
	for i, line := range lines {
		c.text(a.x, a.y+i, a.width, line)
		if chosen {
			c.text(0, a.y+i, 1, paint(m.theme.accent, "▌"))
		}
	}
	if chosen && m.theme.band != "" {
		c.band(area{1, a.y, a.x + a.width, len(lines)}, m.theme.band)
	}
}

// drawRuns draws one line for each project, or two in a narrow window.
func (m *model) drawRuns(c *canvas, a area) (info string) {
	if len(m.home) == 0 {
		c.text(a.x, a.y, a.width, paint(strong, "No runs yet"))
		for i, line := range wrap("Type harbour run in a folder that has a harbour.yml file.", a.width) {
			c.text(a.x, a.y+2+i, a.width, paint(m.theme.muted, line))
		}
		return ""
	}
	lines, names := 1, 0
	if a.width < oneLine {
		lines = 2
	}
	for _, o := range m.home {
		names = max(names, ansi.StringWidth(m.called(o)))
	}
	names = min(names, a.width/4)
	each := lines + 1
	if len(m.home)*each-1 > a.height {
		each = lines // Without empty lines between them.
	}
	fits := min((a.height+each-lines)/each, len(m.home))
	at := max(slices.Index(m.home, m.current()), 0)
	from := min(max(at-fits/2, 0), len(m.home)-fits)
	for i, o := range m.home[from : from+fits] {
		chosen := from+i == at
		name, when := m.called(o), ago(m.now.Sub(o.Started))
		if chosen {
			name = paint(strong, name)
		}
		if o.State == run.Running {
			when = lasting(m.now.Sub(o.Started))
		}
		sign, when := m.sign(o.State, o.Waiting)+"  ", paint(m.theme.muted, when)
		var text []string
		if lines == 1 {
			text = []string{sign + fit(name, names) + "   " + spread(m.fact(o, a.width-names-6-14), when, a.width-names-6)}
		} else {
			text = []string{sign + spread(name, when, a.width-3), "   " + fit(m.fact(o, a.width-3), a.width-3)}
		}
		m.item(c, area{a.x, a.y + i*each, a.width, lines}, text, chosen)
	}
	if fits < len(m.home) {
		return fmt.Sprintf("%d of %d", at+1, len(m.home))
	}
	return ""
}

// called is the name of a run. It has the folder too if two projects have the
// same name.
func (m *model) called(o *run.Overview) string {
	name := clean(o.Name)
	if slices.ContainsFunc(m.home, func(other *run.Overview) bool { return other.Name == o.Name && other.Project != o.Project }) {
		name += " in " + clean(filepath.Base(filepath.Dir(o.Project)))
	}
	return name
}

// fact is the one thing to know about a run.
func (m *model) fact(o *run.Overview, width int) string {
	if o.State != run.Running {
		text := m.outcome(o)
		if tests := failures(o); len(tests) > 0 {
			text += paint(m.theme.muted, ": ") + testName(tests[0])
		}
		return text
	}
	l := m.logs[o.ID]
	if o.Waiting || l == nil {
		return m.outcome(o)
	}
	names := 0
	for _, r := range l.rows {
		names = max(names, ansi.StringWidth(r.name))
	}
	at := l.latest()
	step := fit(l.rows[at].name, min(names, width/3))
	done, left := m.progress(o, l)
	if left < 0 {
		return step + paint(m.theme.muted, fmt.Sprintf("  step %d of %d", max(at, 1), len(l.rows)-1))
	}
	// All lines have one length, whatever the text after them says.
	return step + "  " + m.line(done, min(width-ansi.StringWidth(step)-len(remaining(0))-4, 40)) + "  " + paint(m.theme.muted, remaining(left))
}

func failures(o *run.Overview) []junit.Test {
	if o.State != run.Failed || o.Result == nil || o.Result.Tests == nil {
		return nil
	}
	return o.Result.Tests.Failures
}

func testName(test junit.Test) string {
	name := clean(test.Name)
	if test.Group != "" && test.Group != "test" { // Node calls every group so.
		name = clean(test.Group) + " › " + name
	}
	return name
}

// outcome says in a few words what became of a run, or what it does.
func (m *model) outcome(o *run.Overview) string {
	muted, result := m.theme.muted, o.Result
	switch {
	case o.Waiting:
		return paint(m.theme.notice, "Waiting for memory") + paint(muted, ", starts when another run ends")
	case o.State == run.Running:
		return "Running for " + lasting(m.now.Sub(o.Started))
	case o.State == run.Interrupted || result == nil:
		return paint(m.theme.notice, "Interrupted") + paint(muted, ", because Harbour ended before the run did")
	}
	took := short(time.Duration(result.Milliseconds) * time.Millisecond)
	switch o.State {
	case run.Passed:
		text := "Passed in " + took
		if result.Tests != nil {
			text += ", " + several(result.Tests.Passed, "test")
		}
		return paint(muted, text)
	case run.Canceled:
		return paint(m.theme.notice, "Stopped") + paint(muted, " after "+took)
	case run.Exceeded:
		return paint(m.theme.notice, "Over the limit") + paint(muted, ": ") + clean(result.Reason)
	case run.Failed:
		if result.Tests != nil && result.Tests.Failed > 0 {
			return paint(m.theme.bad, several(result.Tests.Failed, "test")+" failed")
		}
		for _, step := range result.Steps {
			if step.Status == run.Failed {
				return paint(m.theme.bad, clean(step.Name)+" failed") + paint(muted, fmt.Sprintf(" with exit code %d", step.ExitCode))
			}
		}
		return paint(m.theme.bad, "Failed") + paint(muted, ": ") + clean(result.Reason)
	}
	return paint(m.theme.bad, "Harbour had a problem") + paint(muted, ": ") + clean(result.Reason)
}

func several(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// line is a progress line that is full to a part between 0 and 1.
func (m *model) line(part float64, width int) string {
	if width < 5 {
		return ""
	}
	halves := int(min(max(part, 0), 1)*float64(2*width) + 0.5)
	full, rest := strings.Repeat("━", halves/2), width-halves/2
	if halves%2 == 1 {
		full += "╾"
		rest--
	}
	return paint(m.theme.accent, full) + paint(m.theme.rule, strings.Repeat("─", rest))
}

// drawRun draws one run: what became of it, its steps, and the text of the
// chosen step.
func (m *model) drawRun(c *canvas, a area) {
	o, l := m.current(), m.log()
	if o == nil || l == nil {
		c.text(a.x, a.y, a.width, paint(m.theme.muted, "Starting…"))
		return
	}
	top := m.summary(o, l, min(a.width, measure))
	for i, line := range top {
		c.text(a.x, a.y+i, a.width, line)
	}
	a.y, a.height = a.y+len(top)+1, a.height-len(top)-1
	if m.width >= twoColumns {
		names := 0
		for _, r := range l.rows {
			names = max(names, ansi.StringWidth(r.name))
		}
		left := min(max(names+22, 34), 48)
		m.drawSteps(c, area{a.x, a.y, left, a.height}, o, l)
		m.drawPreview(c, area{a.x + left + 4, a.y, a.width - left - 4, a.height}, o, l)
		return
	}
	steps := area{a.x, a.y, min(a.width, 60), min(len(l.rows), max(a.height/2, 1))}
	m.drawSteps(c, steps, o, l)
	m.drawPreview(c, area{a.x, a.y + steps.height + 1, a.width, a.height - steps.height - 1}, o, l)
}

// summary has the result or the progress in the first lines, and the facts
// about the run in the last one.
func (m *model) summary(o *run.Overview, l *log, width int) []string {
	const most = 2
	sign, right := m.sign(o.State, o.Waiting)+"  ", ago(m.now.Sub(o.Started))
	var lines []string
	if o.State == run.Running {
		right = ""
		if done, left := m.progress(o, l); left >= 0 && !o.Waiting {
			right = remaining(left)
			lines = append(lines, "   "+m.line(done, width-3))
		}
	} else if o.State != run.Passed && o.State != run.Canceled && o.Result != nil {
		right = "after " + short(time.Duration(o.Result.Milliseconds)*time.Millisecond) + ", " + right
	}
	outcome := m.outcome(o)
	if len(failures(o)) > 0 {
		outcome += paint(m.theme.muted, fmt.Sprintf(", %d passed", o.Result.Tests.Passed))
	}
	text := wrap(outcome, max(width-3-len(right)-2, 20))
	first := make([]string, 0, most+2)
	for i, part := range text[:min(len(text), most)] {
		if i == 0 {
			first = append(first, sign+spread(part, paint(m.theme.muted, right), width-3))
		} else {
			first = append(first, "   "+part)
		}
	}
	return append(append(first, lines...), "   "+paint(m.theme.muted, fit(m.facts(o), width-3)))
}

func (m *model) facts(o *run.Overview) string {
	project := clean(o.Project)
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(project, home+string(filepath.Separator)) {
		project = "~" + project[len(home):]
	}
	if over := ansi.StringWidth(project) - 40; over > 0 {
		project = ansi.TruncateLeft(project, over+1, "…")
	}
	facts := []string{project, strings.TrimPrefix(strings.TrimPrefix(clean(o.Image), "docker.io/"), "library/")}
	if o.Memory > 0 {
		facts = append(facts, several(o.CPUs, "CPU")+", "+size(o.Memory))
	}
	if o.Result != nil && o.Result.Source != nil && o.Result.Source.Commit != "" {
		facts = append(facts, fmt.Sprintf("%s %.7s", clean(o.Result.Source.Branch), o.Result.Source.Commit))
	}
	if o.Result != nil && o.Result.Waited > 0 {
		facts = append(facts, "waited "+short(time.Duration(o.Result.Waited)*time.Millisecond))
	}
	return strings.Join(slices.DeleteFunc(facts, func(s string) bool { return s == "" }), " · ")
}

func (m *model) drawSteps(c *canvas, a area, o *run.Overview, l *log) {
	height := min(a.height, len(l.rows))
	from := min(max(m.shown(l)-height/2, 0), len(l.rows)-height)
	for i, r := range l.rows[from : from+height] {
		state, name, right := r.state, r.name, ""
		if state == run.Running && o.State != run.Running {
			state = o.State // Its process ended before it could say so.
		}
		switch state {
		case "", run.Skipped:
			name = paint(m.theme.muted, name)
			if o.State != run.Running {
				right = "not run"
			}
		case run.Running:
			if !o.Waiting {
				right = lasting(m.now.Sub(r.begin))
			}
		default:
			right = short(r.took)
		}
		chosen := from+i == m.shown(l)
		if chosen {
			name = paint(strong, r.name)
		}
		right = paint(m.theme.muted, fmt.Sprintf("%7s", right))
		if r.tests != nil && r.tests.Failed > 0 {
			right = paint(m.theme.bad, fmt.Sprintf("%d failed", r.tests.Failed)) + " " + right
		}
		m.item(c, area{a.x, a.y + i, a.width, 1}, []string{m.sign(state, o.Waiting) + "  " + spread(name, right, a.width-3)}, chosen)
	}
}

// drawPreview shows the failed tests or the newest output of the chosen step.
func (m *model) drawPreview(c *canvas, a area, o *run.Overview, l *log) {
	if a.height < 2 {
		return
	}
	r, top := l.rows[m.shown(l)], 1
	if a.height >= 10 {
		top = 2
	}
	title, info := "Output of "+r.name, ""
	var lines []string
	if m.best() == viewTests {
		title = "Failed tests"
		lines = m.testLines(r.tests, a.width)
		if len(lines) > a.height-top {
			info = "Enter shows all"
		}
	} else {
		lines, _ = m.output(l, r, a.width, a.height-top, 0)
		if o.State == run.Running && r.state == run.Running {
			info = "live"
		}
	}
	c.text(a.x, a.y, a.width, "   "+spread(paint(m.theme.muted, title), paint(m.theme.muted, info), a.width-3))
	for i, line := range lines[:min(len(lines), a.height-top)] {
		c.text(a.x, a.y+top+i, a.width, line)
	}
}

// drawText draws the last level. It also notes how far the text can move.
func (m *model) drawText(c *canvas, a area) (info string) {
	o, l := m.current(), m.log()
	if o == nil || l == nil {
		return ""
	}
	var lines []string
	m.page = a.height
	switch m.view {
	case viewTests:
		if tests := m.tests(); tests != nil {
			counts := fmt.Sprintf("%d failed, %d passed, %d skipped", tests.Failed, tests.Passed, tests.Skipped)
			lines = append([]string{paint(m.theme.muted, counts), ""}, m.testLines(tests, a.width)...)
		}
	case viewFiles:
		if o.Result != nil {
			for _, file := range o.Result.Files {
				lines = append(lines, spread(clean(file.Path), paint(m.theme.muted, size(file.Bytes)), min(a.width, measure)))
			}
		}
	default:
		r := l.rows[m.shown(l)]
		lines, m.most = m.output(l, r, a.width, a.height, m.scroll)
		m.scroll = min(m.scroll, m.most)
		if m.scroll > 0 {
			info = several(m.scroll, "line") + " below"
		} else if o.State == run.Running && r.state == run.Running {
			info = "live"
		}
	}
	if m.view != viewOutput {
		m.most = max(len(lines)-a.height, 0)
		m.scroll = min(m.scroll, m.most)
		if m.scroll < m.most {
			info = several(m.most-m.scroll, "line") + " below"
		}
		lines = lines[m.scroll:]
	}
	for i, line := range lines[:min(len(lines), a.height)] {
		c.text(a.x, a.y+i, a.width, line)
	}
	return info
}

// message is the line above the menu.
func (m *model) message(info string, width int) string {
	switch {
	case m.ask != nil:
		if text := paint(strong, m.ask.text) + " " + m.ask.more; ansi.StringWidth(text) <= width {
			return text
		}
		return paint(strong, m.ask.text)
	case m.failure != nil:
		return paint(m.theme.bad, "The runs could not be read: "+clean(m.failure.Error()))
	case m.note != "":
		return m.note
	case !m.closes.IsZero() && !m.touched:
		return fmt.Sprintf("Closes in %ds. Press any key to stay.", int(m.closes.Sub(m.now).Seconds())+1)
	}
	return spread("", paint(m.theme.muted, info), width)
}

// drawMenu draws the entries, and the keys if there is room.
func (m *model) drawMenu(c *canvas, a area) {
	entries, at := m.actions(), 0
	if m.ask != nil {
		entries, at = m.ask.answers, m.ask.chosen
	} else {
		at = m.at(entries)
	}
	var parts []string
	for i, entry := range entries {
		if i == at {
			parts = append(parts, paint("1;7;"+m.theme.accent, " "+entry.label+" "))
		} else {
			parts = append(parts, " "+paint("4", entry.label[:1])+entry.label[1:]+" ")
		}
	}
	// The chosen entry must be in sight.
	from := 0
	for from < at && ansi.StringWidth(strings.Join(parts[from:at+1], " ")) > a.width {
		from++
	}
	// The most useful keys come last, because the first ones are left out in a
	// narrow window.
	keys := []string{"↑↓ project", "←→ action", "Enter confirm"}
	switch {
	case m.ask != nil:
		keys = []string{"←→ answer", "Enter confirm", "Esc cancel"}
	case m.level == levelRun:
		keys = []string{"←→ action", "Enter confirm", "↑↓ step", "Esc back"}
	case m.level == levelText:
		keys = []string{"←→ action", "↑↓ scroll", "Esc back"}
	}
	menu := strings.Join(parts[from:], " ")
	for len(keys) > 0 && ansi.StringWidth(menu+strings.Join(keys, "   "))+4 > a.width {
		keys = keys[1:]
	}
	// The labels start where the text above starts.
	c.text(a.x-1, a.y, a.width+1, spread(menu, paint(m.theme.muted, strings.Join(keys, "   ")), a.width+1))
}

// sign repeats a state for people who scan the screen. Waiting is for a run
// that has no memory yet.
func (m *model) sign(state run.Status, waiting bool) string {
	switch {
	case waiting && state == run.Running:
		return paint(m.theme.notice, "○")
	case state == run.Running:
		return paint(m.theme.accent, "●")
	case state == run.Passed:
		return paint(m.theme.good, "✓")
	case state == "" || state == run.Skipped:
		return paint(m.theme.muted, "○")
	case state == run.Canceled || state == run.Interrupted || state == run.Exceeded:
		return paint(m.theme.notice, "■")
	}
	return paint(m.theme.bad, "✗")
}

// progress compares a run with the last one of the same project that passed.
// The time left is negative if there is none.
func (m *model) progress(o *run.Overview, l *log) (done float64, left time.Duration) {
	expected := m.expected(o)
	var total time.Duration
	for i, r := range l.rows {
		if expected == nil {
			break
		}
		total += expected[i]
		switch r.state {
		case "":
			left += expected[i]
		case run.Running:
			left += max(expected[i]-m.now.Sub(r.begin), 0)
		}
	}
	if total <= 0 {
		return 0, -1
	}
	return min(max(1-float64(left)/float64(total), 0), 1), left
}

// expected is how long each step took in the last run of the same project that
// passed. It is empty if there is none.
func (m *model) expected(o *run.Overview) []time.Duration {
	at := slices.IndexFunc(m.runs, func(old *run.Overview) bool {
		return old.State == run.Passed && old.Project == o.Project && len(old.Result.Steps) == len(o.Steps) && slices.Equal(old.Steps, o.Steps)
	})
	if at < 0 {
		return nil
	}
	old := m.runs[at].Result
	expected := []time.Duration{time.Duration(old.Milliseconds) * time.Millisecond}
	for _, step := range old.Steps {
		took := time.Duration(step.Milliseconds) * time.Millisecond
		expected[0] -= took
		expected = append(expected, took)
	}
	return expected
}

// output draws the lines of a step, up to the one that is scroll lines from the
// end. Most is the scroll that shows the first line at the top. A bar marks the
// messages of Harbour, and nothing that a project prints can be in its place.
func (m *model) output(l *log, r *row, width, height, scroll int) (out []string, most int) {
	draw := func(at line) (lines []string) {
		if at.harbour {
			for _, part := range wrap(at.text, width-3) {
				lines = append(lines, paint(m.theme.accent, "┃  "+part))
			}
			return lines
		}
		for _, part := range cut(at.text, width-3) {
			lines = append(lines, "   "+part)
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
		return append([]string{paint(m.theme.muted, fmt.Sprintf("   %d earlier lines are in the log file.", r.missed))}, out...), most
	case len(out) == 0 && l.known:
		return []string{paint(m.theme.muted, "   Nothing was printed.")}, most
	}
	return out, most
}

func (m *model) testLines(tests *run.Tests, width int) []string {
	var lines []string
	for i, test := range tests.Failures {
		if i > 0 {
			lines = append(lines, "")
		}
		for j, part := range wrap(testName(test), width-3) {
			sign := "   "
			if j == 0 {
				sign = paint(m.theme.bad, "✗") + "  "
			}
			lines = append(lines, sign+paint(strong, part))
		}
		if test.File != "" {
			place := clean(test.File)
			if test.Line > 0 {
				place += fmt.Sprintf(":%d", test.Line)
			}
			lines = append(lines, paint(m.theme.muted, "   "+place))
		}
		for _, part := range wrap(clean(strings.ReplaceAll(test.Message, "\n", " ")), width-3) {
			lines = append(lines, "   "+part)
		}
		for text := range strings.SplitSeq(test.Details, "\n") {
			for _, part := range cut(clean(text), width-3) {
				lines = append(lines, paint(m.theme.muted, "   "+part))
			}
		}
	}
	if more := tests.Failed - len(tests.Failures); more > 0 {
		lines = append(lines, "", fmt.Sprintf("%d more failed tests are in the file tests.json of this run.", more))
	}
	return lines
}

// remaining is rounded, because it is an estimate.
func remaining(left time.Duration) string {
	switch {
	case left <= 0:
		return "longer than last time"
	case left <= 90*time.Second:
		return fmt.Sprintf("about %ds left", (int(left.Seconds())/5+1)*5)
	}
	return fmt.Sprintf("about %d min left", int(left.Minutes()+0.5))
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
		return fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh %02dm", int(d.Hours()), int(d.Minutes())%60)
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

func size(n int64) string {
	switch {
	case n >= 100<<30:
		return fmt.Sprintf("%d GB", n>>30)
	case n >= 1<<30:
		return strings.Replace(fmt.Sprintf("%.1f GB", float64(n)/(1<<30)), ".0", "", 1)
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
