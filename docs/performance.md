# Performance

## Budgets

The times are medians on the reference computer, a MacBook Air with an M2 chip and 16 GB of memory, with the image already downloaded. `make speed BUDGET=1` checks the first four before each release.

| What | Budget |
|:--|:--|
| A run with one step that does nothing | 1.3 s |
| A run with five such steps, one after another | 1.8 s |
| A step that prints 300,000 lines | 1.7 s for the whole run |
| A project with 5,000 files | 1.9 s for the whole run |
| A command that only reads saved data, such as `harbour status` | 0.1 s |
| The panel, from a key to the change on the screen | 0.1 s |

About 0.8 s of each run is the engine, which creates, starts and deletes the virtual machine. Harbour cannot shorten this part, so the budgets mostly limit the rest.

The last two values follow the usual limits for response times, in which 0.1 s feels immediate and 1 s does not interrupt a thought ([Nielsen Norman Group](https://www.nngroup.com/articles/response-times-3-important-limits/)). They are targets from experience, without a published experiment.

## Rules for every change

1. Safety comes first. A change never gets faster by leaving out a check, sharing a machine between runs, reusing a process that a step could have reached, or skipping a write that protects a result.
2. Measure before and after. A pull request that claims to be faster shows the numbers from `make speed OLD=main`, and says what else was running.
3. Look for work to remove before making it faster. The order is: leave it out, do it once, do it at the same time as something else, and only then improve the code.
4. Work that does not depend on other work overlaps with it. The project is copied while the machine starts, for example.
5. Each command in the machine is a new process of the engine and costs about 50 ms. `TestCost` holds their exact number for several recipes, and it is a required check. A change that needs a higher number explains it in the pull request.
6. Nothing waits for a fixed time. Code waits for an event. If it has to look again and again, it starts with a short pause and doubles it up to a limit.
7. Memory has a limit that does not depend on the size of the project, the log or the list of runs.
8. Files are read through `internal/nearby` when there can be many, and written through a buffer.
9. A write waits for the disk only if the data must survive a loss of power. Results do. The state of an active run does not.
10. While nothing happens, the panel and the background service do no more than look at the clock and the list of runs. A new timer needs a reason.
11. A test never sleeps to make something true. It waits for the event, or uses `testing/synctest`. It checks a count of work where one exists, because a time limit fails on a busy computer and can still miss a real change.
12. A regression is a bug. If a change makes a run slower, it is corrected or reverted before the next release, unless the pull request gave the reason and the maintainer accepted it.

## How to measure

| Command | What it does |
|:--|:--|
| `make test` | Runs the tests that count work, such as `TestCost` and `TestLineCost`. They give the same answer on every computer |
| `make speed` | Measures whole runs in real virtual machines, on a Mac |
| `make speed OLD=main` | Builds another commit too, and lets both programs take turns |
| `make speed BUDGET=1` | Fails if a median is over its budget |
| `go test ./internal/source ./internal/logsafe -bench .` | Measures the copy of a project and the processing of the output |

Close other programs, connect the charger and let the computer cool down first. `ROUNDS=10` or more is needed to compare small differences with [benchstat](https://pkg.go.dev/golang.org/x/perf/cmd/benchstat), which reads the lines that start with `Benchmark`. Choose the number before the first run, because repeating a measurement until it shows a difference finds differences that are not there.

## Why the checks count work

Times on shared computers vary, so a strict limit on time either fails without a reason or misses real changes. [MongoDB](https://arxiv.org/abs/2003.00584) found that up to 99% of the alerts from fixed limits were false. [SQLite](https://sqlite.org/cpu.html) counts processor cycles for the same reason, since they repeat almost exactly.

Most of the time in Harbour goes to processes, files and machines, which cycles do not show. Its required checks therefore count those. They cannot see that a single piece of work became slower, so `make speed` compares two builds that take turns, as [Go](https://go.dev/wiki/PerformanceMonitoring) does with its own releases. Rule 12 follows [Chromium](https://chromium.googlesource.com/chromium/src/+/main/docs/benchmark_performance_regressions.md), where a regression that nobody resolves is reverted.

## Known limits

- The engine starts machines one after another, so several versions of a project begin with a delay of about 0.7 s each.
- In about 2 of 100 runs, the engine waits 3 seconds before it deletes a machine.
- macOS takes most of the time in the copy of a project with many small files, and an antivirus program adds to it. More than four readers were not faster.
- A tool from another image is sent into the machine for every run, which takes about half a second for 200 MB.
