// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mughr4m/harbour/internal/run"
	"github.com/mughr4m/harbour/internal/service"
)

func TestServiceCommandsTakeNoName(t *testing.T) {
	t.Setenv("HARBOUR_DATA", t.TempDir())
	for _, args := range [][]string{{"start", "now"}, {"stop", "now"}, {"status", "now"}, {"stop", "--wait", "soon"}} {
		var out, errors bytes.Buffer
		if code := command(args, &out, &errors); code != exitMistake || out.Len() != 0 {
			t.Errorf("%v: %d %s %s", args, code, &out, &errors)
		}
	}
}

func TestStopAndStatusWithoutAService(t *testing.T) {
	data := t.TempDir()
	t.Setenv("HARBOUR_DATA", data)
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"status"}, "The background service is off. To turn it on: harbour start\nNo run is active.\n"},
		{[]string{"status", "--json"}, `{"runs":[],"service":{"installed":false},"version":1}`},
		{[]string{"stop"}, "The background service was not running."},
		{[]string{"stop", "--wait", "-1s"}, ""},
	} {
		var out, errors bytes.Buffer
		code := command(test.args, &out, &errors)
		if runtime.GOOS != "darwin" {
			if code != exitProblem || !strings.Contains(errors.String(), "only on macOS") {
				t.Errorf("%v: %d %s", test.args, code, &errors)
			}
			continue
		}
		if (code == exitPassed) != (test.want != "") || !strings.Contains(out.String(), test.want) {
			t.Errorf("%v: %d %s %s", test.args, code, &out, &errors)
		}
		if left, _ := os.ReadDir(data); test.args[0] == "status" && len(left) > 0 {
			t.Errorf("looking changed something: %v", left)
		}
	}
}

// installation is a real service with launchd, with a data folder and a name of
// its own, so it does not touch the one of the owner.
type installation struct {
	t             *testing.T
	program, data string
}

var agents = filepath.Join(os.Getenv("HOME"), "Library", "LaunchAgents")

func install(t *testing.T) *installation {
	t.Helper()
	if os.Getenv("HARBOUR_SERVICE_TESTS") == "" {
		t.Skip("set HARBOUR_SERVICE_TESTS=1 to set up real services on this Mac")
	}
	t.Parallel()
	data, err := os.MkdirTemp("", "h b") // Short enough for the path of a socket, and with a space like the usual folder.
	if err != nil {
		t.Fatal(err)
	}
	i := &installation{t, filepath.Join(t.TempDir(), "harbour"), data}
	i.build("first")
	t.Cleanup(func() {
		i.run("stop", "--wait", "0s")
		os.RemoveAll(data)
	})
	return i
}

func (i *installation) build(version string) {
	i.t.Helper()
	if out, err := exec.Command("go", "build", "-ldflags", "-X main.version="+version, "-o", i.program, ".").CombinedOutput(); err != nil {
		i.t.Fatalf("%v: %s", err, out)
	}
}

func (i *installation) command(args ...string) *exec.Cmd {
	command := exec.Command(i.program, args...)
	command.Env = append(os.Environ(), "HARBOUR_DATA="+i.data)
	return command
}

func (i *installation) run(args ...string) (string, int) {
	i.t.Helper()
	command := i.command(args...)
	out, _ := command.CombinedOutput()
	return string(out), command.ProcessState.ExitCode()
}

// must runs a command that has to work.
func (i *installation) must(args ...string) string {
	i.t.Helper()
	out, code := i.run(args...)
	if code != exitPassed {
		i.t.Fatalf("%v: %d %s", args, code, out)
	}
	return out
}

func (i *installation) status() service.Status {
	i.t.Helper()
	var status struct{ Service service.Status }
	if out := i.must("status", "--json"); json.Unmarshal([]byte(out), &status) != nil {
		i.t.Fatalf("not JSON: %s", out)
	}
	return status.Service
}

func (i *installation) until(what string, most time.Duration, done func() bool) {
	i.t.Helper()
	for began := time.Now(); time.Since(began) < most; time.Sleep(200 * time.Millisecond) {
		if done() {
			return
		}
	}
	log, _ := os.ReadFile(filepath.Join(i.data, "service", "log.txt"))
	i.t.Fatalf("not in time: %s. The log:\n%s", what, log)
}

// files lists everything that belongs to this service. The lock for the removal of
// machines is left out, because every run uses it too.
func (i *installation) files() (names []string) {
	_ = filepath.WalkDir(i.data, func(name string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && entry.Name() != "clean.lock" {
			names = append(names, name)
		}
		return nil
	})
	entries, _ := os.ReadDir(agents)
	for _, entry := range entries {
		text, _ := os.ReadFile(filepath.Join(agents, entry.Name()))
		if bytes.Contains(text, []byte(i.data)) {
			names = append(names, filepath.Join(agents, entry.Name()))
		}
	}
	return names
}

func (i *installation) kill(process int) {
	i.t.Helper()
	if process <= 1 {
		i.t.Fatalf("no process: %d", process)
	}
	if err := syscall.Kill(process, syscall.SIGKILL); err != nil {
		i.t.Fatal(err)
	}
}

