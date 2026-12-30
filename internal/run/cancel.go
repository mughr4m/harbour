// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mughr4m/harbour/internal/logsafe"
)

const (
	cancelFile  = "cancel.json"
	listenEvery = 200 * time.Millisecond
	maxReason   = 500
)

// Request is the wish of someone to end a run.
type Request struct {
	By     string    `json:"by"` // One of the values below.
	Reason string    `json:"reason,omitempty"`
	Time   time.Time `json:"time"`
}

// Where a request can come from.
const (
	ByCommand  = "harbour cancel"
	ByPanel    = "panel"
	ByKeyboard = "Ctrl+C"
	ByTerminal = "closed terminal"
)

// Canceled is the reason to end the context of a run that someone stopped.
func (r Request) Canceled() error {
	text := map[string]string{
		ByCommand: "the run was stopped with harbour cancel", ByPanel: "the run was stopped in the panel",
		ByKeyboard: "the run was stopped with Ctrl+C", ByTerminal: "the run was stopped, because its terminal was closed",
	}[r.By]
	if text == "" {
		text = canceled.reason
	}
	if r.Reason != "" {
		text += ": " + r.Reason
	}
	return &stopped{Canceled, text, &r}
}

// Cancel asks a run to end. Only the first request counts, so it can be
// repeated. The run removes its machine before it ends.
func (o *Overview) Cancel(request Request) error {
	if !locked(o.Folder) {
		return errors.New("the run has already ended")
	}
	request.Time = time.Now().UTC()
	return ask(o.Folder, request)
}

func ask(folder string, request Request) error {
	data, err := json.Marshal(request.plain())
	if err != nil {
		return err
	}
	// The file appears in one step, and a link never replaces an earlier one.
	file, err := os.CreateTemp(folder, ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(append(data, '\n'))
	if closing := file.Close(); err == nil {
		err = closing
	}
	if err != nil {
		return err
	}
	if err := os.Link(file.Name(), filepath.Join(folder, cancelFile)); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// plain keeps only what is safe to show. Every program of the owner can write the
// file of a request.
func (r Request) plain() Request {
	if !slices.Contains([]string{ByCommand, ByPanel, ByKeyboard, ByTerminal}, r.By) {
		r.By = ""
	}
	r.Reason = strings.Join(strings.Fields(logsafe.Plain(logsafe.Clean(strings.ReplaceAll(r.Reason, "\n", " ")))), " ")
	if len(r.Reason) > maxReason {
		r.Reason = strings.ToValidUTF8(r.Reason[:maxReason-4], "") + " ..."
	}
	return r
}

func requested(folder string) *Request {
	request := &Request{}
	if readJSON(filepath.Join(folder, cancelFile), request) != nil {
		return nil
	}
	*request = request.plain()
	return request
}

// listen ends the run when someone asks for it. A run that is stopped in another
// way, such as with Ctrl+C, leaves the same file, so that everyone sees it.
func (r *runner) listen(ctx context.Context, end context.CancelCauseFunc) {
	ticker := time.NewTicker(listenEvery)
	defer ticker.Stop()
	for {
		if request := requested(r.result.Folder); request != nil {
			end(request.Canceled())
			return
		}
		select {
		case <-ctx.Done():
			var outcome *stopped
			if errors.As(context.Cause(ctx), &outcome) && outcome.request != nil {
				_ = ask(r.result.Folder, *outcome.request) // The result says it too.
			}
			return
		case <-ticker.C:
		}
	}
}

// Match lists the runs that go on and whose number starts with this text. They
// are one run, or versions of one. Without a text there must be only one run.
func Match(data, id string) ([]*Overview, error) {
	if id != "" && !idPattern.MatchString(id) {
		return nil, fmt.Errorf("%q is not the number of a run", id)
	}
	active, err := Active(data)
	if err != nil {
		return nil, err
	}
	active = slices.DeleteFunc(active, func(o *Overview) bool { return !strings.HasPrefix(o.ID, id) })
	sets := map[string]bool{}
	for _, o := range active {
		sets[o.ID[:min(len(o.ID), setLength)]] = true
	}
	switch {
	case len(sets) > 1 && id == "":
		return nil, fmt.Errorf("%d runs are active. Name one of them. To see their numbers: harbour status", len(sets))
	case len(sets) > 1 || len(id) > setLength && len(active) > 1:
		return nil, fmt.Errorf("%d active runs start with %s", len(active), id)
	}
	return active, nil
}

// Cancel ends runs and returns when they have ended. A process that does not
// answer is killed if it has no other runs. Its machines are then left for Clean.
func Cancel(ctx context.Context, data string, runs []*Overview, request Request) error {
	return cancelRuns(ctx, data, runs, request, endTime)
}

func cancelRuns(ctx context.Context, data string, runs []*Overview, request Request, patience time.Duration) error {
	for _, o := range runs {
		if err := o.Cancel(request); err != nil && locked(o.Folder) {
			return err
		}
	}
	killed := false
	for began := time.Now(); ; {
		left := slices.DeleteFunc(slices.Clone(runs), func(o *Overview) bool { return !locked(o.Folder) })
		if len(left) == 0 {
			_, err := Recover(data)
			return err
		}
		if time.Since(began) >= patience && !killed {
			active, err := Active(data)
			if err != nil {
				return err
			}
			for _, o := range left {
				if slices.ContainsFunc(active, func(other *Overview) bool {
					return other.Process == o.Process && !slices.ContainsFunc(runs, func(one *Overview) bool { return one.ID == other.ID })
				}) {
					return fmt.Errorf("run %s did not end within %s. To end it by force, cancel all of its versions", o.ID, patience)
				}
			}
			for _, o := range left {
				_ = o.signal(syscall.SIGKILL) // It fails only if the run has just ended.
			}
			killed = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(haltEvery):
		}
	}
}

// Await returns the result of a run when it has ended. The number can be that of
// one version, or the start of a number.
func Await(ctx context.Context, data, id string) (*Result, error) {
	quiet := 0
	for {
		active, err := Match(data, id)
		if err != nil {
			return nil, err
		}
		// The versions of a run appear one after the other.
		if quiet++; len(active) > 0 {
			quiet = 0
		}
		if quiet > 2 {
			if _, err := Recover(data); err != nil {
				return nil, err
			}
			return Find(data, id)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(haltEvery):
		}
	}
}
