// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

//go:build unix

package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	labelProcess = "harbour.process"
	labelRun     = "harbour.run"
	labelHome    = "harbour.home" // The folder of the channels, because tests and other copies have their own.
	namePrefix   = "harbour-"

	maxSocketPath = 103 // A limit of macOS.

	signaled   = 128 // Exit codes above this mean that a signal ended the program.
	noticeTime = 2 * time.Second
	createTime = 20 * time.Second // For the start of a machine that nobody needs any more. It takes 6 seconds when 8 start.
)

// Apple uses Apple's container program, which runs each container in its own
// virtual machine.
type Apple struct {
	Offline bool // Download nothing, also not what the engine itself needs.

	program string
	data    string // Where the engine keeps its machines.
	sockets string // A private folder for the channels into the machines.

	listed atomic.Pointer[processes] // From Prepare, for the first cleanup after it.
}

type processes struct {
	text string
	err  error
}

// NewApple finds the container program. The sockets folder must exist, and its
// path must be short, because macOS limits the length of a socket's path.
func NewApple(sockets string) (*Apple, error) {
	// The Homebrew package keeps its parts next to this path.
	program := "/opt/homebrew/opt/container/bin/container"
	if _, err := os.Stat(program); err != nil {
		program, err = exec.LookPath("container")
		if err != nil {
			return nil, errors.New("install Apple's container program first, with: brew install container")
		}
	}
	return &Apple{program: program, sockets: sockets}, nil
}

// command starts the engine in a process group of its own, so that Ctrl+C
// reaches only Harbour, which then removes the machine in order.
func (a *Apple) command(ctx context.Context, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, a.program, args...)
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return command
}

func (a *Apple) run(ctx context.Context, args ...string) ([]byte, error) {
	command := a.command(ctx, args...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	out, err := command.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if text := lastError(stderr.String()); text != "" {
			return nil, errors.New(text)
		}
	}
	return out, err
}

// lastError picks the engine's own message from its output.
func lastError(text string) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for _, line := range lines {
		if message, ok := strings.CutPrefix(line, "Error: "); ok {
			return message
		}
	}
	return lines[len(lines)-1]
}

func (a *Apple) Prepare(ctx context.Context) error {
	// A cleanup usually follows. It needs the processes from before it asks for the
	// machines, so they are listed while the service answers.
	listing := make(chan *processes, 1)
	go func() { listing <- list(ctx) }()
	defer func() { a.listed.Store(<-listing) }()
	status, err := a.status(ctx)
	if err != nil {
		kernel := "--enable-kernel-install"
		if a.Offline {
			kernel = "--disable-kernel-install"
		}
		if _, err := a.run(ctx, "system", "start", kernel, "--timeout", "60"); err != nil {
			return fmt.Errorf("the virtual machine service did not start: %w", err)
		}
		if status, err = a.status(ctx); err != nil {
			return fmt.Errorf("the virtual machine service does not answer: %w", err)
		}
	}
	a.data = status
	return nil
}

func (a *Apple) status(ctx context.Context) (data string, err error) {
	out, err := a.run(ctx, "system", "status", "--format", "json")
	if err != nil {
		return "", err
	}
	var status struct {
		Status string
		Paths  struct{ AppRoot string }
	}
	if err := json.Unmarshal(out, &status); err != nil {
		return "", err
	}
	if status.Status != "running" || status.Paths.AppRoot == "" {
		return "", errors.New("the service is not running")
	}
	return status.Paths.AppRoot, nil
}

// Running reports whether the engine's own service runs. It does not start it.
func (a *Apple) Running(ctx context.Context) bool {
	_, err := a.status(ctx)
	return err == nil
}

// Supported reports whether this computer can run virtual machines.
func (a *Apple) Supported(context.Context) error {
	if !virtual() {
		return errors.New("this computer cannot run virtual machines")
	}
	return nil
}

func (a *Apple) Capacity(context.Context) (Capacity, error) {
	memory, err := memorySize()
	if err != nil {
		return Capacity{}, fmt.Errorf("the size of the memory is unknown: %w", err)
	}
	return Capacity{CPUs: runtime.NumCPU(), Memory: memory}, nil
}

