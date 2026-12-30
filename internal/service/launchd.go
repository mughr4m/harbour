// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mughr4m/harbour/internal/run"
)

const (
	defaultLabel = "io.github.mughr4m.harbour"
	answerTime   = 20 * time.Second // For a service that was just started, or asked to end.

	// The service gets this path instead of the one of a terminal, so that it
	// does not depend on where it was set up.
	searchPath = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
)

// Agent sets up the service with launchd, which starts it when the owner signs
// in and again when it fails. It needs no administrator rights.
type Agent struct {
	Data   string // Harbour's own folder.
	Folder string // Where launchd looks for the services of this account.
	Label  string // The name of the service.

	custom  bool // Data is not the usual folder, so the service has to be told.
	control func(ctx context.Context, args ...string) (string, error)
	patient time.Duration
}

// NewAgent describes the service for Harbour's own folder. Another folder than
// the usual one gets a service of its own.
func NewAgent(data string, custom bool) (*Agent, error) {
	if runtime.GOOS != "darwin" {
		return nil, errors.New("the background service works only on macOS so far. A run does not need it")
	}
	if os.Getuid() == 0 {
		return nil, errors.New("the service belongs to your own account. Use this command without sudo")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	a := &Agent{Data: data, Folder: filepath.Join(home, "Library", "LaunchAgents"), Label: defaultLabel, custom: custom, control: launchctl, patient: answerTime}
	if custom {
		sum := sha256.Sum256([]byte(data))
		a.Label += "." + hex.EncodeToString(sum[:4])
	}
	return a, nil
}

func launchctl(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, answerTime)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput()
	text, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return text, err
}

func (a *Agent) domain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }
func (a *Agent) target() string { return a.domain() + "/" + a.Label }
func (a *Agent) plist() string  { return filepath.Join(a.Folder, a.Label+".plist") }

// Item is something that the service adds to this computer.
type Item struct {
	Name string `json:"name"`
	What string `json:"what"`
}

// items lists everything that Start adds and Stop removes.
func (a *Agent) items() []Item {
	return []Item{
		{a.plist(), "tells macOS to start Harbour when you sign in"},
		{folder(a.Data), "holds a copy of this program, its state and its log"},
		{a.Label, "is the name of the service in launchd, the part of macOS that starts it"},
	}
}

