<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/readme/logo-dark.svg">
    <img src="assets/readme/logo-light.svg" alt="Harbour, Continuous Integration &amp; Delivery" width="300">
  </picture>
</h1>

<p align="center">A CI/CD server for your own computer. Each run gets its own throwaway virtual machine.</p>

<p align="center">
  <a href="https://github.com/mughr4m/harbour/actions/workflows/checks.yml"><img src="https://img.shields.io/github/actions/workflow/status/mughr4m/harbour/checks.yml?branch=main&amp;label=checks" alt="Status of the checks on main"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-GPL--3.0--only-466EFF" alt="License: GPL-3.0-only"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/mughr4m/harbour?label=go&amp;color=466EFF" alt="Go version from go.mod"></a>
  <a href="#getting-started"><img src="https://img.shields.io/badge/macOS-26%2B%20on%20Apple%20silicon-466EFF" alt="Runs on macOS 26 or later with Apple silicon"></a>
</p>

> [!NOTE]
> Harbour is at an early stage. You can run a project and follow it in the live panel, and there is no release yet. The plans below may change.

## Overview

CI/CD tools test code whenever it changes and publish the versions that pass. Most hosted services see code only after it has been pushed, and a script written for one project rarely works for the next. Harbour is being built to test code before it is committed, on hardware you already own, with one small file per project that lists the steps.

People and AI agents will be able to send it code at any time, and it will deploy only the versions that pass your rules.

## Getting started

