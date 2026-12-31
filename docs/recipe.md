# The recipe format

A recipe is a file named `harbour.yml` in the root folder of a project. It says which tools the project needs and which commands test it. This page describes version 1, which may still change before the first release of Harbour.

```yaml
version: 1
tools:
  python: "3.13"
steps:
  - name: Install
    network: [pypi.org, files.pythonhosted.org]
    run: pip install -e '.[dev]'
  - name: Test
    run: pytest
```

`harbour check` lists every mistake in a recipe, with its line and a suggested fix. An unknown key is a mistake.

## Drafting a recipe

`harbour init` reads the files of a project and writes a first `harbour.yml`. It knows Go, Python and Node.js, and writes a starter recipe for everything else. `harbour run` in a project without a recipe shows the same draft, and writes and runs it only after a yes.

| File | What the draft takes from it |
| --- | --- |
| `go.mod`, `go.sum`, `vendor/modules.txt` | The Go version, the download of modules, `go vet` and `go test` |
| `package.json`, `.nvmrc`, `.node-version` | The Node.js version and the script `test` |
| `package-lock.json`, `pnpm-lock.yaml`, `yarn.lock` | The installation with npm, pnpm or Yarn 1, in the form that refuses a changed lockfile |
| `pyproject.toml`, `.python-version`, `setup.py` | The Python version and the installation of the project |
| `uv.lock`, `poetry.lock`, `requirements.txt`, `requirements-dev.txt` | The installation with uv, Poetry or pip |
| `.tool-versions` | The versions of Node.js and Python |

A comment behind each version and step names the file that caused it. The comments at the top list what the draft does not cover, for example a Makefile, a database or a second project in a subfolder. If the tests need another command first, such as `make generate`, add it as a step. Read the commands and the sites before the first run.

`harbour init --print` shows the draft without writing it. An existing recipe is replaced only with `--replace`. The command needs no network and starts nothing from the project. It does not follow links, and it reads no file larger than 8 MB.

## Editor support

