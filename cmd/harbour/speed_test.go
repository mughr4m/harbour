// SPDX-FileCopyrightText: 2026 Ahmed Mughram
// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// speeds are projects that each show one part of the time that Harbour adds. The
// budgets are the medians that docs/performance.md allows on its reference Mac.
var speeds = []struct {
	name, steps string
	files       int
	budget      time.Duration
}{
	{"one step", "[{run: 'true'}]", 0, 1300 * time.Millisecond},
	{"five steps", "[{run: 'true'}, {run: 'true'}, {run: 'true'}, {run: 'true'}, {run: 'true'}]", 0, 1800 * time.Millisecond},
	{"long log", "[{run: 'seq 1 300000 | sed \"s/$/ this is a usual line of a build log/\"'}]", 0, 1700 * time.Millisecond},
	{"many files", "[{run: 'true'}]", 5000, 1900 * time.Millisecond},
}

// TestSpeed measures whole runs in real virtual machines with the finished
// programs. HARBOUR_SPEED lists the programs, and with two of them they take
// turns, so that both see the same computer. The lines have the format of Go
// benchmarks, for benchstat. With HARBOUR_SPEED_BUDGET, a median of the last
// program over its budget is a failure.
func TestSpeed(t *testing.T) {
	programs := strings.Fields(os.Getenv("HARBOUR_SPEED"))
	if len(programs) == 0 {
		t.Skip("set HARBOUR_SPEED, or use make speed")
	}
	rounds, err := strconv.Atoi(os.Getenv("HARBOUR_SPEED_ROUNDS"))
	if err != nil {
		rounds = 5
	}
	data, err := os.MkdirTemp("/tmp", "hb-speed-") // The path of a socket must be short.
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(data)
	for _, speed := range speeds {
		folder := t.TempDir()
		recipe := "version: 1\nimage: alpine:3.22\nsteps: " + speed.steps + "\n"
		if err := os.WriteFile(filepath.Join(folder, "harbour.yml"), []byte(recipe), 0o644); err != nil {
			t.Fatal(err)
		}
		for i := range speed.files {
			name := filepath.Join(folder, fmt.Sprint(i%100), fmt.Sprintf("%d.txt", i))
			if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(name, []byte(strings.Repeat(name+"\n", 20)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		times := make([][]time.Duration, len(programs))
		for round := range rounds + 1 {
			for i := range programs {
				at := (i + round) % len(programs)
				run := exec.Command(programs[at], "run", "--plain")
				run.Dir = folder
				run.Env = append(os.Environ(), "HARBOUR_DATA="+data)
				began := time.Now()
				if out, err := run.CombinedOutput(); err != nil {
					t.Fatalf("%s: %v\n%s", programs[at], err, out[max(0, len(out)-2000):])
				}
				if round > 0 { // The first round fills the caches.
					times[at] = append(times[at], time.Since(began))
				}
			}
		}
		for at, all := range times {
			for _, one := range all {
				fmt.Printf("BenchmarkRun/%s/build=%d 1 %d ns/op\n", strings.ReplaceAll(speed.name, " ", "-"), at+1, one.Nanoseconds())
			}
			slices.Sort(all)
			median := all[len(all)/2]
			t.Logf("%-10s build %d: median %s, fastest %s, slowest %s", speed.name, at+1, median.Round(time.Millisecond), all[0].Round(time.Millisecond), all[len(all)-1].Round(time.Millisecond))
			if at == len(times)-1 && median > speed.budget && os.Getenv("HARBOUR_SPEED_BUDGET") != "" {
				t.Errorf("%s: the median of %s is over the budget of %s", speed.name, median.Round(time.Millisecond), speed.budget)
			}
		}
	}
}