func (a *Apple) Room(context.Context) (Room, error) {
	room := Room{Disk: math.MaxInt64, LowMemory: lowMemory()}
	for _, folder := range []string{a.data, a.sockets} {
		var stat syscall.Statfs_t
		if err := syscall.Statfs(folder, &stat); err != nil {
			return Room{}, fmt.Errorf("%s: %w", folder, err)
		}
		room.Disk = min(room.Disk, int64(stat.Bavail)*int64(stat.Bsize))
	}
	return room, nil
}

// Image does not tell why an image cannot be described, because a download also
// repairs a damaged one.
func (a *Apple) Image(ctx context.Context, name string) (Image, error) {
	out, err := a.run(ctx, "image", "inspect", name)
	if err == nil {
		var image Image
		if image, err = readImage(name, runtime.GOARCH, out); err == nil {
			return image, nil
		}
	}
	if ctx.Err() != nil {
		return Image{}, ctx.Err()
	}
	return Image{}, fmt.Errorf("%w: %w", ErrNoImage, err)
}

func (a *Apple) Download(ctx context.Context, name string) error {
	if _, err := a.run(ctx, "image", "pull", "--progress", "none", "--platform", "linux/"+runtime.GOARCH, name); err != nil {
		return fmt.Errorf("the image %s could not be downloaded: %w", name, err)
	}
	return nil
}

func readImage(name, processor string, text []byte) (Image, error) {
	var images []struct {
		Configuration struct{ Descriptor struct{ Digest string } }
		Variants      []struct {
			Digest string
			Config struct {
				Architecture string
				OS           string
				Config       struct{ Env []string }
			}
		}
	}
	if err := json.Unmarshal(text, &images); err != nil {
		return Image{}, err
	}
	if len(images) == 0 || images[0].Configuration.Descriptor.Digest == "" {
		return Image{}, fmt.Errorf("the image %s has no checksum", name)
	}
	image := Image{Checksum: images[0].Configuration.Descriptor.Digest, Processor: processor, Env: map[string]string{}}
	wrong := &ProcessorError{Image: name, Needed: processor}
	found := false
	for _, variant := range images[0].Variants {
		config := variant.Config
		if config.OS != "linux" {
			continue // Such as notes about how the image was built.
		}
		if config.Architecture != processor {
			if !slices.Contains(wrong.Has, config.Architecture) {
				wrong.Has = append(wrong.Has, config.Architecture)
			}
			continue
		}
		found, image.Part = true, variant.Digest
		for _, variable := range config.Config.Env {
			name, value, _ := strings.Cut(variable, "=")
			image.Env[name] = value
		}
	}
	if !found {
		return Image{}, wrong
	}
	return image, nil
}

func (a *Apple) Start(ctx context.Context, spec Spec) (Machine, error) {
	m := &appleMachine{
		engine: a,
		name:   namePrefix + spec.ID,
	}
	for door := range spec.Doors {
		m.sockets = append(m.sockets, a.socket(spec.ID, door))
		if len(m.sockets[door]) > maxSocketPath {
			return nil, fmt.Errorf("the path %s is too long for a channel", m.sockets[door])
		}
	}
	args := []string{
		"run", "--detach", "--rm", "--name", m.name, "--progress", "none",
		"--network", "none", "--no-dns",
		"--cpus", strconv.Itoa(spec.CPUs),
		"--memory", strconv.FormatInt(spec.Memory>>20, 10) + "M",
		"--user", "0", "--workdir", "/",
		"--label", labelRun + "=" + spec.ID,
		"--label", labelHome + "=" + a.sockets,
		"--label", labelProcess + "=" + strconv.Itoa(os.Getpid()),
		"--mount", "type=bind,source=" + spec.Helper + ",target=" + filepath.Dir(HelperPath) + ",readonly",
		"--entrypoint", HelperPath,
	}
	for door, socket := range m.sockets {
		args = append(args, "--publish-socket", socket+":"+RelayPath(door))
	}
	args = append(args, spec.Image, "hold", strconv.Itoa(int(spec.Time/time.Second)))
	if err := a.create(ctx, args...); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		_ = m.Destroy(cleanup)
		return nil, fmt.Errorf("the virtual machine did not start: %w", err)
	}
	m.unused, _ = m.allocated()
	return m, nil
}

