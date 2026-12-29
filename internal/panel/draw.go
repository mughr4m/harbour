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

	"github.com/mughr4m/harbour/internal/logsafe"
	"github.com/mughr4m/harbour/internal/run"
)

// Color codes for parts of a text. The canvas gives them the inks of the panel.
// A sign or a word always repeats what a color says.
const (
	strong     = "1"
	faint      = "2"
	underlined = "4"
	bad        = "31"
	good       = "32"
	notice     = "33"
	active     = "36"
)

var (
	page    = style{fg: soft, bg: blue}
	bar     = style{fg: soft, bg: night}
	inset   = style{fg: soft, bg: night}
	frames  = style{fg: muted, bg: blue}
	titles  = style{fg: yellow, bg: blue, bold: true}
	focused = style{fg: black, bg: cyan, bold: true, inverse: true}
	chosen  = style{fg: white, bg: sky, bold: true}
	window  = style{fg: white, bg: alarm}
	about   = style{fg: soft, bg: night}
	button  = style{fg: black, bg: white, bold: true, inverse: true}
)

const (
	smallWidth  = 50
	smallHeight = 14
	twoColumns  = 76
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

// part returns the part of a list that keeps the chosen line in sight.
func part(lines []string, chosen, height int) []string {
	from := min(max(chosen-height/2, 0), max(len(lines)-height, 0))
	return lines[from:min(from+height, len(lines))]
}

func (m *model) View() tea.View {
	view := tea.NewView(m.draw())
	view.AltScreen = true
	return view
}

// draw puts the screen together: a bar with the name, a frame with the runs and
// the chosen run, an explanation, and the menu.
func (m *model) draw() string {
	if m.width == 0 {
		return ""
	}
	c := newCanvas(m.width, m.height, page)
	c.few = m.few
	if m.width < smallWidth || m.height < smallHeight {
		c.text(0, 0, m.width, page, "Make this window larger.")
		return c.String()
	}
	m.drawHead(c)
	bottom := m.height - 2
	split := bottom - 2
	c.frame(area{0, 1, m.width, bottom}, double)
	c.across(0, split, m.width-1, single)
	inside := area{1, 2, m.width - 2, split - 2}
	switch {
	case m.width >= twoColumns:
		left := min(max(m.width*3/10, 26), 40)
		c.down(left, 1, split, single)
		m.drawLeft(c, area{1, 2, left - 1, inside.height})
		m.drawRun(c, area{left + 1, 2, m.width - left - 2, inside.height})
	case m.pane == paneRuns:
		m.drawLeft(c, inside)
	default:
		m.drawRun(c, inside)
	}
	c.join(frames)
	c.text(1, bottom-1, m.width-2, page, fit(" "+m.explain(), m.width-3))
	m.drawMenu(c, m.height-1)
	switch {
	case m.help:
		m.drawHelp(c)
	case m.ask != nil:
		m.drawQuestion(c)
	}
	return c.String()
}

func (m *model) drawHead(c *canvas) {
	left := paint(strong, " HARBOUR") + "  " + m.Version
	right := m.now.Format("Mon 2 Jan 2006  ") + paint(strong, m.now.Format("15:04:05")) + " "
	c.text(0, 0, m.width, bar, spread(left, right, m.width))
	title := "Local CI/CD Control Utility"
	at, width := (m.width-len(title))/2, len(title)
	if at > ansi.StringWidth(left)+2 && at+width+2 < m.width-ansi.StringWidth(right) {
		c.text(at, 0, width, bar, paint(notice, title))
	}
}

// title names the pane below a line.
func (m *model) title(c *canvas, a area, text string, focus bool) {
	s := titles
	if focus {
		s = focused
	}
	c.labels = append(c.labels, label{x: a.x + 1, y: a.y - 1, text: ansi.Truncate(text, a.width-6, "…"), style: s})
}

// item draws a line of a list. The chosen one has a sign, and stands out more
// while its pane has the focus.
func item(c *canvas, x, y, width int, text string, picked, focus bool) {
	switch {
	case picked && focus:
		c.text(x, y, width, focused, " ► "+ansi.Strip(text))
	case picked:
		c.text(x, y, width, chosen, " ► "+ansi.Strip(text))
	default:
		c.text(x, y, width, page, "   "+text)
	}
}

// drawLeft draws the runs, and the state of the computer if there is room.
func (m *model) drawLeft(c *canvas, a area) {
	const facts = 4
	if a.height >= 17 {
		a.height -= facts + 1
		below := area{a.x, a.y + a.height + 1, a.width, facts}
		c.across(a.x-1, below.y-1, a.x+a.width, single)
		m.title(c, below, "Computer", false)
		m.drawComputer(c, below)
	}
	m.title(c, a, "Runs", m.pane == paneRuns)
	if len(m.runs) == 0 {
		for i, line := range wrap("No runs yet. Type harbour run in a folder that has a harbour.yml file.", a.width-2) {
			c.text(a.x, a.y+i, a.width, page, " "+line)
		}
		return
	}
	at := max(slices.IndexFunc(m.runs, func(o *run.Overview) bool { return o.ID == m.chosen }), 0)
	from := min(max(at-a.height/2, 0), max(len(m.runs)-a.height, 0))
	for i, o := range m.runs[from:min(from+a.height, len(m.runs))] {
		when := ago(m.now.Sub(o.Started))
		if o.State == run.Running {
			when = short(m.now.Sub(o.Started))
		}
		state := stateOf(o)
		if o.State == run.Running && !o.Waiting {
			state.word = ansi.Strip(m.sign(run.Running)) + "RUN"
		}
		right := paint(state.color, "["+state.word+"]")
		if a.width >= 32 {
			right += fmt.Sprintf("%8s", when)
		}
		item(c, a.x, a.y+i, a.width, spread(clean(o.Name), right, a.width-4), o.ID == m.chosen, m.pane == paneRuns)
	}
	m.drawBar(c, a.x+a.width-1, a.y, a.height, from, len(m.runs), page)
}

// drawBar shows which part of a list is on screen.
func (m *model) drawBar(c *canvas, x, y, height, from, total int, s style) {
	if total <= height || height < 2 {
		return
	}
	size := max(height*height/total, 1)
	at := (height - size) * from / (total - height)
	for i := range size {
		c.set(x, y+at+i, "▐", 1, style{fg: muted, bg: s.bg})
	}
}

// gauge is a bar that is full to a part between 0 and 1.
func gauge(part float64, width int, color string) string {
	full := int(min(max(part, 0), 1)*float64(width) + 0.5)
	return paint(color, strings.Repeat("█", full)) + paint(faint, strings.Repeat("░", width-full))
}

func (m *model) drawComputer(c *canvas, a area) {
	var running, waiting, passed int
	var used, share int64
	for _, o := range m.runs {
		share = max(share, o.Share)
		switch {
		case o.Waiting:
			waiting++
		case o.State == run.Running:
			running++
			used += o.Memory
		case o.State == run.Passed:
			passed++
		}
	}
	ended := len(m.runs) - running - waiting
	level := func(name string, part float64, text string) string {
		color := good
		if part > 0.9 {
			color = notice
		}
		width := a.width - 11 - max(ansi.StringWidth(text), 11)
		if width < 4 {
			return paint(notice, name) + text
		}
		return paint(notice, name) + gauge(part, width, color) + " " + text
	}
	var lines []string
	if share > 0 {
		lines = append(lines, level("Memory  ", float64(used)/float64(share), fmt.Sprintf("%s of %s", gigabytes(used), size(share))))
	}
	if m.disk.size > 0 {
		lines = append(lines, level("Disk    ", 1-float64(m.disk.free)/float64(m.disk.size), size(m.disk.free)+" free"))
	}
	now, before := "%d running, %d waiting", "%d passed, %d others"
	if a.width < 32 {
		now, before = "%d run, %d wait", "%d ok, %d not"
	}
	lines = append(lines,
		paint(notice, "Now     ")+fmt.Sprintf(now, running, waiting),
		paint(notice, "Ended   ")+fmt.Sprintf(before, passed, ended-passed))
	for i, line := range lines[:min(len(lines), a.height)] {
		c.text(a.x, a.y+i, a.width, page, " "+line)
	}
}

// drawRun draws the facts, the steps and the output of the chosen run.
func (m *model) drawRun(c *canvas, a area) {
	o := m.current()
	if o == nil || m.log == nil || m.log.id != o.ID {
		m.title(c, a, "Run", m.pane != paneRuns)
		if m.chosen != "" {
			c.text(a.x, a.y, a.width, page, " "+m.sign(run.Running)+" Starting…")
		} else {
			drawLogo(c, a)
		}
		return
	}
	state := stateOf(o)
	c.labels = append(c.labels,
		label{x: a.x + 1, y: a.y - 1, text: ansi.Truncate(clean(o.Name), a.width-len(state.name)-10, "…"), style: titles},
		label{x: a.x + a.width - 1, y: a.y - 1, text: state.name, style: state.chip, right: true})

	head := m.headline(o, a.width-2)
	switch {
	case a.height >= 21:
		head = append(m.facts(o, a.width-2), head...)
	case a.height >= 17:
		head = append(m.facts(o, a.width-2)[:2], head...)
	}
	for i, line := range head {
		c.text(a.x, a.y+i, a.width, page, " "+line)
	}

	rows := m.steps(o, a.width-4)
	steps := area{a.x, a.y + len(head) + 1, a.width, 0}
	steps.height = min(len(rows), max((a.height-len(head)-2)/2, 2))
	c.across(a.x-1, steps.y-1, a.x+a.width, single)
	m.title(c, steps, "Steps", m.pane == paneSteps)
	from := min(max(m.shown()-steps.height/2, 0), len(rows)-steps.height)
	for i, row := range rows[from : from+steps.height] {
		item(c, a.x, steps.y+i, a.width, row, from+i == m.shown(), m.pane == paneSteps)
	}
	m.drawBar(c, a.x+a.width-1, steps.y, steps.height, from, len(rows), page)

	text := area{a.x, steps.y + steps.height + 1, a.width, 0}
	text.height = a.y + a.height - text.y
	c.across(a.x-1, text.y-1, a.x+a.width, single)
	shown := m.text(o, a.width-3, text.height)
	m.title(c, text, shown.title, m.pane == paneText)
	if shown.info != "" {
		c.labels = append(c.labels, label{x: a.x + a.width - 1, y: text.y - 1, text: shown.info, style: style{fg: cyan, bg: blue}, right: true})
	}
	c.fill(text, inset)
	for i, line := range shown.lines[:min(len(shown.lines), text.height)] {
		c.text(a.x, text.y+i, a.width, inset, " "+line)
	}
	m.drawBar(c, a.x+a.width-1, text.y, text.height, shown.from, shown.total, inset)
}

// facts are three lines with two facts each.
func (m *model) facts(o *run.Overview, width int) []string {
	unknown := paint(faint, "not saved")
	machine, copied, done := unknown, unknown, 0
	if o.Memory > 0 {
		machine = fmt.Sprintf("%d CPUs, %s", o.CPUs, size(o.Memory))
	}
	for _, r := range m.log.rows[1:] {
		if r.state == run.Passed {
			done++
		}
	}
	left := [2]string{"Source", copied}
	if o.State == run.Running {
		left = [2]string{"Steps", fmt.Sprintf("%d of %d done", done, len(o.Steps))}
	} else if o.Result != nil && o.Result.Source != nil {
		source := o.Result.Source
		left[1] = fmt.Sprintf("%d files", source.Files)
		if source.Commit != "" {
			left[1] += fmt.Sprintf(", %s %.7s", clean(source.Branch), source.Commit)
		}
	}
	image := strings.TrimPrefix(strings.TrimPrefix(clean(o.Image), "docker.io/"), "library/")
	half := width / 2
	pair := func(name, value string, width int) string {
		return fit(paint(notice, fit(name, 9))+value, width)
	}
	project := clean(o.Project)
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(project, home+string(filepath.Separator)) {
		project = "~" + project[len(home):]
	}
	if over := ansi.StringWidth(project) - (half - 11); over > 0 {
		project = ansi.TruncateLeft(project, over+1, "…")
	}
	started := o.Started.Local().Format("15:04:05")
	if o.State != run.Running {
		started += ", " + ago(m.now.Sub(o.Started))
	}
	return []string{
		pair("Project", project, half) + pair("Started", started, width-half),
		pair("Image", image, half) + pair("Machine", machine, width-half),
		pair(left[0], left[1], half) + pair("History", m.history(o, min(width-half-9, 20)), width-half),
	}
}

// history draws the last runs of the same project. The height of a bar is the
// duration.
func (m *model) history(o *run.Overview, most int) string {
	var runs []*run.Overview
	longest := int64(1)
	for _, old := range m.runs {
		if old.Project == o.Project && old.Result != nil && len(runs) < most {
			runs = append(runs, old)
			longest = max(longest, old.Result.Milliseconds)
		}
	}
	if len(runs) == 0 {
		return "first run"
	}
	var out strings.Builder
	for _, old := range slices.Backward(runs) {
		bars := []rune("▁▂▃▄▅▆▇█")
		out.WriteString(paint(stateOf(old).color, string(bars[old.Result.Milliseconds*7/longest])))
	}
	return out.String()
}

// headline is the result of a run, or how far it is.
func (m *model) headline(o *run.Overview, width int) []string {
	const most = 3
	var lines []string
	switch {
	case o.Waiting:
		return []string{paint(notice, "Waiting") + " for memory. It starts when another run ends."}
	case o.State == run.Running:
		size := max(min(width-30, 60), 5)
		done, left := m.progress(o)
		switch {
		case left < 0: // A block goes to and fro.
			const block = 6
			ways := max(size-block, 1)
			at := int(m.now.UnixMilli()/frameTime.Milliseconds()) % (2 * ways)
			if at > ways {
				at = 2*ways - at
			}
			rest := max(size-block-at, 0)
			return []string{paint(faint, strings.Repeat("░", at)) + paint(active, strings.Repeat("█", min(block, size))) + paint(faint, strings.Repeat("░", rest)) +
				"  running for " + short(m.now.Sub(o.Started))}
		case left == 0:
			return []string{gauge(1, size, active) + "  longer than last time"}
		}
		return []string{gauge(done, size, active) + fmt.Sprintf(" %3.0f%%  about %s left", done*100, short(left))}
	case o.State == run.Passed:
		text := paint(good, "Passed") + " in " + short(time.Duration(o.Result.Milliseconds)*time.Millisecond)
		if o.Result.Waited > 0 {
			text += ", after waiting " + short(time.Duration(o.Result.Waited)*time.Millisecond)
		}
		if o.Result.Tests != nil {
			text += fmt.Sprintf(", with %d tests", o.Result.Tests.Passed)
		}
		return []string{text}
	case o.State == run.Canceled:
		return []string{paint(notice, "Stopped") + " after " + short(time.Duration(o.Result.Milliseconds)*time.Millisecond)}
	case o.Result == nil:
		lines = wrap(paint(notice, "Interrupted")+". Harbour ended before the run did.", width)
	default:
		word, color := "Failed", bad
		if o.State != run.Failed {
			word = "Harbour had a problem"
		}
		if o.State == run.Exceeded {
			word, color = "Over the limit", notice
		}
		lines = wrap(paint(color, word)+": "+clean(o.Result.Reason), width)
	}
	return lines[:min(len(lines), most)]
}

// steps draws a line for each step, with a chart of when it ran.
func (m *model) steps(o *run.Overview, width int) []string {
	names := 0
	for _, r := range m.log.rows {
		names = max(names, ansi.StringWidth(r.name))
	}
	names = min(names, max(width/4, 12))
	chart := width - names - 2 - 24
	if chart < 10 {
		names, chart = width-2-22, 0
	}
	bars := m.chart(o, chart)
	var lines []string
	for i, r := range m.log.rows {
		state, right := r.state, ""
		if state == run.Running && o.State != run.Running {
			state = o.State // Its process ended before it could say so.
		}
		switch state {
		case "", run.Skipped:
			if o.State != run.Running {
				right = "not run"
			}
		case run.Running:
			right = short(m.now.Sub(r.begin))
		default:
			right = short(r.took)
		}
		tests := ""
		if r.tests != nil {
			tests = fmt.Sprintf("%d passed", r.tests.Passed)
			if r.tests.Failed > 0 {
				tests = fmt.Sprintf("%d failed", r.tests.Failed)
			}
		}
		lines = append(lines, m.sign(state)+" "+fit(r.name, names)+bars[i]+fmt.Sprintf(" %13s %7s", tests, right))
	}
	return lines
}

// chart shows on one scale when each step ran. Steps that did not start yet are
// drawn as long as they took the last time.
func (m *model) chart(o *run.Overview, width int) []string {
	rows := m.log.rows
	bars := make([]string, len(rows))
	if width < 4 {
		return bars
	}
	type span struct{ from, to time.Duration }
	spans := make([]span, len(rows))
	var end time.Duration
	expected := m.expected(o)
	for i, r := range rows {
		from := end
		if !r.begin.IsZero() {
			from = max(r.begin.Sub(o.Started), 0)
		}
		took := r.took
		switch {
		case r.state == run.Running && o.State == run.Running:
			took = m.now.Sub(r.begin)
			if expected != nil {
				end = max(end, from+expected[i])
			}
		case r.state == "" && expected != nil && o.State == run.Running:
			took = expected[i]
		}
		spans[i] = span{from, from + took}
		end = max(end, from+took)
	}
	for i, r := range rows {
		color, solid := active, true
		switch r.state {
		case run.Passed:
			color = good
		case "", run.Skipped:
			color, solid = faint, false
		case run.Running:
		case run.Canceled, run.Interrupted, run.Exceeded:
			color = notice
		default:
			color = bad
		}
		// Each place has two halves.
		scale := float64(2*width) / float64(max(end, time.Millisecond))
		from, to := int(float64(spans[i].from)*scale), int(float64(spans[i].to)*scale)
		from = min(from, 2*width-1)
		if solid {
			to = max(to, from+1)
		} else if spans[i].from == spans[i].to {
			to = from // Nobody knows how long it takes.
		}
		var out strings.Builder
		out.WriteByte(' ')
		for x := range width {
			first, second := 2*x >= from && 2*x < to, 2*x+1 >= from && 2*x+1 < to
			switch {
			case !solid && (first || second):
				out.WriteString(paint(faint, "░"))
			case first && second:
				out.WriteString(paint(color, "█"))
			case first:
				out.WriteString(paint(color, "▌"))
			case second:
				out.WriteString(paint(color, "▐"))
			default:
				out.WriteString(paint(faint, "·"))
			}
		}
		bars[i] = out.String()
	}
	return bars
}

// shownText is what the lower pane shows. The lines start at the place of the
// first of all lines.
type shownText struct {
	title, info string
	lines       []string
	from, total int
}

func (m *model) text(o *run.Overview, width, height int) shownText {
	var out shownText
	switch m.seen() {
	case viewTests:
		out.title, out.lines = "Tests", testLines(m.tests(), width)
	case viewFiles:
		out.title = "Files"
		if o.Result != nil {
			for _, file := range o.Result.Files {
				out.lines = append(out.lines, spread(clean(file.Path), size(file.Bytes), width))
			}
		}
	default:
		r := m.log.rows[m.shown()]
		out.title, out.lines, out.total = "Output of "+r.name, m.output(r, width, height), len(r.lines)
		out.from = max(out.total-height-m.scroll, 0)
		switch {
		case m.scroll > 0:
			out.info = fmt.Sprintf("%d more below", min(m.scroll, len(r.lines)))
		case o.State == run.Running && r.state == run.Running:
			out.info = m.sign(run.Running) + " live"
		}
		return out
	}
	m.scroll = min(m.scroll, max(len(out.lines)-height, 0))
	if below := len(out.lines) - height - m.scroll; below > 0 {
		out.info = fmt.Sprintf("%d more below", below)
	}
	out.from, out.total = m.scroll, len(out.lines)
	out.lines = out.lines[m.scroll:]
	return out
}

// explain describes what is chosen, as the help line of a BIOS does.
func (m *model) explain() string {
	switch {
	case m.failure != nil:
		return paint(bad, "The runs could not be read: "+clean(m.failure.Error()))
	case m.note != "":
		return paint(strong, m.note)
	case !m.closes.IsZero() && !m.touched:
		return paint(strong, fmt.Sprintf("This panel closes in %ds. Press any key to keep it open.", int(m.closes.Sub(m.now).Seconds())+1))
	case m.ask != nil:
		return paint(notice, "←→ choose   enter confirm   esc back")
	case m.inMenu:
		actions := m.actions()
		return paint(notice, map[string]string{
			"output": "Shows what the chosen step printed.",
			"tests":  "Shows the tests that failed, with the place and the message.",
			"files":  "Lists the files that this run kept.",
			"copy":   "Copies the kept files to Downloads and checks them.",
			"stop":   "Ends this run and removes its virtual machine. It asks first.",
			"again":  "Starts a new run of this project, with its files as they are now.",
			"new":    "Starts a run of the project in this folder.",
			"quit":   "Closes the panel. Runs go on without it.",
		}[actions[m.at(actions)].id])
	case m.pane == paneSteps:
		return paint(notice, "The steps of this run. The chart shows when each one ran and how long it took.")
	case m.pane == paneText:
		return paint(notice, "What the step printed. Lines with ● are from Harbour, the others from the project.")
	}
	return paint(notice, "All runs on this computer, the newest first. Choose one to see its steps.")
}

// drawMenu draws the entries, and the keys if there is room.
func (m *model) drawMenu(c *canvas, y int) {
	entries := m.actions()
	at, from := m.at(entries), 0
	for {
		var parts []string
		for i, entry := range entries[from:] {
			if i+from == at {
				parts = append(parts, focused.String()+" "+entry.label+" \x1b[0m")
			} else {
				parts = append(parts, " "+paint("1;33;"+underlined, entry.label[:1])+entry.label[1:]+" ")
			}
		}
		menu := " " + strings.Join(parts, " ")
		if upto := " " + strings.Join(parts[:at-from+1], " "); ansi.StringWidth(upto) > m.width && from < at {
			from++ // The chosen entry must be in sight.
			continue
		}
		keys := ""
		for _, key := range [][2]string{{"?", "Help"}, {"Enter", "Choose"}, {"←→", "Menu"}, {"Tab", "Pane"}, {"↑↓", "Move"}} {
			longer := paint(strong, key[0]) + " " + key[1] + "  " + keys
			if ansi.StringWidth(menu)+ansi.StringWidth(longer)+3 > m.width {
				break
			}
			keys = longer
		}
		c.text(0, y, m.width, bar, spread(menu, strings.TrimSuffix(keys, " "), m.width))
		return
	}
}

// drawWindow draws a window with a shadow in the middle of the screen, and
// returns the place for its content.
func drawWindow(c *canvas, width, height int, title string, s style) area {
	width, height = min(width+6, c.width-2), min(height+2, c.height)
	a := area{(c.width - width) / 2, (c.height - height) / 2, width, height}
	c.shade(area{a.x + 2, a.y + 1, a.width, a.height})
	c.fill(a, s)
	c.frame(a, double)
	c.labels = append(c.labels, label{x: a.x + 2, y: a.y, text: title, style: style{fg: yellow, bg: s.bg, bold: true}})
	c.join(style{fg: white, bg: s.bg})
	return area{a.x + 3, a.y + 1, a.width - 6, a.height - 2}
}

func (m *model) drawQuestion(c *canvas) {
	var buttons []string
	width := 0
	for i, answer := range m.ask.answers {
		text := "[ " + answer.label + " ]"
		width += len(text) + 2
		if i == m.ask.chosen {
			text = button.String() + text + "\x1b[0m"
		}
		buttons = append(buttons, text)
	}
	rows := []string{strings.Join(buttons, "  ")}
	if width -= 2; width > c.width-8 {
		rows, width = buttons, 0
	}
	lines := append([]string{"", paint(strong, m.ask.text)}, wrap(m.ask.more, c.width-8)...)
	lines = slices.Concat(lines, []string{""}, rows, []string{""})
	for _, line := range lines {
		width = max(width, ansi.StringWidth(line))
	}
	inside := drawWindow(c, width, len(lines), "Question", window)
	for i, line := range lines[:min(len(lines), inside.height)] {
		space := max(inside.width-ansi.StringWidth(line), 0) / 2
		c.text(inside.x, inside.y+i, inside.width, window, strings.Repeat(" ", space)+line)
	}
}

var logo = []string{
	"██╗  ██╗ █████╗ ██████╗ ██████╗  ██████╗ ██╗   ██╗██████╗ ",
	"██║  ██║██╔══██╗██╔══██╗██╔══██╗██╔═══██╗██║   ██║██╔══██╗",
	"███████║███████║██████╔╝██████╔╝██║   ██║██║   ██║██████╔╝",
	"██╔══██║██╔══██║██╔══██╗██╔══██╗██║   ██║██║   ██║██╔══██╗",
	"██║  ██║██║  ██║██║  ██║██████╔╝╚██████╔╝╚██████╔╝██║  ██║",
	"╚═╝  ╚═╝╚═╝  ╚═╝╚═╝  ╚═╝╚═════╝  ╚═════╝  ╚═════╝ ╚═╝  ╚═╝",
}

const logoWidth = 58

func drawLogo(c *canvas, a area) {
	if a.width < logoWidth+2 || a.height < len(logo)+2 {
		return
	}
	for i, line := range logo {
		c.text(a.x+(a.width-logoWidth)/2, a.y+(a.height-len(logo))/2+i, logoWidth, page, paint(active, line))
	}
}

func (m *model) drawHelp(c *canvas) {
	var lines []string
	if c.height >= 26 && c.width >= logoWidth+8 {
		lines = append(lines, "")
		for _, line := range logo {
			lines = append(lines, paint(active, line))
		}
	}
	lines = append(lines, "")
	for _, key := range [][2]string{
		{"↑ ↓", "move in the pane, one line at a time"},
		{"PgUp PgDn", "move half a screen"},
		{"Home End", "go to the start or the end"},
		{"Tab", "go to the next pane"},
		{"← →", "move in the menu at the bottom"},
		{"Enter", "do what the menu says"},
		{"S, R, T …", "the first letter of an entry does it"},
		{"Q or F10", "close the panel, runs go on"},
	} {
		lines = append(lines, paint(notice, fit(key[0], 12))+key[1])
	}
	lines = append(lines, "", "["+paint(good, "PASS")+"] passed   ["+paint(bad, "FAIL")+"] failed   ["+paint(notice, "STOP")+"] stopped", "")
	width := 0
	for _, line := range lines {
		width = max(width, ansi.StringWidth(line))
	}
	inside := drawWindow(c, width, len(lines), "Help", about)
	if over := len(lines) - inside.height; over > 0 {
		lines = lines[1:] // The first line is empty.
	}
	for i, line := range lines[:min(len(lines), inside.height)] {
		c.text(inside.x, inside.y+i, inside.width, about, line)
	}
}

// state is how the panel names what became of a run.
type state struct {
	word, name string
	color      string
	chip       style
}

func stateOf(o *run.Overview) state {
	calm := style{fg: black, bg: yellow, bold: true, inverse: true}
	alert := style{fg: white, bg: alarm, bold: true, inverse: true}
	switch {
	case o.Waiting:
		return state{"WAIT", "WAITING", notice, calm}
	case o.State == run.Running:
		return state{"RUN", "RUNNING", active, focused}
	case o.State == run.Passed:
		return state{"PASS", "PASSED", good, style{fg: black, bg: green, bold: true, inverse: true}}
	case o.State == run.Failed:
		return state{"FAIL", "FAILED", bad, alert}
	case o.State == run.Canceled:
		return state{"STOP", "STOPPED", notice, calm}
	case o.State == run.Exceeded:
		return state{"OVER", "OVER THE LIMIT", notice, calm}
	case o.State == run.Interrupted:
		return state{"LOST", "INTERRUPTED", notice, calm}
	}
	return state{"HALT", "PROBLEM", bad, alert}
}

func (m *model) sign(state run.Status) string {
	switch state {
	case run.Running:
		frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
		return paint(active, string(frames[int(m.now.UnixMilli()/frameTime.Milliseconds())%len(frames)]))
	case run.Passed:
		return paint(good, "✓")
	case "", run.Skipped:
		return paint(faint, "○")
	case run.Canceled, run.Interrupted, run.Exceeded:
		return paint(notice, "■")
	}
	return paint(bad, "✗")
}

func gigabytes(n int64) string { return strings.TrimSuffix(size(n), " GB") }

// progress compares a run with the last one of the same project that passed.
// The time left is negative if there is none.
func (m *model) progress(o *run.Overview) (done float64, left time.Duration) {
	expected := m.expected(o)
	var total time.Duration
	for i, r := range m.log.rows {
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

// output draws the lines of a step from the end. A bar marks what the project
// wrote, so that it cannot pass for a message of Harbour.
func (m *model) output(r *row, width, height int) []string {
	m.scroll = min(m.scroll, max(len(r.lines)-1, 0))
	var out []string
	for i := len(r.lines) - 1 - m.scroll; i >= 0 && len(out) < height; i-- {
		if r.lines[i].harbour {
			parts := wrap(r.lines[i].text, width-2)
			for j := len(parts) - 1; j > 0; j-- {
				out = append(out, paint(active, "  "+parts[j]))
			}
			out = append(out, paint(active, "● "+parts[0]))
			continue
		}
		parts := cut(r.lines[i].text, width-2)
		for j := len(parts) - 1; j >= 0; j-- {
			out = append(out, paint(faint, "│ ")+parts[j])
		}
	}
	slices.Reverse(out)
	if len(out) >= height {
		return out[len(out)-height:]
	}
	if r.missed > 0 {
		return append([]string{paint(faint, fmt.Sprintf("%d earlier lines are in the log file.", r.missed))}, out...)
	}
	if len(out) == 0 {
		return []string{paint(faint, "No output.")}
	}
	return out
}

func testLines(tests *run.Tests, width int) []string {
	if tests == nil {
		return []string{paint(faint, "No test reports.")}
	}
	lines := []string{fmt.Sprintf("%d passed, %d failed, %d skipped", tests.Passed, tests.Failed, tests.Skipped)}
	for _, test := range tests.Failures {
		name := clean(test.Name)
		if test.Group != "" {
			name = clean(test.Group) + " › " + name
		}
		lines = append(lines, "", paint(bad, fit("✗ "+name, min(width, ansi.StringWidth(name)+2))))
		if test.File != "" {
			place := clean(test.File)
			if test.Line > 0 {
				place += fmt.Sprintf(":%d", test.Line)
			}
			lines = append(lines, "  "+place)
		}
		for _, part := range wrap(clean(strings.ReplaceAll(test.Message, "\n", " ")), width-2) {
			lines = append(lines, "  "+part)
		}
		for text := range strings.SplitSeq(test.Details, "\n") {
			for _, part := range cut(clean(text), width-4) {
				lines = append(lines, paint(faint, "  │ "+part))
			}
		}
	}
	if more := tests.Failed - len(tests.Failures); more > 0 {
		lines = append(lines, "", fmt.Sprintf("%d more failed tests are in the file tests.json of this run.", more))
	}
	return lines
}

func short(d time.Duration) string {
	d = max(d, 0)
	switch {
	case d < 10*time.Second:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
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
