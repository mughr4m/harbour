// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mughr4m/harbour/internal/engine"
	"github.com/mughr4m/harbour/internal/gate"
	"github.com/mughr4m/harbour/internal/logsafe"
	"github.com/mughr4m/harbour/internal/recipe"
)

// killedCode is the exit code of a program that the kernel ended.
const killedCode = 128 + 9

// steps starts each step as soon as the steps that it needs have passed. A step
// that the run leaves out holds nobody up. After a failure no other step starts,
// and those that go on may finish, so that one run finds more than one mistake.
func (r *runner) steps(ctx context.Context, machine engine.Machine, early *relay) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	r.values = make([]map[string]string, len(r.recipe.Steps))
	order := r.recipe.Order()
	together := recipe.Together(order)
	passed := func(at int) bool { return r.result.Steps[at].Status == Passed || r.leftOut(at) }

	type end struct {
		at, door int
		result   StepResult
		err      error
	}
	ended := make(chan end)
	started := make([]bool, len(order))
	open := make([]bool, r.doors)
	running, first := 0, true
	var problems []error
	for {
		var next []place
		for i, waits := range order {
			door := slices.Index(open, false)
			if len(problems) > 0 || door < 0 {
				break
			}
			if started[i] || r.leftOut(i) || slices.ContainsFunc(waits, func(at int) bool { return !passed(at) }) {
				continue
			}
			started[i], open[door] = true, true
			next = append(next, place{at: i, door: door, shared: r.doors > 1 && slices.Contains(together[i], true)})
		}
		if running == 0 && !first && len(next) > 0 {
			// A process that an earlier step left behind must not use the network
			// access of this one. Steps with other sites never overlap, so there is
			// such a pause before each change of sites. A single step does this in
			// its own relay. With several, one of them would end the others.
			if len(next) == 1 {
				next[0].sweep = true
			} else if err := r.inside(ctx, machine, nil, "sweep"); err != nil {
				return err
			}
		}
		if first && len(next) > 0 {
			next[0].relay = early
		}
		for _, at := range next {
			first = false
			running++
			r.log.begin(r.recipe.Steps[at.at].Name)
			go func() {
				result, err := r.one(ctx, machine, at)
				ended <- end{at.at, at.door, result, err}
			}()
		}
		if running == 0 {
			return joined(problems)
		}
		e := <-ended
		running--
		open[e.door], r.result.Steps[e.at] = false, e.result
		if e.err == nil {
			continue
		}
		var outcome *stopped
		if !errors.As(e.err, &outcome) {
			if len(problems) > 0 && ctx.Err() == nil {
				r.log.say(r.recipe.Steps[e.at].Name, "This step had a problem: %v", e.err)
			}
			cancel(stop(Canceled, "another step had a problem"))
		}
		problems = append(problems, e.err)
	}
}

// joined is the outcome of a run. The first problem decides its status, and the
// reason also names the other steps that failed.
func joined(problems []error) error {
	if len(problems) == 0 {
		return nil
	}
	var first *stopped
	if !errors.As(problems[0], &first) {
		return problems[0]
	}
	reasons := []string{first.reason}
	for _, problem := range problems[1:] {
		var other *stopped
		if errors.As(problem, &other) && other.status != Canceled && !slices.Contains(reasons, other.reason) {
			reasons = append(reasons, other.reason)
		}
	}
	return &stopped{first.status, strings.Join(reasons, "; "), first.request}
}

// place is where a step runs.
type place struct {
	at     int    // In the recipe.
	door   int    // Its own way to the network gate.
	shared bool   // Other steps can run at the same time.
	sweep  bool   // It first ends what earlier steps left behind.
	relay  *relay // The one that was started before the first step.
}

func (p place) proxy() string { return fmt.Sprintf("127.0.0.1:%d", firstPort+p.door) }

