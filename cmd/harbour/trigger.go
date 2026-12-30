// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mughr4m/harbour/internal/logsafe"
	"github.com/mughr4m/harbour/internal/phrase"
	"github.com/mughr4m/harbour/internal/recipe"
	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/schedule"
	"github.com/mughr4m/harbour/internal/service"
	"github.com/mughr4m/harbour/internal/source"
	"github.com/mughr4m/harbour/internal/trigger"
)

const (
	defaultMost = 4 // Starts in an hour.
	nextTimes   = 5
	logLines    = 20
	answerTime  = time.Minute // For the question of macOS.
	timeFormat  = "Mon 2006-01-02 15:04"
)

func triggerCommand(args []string, stdout, stderr io.Writer) int {
	what := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		what, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet("trigger", flag.ContinueOnError)
	var asJSON *bool
	var add addition
	switch what {
	case "list", "test", "log":
		asJSON = flags.Bool("json", false, "")
	case "add":
		flags.StringVar(&add.schedule, "schedule", "", "")
		flags.StringVar(&add.zone, "zone", "", "")
		flags.StringVar(&add.missed, "missed", trigger.Once, "")
		flags.IntVar(&add.most, "most", defaultMost, "")
		flags.StringVar(&add.only, "only", "", "")
	case "remove", "pause", "resume":
	default:
		fmt.Fprintf(stderr, "harbour: there is no command \"trigger %s\". Try: harbour help\n", what)
		return exitMistake
	}
	name, code, ok := argument(flags, args, stdout, stderr)
	if !ok {
		return code
	}
	data, err := dataFolder()
	if err != nil {
		return problem(stderr, err)
	}
	if what == "add" {
		add.folder = name
		return add.run(data, stdout, stderr)
	}
	list, err := trigger.Read(data)
	if err != nil {
		return problem(stderr, err)
	}
	var chosen []*trigger.Trigger
	switch {
	case name == "" && what != "remove":
		chosen = list.Triggers
	case what == "test" || what == "log" || what == "remove":
		id, err := strconv.Atoi(name)
		one := list.Find(id)
		if what == "log" && err == nil && id > 0 && id <= list.LastID && one == nil {
			one = &trigger.Trigger{ID: id} // It was removed, and its log is still there.
		}
		if err != nil || one == nil {
			fmt.Fprintf(stderr, "harbour: there is no trigger %q. To see the numbers: harbour trigger\n", name)
			return exitMistake
		}
		chosen = []*trigger.Trigger{one}
	default:
		fmt.Fprintf(stderr, "harbour: this command takes no name, and not %q. Try: harbour help\n", name)
		return exitMistake
	}
	switch what {
	case "test":
		return testTriggers(chosen, *asJSON, stdout, stderr)
	case "log":
		return triggerLog(data, chosen, name != "", *asJSON, stdout, stderr)
	case "remove":
		err := trigger.Change(data, func(list *trigger.List) error {
			list.Triggers = slices.DeleteFunc(list.Triggers, func(t *trigger.Trigger) bool { return t.ID == chosen[0].ID })
			return nil
		})
		if err != nil {
			return problem(stderr, err)
		}
		fmt.Fprintf(stdout, "Trigger %d is removed. A run that it has started goes on.\n", chosen[0].ID)
		return exitPassed
	case "pause", "resume":
		pause := what == "pause"
		err := trigger.Change(data, func(list *trigger.List) error {
			if list.Paused && !pause {
				list.Resumed = time.Now().Round(0).UTC()
			}
			list.Paused = pause
			return nil
		})
		if err != nil {
			return problem(stderr, err)
		}
		if pause {
			fmt.Fprintln(stdout, "The triggers are paused. Runs that you start yourself still work. To go on: harbour trigger resume")
		} else {
			fmt.Fprintln(stdout, "The triggers go on with their next times. Nothing makes up for the times during the pause.")
		}
		return exitPassed
	}
	return listTriggers(data, list, *asJSON, stdout, stderr)
}

// addition is a trigger that the owner wants.
type addition struct {
	folder, schedule, zone, missed, only string
	most                                 int
}

