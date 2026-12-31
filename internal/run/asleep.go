// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package run

import (
	"errors"
	"time"
)

// cutBySleep returns a problem that sleep can have caused. A machine stands still
// while the computer sleeps, and its connections end, so such a problem says
// nothing about the project. A stop by a person stays what it is.
func (r *runner) cutBySleep(since time.Time, err error) error {
	if err == nil || r.Slept == nil || since.IsZero() || !r.Slept(since) {
		return nil
	}
	var outcome *stopped
	if errors.As(err, &outcome) {
		switch outcome.status {
		case Failed, Broken, Exceeded:
		default:
			return nil
		}
	}
	return err
}

// asleep gives a run its own outcome if the computer slept while it was active.
func (r *runner) asleep(err error) error {
	if r.turn.IsZero() || r.Slept == nil || !r.Slept(r.turn) {
		return err
	}
	r.result.Slept = true
	r.log.say("", "The computer went to sleep during this run.")
	var outcome *stopped
	if errors.As(err, &outcome) {
		// A step that failed before the computer slept has found a real mistake.
		return err
	}
	if cut := r.cutBySleep(r.turn, err); cut != nil {
		return stop(Interrupted, "the computer went to sleep during the run, and the run could not go on: %v", cut)
	}
	return err
}