// marks name the processes of this step and of its relay inside the machine.
func (p place) marks() []string {
	return []string{fmt.Sprintf("%s=%d", stepMark, p.at+1), fmt.Sprintf("%s=%d", doorMark, p.door)}
}

// one runs a step and notes its result.
func (r *runner) one(ctx context.Context, machine engine.Machine, at place) (result StepResult, err error) {
	started := time.Now()
	result = StepResult{Name: r.recipe.Steps[at.at].Name, Status: Passed, Inputs: r.result.Steps[at.at].Inputs}
	result.Began = started.Sub(r.result.Started).Milliseconds() - r.result.Waited
	err = r.step(ctx, machine, at, &result)
	if cut := r.cutBySleep(started, err); cut != nil {
		err = stop(Interrupted, "the computer went to sleep during %q, and the step did not pass after that: %v", result.Name, cut)
	}
	result.Milliseconds = time.Since(started).Milliseconds()
	if err != nil {
		var outcome *stopped
		result.Status = Broken
		if errors.As(err, &outcome) {
			result.Status = outcome.status
		} else if errors.Is(err, context.Canceled) {
			result.Status = Canceled
		}
	}
	r.log.end(result)
	return result, err
}

func (r *runner) step(run context.Context, machine engine.Machine, at place, result *StepResult) error {
	step, ctx := r.recipe.Steps[at.at], run
	if step.Time > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, step.Time, stop(Exceeded, "%q took longer than its limit of %s", step.Name, step.Time))
		defer cancel()
	}
	secrets := r.common.secrets
	out := logsafe.NewSplitter(secrets, func(line string) { r.log.line(step.Name, Stdout, line) })
	problems := logsafe.NewSplitter(secrets, func(line string) { r.log.line(step.Name, Stderr, line) })

	blocked := func(blocked gate.Blocked) {
		if _, err := recipe.ParseSite(blocked.Site); err != nil {
			r.log.say(step.Name, "Blocked %s. A step cannot reach this computer, its network or an address made of numbers.", blocked.Site)
		} else if blocked.Reason == gate.NotNamed {
			r.log.say(step.Name, "Blocked %s. To allow it, add it to \"network\" of this step.", blocked.Site)
		} else {
			r.log.say(step.Name, "Blocked %s: %s.", blocked.Site, blocked.Reason)
		}
	}
	door := gate.New(step.Network, blocked)
	if r.Offline {
		door = gate.NewOffline(blocked)
	}
	env, err := r.environment(step, at)
	if err != nil {
		return err
	}
	relay, limit := at.relay, relayTime
	if relay == nil {
		relay = startRelay(ctx, machine, at, step.Reports)
	}
	if len(step.Reports) > 0 {
		limit = setupTime // It can have to look through many folders.
	}
	killed, err := relay.open(ctx, machine, door, limit)
	if err != nil {
		return cause(ctx, err)
	}
	ctx, lose := context.WithCancelCause(ctx)
	defer lose(nil)
	lost := watchDoor(relay.ended, lose)
	user := stepUser
	if step.Root {
		user = 0
	}
	command := []string{engine.HelperPath, "step", path.Join(work, step.Dir), step.Run}
	if len(step.Outputs) > 0 {
		command = append(command, at.outputFile())
	}
	code, err := machine.Exec(ctx, engine.Command{
		Args:   command,
		User:   user,
		Env:    env,
		Stdout: out,
		Stderr: problems,
	})
	problem := lost()
	relay.close()
	_ = out.Close()
	_ = problems.Close()
	result.Blocked = door.Blocked()
	result.Sent, result.Received = door.Traffic()
	result.Sites = door.Reached()
	if at.shared && run.Err() == nil && (err == nil || ctx.Err() != nil) {
		// This also ends a step that took too long, while the others go on.
		if err := r.tidy(run, machine, at); err != nil {
			return err
		}
	}
	if problem != nil && run.Err() == nil && (err == nil || context.Cause(ctx) == problem) {
		// The step can have failed because of this, or left out a test.
		if r.killed(run, machine) > killed {
			return stop(Exceeded, "the memory was full, so the network of %q was ended. The limit of the run is %d MB", step.Name, r.recipe.Limits.Memory>>20)
		}
		return fmt.Errorf("the network of %q stopped, so its result does not count: %w", step.Name, problem)
	}
	if err != nil {
		return cause(ctx, err)
	}
	result.ExitCode = code
	if code != 0 && r.killed(ctx, machine) > killed {
		if code == killedCode {
			// The programs of a step share the memory with those of the steps
			// beside it, so this names the limit of the run.
			return stop(Exceeded, "the memory was full, so %q was ended. The limit of the run is %d MB", step.Name, r.recipe.Limits.Memory>>20)
		}
		r.log.say(step.Name, "The memory was full during this step, and a program was ended. The limit of the run is %d MB.", r.recipe.Limits.Memory>>20)
	}
	if err := r.deliver(ctx, machine, step, at, code, result); err != nil || len(step.Outputs) == 0 {
		return err
	}
	return r.outputs(ctx, machine, step, at, result)
}

