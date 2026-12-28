# Harbour

Harbour is a CI/CD server that runs on your own computer. It will test each project in a separate virtual machine, delete that machine when the run ends, and deploy only the versions you approve.

> [!NOTE]
> Harbour is in the design stage. There is nothing to install yet.

## What it is for

CI/CD tools test code whenever it changes and publish the versions that pass. Hosted services charge by the minute, and a script written for one project rarely works for the next. Harbour is being built to run on hardware you already own, with one small file per project that lists the steps.

## Planned design

- Every run gets a new Linux virtual machine, used once and then destroyed.
- The internet is off during a run unless you approve the sites a step needs.
- Deployment keys never enter the machine that runs tests.
- CPU, memory, disk, log size and time all have limits.
- Everything can be done from the terminal. A local web page shows runs and logs.

Harbour is meant for one owner and their own repositories, on macOS, Windows or Linux. It will not run GitHub Actions files or host the projects it deploys.

## A recipe

Each project will carry a `harbour.yml` file. The format may still change.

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

## Take part

Anyone can [open an issue](https://github.com/mughr4m/harbour/issues) or [start a discussion](https://github.com/mughr4m/harbour/discussions). Code changes are by invitation, as explained in [CONTRIBUTING.md](CONTRIBUTING.md).

Report security problems privately by following [SECURITY.md](SECURITY.md).

## License

Copyright (C) 2026 Ahmed Mughram.

Harbour is free software under the [GNU General Public License, version 3 only](LICENSE). It comes with no warranty, and the author is not liable for damage caused by using it, to the extent the law allows. [NOTICE.md](NOTICE.md) has the details.
