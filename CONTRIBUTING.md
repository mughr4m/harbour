# Contributing

Harbour is open source, and anyone may use, study and change it under the [license](LICENSE). In this repository, only invited collaborators can open pull requests.

## Ways to contribute

- Report a bug or suggest a feature in [issues](https://github.com/mughr4m/harbour/issues).
- Ask a question or share an idea in [discussions](https://github.com/mughr4m/harbour/discussions).
- Report a security problem privately. See [SECURITY.md](SECURITY.md).
- Comment on a planned feature or an open design question. The [milestones](https://github.com/mughr4m/harbour/milestones) show the order of the work.

Search first, because someone may have raised the same thing. One topic per issue makes it easier to track.

## Becoming a collaborator

Invitations are the maintainer's decision and usually follow helpful issues or discussions. If you would like to work on something, say so in the issue before writing code.

## For collaborators

1. Pick an issue and agree on the approach there. Planned issues are proposals until then. Start with one whose "Depends on" issues are closed.
2. Create a branch from `main` named `type/short-name`, such as `fix/log-limit`. The types are `build`, `chore`, `ci`, `docs`, `feat`, `fix`, `perf`, `refactor`, `revert`, `style` and `test`.
3. Keep the change to one purpose. Add tests, and update the documents and [CHANGELOG.md](CHANGELOG.md) if users will notice it. Update the checkboxes of every issue that the change affects.
4. Open a pull request. Its title follows [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/), such as `fix(run): enforce the log size limit`. It names the change with a precise verb, and the affected area in parentheses. Issue titles name the feature or the problem, such as `JSON Schema for harbour.yml`. Link the issue with `Closes #12`.
5. The checks must pass and the maintainer must approve before it is merged.

Pull requests are squashed into one commit, and the branch is deleted after the merge. Nobody pushes to `main` directly.

`make check`, `make lint` and `make test` run the same code checks as GitHub. `make lint` downloads [Staticcheck](https://staticcheck.dev/) the first time. `make test-vm` starts real virtual machines, so it needs a Mac. Run it after a change to the engine, the gate, the helper or the steps. `make test-service` sets up real background services on a Mac for about a minute and removes them. Run it after a change to the service. `make test-parts` runs the [maintained parts](docs/parts.md) and the example projects of `harbour init` in virtual machines, and downloads more than 1 GB. Run it after a change to one of them.

Every change follows the [performance rules](docs/performance.md). `make speed OLD=main` compares its speed with the last version, in real virtual machines on a Mac.

The rules of `harbour init` are the files in `internal/draft/rules`, and each kind of project has an example in `internal/draft/testdata`. After a change to a rule, `go test ./internal/draft -update` writes the drafts of the examples again.

Start each new source file with these two lines, written as comments:

```text
SPDX-FileCopyrightText: 2026 Ahmed Mughram
SPDX-License-Identifier: GPL-3.0-only
```

If you hold the copyright on a file you wrote, use your own name in the first line.

Only submit work that you have the right to share under the GNU General Public License, version 3.

Everyone taking part follows the [code of conduct](CODE_OF_CONDUCT.md).
