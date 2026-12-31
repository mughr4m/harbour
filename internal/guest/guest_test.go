// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package guest

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHelpersOfOldBuilds(t *testing.T) {
	base, now := t.TempDir(), time.Now()
	const month = 30 * 24 * time.Hour
	if err := Expire(filepath.Join(base, "missing"), now); err != nil {
		t.Error(err)
	}
	used, err := Install(base)
	if err != nil {
		t.Fatal(err)
	}
	put := func(name string, age time.Duration) string {
		folder := filepath.Join(base, name)
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "harbour-guest"), nil, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(folder, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
		return folder
	}
	old, recent := put("old", month+time.Hour), put("recent", month-time.Hour)
	// The current helper is as old as its build, and each run marks it as used.
	if err := os.Chtimes(used, now.Add(-2*month), now.Add(-2*month)); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(base); err != nil {
		t.Fatal(err)
	}
	if err := Expire(base, now.Add(-month)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("the helper of an old build stayed")
	}
	for _, folder := range []string{used, recent} {
		if _, err := os.Stat(filepath.Join(folder, "harbour-guest")); err != nil {
			t.Error(err)
		}
	}
}
