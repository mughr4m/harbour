# States of a run

Every run has one of these states. `harbour status` and all `--json` output use the names in the first column, and the panel uses the short words.

A run without a result:

| State | In the panel | Meaning |
|:--|:--|:--|
| `waiting` | WAITING | It waits for its turn, memory or disk space. It has no virtual machine |
| `running` | RUNNING | It prepares its virtual machine or runs its steps |
| `stopping` | ENDING | Someone stopped it, and it removes its virtual machine |

A run with a result:

| State | In the panel | Exit code | Meaning |
|:--|:--|:--|:--|
| `passed` | PASSED | 0 | All steps passed |
| `failed` | FAILED | 1 | A step ended with an error |
| `invalid` | INVALID | 2 | The recipe has a mistake |
| `refused` | REFUSED | 3 | The recipe asks for more than this computer allows, or the disk is too full |
| `exceeded` | LIMIT | 4 | The run went over its time, memory or disk limit |
| `error` | ERROR | 5 | Harbour, the virtual machine or its network access had a problem, or the disk of the computer was almost full |
| `canceled` | STOPPED | 130 | Someone stopped the run |
| `interrupted` | LOST | 130 | The run was cut off by a crash, a restart, a loss of power, [sleep](#sleep-of-the-computer) or `harbour stop` |

A step can also be `skipped`. It did not run, because an earlier step ended the run, its [condition](recipe.md#steps-with-a-condition) was not true, or `--step` chose another one. In the last two cases, the step has a `reason`.

Only `failed` means that the project did not pass its own checks. A result has a `reason` for every state except `passed`.

A run of several versions has one state for each version. Its own state is `passed` only if all versions passed.

## What a run tests

A run tests one fixed copy of the project. Later changes do not reach it.

| Command | Files |
|:--|:--|
| `harbour run` | The folder with its uncommitted and new files |
| `harbour run --staged` | The staged files, which are those that `git commit` would save |
| `harbour run --commit v1.0` | A commit, a branch or a tag |

- With `--staged` and `--commit`, the recipe and its parts come from the same place as the other files. The project's folder still needs a `harbour.yml`, because Harbour finds the project by it.
- A branch stands for its newest commit on this computer. Harbour does not contact a server.
- If a branch and a tag have the same name, `refs/heads/name` or `refs/tags/name` says which one is meant.
- Files that look like secrets are left out in every case, and so are repositories inside the project. Files that Git LFS stores elsewhere are only pointers in a commit.
- Harbour reads the files as Git has saved them and starts none of the hooks and filters of the repository.
- The log warns about names that differ only in the case of their letters, and about files that a sparse checkout leaves out.

The result names the commit, the branch or tag, and a checksum of all copied files. The same files have the same checksum, whether they come from the folder or from a commit.

## Sleep of the computer

The computer does not go to sleep on its own while a run is active or waits for its turn. The display can still turn off. After the last run, the computer sleeps on its usual schedule.

- `harbour awake off` allows sleep during runs, and `harbour awake on` prevents it again. The choice applies to all projects and to runs that start after it. `harbour awake` shows it.
- Harbour uses `caffeinate`, a program of macOS, and needs no administrator rights. `pmset -g assertions` lists it with the name of the `harbour` program. The entry also disappears if a run is killed.
- Closing the lid or choosing Sleep in the Apple menu still puts the computer to sleep. The machine stands still, and the run goes on after the computer wakes.
- If a step does not pass and the computer slept during it, the run ends as `interrupted` and not as `failed`, because connections can break during sleep. A step that failed before the sleep still counts as failed.
- The result has `slept: true` if the computer slept during the run, also if the run passed.

## Secret values in the log

A test can print a key, for example because it is also in the code. Harbour reads the files that look like secrets on your computer and replaces their values with `[hidden]`. This covers the live output, the saved log, the test results and the JSON output.

- It takes values with at least 8 characters whose name says that they are secret, such as `API_KEY` or `DB_PASSWORD`. It also takes passwords in addresses, private keys, and long values that look random.
- Files that Git ignores count as well, except for those in ignored folders. A file with more than 64 KB, or a link that leaves the project, is not read, and the log names it.
- The values stay in memory. Harbour does not save them or pass them to the virtual machine.
- Kept files are not changed.

This protects against accidents. A program can encode or split a value, and Harbour does not recognize it then. The main protection is that these files are never copied into the machine.

## Waiting for a run

`harbour wait` waits for the latest run, prints its result and ends with the exit code of the run. With a number, it waits for that run. Ctrl+C ends only the waiting, and the run goes on.

```sh
harbour wait 20261230-101500-a1b2c3
```

## Stopping a run

`harbour cancel` stops a run in every state that has no result, and returns when its virtual machine is gone.

```sh
harbour cancel --reason "wrong branch"
```

- Without a number there must be only one active run. `--all` stops all of them, including those that wait.
- The number of a version, such as `20261230-101500-a1b2c3-02`, stops only this version.
- The result has the state `canceled`. It records the time, the reason and what asked for the end: the command, the panel, Ctrl+C or a closed terminal. If a run is stopped twice, the first request counts.
- A process that does not answer within 65 seconds is ended by force. The versions of a run share one process, so this needs a cancel of all versions that are still active.

The exit code of `harbour cancel` is 0 when the runs have ended, and 2 when no such run is active.

## JSON output

Commands with the option `--json` print one JSON object per line. [output.schema.json](output.schema.json) is a JSON Schema for all of them, with a description of every field. The number in `version` changes only when a field is removed or gets another meaning. New fields can appear at any time, so a program should ignore those it does not know.

`harbour run --json` prints each line of the log as it appears, and the result as the last line:

```json
{"version": 1, "type": "log", "log": {"number": 7, "time": "2026-12-30T10:15:02Z", "step": "Test", "source": "stdout", "text": "2 passed, 1 failed"}}
{"version": 1, "type": "result", "result": {"id": "20261230-101500-a1b2c3", "status": "failed", "started": "2026-12-30T10:15:00Z", "milliseconds": 2300}}
```

The `tests` of a result contain the number of passed, failed and skipped tests, and the first 50 failed tests with their message, file and duration.

## Runs without a connection

```sh
harbour fetch
harbour run --offline
```

`harbour fetch` downloads the images and the [shared parts](recipe.md#parts) of a recipe. It is the only step that needs a connection. If the project has a [lock file](recipe.md#fixed-images), it downloads exactly the listed content.

With `--offline`, Harbour downloads nothing and opens no connection:

- Before a virtual machine starts, Harbour lists every image and part that this computer does not have, and refuses the run.
- The steps reach no site, not even those that the recipe names. The log says so, and the result lists what a step tried to reach. A step that must download packages fails.
- The result has `"offline": true`.

The option applies to one run. Runs that a schedule starts do not have it.

Apple's container program runs as a service of its own. Harbour asks it for no download during such a run. If that program has never started on this computer, `harbour fetch` must run first, because the program also downloads a Linux kernel.

## Sites that Harbour contacts

```sh
harbour connections
harbour connections --runs
```

Harbour has no telemetry, and no server of its own. `harbour connections` lists every site that it can contact for the current project and for each project with a trigger, with the reason. The command itself opens no connection.

| Reason | When | How to avoid it |
|---|---|---|
| Apple's container program | When it starts for the first time on a computer | `harbour fetch` in advance, or `--offline` |
| An image | Until this computer has it | The same |
| A shared part | Until this computer has it | The same |
| A step | In every run, only the sites under `network` in the recipe | Remove the site, or use `--offline` |

`harbour trigger pause` stops all automatic runs.

- A registry chooses the server for a download. The list names those that Docker Hub and GitHub use. For another registry, the list says that its download server is not known.
- If a part has not been downloaded yet, its steps are unknown, and Harbour says that the list is not complete.
- The addresses of the sites come from the DNS server of the computer.

`harbour connections --runs` lists the sites that the steps of all saved runs reached, with the start of the step, the number of connections and the amount of data. Downloads of images and parts are in the log of a run.

## Environment of a run

The `environment` of a result says what the run used beside the files of the project:

```json
{"checksum": "sha256:d58df1465b0d5e8cf18b12db5171d6804329acbddd91cad83e43a8fee0f6c2b8", "harbour_version": "v0.1.0", "processor": "arm64", "tools": [{"name": "python", "version": "3.13.18"}], "images_fixed": true, "not_fixed": ["what the step \"Install\" gets from the internet", "the clock"]}
```

- `tools` has the exact versions, as the official image of each tool names them. An image that Harbour does not know has no entry.
- `checksum` is the same for two runs with the same images, tool versions, limits, names of variables, processor type and version of Harbour. It is not made from the values of variables, so it reveals nothing about them.
- `images_fixed` is true if a [lock file](recipe.md#fixed-images) or the recipe has the checksum of every image.
- `not_fixed` lists what can be different the next time.

The files of the project have a checksum of their own, in `source`. It covers the lockfiles of package managers too. A run that ends before its images are known has no `environment`.

## Export of all data

```sh
harbour export ~/harbour-export
```

The command copies everything that Harbour has saved into a new folder, and changes nothing in Harbour itself. The export can contain private code and text from logs. Known secret values were already hidden when the logs were saved, as described in [Secret values in the log](#secret-values-in-the-log). Kept files are copied as the steps wrote them.

| File | Content |
|---|---|
| `README.txt` | An explanation of the files. It is written last, so an export without it is not complete |
| `runs.csv` | One line for each run, for a spreadsheet |
| `runs/<run>/result.json` | The result, with the same fields as `harbour show --json` |
| `runs/<run>/log.jsonl` | The log, one JSON object in each line |
| `runs/<run>/tests.json` | The test results, if there are any |
| `runs/<run>/files/` | The kept files that have not expired, under their own names |
| `triggers.json`, `trigger-log.jsonl` | The schedules, and what they started or skipped |
| `settings.json`, `colors` | The settings, if they were changed |

Every kept file is compared with its checksum. If something is damaged, the command copies the rest, lists the problem and ends with an error. A run that is still active is left out. In `runs.csv`, a text that a spreadsheet would run as a formula begins with an apostrophe.

Harbour has no database. The same files are in its own folder, `~/Library/Application Support/Harbour`, where kept files have their checksum as the name. That folder also holds locks, the state of the service, downloaded parts and prepared tools. All of them can be made again, so they are not exported.

## Files of a run

Each run has a folder in `~/Library/Application Support/Harbour/runs`. The process of the run holds a lock on `run.json` while it is alive, and the system releases the lock even after a crash. This is how Harbour knows that a run without a result was cut off. The format of these files can still change before the first release, so scripts should use the `--json` options.