// create starts a machine. A command that is killed leaves the engine at work, and
// the machine then appears after its removal. So a canceled start may finish.
func (a *Apple) create(ctx context.Context, args ...string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	command, kill := context.WithCancel(context.WithoutCancel(ctx))
	defer kill()
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-command.Done():
		case <-time.After(createTime):
			kill()
		}
	})
	defer stop()
	if _, err := a.run(command, args...); err != nil && ctx.Err() == nil {
		return err
	}
	return ctx.Err()
}

func (a *Apple) socket(id string, door int) string {
	return filepath.Join(a.sockets, fmt.Sprintf("%s-%d.sock", id, door))
}

type listed struct {
	Configuration struct {
		ID     string
		Labels map[string]string
	}
	Status struct{ State string }
}

func (a *Apple) list(ctx context.Context) ([]listed, error) {
	out, err := a.run(ctx, "list", "--all", "--format", "json")
	if err != nil {
		return nil, err
	}
	var machines []listed
	return machines, json.Unmarshal(out, &machines)
}

// Exists reports whether the machine of a run is still there.
func (a *Apple) Exists(ctx context.Context, id string) (bool, error) {
	machines, err := a.list(ctx)
	if err != nil {
		return false, err
	}
	for _, machine := range machines {
		if machine.Configuration.ID == namePrefix+id {
			return true, nil
		}
	}
	return false, nil
}

