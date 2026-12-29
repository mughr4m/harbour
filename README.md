<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/readme/logo-dark.svg">
    <img src="assets/readme/logo-light.svg" alt="Harbour" width="318">
  </picture>
</h1>

Harbour is a CI/CD server that runs on your own computer. People and AI agents will be able to send it code at any time. It will test that code in throwaway virtual machines and deploy only the versions that pass your rules.

> [!NOTE]
> Harbour is at an early stage. You can run a project and follow it in the live panel, and there is no release yet. The plans below may change.

## What it is for

CI/CD tools test code whenever it changes and publish the versions that pass. Most hosted services see code only after it has been pushed, and a script written for one project rarely works for the next. Harbour is being built to test code before it is committed, on hardware you already own, with one small file per project that lists the steps.

## Try it

You need a Mac with Apple silicon and macOS 26 or later (tested on macOS 27), [Go](https://go.dev/) 1.27, and Apple's [container](https://github.com/apple/container) program, which runs the virtual machines.

```sh
brew install go container
git clone https://github.com/mughr4m/harbour.git
cd harbour
make
./bin/harbour run path/to/your/project
```

The project needs a `harbour.yml` file, which is described [below](#a-recipe). `harbour run` does the following:

1. It copies the project with its uncommitted changes. Files that Git ignores stay behind, and so do files whose names look like secrets, such as `.env`.
2. It starts a new Linux virtual machine without a network card and runs the steps in order. It stops at the first step that fails.
3. It lists the sites that a step tried to reach without being allowed to.
4. It reads the test reports that the recipe names, and lists the failed tests with their messages.
5. It saves the log, the result and the files that the recipe keeps, and removes the machine.

In a terminal, `harbour run` shows all of this live. When a program reads the output, or with `--plain`, it prints lines.

`harbour check` reads a recipe without running it. `harbour show` prints a finished run again, and `harbour files` lists or copies its files. These commands have a `--json` option for scripts, and `harbour help` lists the exit codes.

## The live panel

`harbour` without a command opens the same panel for all runs on the computer.

```text
 harbour   1 running, 2 ended
╭─ Runs ─────────────────╮╭─ shop ────────────────────────────── started 13:49:32 ─╮
│ › ⠋ shop          2.8s ││ ━━━━━━━━━━━━━───────────────────  41%  about 5.4s left │
│   ✓ shop           now ││                                                        │
│   ✓ website        now ││   ✓ Prepare                                       0.8s │
│                        ││   ✓ Test                              47 passed   0.4s │
│                        ││ › ⠋ Build                                         1.5s │
│                        ││   ○ Package                                            │
│                        │╰────────────────────────────────────────────────────────╯
│                        │╭─ Output of Build ─────────────────────────────── live ─╮
│                        ││ │ compiled src/cart.js                                 │
│                        ││ │ compiled src/catalog.js                              │
│                        ││ │ compiled src/checkout.js                             │
│                        ││ │ compiled src/customers.js                            │
│                        ││ │ compiled src/invoices.js                             │
│                        ││                                                        │
│                        ││                                                        │
╰────────────────────────╯╰────────────────────────────────────────────────────────╯
 Output   Tests   Stop   Quit
 ↑↓ move   tab next pane   ←→ menu   enter choose   q quit
```

The arrow keys move through the runs, steps and output, and Tab goes to the next pane. The left and right arrows choose an entry in the menu at the bottom, and Enter starts it. The menu can show the failed tests, copy the files that a run kept to the Downloads folder, stop a run and start it again. The underlined letter of an entry is its shortcut.

A run is a process of its own, so it goes on when the panel or the terminal is closed. The time left is an estimate from the last run of the same project that passed. After `harbour run`, the panel closes 10 seconds after the run ends, unless a key was pressed.

The panel fits a window of 80 columns, works without a mouse, and shows a sign or a word beside each color. It leaves out colors when the `NO_COLOR` variable is set.

## Planned design

- Every run uses new Linux virtual machines, which are destroyed when it ends. An option to run a trusted project without one is planned for later. It will be off by default and marked as unsafe.
- The internet is off during a run, except for the sites that a step names in the recipe.
- Deployment keys never enter a machine that runs tests.
- Every run has limits on CPU, memory, disk, log size and time.
- Several projects can run in parallel within a total limit that you set. Other work waits in a queue.
- AI agents will have their own identities and permissions.
- The first versions have no approval system and never stop to ask. A run that wants more than your limits does not start. Approval rules, with proof that a person agreed, are planned for after the first stable release.
- Everything can be done from the terminal. A local dashboard will show live runs, logs and statistics, and let you cancel and rerun.
- Harbour will contain no telemetry and will not need an account.

Harbour is meant for one owner, their AI agents and their own repositories. Support for a small team may follow later. macOS on Apple silicon comes first, followed by Windows and Linux. Harbour will not host the projects it deploys.

Harbour will import GitHub Actions files as a draft recipe. It will not run them directly.

## Roadmap

Each stage is a [milestone](https://github.com/mughr4m/harbour/milestones), and each planned feature is an issue. There are no dates.

| Stage | Goal |
|---|---|
| [1. Agree on the plan](https://github.com/mughr4m/harbour/milestone/1) | Record the main design decisions |
| [2. VM engine trial](https://github.com/mughr4m/harbour/milestone/2) | Measure the candidate engines and choose one |
| [3. First useful version](https://github.com/mughr4m/harbour/milestone/3) | Test uncommitted code with one command, released as 0.1.0 |
| [4. The local hub](https://github.com/mughr4m/harbour/milestone/4) | Add parallel runs, a queue, profiles, triggers and a cache |
| [5. Fast fixes](https://github.com/mughr4m/harbour/milestone/5) | Continue, inspect, compare and explain failed runs |
| [6. Agents and records](https://github.com/mughr4m/harbour/milestone/6) | Add agent identities, permissions and signed records |
| [7. GitHub and deployment](https://github.com/mughr4m/harbour/milestone/7) | Post results to GitHub and deploy approved builds |
| [8. Dashboard](https://github.com/mughr4m/harbour/milestone/8) | Follow and control runs in the browser |
| [9. Windows and Linux](https://github.com/mughr4m/harbour/milestone/9) | Support both as host systems |
| [10. Several computers](https://github.com/mughr4m/harbour/milestone/10) | Share the queue with a second trusted computer |

Ideas without a planned stage are in [Later](https://github.com/mughr4m/harbour/milestone/11).

## A recipe

Each project carries a `harbour.yml` file in its root folder. [The recipe format](docs/recipe.md) lists every key. It may still change before the first release.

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

## Take part

Anyone can [open an issue](https://github.com/mughr4m/harbour/issues) or [start a discussion](https://github.com/mughr4m/harbour/discussions). Comments on the [design issues](https://github.com/mughr4m/harbour/issues?q=is%3Aissue+is%3Aopen+label%3Adesign) are especially useful now, while the code is new. Code changes are by invitation, as explained in [CONTRIBUTING.md](CONTRIBUTING.md).

Report security problems privately by following [SECURITY.md](SECURITY.md).

## License

Copyright (C) 2026 Ahmed Mughram.

Harbour is free software under the [GNU General Public License, version 3 only](LICENSE). It comes with no warranty, and the author is not liable for damage caused by using it, to the extent the law allows. [NOTICE.md](NOTICE.md) has the details.