func (a *addition) run(data string, stdout, stderr io.Writer) int {
	made, code, err := a.make(data)
	if err != nil {
		fmt.Fprintln(stderr, "harbour:", err)
		return code
	}
	replaced := false
	err = trigger.Change(data, func(list *trigger.List) (err error) {
		replaced, err = list.Add(made)
		return err
	})
	if err != nil {
		return problem(stderr, err)
	}
	next, err := made.Next(time.Now())
	if err != nil {
		return problem(stderr, err)
	}
	verb := "added"
	if replaced {
		verb = "changed"
	}
	fmt.Fprintf(stdout, "Trigger %d is %s: %q for %s\nThe next time: %s\n", made.ID, verb, made.Schedule, plainText(made.Folder), next.Format(timeFormat))
	warnCrowded(stdout, made)
	if service.Running(data) == nil {
		fmt.Fprintln(stdout, "It starts nothing yet, because the background service is off. To turn it on: harbour start")
		return exitPassed
	}
	ctx, release := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer release()
	awaitAccess(ctx, stdout, data, []*trigger.Trigger{made})
	return exitPassed
}

// make checks everything while the owner is here to correct it.
func (a *addition) make(data string) (*trigger.Trigger, int, error) {
	project, err := source.FindRoot(a.folder, recipe.FileName)
	if err != nil {
		return nil, exitMistake, err
	}
	read, err := run.Load(project, data)
	if err == nil {
		_, err = run.Pick(read, a.only)
	}
	if err != nil {
		return nil, exitMistake, err
	}
	t := &trigger.Trigger{Folder: project, Schedule: a.schedule, Zone: a.zone, Missed: a.missed, Most: a.most, Only: a.only, Since: time.Now().Round(0).UTC()}
	if t.Schedule == "" {
		if t.Schedule, t.Suggested = read.Schedule, true; t.Schedule == "" {
			return nil, exitMistake, errors.New("name the times, because the recipe suggests none. Example: harbour trigger add --schedule \"every 6h\"")
		}
	}
	times, err := schedule.Parse(t.Schedule)
	if err != nil {
		return nil, exitMistake, err
	}
	t.Schedule = times.String()
	if _, err := schedule.Zone(t.Zone); err != nil {
		return nil, exitMistake, err
	}
	if t.Missed != trigger.Once && t.Missed != trigger.Skip {
		return nil, exitMistake, fmt.Errorf("%q is not possible after --missed. Use once or skip", t.Missed)
	}
	if t.Most < 1 || t.Most > 60 {
		return nil, exitMistake, errors.New("the number after --most goes from 1 to 60")
	}
	return t, exitPassed, nil
}

func warnCrowded(out io.Writer, t *trigger.Trigger) {
	if t.Crowded(time.Now()) {
		fmt.Fprintf(out, "It has more than %s in an hour, and the others are skipped. To allow more, add it with --most.\n", phrase.Count(t.Most, "time"))
	}
}

