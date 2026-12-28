# Harbour

Harbour is a CI/CD server that runs on your own computer. People and AI agents will be able to send it code at any time. It will test that code in throwaway virtual machines and deploy only the versions that your rules approve.

> [!NOTE]
> Harbour is in the design stage. There is nothing to install yet, and the plans below may change.

## What it is for

CI/CD tools test code whenever it changes and publish the versions that pass. Most hosted services see code only after it has been pushed, and a script written for one project rarely works for the next. Harbour is being built to test code before it is committed, on hardware you already own, with one small file per project that lists the steps.

## Planned design

- Every run uses new Linux virtual machines, which are destroyed when it ends. An option to run a trusted project without one is planned for later. It will be off by default and marked as unsafe.
- The internet is off during a run, except for the sites approved for a step.
- Deployment keys never enter a machine that runs tests.
- Every run has limits on CPU, memory, disk, log size and time.
- Several projects can run in parallel within a total limit that you set. Other work waits in a queue.
- AI agents will have their own identities and permissions. Your rules decide what an agent may approve and what needs a person.
- Test runs never ask for approval, because they run without keys and with the network closed. A site outside a project's list stays blocked until you approve it after the run: a click for a well-known package source, Touch ID or your password for any other site. A run that wants more than your limits waits for one click. Deployments and changes to safety rules need Touch ID or your password. Harbour also pauses a run that shows signs of an attack, such as an attempt to reach your local network.
- Everything can be done from the terminal. A local dashboard will show live runs, logs and statistics, and let you cancel, rerun and approve.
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
| [6. Agents and approvals](https://github.com/mughr4m/harbour/milestone/6) | Add agent permissions, approval rules and signed records |
| [7. GitHub and deployment](https://github.com/mughr4m/harbour/milestone/7) | Post results to GitHub and deploy approved builds |
| [8. Dashboard](https://github.com/mughr4m/harbour/milestone/8) | Follow and control runs in the browser |
| [9. Windows and Linux](https://github.com/mughr4m/harbour/milestone/9) | Support both as host systems |
| [10. Several computers](https://github.com/mughr4m/harbour/milestone/10) | Share the queue with a second trusted computer |

Ideas without a planned stage are in [Later](https://github.com/mughr4m/harbour/milestone/11).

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

Anyone can [open an issue](https://github.com/mughr4m/harbour/issues) or [start a discussion](https://github.com/mughr4m/harbour/discussions). Comments on the [design issues](https://github.com/mughr4m/harbour/issues?q=is%3Aissue+is%3Aopen+label%3Adesign) are especially useful now, before the code is written. Code changes are by invitation, as explained in [CONTRIBUTING.md](CONTRIBUTING.md).

Report security problems privately by following [SECURITY.md](SECURITY.md).

## License

Copyright (C) 2026 Ahmed Mughram.

Harbour is free software under the [GNU General Public License, version 3 only](LICENSE). It comes with no warranty, and the author is not liable for damage caused by using it, to the extent the law allows. [NOTICE.md](NOTICE.md) has the details.
