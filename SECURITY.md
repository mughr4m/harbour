# Security policy

## Reporting a problem

Do not open a public issue for a security problem. Use [private vulnerability reporting](https://github.com/mughr4m/harbour/security/advisories/new), which only the maintainers can read.

Include the version or commit, your operating system, the steps to reproduce the problem, and what an attacker could gain. A small test project helps.

## What happens next

1. The maintainer replies in the private report within 14 days.
2. If the problem is confirmed, its severity is scored with CVSS 4.0 and a fix is prepared in private.
3. The fix and a security advisory are published together. The advisory credits you if you want it to.

Please keep the problem private until then. If there is no fix after 90 days, you may publish it. Tell the maintainer first so that users can be warned.

This process is based on the guidance in ISO/IEC 29147 and ISO/IEC 30111.

## What counts

Harbour runs code that it treats as hostile. These are security problems:

- code that escapes its virtual machine or reaches the host's files
- a run that reaches a site or local address that was not approved
- a deployment key, GitHub token or other stored secret that a test can read
- a user, program or AI agent that performs or approves an action without permission
- a run that affects another project or a more trusted run
- a run that leaves something behind for a later run, other than a cache or saved state that the project allows

## Supported versions

There is no release yet. After the first one, fixes will go to the latest release.