// deliver saves the files of a step and judges it.
func (r *runner) deliver(ctx context.Context, machine engine.Machine, step recipe.Step, at place, code int, result *StepResult) error {
	if len(step.Keep)+len(step.Reports) == 0 {
		return judge(step, code, nil)
	}
	delivered, err := r.collect(ctx, machine, step, at.shared)
	if delivered != nil && len(delivered.tests) > 0 {
		result.Tests = &Tests{}
		result.Tests.add(delivered.tests)
	}
	if err != nil && code != 0 {
		// The failure of the step matters more than what it left behind.
		r.log.say(step.Name, "The files of this step could not be saved: %v", err)
	} else if err != nil {
		return cause(ctx, err)
	}
	return judge(step, code, delivered)
}

// killed returns how many programs the machine has ended because its memory was
// full. Without an answer it is 0, and the exit code of the step decides alone.
func (r *runner) killed(ctx context.Context, machine engine.Machine) int {
	var out bytes.Buffer
	_, err := machine.Exec(ctx, engine.Command{
		Args:   []string{engine.HelperPath, "killed"},
		Stdout: &limitedWriter{to: &out, left: 32},
		Stderr: io.Discard,
	})
	if err != nil {
		return 0
	}
	count, _ := strconv.Atoi(strings.TrimSpace(out.String()))
	return count
}

// tidy ends the processes of one step while others go on.
func (r *runner) tidy(ctx context.Context, machine engine.Machine, at place) error {
	// Each user can see only the marks of its own processes.
	other := make(chan error, 1)
	go func() { other <- r.insideAs(ctx, machine, stepUser, nil, append([]string{"sweep"}, at.marks()...)...) }()
	err := r.inside(ctx, machine, nil, append([]string{"sweep"}, at.marks()...)...)
	return errors.Join(err, <-other)
}

// environment lists the variables of a step. Nothing from this computer's own
// environment is passed on.
func (r *runner) environment(step recipe.Step, at place) (map[string]string, error) {
	const local = "localhost,127.0.0.1,::1"
	address := "http://" + at.proxy()
	env := map[string]string{
		"CI": "true", "HARBOUR": "true", "HOME": home,
		"HTTP_PROXY": address, "HTTPS_PROXY": address, "http_proxy": address, "https_proxy": address,
		"NO_PROXY": local, "no_proxy": local,
	}
	if len(step.Network) > 0 {
		// Node ignores the proxy without this, and prints a warning with it.
		env["NODE_USE_ENV_PROXY"] = "1"
	}
	maps.Copy(env, r.env)
	for name, value := range step.Env {
		env[name] = value
	}
	taken, err := r.taken(step)
	maps.Copy(env, taken)
	env[stepMark] = fmt.Sprint(at.at + 1)
	if len(step.Outputs) > 0 {
		env[outputVariable] = at.outputFile()
	}
	return env, err
}

