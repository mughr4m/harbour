// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/service"
	"github.com/mughr4m/harbour/internal/trigger"
)

const scheduled = "version: 1\nname: nightly\nimage: docker.io/library/alpine:3.22\nschedule: %s\nlimits: {memory: 512MB}\nsteps: [{run: echo here}]\n"

func TestTriggerCommands(t *testing.T) {
	t.Setenv("HARBOUR_DATA", t.TempDir())
	project := write(t, fmt.Sprintf(scheduled, "every 6h"))
	for _, step := range []struct {
		args string
		code int
		want string
	}{
		{"trigger", 0, "Nothing starts by itself"},
		{"check FOLDER", 0, `suggests the schedule "every 6h", which starts nothing by itself`},
		{"trigger", 0, "Nothing starts by itself"}, // The recipe alone changes nothing.
		{"trigger add FOLDER", 0, `Trigger 1 is added: "every 6h"`},
		{"trigger add --schedule 0_2_*_*_* --zone Asia/Riyadh --missed skip --most 2 FOLDER", 0, "It starts nothing yet, because the background service is off"},
		{"trigger add --schedule 0_2_*_*_* --zone Asia/Riyadh FOLDER", 5, "already the same"},
		{"trigger add --schedule every_5m FOLDER", 0, "It has more than 4 times in an hour"},
		{"trigger", 0, "2  0 2 * * * (Asia/Riyadh)\n   " + project},
		{"trigger", 0, "They start nothing, because the background service is off"},
		{"trigger test 2", 0, " 02:00 +03\n"},
		{"trigger test --json 3", 0, `"above_limit":true`},
		{"trigger log", 0, "No trigger has started"},
		{"trigger pause", 0, "are paused"},
		{"trigger", 0, "The triggers are paused"},
		{"trigger resume", 0, "go on"},
		{"trigger remove 2", 0, "Trigger 2 is removed"},
		{"trigger remove 2", 2, `no trigger "2"`},
		{"trigger remove", 2, `no trigger ""`},
		{"trigger log 2", 0, "No trigger has started"},
		{"trigger log 9", 2, `no trigger "9"`},
		{"trigger pause 1", 2, "takes no name"},
		{"trigger now", 2, `no command "trigger now"`},
		{"trigger add --schedule daily FOLDER", 2, "not a schedule"},
		{"trigger add --zone Mars FOLDER", 2, "not a time zone"},
		{"trigger add --missed never FOLDER", 2, "once or skip"},
		{"trigger add --most 0 FOLDER", 2, "from 1 to 60"},
		{"trigger add --only 3.13 FOLDER", 2, "has no versions"},
		{"trigger add /", 2, "harbour.yml"},
	} {
		args := strings.Fields(step.args)
		for i := range args {
			args[i] = strings.ReplaceAll(strings.ReplaceAll(args[i], "_", " "), "FOLDER", project)
		}
		var out, errors bytes.Buffer
		if code := command(args, &out, &errors); code != step.code || !strings.Contains(out.String()+errors.String(), step.want) {
			t.Errorf("%s: %d, want %d with %q\n%s%s", step.args, code, step.code, step.want, &out, &errors)
		}
	}
}

func TestChangedSuggestionStaysInactive(t *testing.T) {
	data := t.TempDir()
	t.Setenv("HARBOUR_DATA", data)
	project := write(t, fmt.Sprintf(scheduled, "every 6h"))
	try := func(want string, args ...string) {
		t.Helper()
		var out, errors bytes.Buffer
		if code := command(args, &out, &errors); code != exitPassed || !strings.Contains(out.String(), want) {
			t.Errorf("%v: %d %s%s", args, code, &out, &errors)
		}
	}
	suggest := func(schedule string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(project, "harbour.yml"), fmt.Appendf(nil, scheduled, schedule), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	active := func() string {
		t.Helper()
		list, err := trigger.Read(data)
		if err != nil || len(list.Triggers) != 1 {
			t.Fatalf("%+v %v", list, err)
		}
		return list.Triggers[0].Schedule
	}
	try("added", "trigger", "add", project)
	suggest("every 5m")
	try(`now suggests "every 5m", which is not active`, "trigger")
	if got := active(); got != "every 6h" {
		t.Errorf("a change in the recipe became active: %s", got)
	}
	try("Trigger 1 is changed", "trigger", "add", project)
	if got := active(); got != "every 5m" {
		t.Errorf("the accepted change is not active: %s", got)
	}
	suggest(`""`) // A recipe that can no longer be read changes nothing.
	try("1  every 5m", "trigger")
}

func (i *installation) entries(event string) []trigger.Entry {
	i.t.Helper()
	var log struct{ Entries []trigger.Entry }
	if out := i.must("trigger", "log", "--json"); json.Unmarshal([]byte(out), &log) != nil {
		i.t.Fatalf("not JSON: %s", out)
	}
	return slices.DeleteFunc(log.Entries, func(entry trigger.Entry) bool { return entry.Event != event })
}

// A real service makes up for a time that was missed, and starts nothing while
// the triggers are paused.
func TestSystemCarriesOutTriggers(t *testing.T) {
	i := install(t)
	project := write(t, fmt.Sprintf(scheduled, "every 1d"))
	i.must("start")
	missed := time.Now().Add(-30 * time.Minute)
	if out := i.must("trigger", "add", "--schedule", missed.Format("4 15 * * *"), project); !strings.Contains(out, "can read the project folders") {
		t.Error(out)
	}

	// The service ends, and its memory becomes an hour older, as after a sleep.
	process := i.status().Running.Process
	i.kill(process)
	old := time.Now().Add(-time.Hour)
	if err := trigger.Change(i.data, func(list *trigger.List) error { list.Triggers[0].Since = old; return nil }); err != nil {
		t.Fatal(err)
	}
	state, err := trigger.ReadState(service.Folder(i.data))
	if err != nil {
		t.Fatal(err)
	}
	state.Began = old
	text, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(service.Folder(i.data), "triggers.json"), text, 0o600); err != nil {
		t.Fatal(err)
	}
	i.until("the missed run ends", 90*time.Second, func() bool { return len(i.entries(trigger.Ended)) > 0 })
	starts, ends := i.entries(trigger.Started), i.entries(trigger.Ended)
	if len(starts) != 1 || !strings.Contains(starts[0].Reason, "1 time passed") || ends[0].Status != run.Passed {
		t.Fatalf("%+v %+v", starts, ends)
	}
	if result, err := run.Find(i.data, ends[0].Run); err != nil || result.Trigger != 1 {
		t.Errorf("%+v %v", result, err)
	}
	if out := i.must("show"); !strings.Contains(out, "Started by trigger 1") {
		t.Error(out)
	}

	i.must("trigger", "add", "--schedule", "* * * * *", "--most", "1", project)
	i.must("trigger", "pause")
	i.must("run", "--plain", project) // By hand it still works.
	i.until("a time during the pause", 70*time.Second, func() bool { return len(i.entries(trigger.Skipped)) > 0 })
	if skips := i.entries(trigger.Skipped); !strings.Contains(skips[0].Reason, "paused") || len(i.entries(trigger.Started)) != 1 {
		t.Errorf("%+v", skips)
	}

	if out := i.must("stop"); !strings.Contains(out, "The list of triggers is kept (2 triggers)") {
		t.Error(out)
	}
	i.must("start") // It knows nothing of the time without a service.
	if out := i.must("trigger"); !strings.Contains(out, "paused") || len(i.entries(trigger.Started)) != 1 {
		t.Error(out)
	}
}
