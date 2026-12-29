// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"sync"
	"time"

	"github.com/mughr4m/harbour/internal/engine"
	"github.com/mughr4m/harbour/internal/gate"
	"github.com/mughr4m/harbour/internal/logsafe"
	"github.com/mughr4m/harbour/internal/recipe"
)

func (r *runner) steps(ctx context.Context, machine engine.Machine) error {
	r.result.Steps = make([]StepResult, len(r.recipe.Steps))
	for i, step := range r.recipe.Steps {
		r.result.Steps[i] = StepResult{Name: step.Name, Status: Skipped}
	}
	for i, step := range r.recipe.Steps {
		if i > 0 {
			// A process that the last step left behind must not use the
			// network access of this one.
			if err := r.inside(ctx, machine, nil, "sweep"); err != nil {
				return err
			}
		}
		result := &r.result.Steps[i]
		started := time.Now()
		r.log.begin(step.Name)
		err := r.step(ctx, machine, step, result)
		result.Milliseconds = time.Since(started).Milliseconds()
		if err != nil {
			var outcome *stopped
			result.Status = Broken
			if errors.As(err, &outcome) {
				result.Status = outcome.status
			} else if errors.Is(err, context.Canceled) {
				result.Status = Canceled
			}
			r.log.end(*result)
			return err
		}
		result.Status = Passed
		r.log.end(*result)
	}
	return nil
}

func (r *runner) step(ctx context.Context, machine engine.Machine, step recipe.Step, result *StepResult) error {
	if step.Time > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, step.Time, stop(Exceeded, "%q took longer than its limit of %s", step.Name, step.Time))
		defer cancel()
	}
	out := logsafe.NewSplitter(func(line string) { r.log.line(step.Name, Stdout, line) })
	problems := logsafe.NewSplitter(func(line string) { r.log.line(step.Name, Stderr, line) })

	door := gate.New(step.Network, func(blocked gate.Blocked) {
		if _, err := recipe.ParseSite(blocked.Site); err != nil {
			r.log.say(step.Name, "Blocked %s. A step cannot reach this computer, its network or an address made of numbers.", blocked.Site)
		} else if blocked.Reason == gate.NotNamed {
			r.log.say(step.Name, "Blocked %s. To allow it, add it to \"network\" of this step.", blocked.Site)
		} else {
			r.log.say(step.Name, "Blocked %s: %s.", blocked.Site, blocked.Reason)
		}
	})
	if len(step.Reports) > 0 {
		if err := r.inside(ctx, machine, nil, append([]string{"discard", work}, step.Reports...)...); err != nil {
			return err
		}
	}
	closeDoor, err := openDoor(ctx, machine, door)
	if err != nil {
		return cause(ctx, err)
	}
	user := stepUser
	if step.Root {
		user = 0
	}
	code, err := machine.Exec(ctx, engine.Command{
		Args:   []string{engine.HelperPath, "step", path.Join(work, step.Dir), step.Run},
		User:   user,
		Env:    environment(step),
		Stdout: out,
		Stderr: problems,
	})
	closeDoor()
	_ = out.Close()
	_ = problems.Close()
	result.Blocked = door.Blocked()
	result.Sent, result.Received = door.Traffic()
	if err != nil {
		return cause(ctx, err)
	}
	result.ExitCode = code
	if len(step.Keep)+len(step.Reports) == 0 {
		return judge(step, code, nil)
	}
	delivered, err := r.collect(ctx, machine, step)
	if err != nil && code != 0 {
		// The failure of the step matters more than what it left behind.
		r.log.say(step.Name, "The files of this step could not be saved: %v", err)
	} else if err != nil {
		return cause(ctx, err)
	}
	if delivered != nil && len(delivered.tests) > 0 {
		result.Tests = &Tests{}
		result.Tests.add(delivered.tests)
		if r.result.Tests == nil {
			r.result.Tests = &Tests{}
		}
		r.result.Tests.add(delivered.tests)
		r.tests = append(r.tests, delivered.tests...)
	}
	return judge(step, code, delivered)
}

// environment lists the variables of a step. Nothing from this computer's own
// environment is passed on.
func environment(step recipe.Step) map[string]string {
	const address, local = "http://" + proxy, "localhost,127.0.0.1,::1"
	env := map[string]string{
		"CI": "true", "HARBOUR": "true", "HOME": home,
		"HTTP_PROXY": address, "HTTPS_PROXY": address, "http_proxy": address, "https_proxy": address,
		"NO_PROXY": local, "no_proxy": local,
	}
	if len(step.Network) > 0 {
		// Node ignores the proxy without this, and prints a warning with it.
		env["NODE_USE_ENV_PROXY"] = "1"
	}
	for name, value := range step.Env {
		env[name] = value
	}
	return env
}

// openDoor starts the relay inside the machine and the gate outside it. The
// returned function closes both and every connection between them.
func openDoor(ctx context.Context, machine engine.Machine, door *gate.Gate) (closeDoor func(), err error) {
	ctx, cancel := context.WithCancel(ctx)
	var group sync.WaitGroup
	closeDoor = func() {
		cancel()
		group.Wait()
	}
	ready := &signal{done: make(chan struct{})}
	ended := make(chan error, 1)
	group.Go(func() {
		var problems bytes.Buffer
		code, err := machine.Exec(ctx, engine.Command{
			Args:   []string{engine.HelperPath, "relay", engine.RelayPath, proxy},
			Stdout: ready,
			Stderr: &limitedWriter{to: &problems, left: 4 << 10},
		})
		if err == nil {
			err = fmt.Errorf("the network relay ended with code %d: %s", code, bytes.TrimSpace(problems.Bytes()))
		}
		ended <- err
	})
	select {
	case <-ready.done:
	case err := <-ended:
		closeDoor()
		return nil, err
	case <-time.After(relayTime):
		closeDoor()
		return nil, errors.New("the network relay did not start")
	}
	group.Go(func() { door.Serve(ctx, machine.Dial) })
	return closeDoor, nil
}

// signal closes a channel at the first byte.
type signal struct {
	once sync.Once
	done chan struct{}
}

func (s *signal) Write(data []byte) (int, error) {
	s.once.Do(func() { close(s.done) })
	return len(data), nil
}

type limitedWriter struct {
	to   io.Writer
	left int
}

func (w *limitedWriter) Write(data []byte) (int, error) {
	part := data[:min(len(data), w.left)]
	w.left -= len(part)
	_, _ = w.to.Write(part)
	return len(data), nil
}