func (a *Apple) Clean(ctx context.Context, alive func(string) bool) (int, error) {
	if err := a.endStarts(ctx, alive); err != nil {
		return 0, err
	}
	machines, err := a.list(ctx)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, machine := range machines {
		labels := machine.Configuration.Labels
		process, err := strconv.Atoi(labels[labelProcess])
		if err != nil || !strings.HasPrefix(machine.Configuration.ID, namePrefix) || process <= 0 {
			continue // Someone else's machine.
		}
		if labels[labelHome] == a.sockets {
			if alive(labels[labelRun]) {
				continue
			}
		} else if !errors.Is(syscall.Kill(process, 0), syscall.ESRCH) {
			// It belongs to another copy of Harbour. The number of its process can
			// be in use again, and then only that copy removes the machine.
			continue
		}
		m := &appleMachine{engine: a, name: machine.Configuration.ID}
		if err := m.Destroy(ctx); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, a.closeChannels(alive)
}

// endStarts waits for the commands of runs that were cut off while their machine
// was starting. Otherwise the machine could appear after the cleanup.
func (a *Apple) endStarts(ctx context.Context, alive func(string) bool) error {
	for began := time.Now(); ; {
		now := a.listed.Swap(nil)
		if now == nil {
			now = list(ctx)
		}
		if now.err != nil {
			return fmt.Errorf("the processes could not be listed: %w", now.err)
		}
		var left []int
		for line := range strings.Lines(now.text) {
			number, command, _ := strings.Cut(strings.TrimSpace(line), " ")
			id, mine := a.starts(strings.TrimSpace(command))
			if process, err := strconv.Atoi(number); err == nil && mine && !alive(id) {
				left = append(left, process)
			}
		}
		if len(left) == 0 {
			return nil
		}
		if time.Since(began) >= createTime {
			for _, process := range left {
				_ = syscall.Kill(process, syscall.SIGKILL) // It can have ended by itself.
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func list(ctx context.Context) *processes {
	out, err := exec.CommandContext(ctx, "/bin/ps", "-axww", "-o", "pid=,command=").Output()
	return &processes{string(out), err}
}

// starts reports whether a command starts a machine of this copy of Harbour.
func (a *Apple) starts(command string) (id string, mine bool) {
	rest, ok := strings.CutPrefix(command, a.program+" run --detach --rm --name "+namePrefix)
	if !ok || !strings.Contains(rest, " --label "+labelHome+"="+a.sockets+" --label ") {
		return "", false
	}
	id, _, _ = strings.Cut(rest, " ")
	return id, true
}

// closeChannels removes the channels of machines that no longer exist.
func (a *Apple) closeChannels(alive func(string) bool) error {
	entries, err := os.ReadDir(a.sockets)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // No machine was ever started.
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name, isChannel := strings.CutSuffix(entry.Name(), ".sock")
		end := strings.LastIndex(name, "-")
		if !isChannel || end < 0 || alive(name[:end]) {
			continue
		}
		if err := os.Remove(filepath.Join(a.sockets, entry.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

type appleMachine struct {
	engine  *Apple
	name    string
	sockets []string
	unused  int64 // Disk use before the first command.
}

func (m *appleMachine) Exec(ctx context.Context, c Command) (int, error) {
	args := []string{"exec", "--user", strconv.Itoa(c.User)}
	if c.Stdin != nil {
		args = append(args, "--interactive")
	}
	for name, value := range c.Env {
		args = append(args, "--env", name+"="+value)
	}
	args = append(append(args, m.name), c.Args...)
	command := m.engine.command(ctx, args...)
	var problems tail
	command.Stdin, command.Stdout = c.Stdin, c.Stdout
	command.Stderr = &problems
	if c.Stderr != nil {
		command.Stderr = io.MultiWriter(c.Stderr, &problems)
	}
	command.WaitDelay = 5 * time.Second
	err := command.Run()
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if err == nil {
		return 0, nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || !exit.Exited() {
		return 0, err
	}
	// The engine uses ordinary exit codes for its own failures. The result
	// counts only if the machine is still there. A machine that dies ends its
	// programs with a signal or refuses new ones, and the engine can list it as
	// running for a moment longer.
	doubtful := exit.ExitCode() > signaled || m.refused(string(problems.data))
	for began := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		if !m.running(ctx) {
			return 0, fmt.Errorf("the virtual machine stopped: %s", lastError(string(problems.data)))
		}
		if !doubtful || time.Since(began) >= noticeTime {
			return exit.ExitCode(), nil
		}
	}
}

// refused reports whether a command ended with an error of the engine, which
// names the machine. A program can print the same, and then only waits longer.
func (m *appleMachine) refused(problems string) bool {
	lines := strings.Split(strings.TrimSpace(problems), "\n")
	last := lines[len(lines)-1]
	return strings.Contains(last, "Error: ") && strings.Contains(last, m.name)
}

func (m *appleMachine) running(ctx context.Context) bool {
	machines, err := m.engine.list(ctx)
	if err != nil {
		return false
	}
	for _, machine := range machines {
		if machine.Configuration.ID == m.name {
			return machine.Status.State == "running"
		}
	}
	return false
}

func (m *appleMachine) Dial(ctx context.Context, door int) (net.Conn, error) {
	var dialer net.Dialer
	return dialer.DialContext(ctx, "unix", m.sockets[door])
}

func (m *appleMachine) allocated() (int64, error) {
	info, err := os.Stat(filepath.Join(m.engine.data, "containers", m.name, "rootfs.ext4"))
	if err != nil {
		return 0, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, errors.New("the disk use is unknown")
	}
	return stat.Blocks * 512, nil
}

func (m *appleMachine) Disk() (int64, error) {
	now, err := m.allocated()
	return max(0, now-m.unused), err
}

func (m *appleMachine) Destroy(ctx context.Context) error {
	_, err := m.engine.run(ctx, "delete", "--force", m.name)
	for _, socket := range m.sockets {
		_ = os.Remove(socket)
	}
	if err == nil {
		return nil
	}
	// A machine that is already gone needs no removal.
	machines, listErr := m.engine.list(ctx)
	if listErr != nil {
		return errors.Join(err, listErr)
	}
	for _, machine := range machines {
		if machine.Configuration.ID == m.name {
			return err
		}
	}
	return nil
}

// tail remembers the end of a stream.
type tail struct{ data []byte }

func (t *tail) Write(data []byte) (int, error) {
	const keep = 4 << 10
	t.data = append(t.data, data...)
	if len(t.data) > 2*keep {
		t.data = append(t.data[:0], t.data[len(t.data)-keep:]...)
	}
	return len(data), nil
}
