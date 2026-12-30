// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

// Package schedule reads the times at which something happens again and again,
// such as "every 6h" or "0 2 * * *".
package schedule

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	least    = 5 * time.Minute // For "every". A run takes longer than the time to start it.
	most     = 30 * 24 * time.Hour
	mostDays = 9 * 366 // A 29 February can be eight years away.
)

// Schedule is a list of times without an end.
type Schedule struct {
	text  string
	every time.Duration // Zero for the form with five fields.

	minutes, hours, days, months, weekdays uint64 // One bit for each value.
	anyDay, anyWeekday                     bool
}

func (s *Schedule) String() string { return s.text }

type field struct {
	name        string
	first, last int
	names       []string // Of the values, beginning with the first.
}

var (
	everyPattern = regexp.MustCompile(`^every ([0-9]{1,5}) ?(m|h|d)$`)
	units        = map[string]time.Duration{"m": time.Minute, "h": time.Hour, "d": 24 * time.Hour}
	fields       = []field{
		{"minute", 0, 59, nil},
		{"hour", 0, 23, nil},
		{"day of the month", 1, 31, nil},
		{"month", 1, 12, []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}},
		{"day of the week", 0, 7, []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}},
	}
)

// Parse reads "every" with a length of time, or the five fields of cron: minute,
// hour, day of the month, month and day of the week.
func Parse(text string) (*Schedule, error) {
	parts := strings.Fields(strings.ToLower(text))
	s := &Schedule{text: strings.Join(parts, " ")}
	if len(parts) > 0 && parts[0] == "every" {
		match := everyPattern.FindStringSubmatch(s.text)
		if match == nil {
			return nil, fmt.Errorf("%q is not a schedule. Example: every 6h, with m, h or d for minutes, hours or days", text)
		}
		n, _ := strconv.Atoi(match[1])
		if s.every = time.Duration(n) * units[match[2]]; s.every < least || s.every > most {
			return nil, fmt.Errorf("%q is not possible. The shortest time is 5m and the longest is 30d", text)
		}
		return s, nil
	}
	if len(parts) != len(fields) {
		return nil, fmt.Errorf("%q is not a schedule. Examples: \"every 6h\", or \"0 2 * * *\" for 02:00 every day (minute, hour, day, month, weekday)", text)
	}
	for i, into := range []*uint64{&s.minutes, &s.hours, &s.days, &s.months, &s.weekdays} {
		bits, err := fields[i].parse(parts[i])
		if err != nil {
			return nil, err
		}
		*into = bits
	}
	if s.weekdays&(1<<7) != 0 {
		s.weekdays |= 1 // Sunday is 0 and 7.
	}
	s.anyDay, s.anyWeekday = strings.HasPrefix(parts[2], "*"), strings.HasPrefix(parts[4], "*")
	if s.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Time{}, time.UTC).IsZero() {
		return nil, fmt.Errorf("%q never happens, because no month has that day", text)
	}
	return s, nil
}

// parse reads one field, such as "*", "5", "1-5", "*/15" or "mon,wed".
func (f field) parse(text string) (bits uint64, err error) {
	for part := range strings.SplitSeq(text, ",") {
		values, stepText, stepped := strings.Cut(part, "/")
		from, to, step := f.first, f.last, 1
		if stepped {
			if step, err = strconv.Atoi(stepText); err != nil || step < 1 || step > f.last {
				return 0, fmt.Errorf("%q is not a step for the %s. Example: */15", stepText, f.name)
			}
		}
		if values != "*" {
			low, high, ranged := strings.Cut(values, "-")
			if from, err = f.value(low); err != nil {
				return 0, err
			}
			switch {
			case ranged:
				if to, err = f.value(high); err != nil {
					return 0, err
				}
				if f.names != nil && f.first == 0 && to == 0 {
					to = 7 // "fri-sun" ends on a Sunday.
				}
			case !stepped:
				to = from
			}
			if from > to {
				return 0, fmt.Errorf("%q goes backwards in the %s. Write two parts, such as 22-23,0-5", values, f.name)
			}
		}
		for value := from; value <= to; value += step {
			bits |= 1 << value
		}
	}
	return bits, nil
}

