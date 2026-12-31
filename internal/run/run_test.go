// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mughr4m/harbour/internal/engine"
)

// fake is an engine without virtual machines. A step's script says what happens.
type fake struct {
	mu        sync.Mutex
	started   []engine.Spec
	commands  [][]string
	destroyed int
	disk      int64
	startErr  error
	sent      []byte // What "collect" returns.
	endless   bool
	met       chan struct{} // Closed when two steps have the script "meet".
	meeting   int
	proxies   map[string]string            // Of each script.
	room      engine.Room                  // The disk is large without a value.
	unpacked  []int64                      // The size of each copy of the project.
	killed    int                          // Programs that a full memory ended.
	added     []string                     // What "add" received.
	env       map[string]string            // Of the last step.
	envs      map[string]map[string]string // Of each script.
	written   map[string]string            // What a script writes as its outputs.
	outputs   map[string]string            // Of each file.
	cut       chan struct{}                // Closed when the relay of the running step dies.
	images    map[string]engine.Image      // On this computer. Without a value, every image is there.
	registry  map[string]engine.Image      // What can be downloaded.
	downloads []string
}

func (f *fake) Prepare(context.Context) error { return nil }
func (f *fake) Capacity(context.Context) (engine.Capacity, error) {
	return engine.Capacity{CPUs: 8, Memory: 16 << 30}, nil
}
func (f *fake) Room(context.Context) (engine.Room, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.room.Disk == 0 {
		return engine.Room{Disk: 1 << 40, LowMemory: f.room.LowMemory}, nil
	}
	return f.room, nil
}
func (f *fake) Download(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.downloads = append(f.downloads, name)
	image, ok := f.registry[name]
	if !ok {
		return errors.New("no internet")
	}
	f.images[name] = image
	return nil
}
func (f *fake) Image(_ context.Context, name string) (engine.Image, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.images != nil {
		image, ok := f.images[name]
		if !ok {
			return image, engine.ErrNoImage
		}
		if image.Part == "" {
			wrong := &engine.ProcessorError{Image: name, Needed: "arm64", Has: []string{"amd64"}}
			return image, fmt.Errorf("%w: %w", engine.ErrNoImage, wrong)
		}
		return image, nil
	}
	image := engine.Image{Checksum: "sha256:test", Env: map[string]string{"PATH": "/usr/local/bin:/bin", "LANG": "C"}}
	if strings.Contains(name, "golang") {
		image = engine.Image{Checksum: "sha256:go", Env: map[string]string{"PATH": "/go/bin:/usr/local/bin:/bin", "LANG": "D", "GOPATH": "/go"}}
	}
	return image, nil
}
func (f *fake) Clean(context.Context, func(string) bool) (int, error) { return 0, nil }
func (f *fake) Start(_ context.Context, spec engine.Spec) (engine.Machine, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, spec)
	if f.startErr != nil {
		return nil, f.startErr
	}
	return f, nil
}

