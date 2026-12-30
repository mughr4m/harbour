# 0001: What Harbour does and what it leaves out

- Status: accepted
- Date: 2026-12-30
- Issue: [#5](https://github.com/mughr4m/harbour/issues/5)

## Context

Several large features would change the data model, the recipe format and the security rules. Users and contributors need to know which of them are planned before those parts are designed.

## Options

For each topic, Harbour could support the feature in full, support a smaller form of it, or leave it out. The full form always costs the most, because one person maintains the project.

## Decision

| Topic | Decision | Reason |
|:--|:--|:--|
| Teams | Harbour is for one owner. No screen asks for a team or a role. Support for a small team can follow later ([#121](https://github.com/mughr4m/harbour/issues/121)) | Accounts and roles would add work and risk to every feature |
| GitHub Actions files | They are imported as a draft recipe and never run directly ([#68](https://github.com/mughr4m/harbour/issues/68)) | Running them means following a large format that Harbour does not control, and running actions from third parties |
| Visual editing | The recipe is shown as a graph and edited as a file. Forms that keep comments may follow ([#118](https://github.com/mughr4m/harbour/issues/118)). A free canvas is not planned | A canvas would be a second source of truth |
| Sharing between projects | Projects share only downloaded public packages with a verified checksum. A kept file reaches another project only if the owner approves that pair | Shared build results would let one project affect another |
| Runs without a virtual machine | Possible later for a trusted project. The option is off by default and marked as unsafe ([#147](https://github.com/mughr4m/harbour/issues/147)) | The virtual machine is the main protection |
| Integrations | Other programs will use the local API with a token ([#21](https://github.com/mughr4m/harbour/issues/21)). No code from third parties runs inside the service | Code inside the service could reach everything that the service can |

Quality scores and API libraries in several languages are left out as well.

### One free edition

Harbour is free and will always be free. There is one edition with every feature, and it has no payment, no account and no usage counters.

This covers Harbour itself, which is a CI/CD server on its owner's own computer. Anything outside that core, such as a service of another provider, is a third party and not part of Harbour.

## Consequences

- The recipe format and the saved results need no fields for teams.
- A project that relies on GitHub Actions has to turn its workflow into a recipe once.
- None of the later options in the table works yet.