// watchDoor ends a step whose network has stopped. The returned function ends the
// watch and returns the problem, if there was one.
func watchDoor(ended <-chan error, lose context.CancelCauseFunc) func() error {
	done, found := make(chan struct{}), make(chan error, 1)
	go func() {
		var problem error
		select {
		case problem = <-ended:
		case <-done:
			select {
			case problem = <-ended:
			default:
			}
		}
		if errors.Is(problem, context.Canceled) || errors.Is(problem, context.DeadlineExceeded) {
			problem = nil // The step was stopped, and its network with it.
		}
		if problem != nil {
			select {
			case <-done:
			case <-time.After(doorGrace): // A machine that died says so itself in this time.
				lose(problem)
			}
		}
		found <- problem
	}()
	return func() error {
		close(done)
		return <-found
	}
}

// relay is the front door of the network inside the machine.
type relay struct {
	place  place
	ready  *signal
	ended  chan error // When the relay or the gate stops.
	cancel context.CancelFunc
	group  sync.WaitGroup
}

// startRelay starts the relay of a place. Before anything listens, it ends what
// earlier steps left behind, if the place says so, and removes old reports.
func startRelay(ctx context.Context, machine engine.Machine, at place, reports []string) *relay {
	ctx, cancel := context.WithCancel(ctx)
	r := &relay{place: at, ready: &signal{done: make(chan struct{})}, ended: make(chan error, 2), cancel: cancel}
	args := []string{engine.HelperPath, "relay"}
	if at.sweep {
		args = append(args, "-sweep")
	}
	if len(reports) > 0 {
		args = append(args, "-discard", work)
	}
	args = append(append(args, engine.RelayPath(at.door), at.proxy()), reports...)
	r.group.Go(func() {
		var problems bytes.Buffer
		code, err := machine.Exec(ctx, engine.Command{
			Args:   args,
			Env:    map[string]string{doorMark: fmt.Sprint(at.door)},
			Stdout: r.ready,
			Stderr: &limitedWriter{to: &problems, left: 4 << 10},
		})
		if err == nil {
			err = fmt.Errorf("the network relay ended with code %d: %s", code, bytes.TrimSpace(problems.Bytes()))
		}
		r.ended <- err
	})
	return r
}

// close ends the relay, the gate and every connection between them.
func (r *relay) close() {
	r.cancel()
	r.group.Wait()
}

// open waits for the relay and starts the gate outside the machine. The relay
// also tells how many programs a full memory has ended so far.
func (r *relay) open(ctx context.Context, machine engine.Machine, door *gate.Gate, limit time.Duration) (killed int, err error) {
	select {
	case <-r.ready.done:
	case err := <-r.ended:
		r.close()
		return 0, err
	case <-ctx.Done():
		r.close()
		return 0, ctx.Err()
	case <-time.After(limit):
		r.close()
		return 0, errors.New("the network relay did not start")
	}
	serving, cancel := context.WithCancel(ctx)
	end := r.cancel
	r.cancel = func() { cancel(); end() }
	r.group.Go(func() {
		if err := door.Serve(serving, func(ctx context.Context) (net.Conn, error) { return machine.Dial(ctx, r.place.door) }); err != nil {
			r.ended <- err
		}
	})
	_, _ = fmt.Sscanf(r.ready.line.String(), "ready %d", &killed)
	return killed, nil
}

// signal closes a channel at the end of the first line, and keeps that line.
type signal struct {
	line  strings.Builder
	ended bool
	done  chan struct{}
}

func (s *signal) Write(data []byte) (int, error) {
	if s.ended {
		return len(data), nil
	}
	line, _, ended := bytes.Cut(data, []byte("\n"))
	s.line.Write(line[:min(len(line), 64)])
	if ended || s.line.Len() > 64 {
		s.ended = true
		close(s.done)
	}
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