func (f *fake) Dial(ctx context.Context, _ int) (net.Conn, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (f *fake) Disk() (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.disk, nil
}
func (f *fake) Destroy(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.destroyed++
	return ctx.Err()
}

func (f *fake) Exec(ctx context.Context, c engine.Command) (int, error) {
	f.mu.Lock()
	f.commands = append(f.commands, c.Args)
	f.mu.Unlock()
	switch c.Args[1] {
	case "relay":
		f.mu.Lock()
		_, _ = fmt.Fprintln(c.Stdout, "ready", f.killed)
		if f.cut == nil {
			f.cut = make(chan struct{})
		}
		cut := f.cut
		f.mu.Unlock()
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-cut:
			return 137, nil
		}
	case "unpack":
		size, err := io.Copy(io.Discard, c.Stdin)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.unpacked = append(f.unpacked, size)
		return 0, err
	case "pack":
		_, err := c.Stdout.Write([]byte("a tool"))
		return 0, err
	case "add":
		text, err := io.ReadAll(c.Stdin)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.added = append(f.added, string(text))
		return 0, err
	case "collect":
		return 0, f.send(c.Stdout)
	case "output":
		f.mu.Lock()
		defer f.mu.Unlock()
		_, _ = io.WriteString(c.Stdout, f.outputs[c.Args[2]])
		return 0, nil
	case "killed":
		f.mu.Lock()
		defer f.mu.Unlock()
		_, _ = fmt.Fprintln(c.Stdout, f.killed)
		return 0, nil
	case "step":
		script := c.Args[3]
		f.mu.Lock()
		f.env = c.Env
		if f.envs == nil {
			f.envs, f.outputs = map[string]map[string]string{}, map[string]string{}
		}
		f.envs[script] = c.Env
		f.outputs[c.Env["HARBOUR_OUTPUT"]] = f.written[script]
		if f.proxies == nil {
			f.proxies, f.met = map[string]string{}, make(chan struct{})
		}
		f.proxies[c.Env["HARBOUR_STEP"]+" "+script] = c.Env["HTTP_PROXY"]
		if script == "meet" {
			if f.meeting++; f.meeting == 2 {
				close(f.met)
			}
		}
		f.mu.Unlock()
		switch script {
		case "meet":
			select {
			case <-f.met:
			case <-time.After(5 * time.Second):
				return 99, nil
			}
		case "slow":
			time.Sleep(200 * time.Millisecond)
		case "fail on b":
			if c.Env["V"] != "b" {
				return 0, nil
			}
			return 7, nil
		case "fail":
			_, _ = c.Stderr.Write([]byte("bad\n"))
			return 7, nil
		case "wait":
			<-ctx.Done()
			return 0, ctx.Err()
		case "fill":
			f.mu.Lock()
			f.disk = 1 << 40
			f.mu.Unlock()
			<-ctx.Done()
			return 0, ctx.Err()
		case "cut and pass", "cut and fail", "cut and wait", "cut and crash", "eat and cut":
			f.mu.Lock()
			if script == "eat and cut" {
				f.killed++
			}
			close(f.cut)
			f.mu.Unlock()
			time.Sleep(50 * time.Millisecond)
			switch script {
			case "cut and fail":
				return 7, nil
			case "cut and wait":
				<-ctx.Done()
				return 0, ctx.Err()
			case "cut and crash":
				return 0, errors.New("the virtual machine stopped")
			}
		case "eat", "eat a child":
			f.mu.Lock()
			f.killed++
			f.mu.Unlock()
			if script == "eat a child" {
				return 1, nil
			}
			return 137, nil
		case "kill":
			return 137, nil
		case "eat and pass":
			f.mu.Lock()
			f.killed++
			f.mu.Unlock()
		case "crash":
			return 0, errors.New("the virtual machine stopped")
		default:
			_, _ = c.Stdout.Write([]byte("harbour: " + script + "\x1b[2J\n"))
		}
	}
	return 0, nil
}

// numbered makes the number of a run that sorts by its place in a test. Runs that
// start in the same second would otherwise have no order.
func numbered(place int) string { return NewID(time.Date(2026, 1, 1, 0, 0, place, 0, time.UTC)) }

func project(t *testing.T, recipe string) string {
	t.Helper()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "harbour.yml"), []byte("version: 1\nimage: test\n"+recipe), 0o644); err != nil {
		t.Fatal(err)
	}
	return folder
}

