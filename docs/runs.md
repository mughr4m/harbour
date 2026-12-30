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
| `error` | ERROR | 5 | Harbour or the virtual machine had a problem, or the disk of the computer was almost full |
| `canceled` | STOPPED | 130 | Someone stopped the run |
| `interrupted` | LOST | 130 | The run was cut off by a crash, a restart, a loss of power or `harbour stop` |

Only `failed` means that the project did not pass its own checks. A result has a `reason` for every state except `passed`.

A run of several versions has one state for each version. Its own state is `passed` only if all versions passed.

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

## Files of a run

Each run has a folder in `~/Library/Application Support/Harbour/runs`. The process of the run holds a lock on `run.json` while it is alive, and the system releases the lock even after a crash. This is how Harbour knows that a run without a result was cut off. The format of these files can still change before the first release, so scripts should use the `--json` options.
