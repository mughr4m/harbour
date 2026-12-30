// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package schedule

import (
	"strings"
	"testing"
	"time"
)

func parse(t *testing.T, text string) *Schedule {
	t.Helper()
	s, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	found, err := Zone(name)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestNext(t *testing.T) {
	for _, test := range []struct{ schedule, zone, after, want string }{
		{"0 2 * * *", "UTC", "2026-12-30T01:59:59Z", "2026-12-30T02:00:00Z 2026-12-31T02:00:00Z"},
		{"0 2 * * *", "UTC", "2026-12-30T02:00:00Z", "2026-12-31T02:00:00Z"},
		{"0 2 * * *", "Asia/Riyadh", "2026-12-30T01:00:00Z", "2026-12-30T23:00:00Z"},
		{"*/20 22-23,0 * * *", "UTC", "2026-12-30T23:30:00Z", "2026-12-30T23:40:00Z 2026-12-31T00:00:00Z"},
		{"30 9 * * MON-fri", "UTC", "2026-12-31T10:00:00Z", "2027-01-01T09:30:00Z 2027-01-04T09:30:00Z"},
		{"0 0 * * fri-sun", "UTC", "2026-12-31T10:00:00Z", "2027-01-01T00:00:00Z 2027-01-02T00:00:00Z 2027-01-03T00:00:00Z 2027-01-08T00:00:00Z"},
		{"0 0 * * 7", "UTC", "2026-12-31T10:00:00Z", "2027-01-03T00:00:00Z"},
		{"0 0 29 2 *", "UTC", "2096-03-01T00:00:00Z", "2104-02-29T00:00:00Z"}, // 2100 has none.
		{"0 0 13 * fri", "UTC", "2026-12-30T00:00:00Z", "2027-01-01T00:00:00Z 2027-01-08T00:00:00Z 2027-01-13T00:00:00Z"},
		{"0 0 */2 * fri", "UTC", "2026-12-30T00:00:00Z", "2027-01-01T00:00:00Z 2027-01-15T00:00:00Z"},
		{"5/20 0 1 jan *", "UTC", "2026-12-30T00:00:00Z", "2027-01-01T00:05:00Z 2027-01-01T00:25:00Z"},

		// In New York the clock jumps from 02:00 to 03:00, and later back from 02:00 to 01:00.
		{"30 2 * * *", "America/New_York", "2027-03-14T00:00:00-05:00", "2027-03-14T07:00:00Z 2027-03-15T06:30:00Z"},
		{"0,30 2 * * *", "America/New_York", "2027-03-14T00:00:00-05:00", "2027-03-14T07:00:00Z 2027-03-15T06:00:00Z"},
		{"30 1 * * *", "America/New_York", "2027-11-07T00:00:00-04:00", "2027-11-07T05:30:00Z 2027-11-08T06:30:00Z"},
		{"30 1 * * *", "America/New_York", "2027-11-07T06:10:00Z", "2027-11-08T06:30:00Z"},    // Between the two.
		{"0 0 * * *", "America/Havana", "2026-03-07T12:00:00-05:00", "2026-03-08T05:00:00Z"},  // Midnight does not exist.
		{"15 2 * * *", "Australia/Lord_Howe", "2027-10-02T12:00:00Z", "2027-10-02T15:30:00Z"}, // A jump of 30 minutes.
	} {
		at, err := time.Parse(time.RFC3339, test.after)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range strings.Fields(test.want) {
			at = parse(t, test.schedule).Next(at, time.Time{}, zone(t, test.zone))
			if got := at.UTC().Format(time.RFC3339); got != want {
				t.Errorf("%s in %s after %s: %s, want %s", test.schedule, test.zone, test.after, got, want)
				break
			}
		}
	}
}

// Every time that a clock shows must be found, in order, for all days of a year.
func TestNextAgainstAClock(t *testing.T) {
	for _, name := range []string{"America/New_York", "Europe/Berlin", "Australia/Lord_Howe", "Asia/Riyadh"} {
		where := zone(t, name)
		s := parse(t, "10,40 1-3 * * *")
		begin := time.Date(2027, 1, 1, 0, 0, 0, 0, where)
		var want []time.Time
		seen := map[string]bool{}
		for at := begin; at.Year() == 2027; at = at.Add(time.Minute) {
			if shown := at.Format("01-02 15:04"); at.Hour() >= 1 && at.Hour() <= 3 && at.Minute()%30 == 10 && !seen[shown] {
				seen[shown] = true
				want = append(want, at)
			}
		}
		at, extra := begin, 0
		for _, one := range want {
			for at = s.Next(at, time.Time{}, where); at.Before(one); at = s.Next(at, time.Time{}, where) {
				extra++ // The time right after a jump.
			}
			if !at.Equal(one) {
				t.Fatalf("%s: %s, want %s", name, at, one)
			}
		}
		if jump := 3*2*365 - len(want); extra > 1 || (extra == 1) != (jump > 0) {
			t.Errorf("%s: %d times after a jump, and %d that the clock never showed", name, extra, jump)
		}
	}
}

func TestEvery(t *testing.T) {
	s := parse(t, " Every  6h ")
	if s.String() != "every 6h" {
		t.Error(s)
	}
	start := time.Date(2027, 3, 13, 22, 0, 0, 0, zone(t, "America/New_York"))
	for after, want := range map[time.Duration]time.Duration{
		-time.Hour: 0, -6 * time.Hour: 0, -7 * time.Hour: -6 * time.Hour, 0: 6 * time.Hour, 6*time.Hour - 1: 6 * time.Hour, 6 * time.Hour: 12 * time.Hour, 100 * time.Hour: 102 * time.Hour,
	} {
		if got := s.Next(start.Add(after), start, time.UTC); !got.Equal(start.Add(want)) {
			t.Errorf("after %s: %s", after, got.Sub(start))
		}
	}
}

func TestMistakes(t *testing.T) {
	for text, want := range map[string]string{
		"":                 "not a schedule",
		"daily":            "not a schedule",
		"* * * *":          "not a schedule",
		"* * * * * *":      "not a schedule",
		"every 6":          "not a schedule",
		"every -6h":        "not a schedule",
		"every 1m":         "shortest",
		"every 0h":         "shortest",
		"every 99999d":     "longest",
		"60 * * * *":       "minute",
		"* 24 * * *":       "hour",
		"* * 0 * *":        "day of the month",
		"* * * 13 *":       "month",
		"* * * * 8":        "day of the week",
		"* * * mon *":      "month",
		"*/0 * * * *":      "step",
		"*/x * * * *":      "step",
		"1- * * * *":       "minute",
		"1,,2 * * * *":     "minute",
		"+1 * * * *":       "minute",
		"* 22-5 * * *":     "backwards",
		"0 0 31 2,4 *":     "never happens",
		"0 0 30 feb *":     "never happens",
		"1/99999999 * * *": "not a schedule",
	} {
		if s, err := Parse(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v %v", text, s, err)
		}
	}
	for _, name := range []string{"Local", "Mars/Base", "../../etc/passwd"} {
		if _, err := Zone(name); err == nil {
			t.Errorf("the zone %q exists", name)
		}
	}
	if Local().String() == "" {
		t.Error("this computer has no time zone")
	}
}

func FuzzParse(f *testing.F) {
	f.Add("*/15 9-17 * * mon-fri")
	f.Add("every 6h")
	f.Fuzz(func(t *testing.T, text string) {
		s, err := Parse(text)
		if err != nil {
			return
		}
		at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
		if next := s.Next(at, at, time.UTC); !next.After(at) {
			t.Errorf("%q: %s", text, next)
		}
		if again, err := Parse(s.String()); err != nil || again.String() != s.String() {
			t.Errorf("%q becomes %q: %v", text, s, err)
		}
	})
}