You need a Mac with Apple silicon and macOS 26 or later (tested on macOS 27), [Go](https://go.dev/) 1.27, and Apple's [container](https://github.com/apple/container) program, which runs the virtual machines.

```sh
brew install go container
git clone https://github.com/mughr4m/harbour.git
cd harbour
make
./bin/harbour init path/to/your/project
./bin/harbour run path/to/your/project
```

`harbour init` [drafts a recipe](docs/recipe.md#drafting-a-recipe) for projects with Go, Python or Node.js, and a starter for all others. It writes the file `harbour.yml`, which is described [below](#recipe-example) and which you can also write yourself. `harbour run` does the following:

1. It copies the project with its uncommitted changes, or [the staged changes, a commit, a branch or a tag](docs/runs.md#what-a-run-tests). Files that Git ignores stay behind, and so do files whose names look like secrets, such as `.env`. If a value from such a file appears in the output, the log shows [`[hidden]`](docs/runs.md#secret-values-in-the-log) in its place.
2. It starts a new Linux virtual machine without a network card and runs the steps in order, or at the same time where the recipe allows it. After a step fails, no other step starts.
3. It lists the sites that each step reached, with the amount of data, and those that a step tried to reach without being allowed to.
4. It reads the test reports that the recipe names, and lists the failed tests with their messages.
5. It saves the log, the result and the files that the recipe keeps, and removes the machine.

A recipe can name [several tools](docs/recipe.md#several-tools), such as Python and Node.js, and several versions of each. Harbour then does all of this once for each combination of versions, and `harbour run --only 3.13` tests one of them. `harbour run --failed` repeats those that did not pass.

`harbour lock` [fixes the images](docs/recipe.md#fixed-images) of a recipe by their checksums, so that every run uses the same tools.

`harbour fetch` downloads what a recipe needs, and `harbour run --offline` then [opens no connection](docs/runs.md#runs-without-a-connection).

A step can depend on [a condition](docs/recipe.md#steps-with-a-condition), so that slow tests run only after a change of their files. `harbour run --step Test` runs one step and those that it needs.

The computer [stays awake](docs/runs.md#sleep-of-the-computer) while a run is active, and its display can turn off. `harbour awake off` changes that.

In a terminal, `harbour run` shows all of this live. When a program reads the output, or with `--plain`, it prints lines.

A step can hand [small values](docs/recipe.md#outputs), such as a version number, to later steps.

A recipe can take steps from [parts](docs/recipe.md#parts), which are files in the project or in a public Git repository. `harbour run` downloads such a part once. `harbour parts` does this without a run, and shows what each part needs. This repository has [maintained parts](docs/parts.md) for Node.js, Python, Go and browser tests.

`harbour check` reads a recipe without running it. `harbour show` prints a finished run again, and `harbour files` lists or copies its files. They [expire after 30 days](docs/recipe.md#kept-files), unless they are pinned. `harbour wait` waits for a run and ends with its exit code, and `harbour cancel` stops a run and removes its virtual machine. [States of a run](docs/runs.md) describes both and lists what can become of a run. These commands have a `--json` option for scripts, with a [JSON Schema](docs/runs.md#json-output), and `harbour help` lists the exit codes.

## Live panel

`harbour` without a command opens the same panel for all runs on the computer. It looks like the setup utility of a BIOS.

![The live panel in blue. The Runs menu lists four projects with their state and time. The project shop is chosen, and its steps are listed below: three passed, Build is running and Package is pending. The help on the right shows 62%, about 59 seconds left, the machine and the image. The bottom lines name the keys.](assets/readme/panel.png)

There are six menus. Runs lists the projects, with a line for each version, and Steps, Output, Tests and Files show the details of the chosen run. Control lists every action with its key.

| Key | What it does |
|:--|:--|
| `←` `→`, or `1` to `6` | Go to another menu |
| `↑` `↓` | Choose an item. The help on the right describes it |
| `Enter`, `Esc` | Open the item, go back |
| `-`, `+` | Show an older or a newer run of the project |
| `R`, `S` | Run the project again, stop the run. Both apply to all versions of the project |
| `O` | Run only the chosen version, if the project has several |
| `N` | Run the project in the folder where the panel was opened |
| `C` | Copy the files that the run kept to the Downloads folder |
| `V` | Change the colors: blue, gray, or those of the terminal |
| `?`, `Q` | Show all keys, exit |

A run is a process of its own, so it goes on when the panel or the terminal is closed. The time left is an estimate from the last run of the same project that passed. After `harbour run`, the panel closes 10 seconds after the run ends, unless a key was pressed.

The panel fits a window of 80 columns, works without a mouse, and shows a sign or a word beside each color. It leaves out colors when the `NO_COLOR` variable is set.

## Background service

`harbour start` sets up a small service on your Mac. It starts when you sign in and needs no administrator rights. The command lists every file and setting that it added, and `harbour stop` removes them again. The first time, macOS may tell you that a background item was added.

The service starts runs on a [schedule](#schedules). It also cleans up after a crash. If the process of a run ends early, the service notices it within seconds, removes the virtual machine and saves a result with the status `interrupted`. That result shows which steps had passed. `harbour run` and the panel work without the service, and then the next run does this cleanup.

- `harbour status` shows whether the service is running, which runs are active and why others wait.
- `harbour stop` also ends all runs. Each has one minute to finish, or the time that you set with `--wait`, such as `--wait 10m`. After that it is stopped, its virtual machine is removed, and its result says `interrupted`. A run that is still waiting ends at once.
- macOS starts the service again if it fails. After 5 starts within 10 minutes it stays stopped until the next sign-in or `harbour start`, and `harbour status` shows the reason.
- The service uses a copy of the program. After an update, `harbour start` replaces the copy.

The service opens no network port and no socket, and it keeps no virtual machine running while it is idle. It should then use less than 20 MB of memory and almost no processor time. On a MacBook Air with an M2 it used 6 MB.

Any program that runs under your account can start and stop Harbour and change its triggers, including an AI agent.

## Queue and resource limits

Several runs can go on at the same time. A run that does not fit beside the others waits, and `harbour status` and the panel show the reason:

- All runs together use at most half of the computer's memory.
- Each run needs free disk space for its own `disk` limit, and 2 GB must be left over. Space that other runs may still fill does not count as free.
- While macOS reports that memory is critically low, no further run starts beside an active one.

The run that was started first goes first, even if a later one would fit now. If the disk is too full for a run while no other run is active, Harbour refuses it with exit code 3.

When less than 1 GB is left during a run, for example because another program filled the disk, Harbour ends the run with the status `error`. This leaves enough space to save its result.

## Schedules

A trigger tells the background service when to test a project. This one runs every night at 02:00:

```sh
harbour trigger add --schedule "0 2 * * *" ~/code/shop
```

The times are `every 6h` (with `m`, `h` or `d`), or the five fields of cron: minute, hour, day of the month, month and weekday. They follow the clock of your Mac, unless you name a time zone with `--zone Europe/Berlin`.

- Each run tests the files that are in the folder at that moment, including uncommitted changes. It has the same limits and sites as a run that you start yourself.
- Harbour does not wake the Mac. If times pass while it sleeps or is off, one run makes up for all of them afterwards. With `--missed skip` they are left out.
- A run that does not fit beside the others [waits](#queue-and-resource-limits). If the last run of the same trigger is still active, the new one is skipped. A trigger starts at most 4 runs in an hour, or the number after `--most`.
- `harbour trigger` lists the triggers with their next time and last result. `harbour trigger test` shows more of the next times, and `harbour trigger log` shows every start and every skipped time with the reason.
- `harbour trigger pause` stops all automatic starts until `harbour trigger resume`. Runs that you start yourself still work.
- When clocks change, a time that does not exist runs right after the change, and a time that occurs twice runs once.

macOS protects some folders, such as Desktop, Documents and Downloads. The service reads a project once when you add a trigger, so macOS asks for permission while you are there. It may ask again after an update of Harbour. Until you answer, the trigger starts nothing.

A recipe can suggest a schedule, but only `harbour trigger add` makes it active. See [the recipe format](docs/recipe.md#suggested-schedule).

## Isolation and limits

These rules apply today:

- Every run uses a new Linux virtual machine, which is destroyed when the run ends.
- The internet is off, except for the sites that a step names in the recipe.
- Every run has limits on processors, memory, disk, log size and time.
- Harbour never stops to ask. A run that wants more than half of the computer's memory, or more processors than it has, does not start.
- Harbour contains no telemetry and needs no account. `harbour connections` [lists every site](docs/runs.md#sites-that-harbour-contacts) that it can contact. `harbour export` [copies all data](docs/runs.md#export-of-all-data) in open formats.

## Planned design

Nothing in this list works yet:

- You will set the total limit for all runs yourself, and choose which runs go first.
- Harbour will deploy builds that passed. Deployment keys will never enter a machine that runs tests.
- AI agents will have their own identities and permissions.
- A local dashboard will show live runs, logs and statistics, and let you cancel and rerun. Everything will still be possible from the terminal.
- `harbour scan` will look for leaked keys and unsafe packages, and later for risky code. Harbour will also suggest package updates and test each one. The scans will work without sending the code or its package names anywhere.
- Approval rules, with proof that a person agreed, are planned for after the first stable release.
- An option to run a trusted project without a virtual machine is planned for later. It will be off by default and marked as unsafe.

Harbour is meant for one owner, their AI agents and their own repositories. Support for a small team may follow later. macOS on Apple silicon comes first, followed by Windows and Linux. Harbour will not host the projects it deploys.

Harbour will import GitHub Actions files as a draft recipe. It will not run them directly.

## Roadmap

Each stage is a [milestone](https://github.com/mughr4m/harbour/milestones), and each planned feature is an issue. The checkboxes in an issue show what already works. There are no dates.

Harbour is in stage 3. The open decisions of stages 1 and 2 are made when the code needs them, and each one is recorded in [`docs/decisions`](docs/decisions). Until the engines are compared, Harbour uses Apple's container program.

| Stage | Goal |
|---|---|
| [1. Agree on the plan](https://github.com/mughr4m/harbour/milestone/1) | Record the main design decisions |
| [2. VM engine trial](https://github.com/mughr4m/harbour/milestone/2) | Measure the candidate engines and choose one |
| [3. First useful version](https://github.com/mughr4m/harbour/milestone/3) | Test uncommitted code with one command, released as 0.1.0 |
| [4. The local hub](https://github.com/mughr4m/harbour/milestone/4) | Add your own limits, priorities, profiles, more triggers, a cache and the first scans |
| [5. Fast fixes](https://github.com/mughr4m/harbour/milestone/5) | Continue, inspect, compare and explain failed runs, find risky code and test package updates |
| [6. Agents and records](https://github.com/mughr4m/harbour/milestone/6) | Add agent identities, permissions and signed records |
| [7. GitHub and deployment](https://github.com/mughr4m/harbour/milestone/7) | Post results to GitHub and deploy approved builds |
| [8. Dashboard](https://github.com/mughr4m/harbour/milestone/8) | Follow and control runs in the browser |
| [9. Windows and Linux](https://github.com/mughr4m/harbour/milestone/9) | Support both as host systems |
| [10. Several computers](https://github.com/mughr4m/harbour/milestone/10) | Share the queue with a second trusted computer |

Ideas without a planned stage are in [Later](https://github.com/mughr4m/harbour/milestone/11).

## Recipe example

Each project carries a `harbour.yml` file in its root folder. [The recipe format](docs/recipe.md) lists every key. It may still change before the first release. Editors can complete and check the file with a [JSON Schema](docs/recipe.md#editor-support).

```yaml
version: 1
tools:
  python: "3.13"
steps:
  - name: Install
    network: [pypi.org, files.pythonhosted.org]
    run: pip install -e '.[dev]'
  - name: Test
    run: pytest --junitxml=junit.xml
    reports: [junit.xml]
```

## Contributing

Anyone can [open an issue](https://github.com/mughr4m/harbour/issues) or [start a discussion](https://github.com/mughr4m/harbour/discussions). Comments on the [design issues](https://github.com/mughr4m/harbour/issues?q=is%3Aissue+is%3Aopen+label%3Adesign) are especially useful now, while the code is new. Code changes are by invitation, as explained in [CONTRIBUTING.md](CONTRIBUTING.md). Every change follows the [performance rules](docs/performance.md), which set budgets for the time that Harbour adds to a run.

Report security problems privately by following [SECURITY.md](SECURITY.md).

## License

Copyright (C) 2026 Ahmed Mughram.

Harbour is free and will always be free. There is one edition, with no payment, account or usage counters.

It is free software under the [GNU General Public License, version 3 only](LICENSE). It comes with no warranty, and the author is not liable for damage caused by using it, to the extent the law allows. [NOTICE.md](NOTICE.md) has the details.