func TestOutcomes(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		recipe string
		want   Status
		steps  []Status
		reason string
	}{
		"passes":        {"steps: [{run: a}, {run: b}]", Passed, []Status{Passed, Passed}, ""},
		"fails":         {"steps: [{run: a}, {run: fail}, {run: b}]", Failed, []Status{Passed, Failed, Skipped}, "exit code 7"},
		"run limit":     {"limits: {time: 1s}\nsteps: [{run: wait}, {run: b}]", Exceeded, []Status{Exceeded, Skipped}, "limit of 1s"},
		"step limit":    {"steps: [{name: Slow, run: wait, time: 1s}]", Exceeded, []Status{Exceeded}, `"Slow" took longer`},
		"disk limit":    {"steps: [{run: fill}]", Exceeded, []Status{Exceeded}, "disk limit"},
		"memory":        {"limits: {memory: 1GB}\nsteps: [{name: Eat, run: eat}, {run: b}]", Exceeded, []Status{Exceeded, Skipped}, "the memory was full, so \"Eat\" was ended. The limit of the run is 1024 MB"},
		"child memory":  {"steps: [{name: Eat, run: eat a child}]", Failed, []Status{Failed}, "ended with exit code 1"},
		"killed":        {"steps: [{run: kill}]", Failed, []Status{Failed}, "ended with exit code 137"},
		"killed later":  {"steps: [{run: eat and pass}, {run: kill}]", Failed, []Status{Passed, Failed}, "ended with exit code 137"},
		"late failure":  {"steps: [{name: A, run: fail}, {name: B, run: slow, needs: []}, {run: c}]", Failed, []Status{Failed, Passed, Skipped}, "\"A\" ended with exit code 7"},
		"two failures":  {"steps: [{name: A, run: fail}, {name: B, run: wait, time: 1s, needs: []}, {run: c, needs: []}]", Failed, []Status{Failed, Exceeded, Passed}, "exit code 7; \"B\" took longer"},
		"limit for all": {"limits: {time: 1s}\nsteps: [{run: wait}, {run: wait, needs: []}]", Exceeded, []Status{Exceeded, Exceeded}, "the run took longer than its limit of 1s"},
		"error for all": {"steps: [{run: crash}, {run: wait, needs: []}, {run: c}]", Broken, []Status{Broken, Canceled, Skipped}, "machine stopped"},
		"engine error":  {"steps: [{run: crash}, {run: b}]", Broken, []Status{Broken, Skipped}, "machine stopped"},
		"network ends":  {"steps: [{name: A, run: cut and pass}, {run: b}]", Broken, []Status{Broken, Skipped}, "the network of \"A\" stopped, so its result does not count: the network relay ended with code 137"},
		"no network":    {"steps: [{name: A, run: cut and fail}]", Broken, []Status{Broken}, "the network of \"A\" stopped"},
		"lost network":  {"steps: [{name: A, run: cut and wait}]", Broken, []Status{Broken}, "the network of \"A\" stopped"},
		"lost machine":  {"steps: [{name: A, run: cut and crash}]", Broken, []Status{Broken}, "the virtual machine stopped"},
		"lost memory":   {"steps: [{name: A, run: eat and cut}]", Exceeded, []Status{Exceeded}, "the memory was full, so the network of \"A\" was ended"},
		"wrong recipe":  {"stepz: []", Invalid, nil, "2 mistakes"},
		"much memory":   {"limits: {memory: 12GB}\nsteps: [{run: a}]", Refused, nil, "at most half"},
		"many computer": {"limits: {cpus: 64}\nsteps: [{run: a}]", Refused, nil, "this computer has 8"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := &fake{}
			result := Run(t.Context(), Options{Folder: project(t, test.recipe), Data: t.TempDir(), Engine: f})
			if result.Status != test.want || !strings.Contains(result.Reason, test.reason) {
				t.Fatalf("%s: %s", result.Status, result.Reason)
			}
			for i, step := range result.Steps {
				if step.Status != test.steps[i] {
					t.Errorf("step %d: %s, want %s", i, step.Status, test.steps[i])
				}
			}
			if f.destroyed != len(f.started) {
				t.Errorf("%d machines started, %d removed", len(f.started), f.destroyed)
			}
			if test.steps == nil && len(f.started) != 0 {
				t.Error("a machine was started")
			}
		})
	}
}

func TestCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	f := &fake{}
	result := Run(ctx, Options{Folder: project(t, "steps: [{run: wait}, {run: b}]"), Data: t.TempDir(), Engine: f, Emit: func(event Event) {
		if event.Source == Begin {
			cancel()
		}
	}})
	if result.Status != Canceled || result.Steps[0].Status != Canceled || result.Steps[1].Status != Skipped || f.destroyed != 1 {
		t.Errorf("%+v, %d removed", result, f.destroyed)
	}
}

func TestMachineThatDoesNotStart(t *testing.T) {
	f := &fake{startErr: errors.New("no space")}
	result := Run(t.Context(), Options{Folder: project(t, "steps: [{run: a}]"), Data: t.TempDir(), Engine: f})
	if result.Status != Broken || !strings.Contains(result.Reason, "no space") {
		t.Errorf("%+v", result)
	}
}