func (f field) value(text string) (int, error) {
	if at := slices.Index(f.names, text); at >= 0 {
		return f.first + at, nil
	}
	value, err := strconv.Atoi(text)
	if err != nil || value < f.first || value > f.last || strings.HasPrefix(text, "+") {
		return 0, fmt.Errorf("%q is not possible as the %s, which goes from %d to %d", text, f.name, f.first, f.last)
	}
	return value, nil
}

// Next is the first time after the given one, or zero if there is none. "every"
// counts from the start. The five fields mean the clock of the zone. If that
// clock jumps over a time, the time is right after the jump. If the clock shows
// it twice, only the first one counts.
func (s *Schedule) Next(after, start time.Time, zone *time.Location) time.Time {
	if s.every > 0 {
		passed := after.Sub(start)
		times := passed / s.every
		if passed < 0 && passed%s.every != 0 {
			times-- // The clock was set back to before the start.
		}
		return start.Add((times + 1) * s.every)
	}
	year, month, day := after.In(zone).Date()
	for i := -1; i < mostDays; i++ {
		date := time.Date(year, month, day+i, 0, 0, 0, 0, time.UTC)
		if !s.on(date) {
			continue
		}
		for hour := range 24 {
			if s.hours&(1<<hour) == 0 || !clock(date, hour, 59, zone).After(after) {
				continue
			}
			for minute := range 60 {
				if s.minutes&(1<<minute) == 0 {
					continue
				}
				if at := clock(date, hour, minute, zone); at.After(after) {
					return at
				}
			}
		}
	}
	return time.Time{}
}

// on reports whether the schedule has times on a date. As in cron, one of the
// two kinds of days is enough if both are limited.
func (s *Schedule) on(date time.Time) bool {
	if s.months&(1<<date.Month()) == 0 {
		return false
	}
	day, weekday := s.days&(1<<date.Day()) != 0, s.weekdays&(1<<date.Weekday()) != 0
	if s.anyDay || s.anyWeekday {
		return day && weekday
	}
	return day || weekday
}

// clock is the moment at which the clock of a zone shows a time.
func clock(date time.Time, hour, minute int, zone *time.Location) time.Time {
	year, month, day := date.Date()
	at := time.Date(year, month, day, hour, minute, 0, 0, zone)
	wanted := time.Date(year, month, day, hour, minute, 0, 0, time.UTC)
	_, offset := at.Zone()
	shown := time.Unix(at.Unix()+int64(offset), 0)
	begin, end := at.ZoneBounds()
	switch {
	case shown.After(wanted): // The clock jumped over it, and this is after the jump.
		return begin
	case shown.Before(wanted):
		return end
	case begin.IsZero():
		return at
	}
	_, before := begin.Add(-time.Second).Zone()
	if first := at.Add(time.Duration(offset-before) * time.Second); before > offset && first.Before(begin) {
		return first
	}
	return at
}

// Local is the time zone that this computer uses now. A program that runs for
// a long time would otherwise keep the zone from its start.
func Local() *time.Location {
	// macOS and Linux name it in this link.
	target, _ := os.Readlink("/etc/localtime")
	if _, name, found := strings.Cut(target, "/zoneinfo/"); found {
		if zone, err := time.LoadLocation(name); err == nil {
			return zone
		}
	}
	return time.Local
}

// Zone finds a time zone by its name. Without one, it is that of this computer.
func Zone(name string) (*time.Location, error) {
	if name == "" {
		return Local(), nil
	}
	zone, err := time.LoadLocation(name)
	if err != nil || name == "Local" {
		return nil, fmt.Errorf("%q is not a time zone. Example: Europe/Berlin", name)
	}
	return zone, nil
}
