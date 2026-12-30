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
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	labelProcess = "harbour.process"
	labelRun     = "harbour.run"
	namePrefix   = "harbour-"

	maxSocketPath = 103 // A limit of macOS.
)

// Apple uses Apple's container program, which runs each container in its own
// virtual machine.
type Apple struct {
	program string
	data    string // Where the engine keeps its machines.
	sockets string // A private folder for the channels into the machines.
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
	status, err := a.status(ctx)
	if err != nil {
		if _, err := a.run(ctx, "system", "start", "--enable-kernel-install", "--timeout", "60"); err != nil {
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
func (a *Apple) Supported(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, "/usr/sbin/sysctl", "-n", "kern.hv_support").Output()
	if err != nil || strings.TrimSpace(string(out)) != "1" {
		return errors.New("this computer cannot run virtual machines")
	}
	return nil
}

func (a *Apple) Capacity(ctx context.Context) (Capacity, error) {
	out, err := exec.CommandContext(ctx, "/usr/sbin/sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return Capacity{}, fmt.Errorf("the size of the memory is unknown: %w", err)
	}
	memory, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	return Capacity{CPUs: runtime.NumCPU(), Memory: memory}, err
}

func (a *Apple) Image(ctx context.Context, name string, download func()) (string, error) {
	if checksum, err := a.checksum(ctx, name); err == nil {
		return checksum, nil
	} else if ctx.Err() != nil {
		return "", ctx.Err()
	}
	download()
	if _, err := a.run(ctx, "image", "pull", "--progress", "none", "--platform", "linux/arm64", name); err != nil {
		return "", fmt.Errorf("the image %s could not be downloaded: %w", name, err)
	}
	return a.checksum(ctx, name)
}

func (a *Apple) checksum(ctx context.Context, name string) (string, error) {
	out, err := a.run(ctx, "image", "inspect", name)
	if err != nil {
		return "", err
	}
	var images []struct {
		Configuration struct{ Descriptor struct{ Digest string } }
	}
	if err := json.Unmarshal(out, &images); err != nil {
		return "", err
	}
	if len(images) == 0 || images[0].Configuration.Descriptor.Digest == "" {
		return "", fmt.Errorf("the image %s has no checksum", name)
	}
	return images[0].Configuration.Descriptor.Digest, nil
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
		"--label", labelProcess + "=" + strconv.Itoa(os.Getpid()),
		"--mount", "type=bind,source=" + spec.Helper + ",target=" + filepath.Dir(HelperPath) + ",readonly",
		"--entrypoint", HelperPath,
	}
	for door, socket := range m.sockets {
		args = append(args, "--publish-socket", socket+":"+RelayPath(door))
	}
	args = append(args, spec.Image, "hold", strconv.Itoa(int(spec.Time/time.Second)))
	if _, err := a.run(ctx, args...); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		_ = m.Destroy(cleanup)
		return nil, fmt.Errorf("the virtual machine did not start: %w", err)
	}
	m.unused, _ = m.allocated()
	return m, nil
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

func (a *Apple) Clean(ctx context.Context) (int, error) {
	machines, err := a.list(ctx)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, machine := range machines {
		process, err := strconv.Atoi(machine.Configuration.Labels[labelProcess])
		if err != nil || !strings.HasPrefix(machine.Configuration.ID, namePrefix) || process <= 0 {
			continue // Someone else's machine.
		}
		if !errors.Is(syscall.Kill(process, 0), syscall.ESRCH) {
			continue
		}
		m := &appleMachine{engine: a, name: machine.Configuration.ID}
		// A recipe can have 100 steps, so there are not more channels.
		for door := range 100 {
			m.sockets = append(m.sockets, a.socket(machine.Configuration.Labels[labelRun], door))
		}
		if err := m.Destroy(ctx); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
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
	// counts only if the machine is still there.
	if !m.running(ctx) {
		return 0, fmt.Errorf("the virtual machine stopped: %s", lastError(string(problems.data)))
	}
	return exit.ExitCode(), nil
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
