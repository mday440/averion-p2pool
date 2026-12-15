# Code signing policy

Windows releases of Averion P2Pool are planned to be signed through the
SignPath Foundation open-source program (application pending):

> Free code signing provided by [SignPath.io](https://signpath.io), certificate by [SignPath Foundation](https://signpath.org).

## What is signed

Only files built from this repository by GitHub Actions
(`.github/workflows/release.yml`) from a tagged commit:

- `averion-p2pool.exe`
- `AverionP2Pool-Setup-<version>.exe`

Monero, P2Pool and XMRig are **not** part of this project and are never
signed with this project's certificate. Averion P2Pool downloads their
official releases from their publishers and checks them against the
publishers' SHA-256 checksums (see [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)).

## Team roles

| Role | Who |
|---|---|
| Committers and reviewers | [@mday440](https://github.com/mday440) |
| Approvers (approve every signing request) | [@mday440](https://github.com/mday440) |

Changes from anyone outside this list come in as pull requests and are
reviewed before they are merged. All team members use multi-factor
authentication on GitHub and SignPath.

## Privacy policy

See [PRIVACY.md](PRIVACY.md).