// awaitAccess waits until the service could read the projects. macOS asks the
// owner about some folders, and that must not happen at night.
func awaitAccess(ctx context.Context, out io.Writer, data string, triggers []*trigger.Trigger) {
	ctx, cancel := context.WithTimeout(ctx, answerTime)
	defer cancel()
	began, said := time.Now(), false
	for {
		at := service.Running(data)
		if at == nil {
			return
		}
		state, err := trigger.ReadState(service.Folder(data))
		waiting := err != nil || state.Process != at.Process
		for _, t := range triggers {
			if past := state.Memory[t.ID]; waiting || past == nil || past.Access == nil || !past.Access.Known {
				waiting = true
				break
			}
		}
		if !waiting {
			good := true
			for _, t := range triggers {
				if text := state.Memory[t.ID].Access.Problem; text != "" {
					good = false
					fmt.Fprintf(out, "The background service cannot use the project of trigger %d: %s\n", t.ID, plainText(text))
				}
			}
			if good {
				fmt.Fprintln(out, "The background service can read the project folders.")
			}
			return
		}
		// It looks at the list every few seconds, so a longer wait means a question.
		if !said && time.Since(began) > 8*time.Second {
			said = true
			fmt.Fprintln(out, "macOS may ask now whether \"harbour\" may read the folder. The trigger starts nothing until you answer.")
		}
		select {
		case <-ctx.Done():
			fmt.Fprintln(out, "The service has not read the folder yet. To look again: harbour trigger")
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func plainText(text string) string { return logsafe.Plain(logsafe.Clean(text)) }

// seen is a trigger with everything that the owner wants to know about it.
type seen struct {
	*trigger.Trigger
	Next       *time.Time     `json:"next,omitempty"`
	Last       *trigger.Entry `json:"last,omitempty"`
	Suggestion string         `json:"new_suggestion,omitempty"` // The recipe has changed its schedule.
	Problem    string         `json:"problem,omitempty"`
	Waiting    bool           `json:"waiting_for_access,omitempty"`
}

func listTriggers(data string, list *trigger.List, asJSON bool, stdout, stderr io.Writer) int {
	entries, err := trigger.Log(data)
	if err != nil {
		return problem(stderr, err)
	}
	running := service.Running(data)
	state, err := trigger.ReadState(service.Folder(data))
	if err != nil {
		return problem(stderr, err)
	}
	all := make([]seen, len(list.Triggers))
	for i, t := range list.Triggers {
		one := seen{Trigger: t, Last: lastEntry(data, entries, t.ID)}
		if next, err := t.Next(time.Now()); err != nil {
			one.Problem = err.Error()
		} else {
			one.Next = &next
		}
		if t.Suggested {
			if read, err := run.Load(t.Folder, data); err == nil && read.Schedule != t.Schedule {
				if one.Suggestion = read.Schedule; read.Schedule == "" {
					one.Suggestion = "none"
				}
			}
		}
		if past := state.Memory[t.ID]; running != nil && (past == nil || past.Access == nil || !past.Access.Known) {
			one.Waiting = true
		} else if running != nil && one.Problem == "" {
			one.Problem = past.Access.Problem
		}
		all[i] = one
	}
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"version": 1, "paused": list.Paused, "service": running != nil, "triggers": all})
		return exitPassed
	}
	if len(all) == 0 {
		fmt.Fprintln(stdout, "Nothing starts by itself. To run a project every night: harbour trigger add --schedule \"0 2 * * *\" <folder>")
		return exitPassed
	}
	for _, one := range all {
		fmt.Fprintf(stdout, "%d  %s", one.ID, one.Schedule)
		if one.Zone != "" {
			fmt.Fprintf(stdout, " (%s)", one.Zone)
		}
		if one.Only != "" {
			fmt.Fprintf(stdout, ", only %s", plainText(one.Only))
		}
		fmt.Fprintf(stdout, "\n   %s\n", plainText(one.Folder))
		if one.Next != nil && !list.Paused && running != nil {
			fmt.Fprintf(stdout, "   Next: %s\n", one.Next.Format(timeFormat))
		}
		if one.Last != nil {
			fmt.Fprintf(stdout, "   Last: %s\n", entryText(*one.Last))
		}
		if one.Waiting {
			fmt.Fprintln(stdout, "   It waits until the service could read this folder. macOS may be asking you about it.")
		}
		if one.Problem != "" {
			fmt.Fprintf(stdout, "   Problem: %s\n", plainText(one.Problem))
		}
		switch one.Suggestion {
		case "":
		case "none":
			fmt.Fprintln(stdout, "   The recipe no longer suggests a schedule. This one stays until you remove it.")
		default:
			fmt.Fprintf(stdout, "   The recipe now suggests %q, which is not active. To accept it: harbour trigger add <folder>\n", one.Suggestion)
		}
	}
	switch {
	case list.Paused:
		fmt.Fprintln(stdout, "\nThe triggers are paused. To go on: harbour trigger resume")
	case running == nil:
		fmt.Fprintln(stdout, "\nThey start nothing, because the background service is off. To turn it on: harbour start")
	}
	return exitPassed
}

// lastEntry is the newest line about a trigger. A run can end while the service
// is not there to note it.
func lastEntry(data string, entries []trigger.Entry, id int) *trigger.Entry {
	for _, entry := range slices.Backward(entries) {
		if entry.Trigger != id {
			continue
		}
		if entry.Event == trigger.Started {
			if result, err := run.Find(data, entry.Run); err == nil {
				entry.Event, entry.Status, entry.Reason = trigger.Ended, result.Status, result.Reason
			}
		}
		return &entry
	}
	return nil
}