Two JSON Schema files describe this format: [harbour.schema.json](harbour.schema.json) for recipes and [part.schema.json](part.schema.json) for [parts](#parts). An editor with support for YAML schemas, such as Visual Studio Code with the YAML extension from Red Hat, uses them to complete keys, show their meaning and mark mistakes while you type. The first line of the file names the schema:

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/mughr4m/harbour/main/docs/harbour.schema.json
```

The editor downloads the schema from GitHub. Harbour itself does not use it and needs no network for `harbour check`. The schema accepts every recipe that Harbour accepts. Some mistakes appear only in `harbour check`, for example a step in `needs` that does not exist.

## Keys of a recipe

| Key | Required | Meaning |
|---|---|---|
| `version` | yes | The version of this format. Always `1` |
| `name` | no | A name for the project |
| `tools` | one of the two | One or [several tools](#several-tools) with their versions: `go`, `node`, `php`, `python`, `ruby` and `rust`. Harbour uses the official image of each tool. Put the version in quotes, because YAML reads `3.10` as the number 3.1. A list tests [several versions](#several-versions) |
| `image` | one of the two | A Linux image, such as `debian:13` or `ghcr.io/owner/name:tag`. A name without a site comes from Docker Hub. It can be a list too |
| `limits` | no | What one run may use. See below |
| `history` | no | `true` copies the Git history as well. See [Git history](#git-history) |
| `env` | no | Variables for every step. They replace those of the image. A variable can have a list of values |
| `exclude` | no | Combinations of listed values to leave out. See [Several versions](#several-versions) |
| `network` | no | Sites for every step that does not have its own list |
| `schedule` | no | A suggestion for when to run by itself. See [Suggested schedule](#suggested-schedule) |
| `parts` | no | Files with steps that this recipe uses, from the project or from a Git repository. See [Parts](#parts) |
| `steps` | yes | The steps. They run in this order, unless a step has `needs` |

## Keys of a step

| Key | Required | Meaning |
|---|---|---|
| `run` | yes | The command, which may have several lines. It stops at the first error, and a pipe fails if any part of it fails |
| `name` | no | A name, which must be different for each step |
| `needs` | no | The steps that must pass before this one starts. See [Steps at the same time](#steps-at-the-same-time) |
| `outputs` | no | Small values that later steps can use. See [Outputs](#outputs) |
| `if` | no | When the step runs: after a change of its files (`changed`), or on some branches (`branch`). See [Steps with a condition](#steps-with-a-condition) |
| `dir` | no | A folder inside the project in which the command starts |
| `network` | no | The sites that this step may reach. It replaces the recipe's list, and `[]` closes the network |
| `env` | no | More variables for this step |
| `keep` | no | Files and folders to save after the step. See [Kept files](#kept-files) |
| `reports` | no | Test reports in the JUnit XML format. See [Test reports](#test-reports) |
| `time` | no | The most time this step may take, such as `90s` or `10m` |
| `root` | no | `true` runs the command as the administrator of the virtual machine, for example to install system packages |
| `use`, `with` | no | The steps of a part in place of `run`. See [Parts](#parts) |

## Limits

| Key | Default | Meaning |
|---|---|---|
| `cpus` | `4` | Processors. The default is lower on a computer that has fewer |
| `memory` | `4GB` | Memory. Harbour refuses more than half of the computer's memory. All runs together use at most that half, and a run that does not fit waits. If a step fills the memory, Linux ends its program, and the run ends with the status `exceeded` |
| `disk` | `10GB` | How much the disk of the virtual machine may grow. Harbour starts a run only if this much is free, with 2 GB left over |
| `time` | `30m` | Time for all steps together, after the machine has started |

Sizes are whole numbers with `MB` or `GB`. Harbour looks at the disk once a second, so a run can go past that limit for a moment.

## Steps at the same time

A step waits for every step above it. With `needs`, it waits only for the steps that it names, so steps that do not depend on each other can run at the same time.

```yaml
steps:
  - name: Install
    network: [registry.npmjs.org]
    run: npm ci
  - name: Lint
    needs: [Install]
    run: npm run lint
  - name: Test
    needs: [Install]
    run: npm test
  - name: Build
    run: npm run build
```

Lint and Test start together after Install. Build has no `needs`, so it waits for all three. An empty list, `needs: []`, lets a step start at once. A step can name only steps above it.

- No more steps run at the same time than the machine has processors (`cpus`). `harbour check` shows how many can overlap.
- Overlapping saves time when a step leaves processors unused. Two steps that each keep all processors busy take about as long as one after the other.
- When a step fails, the steps that are already running finish, and no other step starts. One run can therefore find several mistakes.
- The steps share one machine with its memory and the project folder. Two steps that write the same files, such as two builds, need an order.
- Steps that can overlap must name the same sites, because one step could use the connections of another. `harbour check` refuses a recipe in which they differ.
- Such steps also need test reports with different names. If two of them keep the same file, the version of the step that ends last is saved.

## Steps with a condition

A step with `if` runs only when its condition is true. This saves the time of slow tests after a change that cannot affect them.

```yaml
steps:
  - name: Test
    if:
      changed: [src, tests, pyproject.toml]
    run: pytest
  - name: Links
    if:
      changed: [docs, "*.md"]
      branch: [main, release/*]
    run: ./check-links.sh
```

- `changed` lists files, folders and patterns, from the root folder of the project. A folder stands for everything in it. Harbour leaves the step out if a saved run shows that it passed with exactly the same files. The recipe and the checksums of the images must be the same as well. Git is not needed for this.
- List everything that the step depends on, such as the lock file of the packages. Harbour cannot see a missing entry. If no file matches an entry, the step always runs, and the log says why.
- `branch` lists the names of branches, with `*` for a part of a name. Files that belong to no branch, such as those of a tag, do not match.
- With both keys, both must be true.
- The result shows the step as `skipped`, never as `passed`, with the reason and the run in which it passed. If every step is left out, no virtual machine starts, and the run passes.
- The kept files and test results of a step that was left out stay with the run in which it passed.
- `harbour run --all` runs every step. A run by a [schedule](#suggested-schedule) does not look at `changed`, because it also finds changes outside the project.
- For a part, the paths of its steps start in the `dir` of the step that uses it. A step with `use` cannot have `if`.

Other steps react to a step that did not pass in this way:

| The earlier step | A step that names it in `needs` | A step that only comes after it |
|---|---|---|
| was left out by its condition | Harbour runs the earlier step as well, because its results may be needed | runs |
| failed, or went over a limit | does not run | does not run |
| was canceled | does not run | does not run |

### Only one step

`harbour run --step Test` runs one step and all steps that must pass before it. Their conditions do not count. The result is marked as partial, in the terminal and with `partial` in the JSON output. It never counts as a full pass.

## Outputs

A step can hand small values to later steps, such as a version number. It lists them in `outputs`, and its command writes each one as a `NAME=value` line to the file `$HARBOUR_OUTPUT`:

```yaml
steps:
  - name: Version
    outputs:
      VERSION: {about: The version from the package file}
      PRERELEASE: {type: bool}
    run: |
      echo "VERSION=$(cat version.txt)" >> "$HARBOUR_OUTPUT"
      echo "PRERELEASE=false" >> "$HARBOUR_OUTPUT"
  - name: Pack
    env:
      VERSION: {from: Version, output: VERSION}
    run: tar czf "app-$VERSION.tar.gz" src
```

- `from` is the name of a step above this one. Without `output`, the output has the name of the variable, so `VERSION: {from: Version}` is the same.
- An output can have `about`, `type` and `options`, with the same meaning as for the [inputs](#inputs) of a part.
- The step fails if it does not write one of its outputs, if a value does not fit, or if it writes a name that is not in the list. If it writes a name twice, the last value counts.
- A value is one line of at most 4096 bytes. For more, use a file in the project's folder or [`keep`](#kept-files).
- The value reaches the later step as a variable. Harbour never puts it into the text of the command, so characters such as `$(...)` in it are not executed. Write it in double quotes, as in `"$VERSION"`, and do not pass it to `eval`.
- The step that takes a value must wait for the one that has it. Without `needs`, it does. `harbour check` finds a missing one.
- The result shows the outputs. Known [secret values](runs.md#secret-values-in-the-log) in them are hidden there. The later step gets the original value.
- With [`if`](#steps-with-a-condition), a step that takes an output is left out only together with the step that the value comes from. If it runs, that step runs as well.

A [part](#parts) hands on the outputs of all its steps. The recipe takes them from the step that uses the part:

```yaml
steps:
  - name: Web
    use: node
    dir: packages/web
  - name: Publish
    use: upload
    with: {VERSION: {from: Web, output: VERSION}}
```

Each output needs its own name within a part. An input with a `type` or with `options` accepts only an output that always fits.

## Parts

Steps that a recipe needs more than once can be in a file of their own, which is called a part. This helps in a repository with several packages. The file is in the project, for example `ci/node.yml`:

```yaml
version: 1
inputs:
  SCRIPT:
    about: The npm script to run
    options: [test, lint]
  LEVEL: {type: number, default: 1}
steps:
  - name: Install
    network: [registry.npmjs.org]
    run: npm ci
  - name: Run
    run: npm run "$SCRIPT" -- --level "$LEVEL"
```

The recipe gives the file a name and uses it in place of a command:

```yaml
version: 1
tools:
  node: "24"
parts:
  node: ci/node.yml
steps:
  - name: Web
    use: node
    dir: packages/web
    network: [registry.npmjs.org]
    with: {SCRIPT: test}
  - name: Server
    use: node
    dir: packages/server
    network: [registry.npmjs.org]
    with: {SCRIPT: lint, LEVEL: 2}
```

This recipe has four steps: `Web: Install`, `Web: Run`, `Server: Install` and `Server: Run`. `harbour check --plan` shows them with all their values, and `harbour parts` shows the inputs, sites and commands of each part.

- A step with `use` can also have `name`, `with`, `needs`, `dir`, `network` and `root`. The paths of the part start in `dir`.
- `needs: [Web]` waits for all steps of the part. The names inside a part cannot be used outside it.
- Later steps can take the [outputs](#outputs) of a part.
- A part has only `version`, `name`, `inputs` and `steps`. It cannot choose the image or the limits, and it cannot use another part.
- The variables of the recipe's `env` reach the steps of a part too. An input with the same name wins. A part cannot set a variable for which the recipe lists several values.

Harbour's own repository has [maintained parts](parts.md) for Node.js, Python, Go and browser tests.

### Parts from a Git repository

Several projects can share a part that is in a public Git repository:

```yaml
parts:
  node:
    git: https://github.com/owner/name
    commit: 0123456789abcdef0123456789abcdef01234567
    file: ci/node.yml
```

`git` is the address of the repository, and `file` is a path inside it. `commit` is the full number of a commit, with 40 characters. The number is a checksum of the content, so the part cannot change unless you change the recipe. A tag or a branch can move to other content, so Harbour does not accept one.

`harbour parts` downloads the part and shows what it needs and which commands it has. Read them before the first run. `harbour run` also downloads a part that is missing. Harbour saves the file, and later runs need no network for it. `harbour check` never downloads anything.

- A branch or a tag of the repository must contain the commit. GitHub also answers with commits from other people's copies of a repository, and Harbour refuses those.
- The address must start with `https://`. Harbour sends no user name or password, so private repositories do not work yet.
- Harbour reads the one file and never runs or unpacks the rest of the repository. It refuses links, files over 256 KB, addresses in a private network, and a repository that sends more than 50 MB or takes longer than 2 minutes.
- For a commit in the middle of the history, Harbour has to download the list of all commits first. In a repository with a very long history that can go over the limit. The newest commit of a branch, or one with a tag, avoids it.

### Inputs

A command gets an input as a variable. Harbour never puts the value into the text of the command, so write it in double quotes like any other variable, as in `"$SCRIPT"`.

| Key | Meaning |
|---|---|
| `default` | The value if the recipe gives none. An input without a default must be given |
| `type` | `text`, `number` (a whole number) or `bool` (`true` or `false`). Without it, the type is `text` |
| `options` | The only possible values |
| `about` | A description for people |

`harbour check` finds a missing, misspelled or wrong input before a run starts.

### What a part may do

A part cannot give itself more access than the recipe allows. Every site that one of its steps names must also be in the `network` of the step that uses it, or in that of the recipe. Otherwise the recipe is refused, and the message names the missing sites. Each step of the part still reaches only the sites that it names itself. In the same way, a part with a `root: true` step needs `root: true` in the step that uses it.

These rules are the same for every part, wherever it comes from. Harbour reads the recipe and its parts on your Mac. It refuses a file that is a link out of the project.

## Several tools

A project that needs more than one tool lists all of them:

```yaml
version: 1
tools:
  python: "3.13"
  node: "22"
steps:
  - name: Test
    run: pytest && npm test
```

- The image of the first tool is the system of the machine. Programs such as Git or a C compiler come from there. Harbour takes only the tool itself, and the libraries that it needs, from the other images.
- All tools share one version of Debian. Harbour chooses the images with Debian 13 (`trixie`), such as `python:3.13-trixie`. If one version names another one, such as `3.8-bookworm`, it counts for all tools. Two different names are a mistake, and so is a version with Alpine Linux.
- Small images work as well, such as `3.13-slim`.
- If two images contain the same file, the one of the first tool stays.
- The first run prepares each additional tool once and saves it on your Mac. Every run then copies it into its machine, where it counts toward the `disk` limit. A saved tool is removed when no run has used it for 30 days.
- Every tool can have a list of versions. Two versions of Python and two of Node.js make four [versions](#several-versions).

## Fixed images

The name of an image, such as `python:3.13`, gets new content from time to time. A run can then pass or fail differently although nothing in the project changed. A lock file prevents that:

```sh
harbour lock
```

The command downloads each image of the recipe and writes its present checksum into `harbour.lock`, next to `harbour.yml`. Commit both files.

```yaml
version: 1
images:
  docker.io/library/python:3.13: sha256:c755b9da2bbf247d2ee0b9ea65436657f28b6e16fe086a8f5a3db99eea1d46de
```

- Every run then uses exactly this content. Harbour never changes the file by itself. To get newer images, run `harbour lock` again. It lists what changed.
- If the recipe names a tool, a version or an image that is not in the file, the recipe is refused until `harbour lock` runs again.
- An image with another checksum is refused before a virtual machine starts.
- With `--staged` and `--commit`, the lock file comes from the same place as the recipe.
- The checksum stands for the whole image with its parts for all processors, so the same file works on computers of different types. If an image has no part for the processor of your computer, the run is refused with a message that says so.
- A name in the recipe can also contain the checksum itself, such as `debian:13@sha256:...`. It needs no entry in the lock file.
- An image is downloaded once. Later runs use the saved copy and need no connection to the registry.

Without a lock file, Harbour uses the content that it downloaded first, and another computer can have a different one. `harbour check` says whether the images are fixed. The lock file covers only images, so use the lockfile of your package manager for packages that a step installs. [The result of a run](runs.md#environment-of-a-run) lists what is not fixed.

## Several versions

A project can be tested with several versions of a tool from one recipe. Write a list where one value would be, and Harbour runs all steps once for each value.

```yaml
version: 1
tools:
  python: ["3.12", "3.13"]
env:
  DATABASE: [postgres, sqlite]
exclude:
  - python: "3.12"
    DATABASE: sqlite
steps:
  - name: Install
    network: [pypi.org, files.pythonhosted.org]
    run: pip install -e '.[dev]'
  - name: Test
    run: pytest
```

Several lists are combined. This recipe has three versions: `python 3.12, DATABASE=postgres`, `python 3.13, DATABASE=postgres` and `python 3.13, DATABASE=sqlite`. `harbour check` lists them.

- `tools`, `image` and the recipe's `env` can have lists. A list in the `env` of a step is a mistake.
- An entry of `exclude` leaves out every version that has all of its values. A recipe can have 20 versions.
- Each version has its own machine, log, result and kept files. All of them test the same copy of the project, even if you change a file in the meantime.
- They start in the order of the recipe, so put the version that is most likely to fail first. The `limits` apply to each version. As many run at the same time as fit into half of the computer's memory, and the others wait.
- The run passes only if every version passes. A failed version does not stop the others. With `fail_fast: true`, no waiting version starts after a failure, and those that already run may finish.

`harbour run --only 3.13` runs the versions with that value, and `--only "python 3.13, DATABASE=sqlite"` runs exactly one. The result then says which versions were not run.

`harbour run --failed` runs only the versions that did not pass in the last run of the project. This helps during a fix. The result lists the others with the run in which they passed, and says whether the files are still the same. Such a run covers only a part of the versions, so run all of them at the end.

`harbour files --to folder` gives each version a folder of its own.

## Network

The virtual machine has no network card. Programs reach the internet through a proxy, which Harbour runs outside the machine and sets with the usual variables, such as `HTTPS_PROXY`. A program that ignores those variables has no connection.

- `pypi.org` allows that name, on ports 80 and 443.
- `*.example.org` allows every name below `example.org`, and not `example.org` itself.
- `example.org:8443` allows only that port.

Addresses made of numbers cannot be named. A name that leads to this computer or to its local network is refused, even if the recipe allows it.

Harbour sees the name of a site and not what is sent, because the connection is encrypted. A step can send anything it can read to a site that it may reach. Whoever can change the recipe chooses these sites, so review a change to it like a change to code.

The result lists each site that a step reached, with the number of connections and the data in both directions. `harbour show`, the panel and the [JSON output](runs.md#json-output) contain these numbers, so a step that sends more than expected is easy to notice.

If the proxy or its connection to the machine stops during a step, the step has no network from then on. Harbour ends it with the status `error`, because its result could be wrong, and not with a failed test.

When a step ends, Harbour stops the processes it left behind. A process can hide from this while other steps are running, and those steps have the same sites. Before a step with other sites starts, Harbour stops every process, so that none can use the sites of a later step. A step with `root: true` has more ways to get around this, so treat a recipe with such a step as if all its steps shared one list of sites.

## Git history

The machine gets the files of a project without its `.git` folder. Some checks need more, for example to scan old commits for secrets, to calculate a version from a tag, or to ask Git which files changed. For these, add one line to the recipe:

```yaml
history: true
```

Harbour then makes a new `.git` folder with the commit that is checked out, all commits before it and the tags of those commits. Other branches, stashes, settings, hooks and remote addresses stay on your computer. `git status` in the machine shows your uncommitted changes. A file that was left out because it looks like a secret appears there as deleted if Git tracks it.

- Old commits can hold secrets that were removed later. Every step can read them and can send them to the sites that it may reach. The log names files in the history that look like secrets.
- The image must contain Git, or a step must install it.
- Git refuses to work in a step with `root: true`, because the project belongs to another user.
- The recipe must be in the root folder of the repository, and the history can have 1 GB.
- Linked worktrees and shallow clones work. A repository that borrows objects from another one is refused, and so is a `.git` entry that leads to another repository. Submodules and Git LFS files are not fetched.

## Suggested schedule

A recipe can suggest when the project should be tested without a person:

```yaml
schedule: every 6h
```

The other form has the five fields of cron: minute, hour, day of the month, month and weekday. `"0 2 * * mon-fri"` means 02:00 from Monday to Friday. Put it in quotes, because `*` has a meaning of its own in YAML.

- The suggestion starts nothing by itself. `harbour trigger add` without `--schedule` accepts it.
- If the recipe later suggests other times, the accepted ones stay active. `harbour trigger` shows the difference, and another `harbour trigger add` accepts the new times.
- As in cron, one of the two is enough if both the day of the month and the weekday are limited.
- The shortest time for `every` is `5m`, and the longest is `30d`. It counts from the moment at which you accept it.

## Kept files

The machine is removed after a run. Files that you want to have later must be named with `keep`.

```yaml
  - name: Build
    run: python -m build
    keep: [dist/*.whl, docs/site]
```

A path starts in the folder of the step. `*` stands for part of a name, `?` for one character and `**` for any number of folders. A folder includes everything in it.

- The step fails if one of the paths matches no file. Files are also saved when the command fails, which helps with screenshots and logs.
- Links are left out, and the log names them. The step fails if a path includes a `.git` folder, because Git can start programs from there.
- A run, or each version of it, can keep 1000 files and 1 GB.
- Kept files expire 30 days after the start of their run. Its result and log stay. The next command or run removes expired files, and so does the background service.
- Harbour stores the last 100 runs, up to 5 GB, and then removes the oldest. The versions of one run count as one and are removed together.

`harbour files` lists the files of the latest run, with the day on which they expire. `harbour files --to folder` copies them to a new or empty folder and tests their checksums. The files come from the project's code, so open them with the same care.

A pinned file never expires:

```sh
harbour files --pin dist/app 20261230-101500-a1b2c3
```

- A run with a pinned file stays as well, so that the origin of the file is known. Such runs do not count toward the 100 runs and the 5 GB.
- `--unpin` ends the protection, and `--delete` removes files at once. A pinned file has to be unpinned before it can be deleted.
- All three take a path or a pattern, as in `keep`. A single `.` stands for all files. Without the number of a run, they apply to the latest one.

## Test reports

Most test tools can write their results in the JUnit XML format. When a step names such a file, Harbour lists the failed tests and counts the others.

```yaml
  - name: Test
    run: pytest --junitxml=junit.xml
    reports: [junit.xml]
```

| Tool | Command |
|---|---|
| pytest | `pytest --junitxml=junit.xml` |
| Node | `node --test --test-reporter=junit --test-reporter-destination=junit.xml` |
| Vitest | `npx vitest run --reporter=junit --outputFile=junit.xml` |
| Jest, with the package `jest-junit` | `npx jest --reporters=jest-junit` |

- The step fails if the report is missing or contains no tests, because a test command that finds nothing to run would look like a success.
- The step also fails if the report shows a failed test and the command ends without an error.
- Harbour removes files that match `reports` from the machine before the step starts, so an old report cannot be read by mistake.

The tested code writes the report, so a report shows what the tests said and does not prove that they ran.

## Inside the machine

- The project is in `/work`, without its `.git` folder unless the recipe asks for the [Git history](#git-history). The next step sees the files that a step changes there. Your own copy does not change.
- Steps run as the user `harbour`, or as the image's own user with the ID 1000. The home folder is `/home/harbour`.
- The proxies for the network use the ports from 3128 on, one for each step that can run at the same time.
- The time zone is UTC and the language setting `LANG` is `C.UTF-8`, unless the image or the recipe sets `TZ` or `LANG`.
- `CI` and `HARBOUR` are set to `true`. No variable of your own computer is passed on.