func TestSystemStartsAKilledService(t *testing.T) {
	i := install(t)
	out := i.must("start")
	added := i.files()
	if len(added) < 4 {
		t.Errorf("added only %v", added)
	}
	for _, name := range added {
		if !strings.Contains(out, "  "+name+"\n") && !strings.Contains(out, "  "+filepath.Dir(name)+"\n") {
			t.Errorf("%s is not listed in: %s", name, out)
		}
	}
	first := i.status()
	if first.Running == nil || !first.Installed {
		t.Fatalf("%+v", first)
	}
	if again := i.must("start"); !strings.Contains(again, "already running") || i.status().Running.Process != first.Running.Process {
		t.Errorf("a second start: %s", again)
	}
	i.kill(first.Running.Process)
	i.until("the service runs again", 30*time.Second, func() bool {
		now := i.status().Running
		return now != nil && now.Process != first.Running.Process
	})

	// An update replaces the copy, and the service goes on with the new version.
	before := i.status().Running
	i.build("second")
	if out := i.must("status"); !strings.Contains(out, "Harbour first,") || !strings.Contains(out, "This command is Harbour second.") {
		t.Errorf("the older service is not noticed: %s", out)
	}
	i.must("start")
	if now := i.status().Running; now == nil || now.Version != "second" || now.Process == before.Process {
		t.Errorf("after the update: %+v", now)
	}
	if out := i.must("stop"); !strings.Contains(out, "no longer starts") {
		t.Error(out)
	}
	if left := i.files(); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestSystemLeavesAFailingServiceAlone(t *testing.T) {
	i := install(t)
	i.must("start")
	// From now on the service cannot save its state, so every start fails.
	state := filepath.Join(i.data, "service", "state.json")
	process := i.status().Running.Process
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(state, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	i.kill(process)
	i.until("the service gives up", 90*time.Second, func() bool { return i.status().GaveUp != nil })
	log := filepath.Join(i.data, "service", "log.txt")
	before, _ := os.ReadFile(log)
	time.Sleep(12 * time.Second) // The system waits 10 seconds between two starts.
	if after, _ := os.ReadFile(log); !bytes.Equal(before, after) {
		t.Errorf("the system started it again: %s", after)
	}
	if starts := bytes.Count(before, []byte("The service ended:")); starts != service.MostStarts-1 {
		t.Errorf("%d failed starts after the first good one:\n%s", starts, before)
	}
	if out := i.must("status"); !strings.Contains(out, "gave up") || !strings.Contains(out, "state.json") {
		t.Error(out)
	}
	if err := os.RemoveAll(state); err != nil {
		t.Fatal(err)
	}
	if i.must("start"); i.status().Running == nil {
		t.Error("it does not start by hand")
	}
}

// Stopping Harbour during a run must leave no machine, and the service must
// remove the machine of a run that was killed.
func TestStopEndsRunsWithTheirMachines(t *testing.T) {
	i := install(t)
	project := write(t, "version: 1\nname: endless\nimage: docker.io/library/alpine:3.22\nlimits: {memory: 512MB}\nsteps: [{run: echo here && sleep 300}]\n")
	begin := func() (*exec.Cmd, string) {
		t.Helper()
		command := i.command("run", "--plain", project)
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = command.Process.Kill() })
		var id string
		i.until("the step runs", time.Minute, func() bool {
			active, _ := run.Active(i.data)
			if len(active) != 1 {
				return false
			}
			id = active[0].ID
			log, _ := os.ReadFile(filepath.Join(active[0].Folder, "log.jsonl"))
			return bytes.Contains(log, []byte(`"text":"here"`))
		})
		return command, id
	}
	machine := func(id string) bool {
		out, err := exec.Command("/opt/homebrew/opt/container/bin/container", "list", "--all").Output()
		if err != nil {
			t.Fatal(err)
		}
		return bytes.Contains(out, []byte("harbour-"+id))
	}

	command, id := begin()
	i.kill(command.Process.Pid)
	_ = command.Wait()
	if !machine(id) {
		t.Fatal("a killed run left no machine, so this shows nothing")
	}
	i.must("start") // It looks for leftovers first.
	i.until("the leftover machine is gone", time.Minute, func() bool { return !machine(id) })

	command, id = begin()
	out := i.must("stop", "--wait", "1s")
	if !strings.Contains(out, "endless: interrupted") || machine(id) {
		t.Errorf("machine left: %v, %s", machine(id), out)
	}
	_ = command.Wait()
	if code := command.ProcessState.ExitCode(); code != exitCanceled {
		t.Errorf("the run ended with code %d", code)
	}
	if result, err := run.Find(i.data, id); err != nil || result.Status != run.Interrupted {
		t.Errorf("%v %v", result, err)
	}
	if sockets, _ := filepath.Glob(filepath.Join(i.data, "sockets", "*")); len(sockets) != 0 {
		t.Errorf("channels were left behind: %v", sockets)
	}
	fmt.Fprintln(t.Output(), out)
}
