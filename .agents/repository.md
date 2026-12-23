<!--
© 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
SPDX-License-Identifier: MIT

Licensed under the MIT License. See LICENSE in the repository root.
https://ayode.institute
-->

# This repository

Sassaby is a durable, versioned JSON store on a mounted filesystem. It preserves
atomic mutations, content-version preconditions, and rejection of invalid JSON,
and it exposes per-table locks and a migration tool.

## Layout

| Path | What lives there |
|---|---|
| `cmd/sassaby` | the store binary and CLI |
| `cmd/sassaby-migrate` | the migration tool |
| `internal/store` | the durable store and its invariants |
| `internal/predicate` | the constrained jq-style selection grammar |
| `internal/control` | the local Unix control socket and client |
| `internal/mount` | the mounted filesystem |
| `internal/tablemeta` | table metadata and attributes |
| `internal/reference` | cross-record references |
| `internal/jsonvalue` | JSON canonicalisation and validation |
| `redact/` | redaction helpers |
| `tests/` | header, install, and behavioural checks |

## Commands

| Command | What it proves |
|---|---|
| `make check` | headers, `go vet ./...`, installer syntax, installer contract |
| `make test` | the full suite under the race detector |
| `make test-fuse` | filesystem behaviour, on Linux with accessible `/dev/fuse` |
| `sassaby select`/`delete`/`transfer` | predicate selection and atomic deletion through the mount daemon's control socket |
| `make build` | both binaries build |

## Environment

Go 1.26.0. Filesystem tests need `/dev/fuse` and are reported as skipped when it
is unavailable. Never test against a user's mounted filesystem or backing store:
use a temporary mount and a temporary directory. Do not remount or reinstall
without a task that calls for it.

## Invariants that must hold

- Atomic mutations, version checks, and rejection of invalid JSON are the
  contract. A change that relaxes one is a contract change, not a cleanup.
- Header conformance is checked by `tests/check_headers.sh` through `make check`.
  Keep the MIT text in the root `LICENSE`; do not insert headers into JSON,
  binaries, or formats without comment support.
- Preserve third-party attribution. `THIRD-PARTY-NOTICES.txt` and `LICENSE` are
  embedded in the binary and exposed by `sassaby --license`.
- Keep `README.md` behaviour and examples aligned with the implementation.

## Code search

`.puku.json` configures the curated documentation and source paths used by
puku's semantic and hybrid search. When puku is available, use
`puku query callers|affected|symbol|references|explain` for code-graph
questions and `puku query lexical|exact|semantic|hybrid` for text evidence; the
index must exist (`puku index build` or `puku index refresh`). Puku is a static
index: verify cited files and never treat an unavailable or stale index as
coverage.

## Out of scope

Remounting or reinstalling as a side effect of a change, and any store behaviour
that cannot be proven against a real temporary mount.