func entryText(entry trigger.Entry) string {
	text := entry.Time.Local().Format(timeFormat) + "  "
	switch entry.Event {
	case trigger.Started:
		text += "started run " + entry.Run
	case trigger.Ended:
		text += fmt.Sprintf("run %s ended: %s", entry.Run, entry.Status)
	default:
		text += entry.Event
	}
	if entry.Reason != "" {
		text += ", " + entry.Reason
	}
	return plainText(text)
}

func testTriggers(chosen []*trigger.Trigger, asJSON bool, stdout, stderr io.Writer) int {
	type upcoming struct {
		ID      int         `json:"id"`
		Times   []time.Time `json:"next"`
		Crowded bool        `json:"above_limit"`
	}
	all := make([]upcoming, len(chosen))
	for i, t := range chosen {
		one := upcoming{ID: t.ID, Crowded: t.Crowded(time.Now())}
		for at := time.Now(); len(one.Times) < nextTimes; {
			next, err := t.Next(at)
			if err != nil {
				return problem(stderr, fmt.Errorf("trigger %d: %w", t.ID, err))
			}
			one.Times = append(one.Times, next)
			at = next
		}
		all[i] = one
	}
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"version": 1, "triggers": all})
		return exitPassed
	}
	if len(all) == 0 {
		fmt.Fprintln(stdout, "There is no trigger. To add one: harbour trigger add")
	}
	for i, one := range all {
		fmt.Fprintf(stdout, "%d  %s\n", one.ID, chosen[i].Schedule)
		for _, at := range one.Times {
			fmt.Fprintf(stdout, "   %s\n", at.Format(timeFormat+" MST"))
		}
		warnCrowded(stdout, chosen[i])
	}
	return exitPassed
}

func triggerLog(data string, chosen []*trigger.Trigger, only, asJSON bool, stdout, stderr io.Writer) int {
	entries, err := trigger.Log(data)
	if err != nil {
		return problem(stderr, err)
	}
	if only {
		entries = slices.DeleteFunc(entries, func(entry trigger.Entry) bool { return entry.Trigger != chosen[0].ID })
	}
	if asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"version": 1, "entries": append([]trigger.Entry{}, entries...)})
		return exitPassed
	}
	if len(entries) == 0 {
		fmt.Fprintln(stdout, "No trigger has started or skipped anything yet.")
	}
	if hidden := len(entries) - logLines; hidden > 0 {
		fmt.Fprintf(stdout, "%s before these are in: harbour trigger log --json\n", phrase.Count(hidden, "line"))
		entries = entries[hidden:]
	}
	for _, entry := range entries {
		fmt.Fprintf(stdout, "%d  %s\n", entry.Trigger, entryText(entry))
	}
	return exitPassed
}

// keeper carries out the triggers in the background service. Every start is a
// process of its own, which goes on when the service ends.
func keeper(data string, say func(string, ...any)) *trigger.Keeper {
	return &trigger.Keeper{
		Data: data, Folder: service.Folder(data), Say: say,
		Check: func(t *trigger.Trigger) (trigger.Process, error) { return begin("check", t.Folder) },
		Start: func(t *trigger.Trigger, id string) (trigger.Process, error) {
			return begin("run", "--background", id, "--trigger", strconv.Itoa(t.ID), "--only", t.Only, t.Folder)
		},
	}
}

// started is a process of this program with its output.
type started struct {
	command *exec.Cmd
	output  *os.File
}

func begin(args ...string) (trigger.Process, error) {
	command, output, err := detach(args...)
	if err != nil {
		return nil, err
	}
	return &started{command, output}, nil
}

func (s *started) Wait() (code int, output string) {
	_ = s.command.Wait()
	defer s.output.Close()
	text, _ := io.ReadAll(io.NewSectionReader(s.output, 0, 4<<10))
	return s.command.ProcessState.ExitCode(), string(text)
}

func (s *started) Kill() { _ = s.command.Process.Kill() }