// definition is the file that describes the service to launchd.
func (a *Agent) definition() []byte {
	text := func(value string) string {
		var out bytes.Buffer
		_ = xml.EscapeText(&out, []byte(value))
		return "<string>" + out.String() + "</string>"
	}
	own := folder(a.Data)
	extra := ""
	if a.custom {
		extra = "\n\t\t<key>HARBOUR_DATA</key>\n\t\t" + text(a.Data)
	}
	// It is started again only after a failure. 63 is the number for 0077, which
	// keeps its files private.
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	` + text(a.Label) + `
	<key>ProgramArguments</key>
	<array>
		` + text(filepath.Join(own, programFile)) + `
		<string>service</string>
	</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		` + text(searchPath) + extra + `
	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>StandardOutPath</key>
	` + text(filepath.Join(own, logFile)) + `
	<key>StandardErrorPath</key>
	` + text(filepath.Join(own, logFile)) + `
	<key>Umask</key>
	<integer>63</integer>
</dict>
</plist>
`)
}

func (a *Agent) registered(ctx context.Context) bool {
	_, err := a.control(ctx, "print", a.target())
	return err == nil
}

// Start sets up the service with a copy of this program and waits until it is
// ready. It changes nothing if the same service runs already.
func (a *Agent) Start(ctx context.Context, program string) (added []Item, already bool, err error) {
	// A copy goes on working when the original is built again or removed.
	code, err := os.ReadFile(program)
	if err != nil {
		return nil, false, err
	}
	copied := filepath.Join(folder(a.Data), programFile)
	if alive(a.Data) != nil && same(copied, code) && same(a.plist(), a.definition()) && a.registered(ctx) {
		return a.items(), true, nil
	}
	if err := a.end(ctx); err != nil {
		return nil, false, err
	}
	if err := a.add(ctx, copied, code); err != nil {
		// Nothing stays behind that does not work.
		if _, problem := a.Stop(context.WithoutCancel(ctx)); problem != nil {
			err = fmt.Errorf("%w. It could not be removed: %w", err, problem)
		}
		return nil, false, err
	}
	return a.items(), false, nil
}

func (a *Agent) add(ctx context.Context, copied string, code []byte) error {
	for _, folder := range []string{filepath.Dir(copied), a.Folder} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			return err
		}
	}
	if err := run.WriteWhole(copied, code); err != nil {
		return err
	}
	if err := os.Chmod(copied, 0o700); err != nil {
		return err
	}
	// The state of an earlier service would look like the state of the new one,
	// until the new one has saved its own.
	for _, name := range []string{startsFile, stateFile} {
		if err := remove(filepath.Join(folder(a.Data), name)); err != nil {
			return err
		}
	}
	if err := run.WriteWhole(a.plist(), a.definition()); err != nil {
		return err
	}
	if text, err := a.control(ctx, "bootstrap", a.domain(), a.plist()); err != nil {
		return fmt.Errorf("macOS did not accept the service (%s). It can be turned off for Harbour in System Settings > General > Login Items & Extensions", text)
	}
	if !a.wait(ctx, func() bool { return alive(a.Data) != nil }) {
		return fmt.Errorf("the service did not get ready. Its log ends with: %s", a.lastWords())
	}
	return nil
}

// Stop ends the service and removes everything that Start added. It returns
// what was there.
func (a *Agent) Stop(ctx context.Context) (removed []Item, err error) {
	registered := a.registered(ctx)
	if err := a.end(ctx); err != nil {
		return nil, err
	}
	for i, item := range a.items() {
		there := registered
		if i < 2 {
			_, err := os.Lstat(item.Name)
			there = err == nil
			if err := os.RemoveAll(item.Name); err != nil {
				return removed, err
			}
		}
		if there {
			removed = append(removed, item)
		}
	}
	return removed, nil
}

// end takes the service away from launchd, which then asks its process to end.
func (a *Agent) end(ctx context.Context) error {
	if a.registered(ctx) {
		if text, err := a.control(ctx, "bootout", a.target()); err != nil && a.registered(ctx) {
			return fmt.Errorf("macOS did not end the service: %s", text)
		}
	}
	if !a.wait(ctx, func() bool { return !a.registered(ctx) && alive(a.Data) == nil }) {
		return errors.New("the service did not end in time")
	}
	return nil
}

func (a *Agent) wait(ctx context.Context, done func() bool) bool {
	for began := time.Now(); time.Since(began) < a.patient && ctx.Err() == nil; time.Sleep(50 * time.Millisecond) {
		if done() {
			return true
		}
	}
	return false
}

// lastWords is the last line of the log.
func (a *Agent) lastWords() string {
	text, _ := os.ReadFile(filepath.Join(folder(a.Data), logFile))
	lines := strings.Split(strings.TrimSpace(string(text)), "\n")
	if last := lines[len(lines)-1]; last != "" {
		return last
	}
	return "(nothing was written)"
}

// Status is what is known about the service.
type Status struct {
	Installed bool       `json:"installed"`         // It starts when the owner signs in.
	Running   *State     `json:"running,omitempty"` // The service that runs now.
	GaveUp    *time.Time `json:"gave_up,omitempty"` // It failed too often.
	Reason    string     `json:"reason,omitempty"`  // Why it does not run.
	Log       string     `json:"log,omitempty"`
}

// Status looks at the service without changing anything.
func (a *Agent) Status(ctx context.Context) (*Status, error) {
	status := &Status{Running: alive(a.Data)}
	_, err := os.Stat(a.plist())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if status.Installed = err == nil; !status.Installed {
		return status, nil
	}
	status.Log = filepath.Join(folder(a.Data), logFile)
	if status.Running != nil {
		return status, nil
	}
	past, err := readStarts(filepath.Join(folder(a.Data), startsFile))
	if err != nil {
		return nil, err
	}
	switch status.GaveUp = past.GaveUp; {
	case past.GaveUp != nil:
		status.Reason = past.why()
	case !a.registered(ctx):
		status.Reason = "macOS has not loaded it. It can be turned off in System Settings > General > Login Items & Extensions"
	default:
		// macOS may be about to start it again.
		status.Reason = "its log ends with: " + a.lastWords()
	}
	return status, nil
}

func same(name string, want []byte) bool {
	got, err := os.ReadFile(name)
	return err == nil && bytes.Equal(got, want)
}
