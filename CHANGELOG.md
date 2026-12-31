# Changelog

This file lists the changes that users will notice. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `harbour run` tests a project, with its uncommitted changes, in a new virtual machine on a Mac with Apple silicon. The machine has no network, except for the sites that a step names, and is removed after the run
- `harbour init` drafts a recipe from the files of a project, for Go, Python and Node.js. `harbour run` offers the same draft if a project has no recipe
- `harbour connections` lists every site that Harbour can contact and why, and with `--runs` the sites that saved runs reached
- `harbour export` copies all runs, logs, kept files, schedules and settings into a folder, in formats that need no Harbour
- `harbour run --offline` opens no connection and lists missing images and parts before it starts. `harbour fetch` downloads them in advance
- `harbour lock` writes the checksum of each image into `harbour.lock`. Later runs use exactly this content, until the command runs again. An image with other content is refused, and so is one without support for the processor of the computer
- The result names the exact version of each tool, the processor type, a checksum of the whole environment and what is not fixed
- Steps use UTC and `C.UTF-8`, unless the image or the recipe sets something else
- The computer does not go to sleep on its own while a run is active. `harbour awake off` turns this off. A run that does not pass because the computer slept anyway ends as `interrupted`
- `harbour run --staged` tests only the staged changes, and `harbour run --commit` tests a commit, a branch or a tag, with the recipe from the same place
- The result lists the sites that each step reached, with the number of connections and the data sent and received
- A step whose network access stops ends with the status `error`, separate from a failed test
- Values from files that look like secrets, such as `.env`, are replaced with `[hidden]` in the live output, the saved log and the test results
- The log warns about file names that differ only in letter case, and about files that a sparse checkout leaves out
- A step can keep files, which `harbour files` lists and copies. It can also name test reports, and Harbour then lists the failed tests
- Kept files expire 30 days after the start of their run. `harbour files --pin` protects a file and its run, `--unpin` ends this, and `--delete` removes files at once
- Steps that do not depend on each other can run at the same time. A step names the steps it waits for with `needs`
- Maintained [parts](docs/parts.md) for Node.js, Python, Go and browser tests with Playwright
- A step can hand small values to later steps with `outputs`, also from a shared part. A later step gets them as variables, and Harbour never puts them into a command
- A step with `if` runs only after a change of its files, or on some branches. The result shows a step that was left out, with the reason. `harbour run --all` runs every step
- `harbour run --step` runs one step and those that it needs, and marks the result as partial
- A recipe can name several tools, such as Python and Node.js. Harbour puts them into one machine, from the official image of each tool
- A recipe can list several versions of a tool, several images or several values of a variable. Harbour runs all steps once for each combination, in separate machines, and `exclude` leaves combinations out. `harbour run --only` runs one version
- `fail_fast: true` in a recipe with several versions starts no other version after one has failed
- `harbour run --failed` runs only the versions that did not pass the last time, and names the runs in which the others passed
- Steps that a recipe needs more than once can be in a file of the project, called a part. A step uses it with `use` and gives it checked inputs with `with`. The recipe must allow every site that the part reaches. `harbour.yml` and its parts cannot be links out of the project
- A part can also come from a public Git repository, at one exact commit. It is downloaded once and saved, so later runs work without a network. `harbour parts` downloads the parts of a recipe and shows their inputs, sites and commands
- `harbour run` shows the run in a live panel, and `harbour` opens the panel for all runs. The panel looks like the setup utility of a BIOS. Its menus show the steps, output, failed tests and kept files, and single keys stop a run or start it again. A run goes on when the panel is closed. `--plain` prints lines instead
- Several runs share at most half of the computer's memory. A run that does not fit waits for the others, and its result shows the waiting time separately. `harbour status` lists the waiting runs in their order, with the reason
- Harbour checks the free disk space before a run and keeps 2 GB free. It waits for other runs or refuses the run, and ends a run before the disk is full
- `harbour start` sets up a background service that starts when you sign in, and lists what it added. It removes virtual machines that a crash left behind, within seconds. `harbour status` shows the service and the active runs
- `harbour stop` removes the service and ends all runs, after giving them time to finish. A run that is cut off has the status `interrupted`, which is separate from a failed test and from a run that someone stopped
- A run that a crash cut off gets a result, with the steps that had passed and the status `interrupted`. If only its virtual machine stops, the status is `error`. Neither counts as a failed test
- `harbour trigger add` runs a project on a schedule, such as `every 6h` or `0 2 * * *`. One run makes up for the times that passed while the computer was asleep. `harbour trigger` shows the next times, a log with a reason for every start and every skipped time, and can pause all automatic starts
- A recipe can suggest a schedule with `schedule`. It stays inactive until the owner accepts it, and so does every later change
- `history: true` in a recipe gives the machine the Git history of the project, with its tags
- `harbour show` prints a finished run and its log
- A run whose step fills the memory ends with the status `exceeded`, and the reason names the limit
- `harbour cancel` stops a run at any time, also while it waits, and returns when its virtual machine is gone. It can stop one version or all runs, and the result records what stopped the run and the reason. `harbour wait` waits for a run and ends with its exit code
- The [states of a run](docs/runs.md) have the same meaning in the panel, the commands and the JSON output
- `harbour check` finds the mistakes in a recipe and shows what would run
- JSON Schema files for recipes and parts, which give editors [completion, descriptions and error marks](docs/recipe.md#editor-support)
- A JSON Schema for the [JSON output](docs/runs.md#json-output) of all commands
- The logo and the [rules for its colors](docs/brand.md)
- License, project documents and repository checks
- Public roadmap with a milestone for each stage and an issue for each planned feature

### Changed

- Runs are faster. The virtual machine starts while the project is copied, large projects are copied several times faster, and each further step begins sooner
- Harbour removes its helper programs of older builds after 30 days without use
- Planned design: the first versions have no approval system. A step reaches only the sites that its recipe names, and approval rules are planned for after the first stable release
- Roadmap: the first release also covers parallel steps, several versions, shared recipe parts and schedules
- Roadmap: Windows is planned before Linux as a host system
- Roadmap: scans for leaked keys, unsafe packages and risky code are planned for after the first release, and so are tested package updates

[Unreleased]: https://github.com/mughr4m/harbour/commits/main