func TestLogAndSweep(t *testing.T) {
	f := &fake{}
	var shown []Event
	result := Run(t.Context(), Options{Folder: project(t, "steps: [{run: one}, {run: two}]"), Data: t.TempDir(), Engine: f, Emit: func(e Event) { shown = append(shown, e) }})
	if result.Status != Passed {
		t.Fatal(result.Reason)
	}
	data, err := os.ReadFile(filepath.Join(result.Folder, "log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var saved []Event
	for line := range strings.Lines(string(data)) {
		var event Event
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		saved = append(saved, event)
	}
	if len(saved) != len(shown) {
		t.Fatalf("%d lines saved, %d shown", len(saved), len(shown))
	}
	found := false
	for i, event := range saved {
		if event.Number != i+1 || strings.ContainsRune(event.Text, '\x1b') {
			t.Errorf("line %d: %+v", i, event)
		}
		if event.Text == "harbour: one" {
			found = event.Source == Stdout && event.Step == "Step 1"
		}
	}
	if !found {
		t.Error("output that imitates Harbour was not marked as output")
	}
	if _, err := os.Stat(filepath.Join(result.Folder, "result.json")); err != nil {
		t.Error(err)
	}
	// The first relay starts beside "unpack", so these two have no order.
	var order []string
	for _, args := range f.commands[2:] {
		order = append(order, strings.Join(args[1:min(3, len(args))], " "))
	}
	if got := strings.Join(order, ", "); got != "step /work, relay -sweep, step /work" {
		t.Errorf("order: %s", got)
	}
}

func TestPrune(t *testing.T) {
	folder := t.TempDir()
	for _, name := range []string{"1", "2", "3", "0-unfinished"} {
		if err := os.Mkdir(filepath.Join(folder, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if name != "0-unfinished" {
			if err := os.WriteFile(filepath.Join(folder, name, "result.json"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := prune(folder, 2, 1<<30); err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(folder, "*"))
	if len(left) != 3 {
		t.Errorf("left: %v", left)
	}
	if _, err := os.Stat(filepath.Join(folder, "1")); err == nil {
		t.Error("the oldest run is still there")
	}
}

func TestLogLimit(t *testing.T) {
	lines, cuts := 0, 0
	j := newJournal(func(e Event) {
		if e.Source == Harbour {
			cuts++
		} else {
			lines++
		}
	})
	text := strings.Repeat("x", 1<<20)
	for range 100 {
		j.line("a", Stdout, text)
	}
	if lines != 49 || cuts != 1 {
		t.Errorf("%d lines and %d marks", lines, cuts)
	}
}

func TestStepsAtTheSameTime(t *testing.T) {
	const recipe = `
steps:
  - {name: Install, run: a}
  - {name: Lint, run: meet, needs: [Install]}
  - {name: Test, run: meet, needs: [Install], reports: [r.xml]}
  - {name: Build, run: b}
`
	f := &fake{}
	var events []string
	result := Run(t.Context(), Options{Folder: project(t, recipe), Data: t.TempDir(), Engine: f, Emit: func(e Event) {
		if e.Source == Begin || e.Source == End {
			events = append(events, string(e.Source)+" "+e.Step)
		}
	}})
	if want := `"Test" did not write its test report r.xml`; result.Reason != want { // The fake has no reports.
		t.Fatalf("%s: %s", result.Status, result.Reason)
	}
	if got := strings.Join(events[:4], ", "); got != "begin Install, end Install, begin Lint, begin Test" || len(events) != 6 {
		t.Errorf("%q", events)
	}
	if result.Steps[1].Began < result.Steps[0].Began+result.Steps[0].Milliseconds {
		t.Errorf("a step began before the one that it needs: %+v", result.Steps)
	}
	if f.started[0].Doors != 2 || f.proxies["2 meet"] == f.proxies["3 meet"] {
		t.Errorf("each step needs its own door: %d, %v", f.started[0].Doors, f.proxies)
	}
	tidied, swept := 0, 0
	for _, args := range f.commands {
		if args[1] == "sweep" && len(args) > 2 {
			tidied++
			if !slices.Contains(args, "HARBOUR_STEP=2") && !slices.Contains(args, "HARBOUR_STEP=3") {
				t.Errorf("%q", args)
			}
		} else if args[1] == "sweep" {
			swept++
		}
	}
	// Both steps are tidied for both users, and only the pause has a full sweep.
	if tidied != 4 || swept != 1 {
		t.Errorf("%d tidied, %d swept: %q", tidied, swept, f.commands)
	}
}

func TestOneProcessorRunsOneStep(t *testing.T) {
	f := &fake{}
	var running, most int
	result := Run(t.Context(), Options{Folder: project(t, "limits: {cpus: 1}\nsteps: [{run: slow}, {run: slow, needs: []}, {run: slow, needs: []}]"), Data: t.TempDir(), Engine: f, Emit: func(e Event) {
		switch e.Source {
		case Begin:
			running++
			most = max(most, running)
		case End:
			running--
		}
	}})
	if result.Status != Passed || most != 1 || f.started[0].Doors != 1 {
		t.Errorf("%s, %d at once, %d doors", result.Status, most, f.started[0].Doors)
	}
}
