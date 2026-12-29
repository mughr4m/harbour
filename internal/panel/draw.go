// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package panel

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mughr4m/harbour/internal/logsafe"
	"github.com/mughr4m/harbour/internal/run"
)

// Styles use the terminal's own colors, so they follow its light or dark theme.
// A sign or a word always repeats what a color says.
const (
	bold    = "1"
	faint   = "2"
	reverse = "7"
	red     = "31"
	green   = "32"
	yellow  = "33"
	cyan    = "36"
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

func box(title, info string, lines []string, width, height int, chosen bool) []string {
	style := faint
	if chosen {
		style = cyan
		title = paint("1;36", title)
	}
	title = ansi.Truncate(title, width-6, "…")
	room := width - 6 - ansi.StringWidth(title)
	if info != "" && ansi.StringWidth(info)+3 <= room {
		room -= ansi.StringWidth(info) + 2
		info = " " + info + " "
	} else {
		info = ""
	}
	out := []string{paint(style, "╭─") + " " + title + " " + paint(style, strings.Repeat("─", max(room, 0))) + info + paint(style, "─╮")}
	for i := range height - 2 {
		text := ""
		if i < len(lines) {
			text = lines[i]
		}
		out = append(out, paint(style, "│")+" "+fit(text, width-4)+" "+paint(style, "│"))
	}
	return append(out, paint(style, "╰"+strings.Repeat("─", width-2)+"╯"))
}

func (m *model) View() tea.View {
	view := tea.NewView(m.draw())
	view.AltScreen = true
	return view
}

func (m *model) draw() string {
	if m.width == 0 {
		return ""
	}
	if m.width < smallWidth || m.height < smallHeight {
		return fit("Make this window larger.", m.width)
	}
	height := m.height - 3
	var body []string
	left := min(max(m.width*3/10, 26), 40)
	switch {
	case m.width >= twoColumns:
		body = m.drawRuns(left, height)
		for i, line := range m.drawRun(m.width-left, height) {
			body[i] += line
		}
	case m.pane == paneRuns:
		body = m.drawRuns(m.width, height)
	default:
		body = m.drawRun(m.width, height)
	}
	return strings.Join(slices.Concat([]string{m.drawHead()}, body, m.drawMenu()), "\n")
}

func (m *model) drawHead() string {
	running := 0
	for _, o := range m.runs {
		if o.State == run.Running {
			running++
		}
	}
	status := fmt.Sprintf("  %d running, %d ended", running, len(m.runs)-running)
	if m.failure != nil {
		status = "  " + clean(m.failure.Error())
	}
	return fit(paint("1;7", " harbour ")+paint(faint, status), m.width)
}

// window returns the part of a list that keeps the chosen line in sight.
func window(lines []string, chosen, height int) []string {
	from := min(max(chosen-height/2, 0), max(len(lines)-height, 0))
	return lines[from:min(from+height, len(lines))]
}

// item draws a line of a list. The chosen one has a sign, and stands out more
// while its pane has the focus.
func item(text string, width int, chosen, focus bool) string {
	switch {
	case chosen && focus:
		return paint(reverse, fit("› "+ansi.Strip(text), width))
	case chosen:
		return fit("› "+text, width)
	}
	return fit("  "+text, width)
}

func (m *model) drawRuns(width, height int) []string {
	focus, chosen := m.pane == paneRuns, 0
	var lines []string
	for i, o := range m.runs {
		if o.ID == m.chosen {
			chosen = i
		}
		when := ago(m.now.Sub(o.Started))
		if o.State == run.Running {
			when = short(m.now.Sub(o.Started))
		}
		text := spread(m.sign(o.State)+" "+clean(o.Name), when, width-6)
		lines = append(lines, item(text, width-4, o.ID == m.chosen, focus))
	}
	if len(lines) == 0 {
		lines = wrap("No runs yet. Type harbour run in a folder that has a harbour.yml file.", width-4)
	}
	return box("Runs", "", window(lines, chosen, height-2), width, height, focus)
}

// drawRun draws the steps of the chosen run above its output.
func (m *model) drawRun(width, height int) []string {
	o := m.current()
	if o == nil || m.log == nil || m.log.id != o.ID {
		text := ""
		if m.chosen != "" {
			text = m.sign(run.Running) + " Starting…"
		}
		return box("Run", "", []string{text}, width, height, m.pane != paneRuns)
	}
	head := m.headline(o, width-4)
	top := min(len(head)+len(m.log.rows)+2, height*55/100)
	steps := slices.Concat(head, window(m.steps(o, width-4), m.shown(), top-2-len(head)))
	state := "started " + o.Started.Local().Format("15:04:05")
	upper := box(clean(o.Name), state, steps, width, top, m.pane == paneSteps)
	title, info, lines := m.text(o, width-4, height-top-2)
	return append(upper, box(title, info, lines, width, height-top, m.pane == paneText)...)
}

// headline is the result of a run, or how far it is.
func (m *model) headline(o *run.Overview, width int) []string {
	const most = 3
	var lines []string
	switch {
	case o.State == run.Running:
		elapsed := m.now.Sub(o.Started)
		done, left := m.progress(o)
		if left < 0 {
			return []string{paint(cyan, "Running") + " for " + short(elapsed), ""}
		}
		label := fmt.Sprintf(" %3.0f%%  about %s left", done*100, short(left))
		if left == 0 {
			label = "  longer than last time"
		}
		size := max(min(width-len(label), 40), 5)
		full := int(done * float64(size))
		return []string{paint(cyan, strings.Repeat("━", full)) + paint(faint, strings.Repeat("─", size-full)) + label, ""}
	case o.State == run.Passed:
		text := paint("1;32", "Passed") + " in " + short(time.Duration(o.Result.Milliseconds)*time.Millisecond)
		if o.Result.Waited > 0 {
			text += ", after waiting " + short(time.Duration(o.Result.Waited)*time.Millisecond)
		}
		return []string{text, ""}
	case o.State == run.Canceled:
		return []string{paint("1;33", "Stopped") + " after " + short(time.Duration(o.Result.Milliseconds)*time.Millisecond), ""}
	case o.Result == nil:
		lines = wrap(paint("1;33", "Interrupted")+". Harbour ended before the run did.", width)
	default:
		word, style := "Failed", "1;31"
		if o.State != run.Failed {
			word, style = "Harbour had a problem", "1;31"
		}
		if o.State == run.Exceeded {
			word, style = "Over the limit", "1;33"
		}
		lines = wrap(paint(style, word)+": "+clean(o.Result.Reason), width)
	}
	if len(lines) > most {
		lines = lines[:most]
	}
	return append(lines, "")
}

// progress compares a run with the last one of the same project that passed.
// The time left is negative if there is none.
func (m *model) progress(o *run.Overview) (done float64, left time.Duration) {
	at := slices.IndexFunc(m.runs, func(old *run.Overview) bool {
		return old.State == run.Passed && old.Project == o.Project && len(old.Result.Steps) == len(o.Steps) && slices.Equal(old.Steps, o.Steps)
	})
	if at < 0 {
		return 0, -1
	}
	old := m.runs[at].Result
	expected := []time.Duration{time.Duration(old.Milliseconds) * time.Millisecond}
	total := expected[0]
	for _, step := range old.Steps {
		took := time.Duration(step.Milliseconds) * time.Millisecond
		expected[0] -= took
		expected = append(expected, took)
	}
	for i, r := range m.log.rows {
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

func (m *model) steps(o *run.Overview, width int) []string {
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
		if r.tests != nil {
			counts := fmt.Sprintf("%d passed", r.tests.Passed)
			if r.tests.Failed > 0 {
				counts += fmt.Sprintf(", %d failed", r.tests.Failed)
			}
			right = counts + "   " + right
		}
		lines = append(lines, item(spread(m.sign(state)+" "+r.name, right, width-2), width, i == m.shown(), m.pane == paneSteps))
	}
	return lines
}

// text draws the lower pane.
func (m *model) text(o *run.Overview, width, height int) (title, info string, lines []string) {
	switch m.seen() {
	case viewTests:
		title, lines = "Tests", testLines(m.tests(), width)
	case viewFiles:
		title = "Files"
		if o.Result != nil {
			for _, file := range o.Result.Files {
				lines = append(lines, spread(clean(file.Path), size(file.Bytes), width))
			}
		}
	default:
		r := m.log.rows[m.shown()]
		return "Output of " + r.name, m.position(o, r), m.output(r, width, height)
	}
	m.scroll = min(m.scroll, max(len(lines)-height, 0))
	if below := len(lines) - height - m.scroll; below > 0 {
		info = fmt.Sprintf("%d more below", below)
	}
	return title, info, lines[m.scroll:]
}

func (m *model) position(o *run.Overview, r *row) string {
	switch {
	case m.scroll > 0:
		return fmt.Sprintf("%d more below", min(m.scroll, len(r.lines)))
	case o.State == run.Running && r.state == run.Running:
		return paint(cyan, "live")
	}
	return ""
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
				out = append(out, paint(cyan, "  "+parts[j]))
			}
			out = append(out, paint(cyan, "● "+parts[0]))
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
		lines = append(lines, "", paint(red, fit("✗ "+name, min(width, ansi.StringWidth(name)+2))))
		if test.File != "" {
			place := clean(test.File)
			if test.Line > 0 {
				place += fmt.Sprintf(":%d", test.Line)
			}
			lines = append(lines, "  "+place)
		}
		for _, part := range wrap(clean(test.Message), width-2) {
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

// drawMenu draws the entries and, below them, a hint.
func (m *model) drawMenu() []string {
	hint := "↑↓ move   tab next pane   ←→ menu   enter choose   q quit"
	entries, chosen, start := m.actions(), 0, ""
	if m.ask != nil {
		entries, chosen, start = m.ask.answers, m.ask.chosen, paint("1;33", " "+m.ask.text+" ")
		hint = "←→ choose   enter confirm   esc back"
	} else {
		chosen = m.at(entries)
	}
	switch {
	case m.note != "":
		hint = m.note
	case !m.closes.IsZero() && !m.touched:
		hint = fmt.Sprintf("This panel closes in %ds. Press any key to keep it open.", int(m.closes.Sub(m.now).Seconds())+1)
	}
	from := 0
	for {
		var parts []string
		for i, entry := range entries[from:] {
			if i+from == chosen {
				parts = append(parts, paint("1;7", " "+entry.label+" "))
			} else {
				parts = append(parts, " "+paint("4", entry.label[:1])+entry.label[1:]+" ")
			}
		}
		menu := start + strings.Join(parts, " ")
		upto := start + strings.Join(parts[:chosen-from+1], " ")
		if ansi.StringWidth(upto) <= m.width || from == chosen {
			return []string{fit(menu, m.width), fit(" "+paint(faint, hint), m.width)}
		}
		from++ // The chosen entry must be in sight.
	}
}

func (m *model) sign(state run.Status) string {
	switch state {
	case run.Running:
		frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
		return paint(cyan, string(frames[int(m.now.UnixMilli()/frameTime.Milliseconds())%len(frames)]))
	case run.Passed:
		return paint(green, "✓")
	case "", run.Skipped:
		return paint(faint, "○")
	case run.Canceled, run.Interrupted, run.Exceeded:
		return paint(yellow, "■")
	}
	return paint(red, "✗")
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
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
