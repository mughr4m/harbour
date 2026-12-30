# Maintained parts

These [parts](recipe.md#parts) are in the folder [`parts`](../parts) of this repository. Harbour's own tests run each of them in a real virtual machine, with a project that passes and, except for the browsers, with one that fails. The tests run on a Mac with Apple silicon.

There are two ways to use one. Copy the file into your project, for example to `ci/node.yml`, or name it with the full number of a commit:

```yaml
parts:
  node:
    git: https://github.com/mughr4m/harbour
    commit: 0123456789abcdef0123456789abcdef01234567
    file: parts/node.yml
```

Replace the number with that of a commit you have looked at. This command shows the newest one:

```sh
git ls-remote https://github.com/mughr4m/harbour refs/heads/main
```

`harbour parts` then shows the commands, sites and inputs of the part. The part stays the same until you change the number.

Each example below is the step in the recipe. `dir` can be added for a project in a folder of its own.

## node.yml

Installs the packages from `package-lock.json` with `npm ci` and runs one npm script. It needs `tools: {node: "24"}` or another version. Only the installation has network access.

```yaml
- name: Web
  use: node
  network: [registry.npmjs.org]
  with: {SCRIPT: test}
```

- `SCRIPT` is the npm script. The default is `test`.

## python.yml

Installs the packages from a requirements file and runs pytest. If the file has no pytest, the newest version is installed. The failed tests appear in the result. It needs `tools: {python: "3.13"}` or another version.

```yaml
- name: Server
  use: python
  network: [pypi.org, files.pythonhosted.org]
```

- `REQUIREMENTS` is the file with the packages. The default is `requirements.txt`.

## go.yml

Downloads the modules, then runs `go vet` and `go test` at the same time. It needs `tools: {go: "1.27"}` or another version.

```yaml
- name: Program
  use: go
  network: [proxy.golang.org, sum.golang.org]
```

- `PACKAGES` is the pattern of the packages. The default is `./...`.

## browsers.yml

Installs the packages from `package-lock.json`, a browser with its system libraries, and runs the tests of [Playwright](https://playwright.dev/). The project needs the package `@playwright/test`. The failed tests appear in the result. It needs `tools: {node: "24"}`, or another version that Playwright supports, on Debian 13.

```yaml
- name: Browser tests
  use: browsers
  root: true
  network: [registry.npmjs.org, deb.debian.org, cdn.playwright.dev, playwright.download.prss.microsoft.com, storage.googleapis.com]
  with: {BROWSER: chromium}
```

- `BROWSER` is `chromium`, `firefox`, `webkit` or `all`. The default is `chromium`.
- `root: true` is for the installation of the system libraries with `apt-get`. The tests run as the normal user.
- Playwright's own address sends the download of Chrome on to `storage.googleapis.com`. Many other owners store files there too, so this site allows more than one source. Only the step that installs the browser can reach it.
- All three browsers with their libraries are a download of about 800 MB for each run, and took about five minutes on a MacBook Air M2.
