<!--
© 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
SPDX-License-Identifier: MIT

Licensed under the MIT License. See LICENSE in the repository root.
https://ayode.institute
-->

# Sassaby

Sassaby is a Linux filesystem implemented in Go with FUSE that exposes JSON Lines (JSONL) storage as ordinary files, with paths for addressing individual records and arbitrarily nested JSON values.

![A sassaby on the floodplain of the Okavango Delta, Botswana](https://upload.wikimedia.org/wikipedia/commons/thumb/f/f8/Tsessebe_%28Botswana%29.jpg/960px-Tsessebe_%28Botswana%29.jpg)

*A sassaby (Damaliscus lunatus lunatus), the southern African tsessebe, on the floodplain of the Okavango Delta in northern Botswana. Photograph: Paulmaz, CC BY-SA 3.0, via [Wikimedia Commons](https://commons.wikimedia.org/wiki/File:Tsessebe_%28Botswana%29.jpg).*

**Status: initial implementation.** The Go storage engine and go-fuse adapter implement the interface below. Unit, race-detector, protocol-dispatch, and opt-in real-mount tests are included. Read the implementation limits below before using this first version with valuable data.

## Contents

- [Records are the caller's business](#records-are-the-callers-business)
- [Configuration files](#configuration-files)
- [Build and install](#build-and-install)
- [Tests](#tests)
- [Implementation layout](#implementation-layout)
- [Mounting and backing storage](#mounting-and-backing-storage)
- [Naming and path grammar](#naming-and-path-grammar)
- [Directory listings](#directory-listings)
- [JSON values and canonicalization](#json-values-and-canonicalization)
- [Metadata and versions](#metadata-and-versions)
- [Migrating a backing tree](#migrating-a-backing-tree)
- [Reads](#reads)
- [Predicate selection and transfer](#predicate-selection-and-transfer)
- [Record count and atomic append helpers](#record-count-and-atomic-append-helpers)
- [First and last positions and records](#first-and-last-positions-and-records)
- [Writes and record creation](#writes-and-record-creation)
- [Conditional operations and concurrency](#conditional-operations-and-concurrency)
- [Commit lifecycle and durability](#commit-lifecycle-and-durability)
- [Deletion, rename, and touch](#deletion-rename-and-touch)
- [Symbolic and hard links](#symbolic-and-hard-links)
- [Error summary](#error-summary)
- [Implementation limits and operational contract](#implementation-limits-and-operational-contract)
- [Suggested acceptance coverage](#suggested-acceptance-coverage)
- [Background references](#background-references)
- [Checked writes and error diagnostics](#checked-writes-and-error-diagnostics)
- [Versioning and support](#versioning-and-support)
- [License and contribution policy](#license-and-contribution-policy)
- [About ĀYŌDÈ](#about-āyōdè)

## Records are the caller's business

Sassaby is a generic record store: it mounts a directory of JSON Lines files and
exposes addressing, atomic publication and the storage guarantees below. It carries
no record schema, no field vocabulary and no lifecycle rules of its own.

A producer writes what it observed, in its own format, under its own subdirectory
of the root it was given — and readers correlate by walking that tree. The record
contracts, replay/joined views and conformance corpora belong to the projects that
produce and consume them, not to the store.

### Declared secrets are refused at the write boundary

The store is the one place every write passes through, so it is where the fleet's
rule that no declared secret is ever persisted is enforced:

```bash
sassaby mount ~/sassaby/registry --source ./store \
  --redact-env GH_TOKEN --redact-env MODELROUTER_AUTH_TOKEN
```

`--redact-env NAME` resolves NAME from the launching environment; `--redact-value
LABEL=VALUE` supplies a literal. The secret check runs against the canonicalized
JSONL bytes being published, matching the raw value plus its URL-query-escaped,
standard-base64, and raw-URL-base64 forms. Ordinary writes, commits, predicate
deletes, and transactions refuse a match with `EACCES` and do not expose the file
or label; only selected-entry `Delete` returns `*DeclaredSecretError`, which
through FUSE currently maps to `EIO` because the mount's errno adapter does not
recognize that error type. The store never rewrites content, so a writer's own
digest stays valid. An unset or empty `--redact-env` variable, and values shorter
than eight bytes and empty `--redact-value` inputs, are ignored (an empty
`--redact-value` label/value is refused at startup), because a redactor that
mangles innocent text gets switched off. The `redact` package is public and
generic (`Placeholder`, `New`, `Empty`, `Find`, `Replace`), so a writer that
seals a record can redact before sealing with the same implementation.

## Configuration files

Sassaby has no configuration file. The backing root is a launch parameter; the path grammar and the canonical JSONL record format are the whole configuration surface. Following the Antelope user-configuration convention, any future Sassaby user configuration must live under `$XDG_CONFIG_HOME/sassaby/` (default `~/.config/sassaby/`), with `config.json` as the primary file.

## Build and install

Requirements: Linux, Go 1.26 or newer, `fusermount3`, an accessible `/dev/fuse`, and a backing filesystem that accepts user extended attributes. No C compiler or libfuse development headers are needed for the executable. Running `install.sh` (or the mocked installer test) additionally expects `curl`, `tar`, `sha256sum`, and, when Go must be bootstrapped, `python3`; a non-root installer invokes `sudo` for system packages.

```bash
./install.sh --check        # report prerequisites; no changes
./install.sh --dry-run      # describe installation; no changes
./install.sh                # install missing prerequisites, test, build, install
```

The installer supports apt, dnf, pacman, zypper, and apk. Run it as your ordinary user; it invokes sudo only for system packages or loading the FUSE module. If distro Go is too old, it downloads an official Go distribution, verifies its published SHA-256 checksum, and installs it beneath `~/.local/lib/sassaby`. The executable goes to `~/.local/bin/sassaby`; override with `SASSABY_BIN_DIR`. Package/tool installation does not automatically grant a container access to the host FUSE device. `install.sh` installs only `sassaby`; build `sassaby-migrate` separately before converting a tree.

Build manually:

```bash
go build -trimpath -o bin/sassaby ./cmd/sassaby
go build -trimpath -o bin/sassaby-migrate ./cmd/sassaby-migrate
./bin/sassaby mount ~/data --source ~/sassaby-store
# In another terminal:
mkdir -p ~/data/alpha/bravo
printf '%s\n' '{"name":"Kelly"}' > ~/data/alpha/bravo/@charlie
cat ~/data/alpha/bravo/'@charlie[0].name'
fusermount3 -u ~/data
```

The daemon runs in the foreground and handles SIGINT/SIGTERM by unmounting. Source and mount directories are created if absent; neither may contain the other, and the mount point must be empty. Mounts are restricted to the mounting user; this version does not expose `allow_other`.

Options:

| Option | Default | Meaning |
|---|---|---|
| `--source PATH` | Required | Backing root |
| `--max-padding N` | `1048576` | Aggregate implicit filler entries per commit; zero disables gaps |
| `--max-bytes N` | `67108864` | Maximum input or backing-file data bytes; minimum 1024 |
| `--debug` | Off | FUSE protocol tracing |
| `--no-fsync` | Off | Skip all store fsync calls; process-crash durability only, not host/power-loss durability |
| `--control-socket PATH` | None | Local control socket for predicate and transaction clients; a clean absolute path outside both the mount point and the backing root |
| `--redact-env NAME` | None | Refuse a write containing this environment variable's value (repeatable) |
| `--redact-value LABEL=VALUE` | None | Refuse a write containing this literal value (repeatable; prefer `--redact-env`) |

The current engine stages writes and read snapshots in memory. The byte limit bounds individual handles/files, not total daemon memory. JSON nesting is limited to 1,024 containers for resource safety (the decoder accepts a 1,025th empty container at depth 1,024 but rejects a 1,025th container containing a scalar).

## Tests

```bash
go test -race ./...                    # no mount required
go vet ./...
bash tests/install_test.sh           # mocked packages/downloads; requires Python 3
SASSABY_FUSE_TEST=1 go test -race ./...  # actual temporary FUSE mounts
```

Live tests require `/dev/fuse`, `fusermount3`, Bash, and standard Linux utilities. Without the opt-in environment variable, live tests explicitly skip; protocol-dispatch tests still run. Temporary mounts are unmounted during test cleanup.

## Implementation layout

- `cmd/sassaby`: the mount daemon, the checked `write` client, and the `select`/`delete`/`transfer` control clients. `cmd/sassaby-migrate`: one-pass conversion to the table metadata attribute.
- `internal/jsonvalue`: strict JSON streams, duplicate-key and Unicode checks, exact-decimal canonical encoding.
- `internal/reference`: filenames, selectors, and version syntax.
- `internal/store`: per-table serialized mutations, staged handles, metadata/version management, snapshots, atomic replacement, predicate select/delete, control-socket transactions and redo recovery, links, and namespace operations.
- `internal/tablemeta`: the `user.sassaby.table` attribute encoding.
- `internal/predicate`: the constrained jq-style selection grammar.
- `internal/control`: the local Unix control socket and its client, including the `transact` operation.
- `internal/mount`: go-fuse nodes, handles, and Linux integration tests.
- `redact` (module root): the shared redaction implementation.

Directory inode identities derive from the backing device, inode and birth time,
so kernel cache eviction preserves identity while replacement or recreation
changes it. This requires Linux `statx` birth-time support on the backing
filesystem; unsupported directory identity reads fail with `EOPNOTSUPP`.
Ordinary child writes, metadata updates and directory renames preserve identity.
No lifetime directory-identity cache is retained. Virtual JSONL selectors keep
their existing independent inode behavior.

The daemon takes an exclusive advisory lock on the backing root to prevent a second cooperating Sassaby instance from mounting the same source. External writers do not participate in that lock.

## Mounting and backing storage

```bash
sassaby mount ~/data --source ~/sassaby-store
```

`--source` is required and identifies the backing storage root. The mount point is `~/data` in this example. Relative directory paths map directly beneath the backing root.

| Virtual path | Backing path |
|---|---|
| `~/data/alpha/bravo` | `~/sassaby-store/alpha/bravo` |
| `~/data/alpha/bravo/@charlie` | `~/sassaby-store/alpha/bravo/@charlie.jsonl` |

Directories use `/` as the separator. Virtual JSONL files have a required `@` prefix and no filename extension. The backing filename appends `.jsonl`.

FUSE permits user mounts when the host has the necessary FUSE support and mount helper configured. Mount permissions and host configuration still apply. Mount options are documented above.

## Naming and path grammar

- Directory names match `[A-Za-z0-9_-]+`. Dots remain reserved for field references.
  For example, `alpha-host/20261126/183605s001122Z-123-worker` is a valid directory path.
- Base virtual filenames match `@[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?`. Hyphens are allowed inside the name (for example, `@Pets-2` or `@2026-11-26`), including consecutive hyphens, but not at the beginning or end. Uppercase letters and digits are allowed anywhere after `@`, including a leading digit (for example, `@Pets2` or `@2026`). Names are case-sensitive: `@Pets2` and `@pets2` are distinct files.
- Currently, `@` is the only supported file type and always denotes JSONL.
- Invalid file or directory names return `EINVAL`.
- `@`, `=`, `[`, and `]` are reserved syntax, not literal characters permitted inside user names or object keys.
- Object keys additionally forbid `/` anywhere and `_` as their leading character. Leading underscores are reserved for system use at every nesting depth.
- Empty object keys are allowed.
- Object keys may contain spaces, dots, Unicode, and escaped control characters, subject to the restrictions above. Interior underscores are allowed.
- Restrictions apply to decoded keys: JSON escapes do not bypass them.

Paths compose the following selectors:

| Path | Meaning |
|---|---|
| `@charlie` | Entire JSONL data file |
| `@charlie._count` | Read-only record count, followed by metadata |
| `@charlie[_count]` | Write one new record at the current end |
| `@charlie._first` | Read-only first data-record position (`0`) |
| `@charlie._last` | Read-only last data-record position (`count - 1`) |
| `@charlie[_first]` | First data record |
| `@charlie[_last]` | Last data record |
| `@charlie[_last].dataValue` | Key `dataValue` in the last data record |
| `@charlie[3]` | Fourth data record |
| `@charlie[3].delta` | Key `delta` in that record |
| `@charlie[3].pets[0].name` | Nested array element and key |
| `@charlie[3]["first.name"]` | Literal key `first.name` |
| `@charlie[3]["full name"]` | Literal key containing a space |
| `@charlie[3][""]` | Empty key |
| `@charlie[3].name=TOKEN` | Reference with an expected file version |

The first index selects a JSONL record; subsequent indices select array elements. Indices are nonnegative decimal integers. Leading zeros are allowed: `[003]` means `[3]`. Negative indices return `ENOENT`. Other malformed selector syntax returns `EINVAL`; an index larger than a 64-bit unsigned integer returns `EFBIG`.

Dot keys match `[A-Za-z][A-Za-z0-9_]*`, including camelCase names such as `dataValue`. Other allowed keys require a bracket selector containing a JSON string, with JSON escaping. For example, `["first\nname"]` addresses a key containing a newline. Reserved symbols remain prohibited even in quoted keys.

Quote selectors in shell commands to prevent bracket wildcard expansion. A version separator `=` following a filename needs no escaping:

```bash
cat "$HOME/data/alpha/bravo/"'@charlie[3]["first.name"]'
```

Do not put `~` inside single quotes and expect home-directory expansion.

## Directory listings

Directories expose subdirectories and base JSONL files only:

```text
ls ~/data/alpha
bravo

ls ~/data/alpha/bravo
@charlie
```

`@charlie` is a regular virtual file, not a directory. Indexed and nested selectors are directly addressable but are not enumerated by `ls`. Use `cat`, `head`, `tail`, or JSON tools to explore contents.

Unsupported backing entries, such as `notes.txt` or directory `host.example`, are hidden from listings and left untouched. Hidden entries still count when deciding whether a backing directory is empty.

## JSON values and canonicalization

Each data record may be any valid JSON value: object, array, string, number, boolean, or `null`. Nested arrays and objects are supported without a fixed schema.

Sassaby never accepts invalid JSON through writes. Strings require double quotes and correct escaping. Duplicate object keys at any depth are rejected with `EINVAL`. Invalid user keys are likewise rejected.

Canonicalization follows these rules:

1. Sort object keys recursively by Unicode code point, case-sensitively and independently of locale.
2. Remove insignificant whitespace.
3. Preserve array order and JSONL record order.
4. Decode equivalent string escapes and serialize consistently using UTF-8 and required JSON escapes.
5. Preserve Unicode sequences: do not apply NFC or other Unicode normalization. For example, `"\u00e9"` and `"e\u0301"` remain distinct.
6. Reject lone Unicode surrogates with `EINVAL`; accept valid surrogate pairs.
7. Preserve exact decimal numeric values without binary floating-point rounding.
8. Normalize equivalent number spellings: `1`, `1.0`, and `1e0` become `1`; negative zero becomes `0`.
9. Use ordinary decimal notation for nonzero values with `10^-6 <= abs(value) < 10^21`; use deterministic scientific notation outside that range.
10. Store one canonical value per line, terminated by LF. Canonical output has no BOM.

Examples:

| Input | Canonical data |
|---|---|
| `{ "z": 1.00, "a": "\u0061" }` | `{"a":"a","z":1}` |
| `1e-6` | `0.000001` |
| `0.0000001` | `1e-7` |
| `1e21` | `1e21` |

Use strings when spelling matters: `"1.0"` and `"1.00"` remain different.

Write input may contain pretty-printed JSON and successive JSON values. Blank lines and other JSON whitespace are ignored. An initial UTF-8 BOM is accepted and stripped; CRLF is accepted and normalized. These permissions concern input formatting, not unescaped control characters inside strings.

## Metadata and versions

Every successful read ends with a JSON system record:

```json
{"_metadata":{"fileVersion":"TOKEN"}}
```

The token is an opaque content hash; the public interface has no algorithm prefix. It hashes the canonical data bytes, excluding the metadata record. This implementation uses SHA-256 encoded as 64 lowercase hexadecimal characters. Clients should still treat the token as opaque.

Identical canonical data produces the same version. If contents change and later return to the identical canonical state, the original token returns too. This is a content version, not a monotonically increasing revision identifier.

The version is recorded in the backing file's `user.sassaby.table` extended
attribute, together with the table's committed byte length and record count:

```
user.sassaby.table = v1:<sha256>:<data length>:<record count>
```

The record is synthesized on every read; it is never written into a backing file,
which holds canonical data only. A zero-record table has no data lines and still
reads as a single metadata record. The attribute is written to the temporary
inode before the rename that publishes it, so one rename publishes content and
version together, and a rename of a table moves its version with it.

Because the attribute describes the committed content, a whole-file read does not
reparse or rehash the table to confirm it. The recorded length must equal the
file size, so an out-of-band append or truncation is detected without reading the
content; the recorded count answers `._count`, `._first` and `._last` without
reading it either.

### Backing files and extended attributes

Sassaby has no fallback format. A backing file without a usable
`user.sassaby.table` attribute, or whose recorded length disagrees with its size,
returns `EIO` on read and is never adopted, repaired, or silently overwritten.
Convert an existing tree with [`sassaby-migrate`](#migrating-a-backing-tree)
before serving it.

The backing filesystem must accept that attribute. Sassaby probes the source
root at startup and refuses to mount a filesystem that cannot record it. A file
that loses its attribute — through a restore that omitted extended attributes,
for example — is refused rather than guessed at.

**External editors must remove the attribute whenever they alter backing data.**
Retaining it leaves Sassaby trusting a stale version. This is an explicit trust
contract, not automatic detection of arbitrary external changes. External
in-place edits also bypass snapshot and locking guarantees. Merely removing
`user.sassaby.table` and remounting makes reads fail with `EIO`/`ErrUnmigrated`;
after editing while unmounted, run `sassaby-migrate --apply` to validate the
canonical content and record the new attribute/version before remounting.

Whole-table reads and `stat` trust the recorded metadata and return the backing
bytes without re-parsing; malformed backing data is detected as `EIO` on
selector reads, control `select`/delete, and mutation commits. Malformed
backing data encountered during validation or selection returns `EIO`; partial
updates are rejected. A malformed table whose attribute still matches its
size can be repaired by a valid whole-file replacement. Users can inspect source
bytes by reading backing storage directly.

## Migrating a backing tree

The pre-attribute format kept the version in a trailing `_metadata` record. The
store no longer reads or writes that record as metadata, so an existing tree must
be converted once:

```bash
sassaby-migrate [--apply] [--max-bytes N] [--quiet] ~/sassaby-store
```

Without `--apply` it reports what it would do and changes nothing.

The run takes the store's exclusive lock, so stop any Sassaby instance serving
the tree first. For every legacy table it removes the trailing metadata record and
records the version, data length and record count in the attribute; a canonical
table without a trailing record is converted by adding the attribute, and an
already-converted table is left unchanged. Each table's version is preserved, so
a token obtained before the conversion remains valid afterwards.

`--max-bytes` defaults to 64 MiB and must be positive. Exit status is `2` for
flag/argument/runtime errors and `1` when any file is refused (including dry-run
refusals); `--quiet` suppresses per-file migrated/would/ignored/stale lines but
still prints refusals and the final summary. A FUSE-mounted path is refused, and
symbolic links or invalid table names are ignored.

The conversion is per-file atomic: the new content is written beside the
original, the attribute is set on that inode, the file is synced, and one rename
publishes it. A post-rename directory-sync failure returns a refusal after the
file has already been replaced. The run is idempotent and reports what it did,
but a re-run verifies each converted table by reading it, so it costs a full
pass over the tree even when nothing changes. It refuses a file it
cannot convert — a metadata record whose token does not describe its data,
non-canonical content without one, a hard-linked table, a file beyond
`--max-bytes`, or a filesystem that cannot record the attribute — and exits
nonzero without touching it (except for that post-publication sync failure).

## Reads

Whole-file reads return the canonical records followed by metadata (whole-table
reads trust the recorded metadata and return backing bytes without re-parsing;
malformed data is detected on selector reads, control operations, and commits):

```jsonl
{"name":"Kelly"}
{"name":"Juniper"}
{"_metadata":{"fileVersion":"TOKEN"}}
```

A selected string returns its JSON encoding, including quotes:

```bash
cat 'alpha/bravo/@charlie[0].name'
```

```jsonl
"Kelly"
{"_metadata":{"fileVersion":"TOKEN"}}
```

Selected arrays and objects are serialized on one line. Clients can pretty-print externally, for example with `jq`. A selected `null` returns `null`; it is not absence.

Missing records, missing keys, out-of-range array indices, and invalid traversal through an existing scalar or wrong container shape return `ENOENT`. For example, with `{"delta":42}`, `.delta` returns `42`, while `.delta.name` is not found.

Reported sizes from `stat` and directory listings match the readable output,
including the synthesized metadata record, for whole tables and for selectors.
A backing file holds the data only, so a whole table's backing file is one
metadata record shorter than the size reported through the mount. Readers that
trust `stat` — `cat`, `cp`, `tail` — therefore receive the record and can obtain
the version the usual way.

Each open reader retains a consistent snapshot: data and metadata describe the same version. An open backing-file descriptor can supply this snapshot when all Sassaby mutations use replacement rather than in-place changes. Existing readers finish even after replacement or deletion; new opens after deletion return `ENOENT`.

## Predicate selection and transfer

A Sassaby collection is a live registry, not a permanent history log. When a
record leaves the live set, the operator can move it to a flat per-issue log and
delete it from the collection. The predicate commands are the supported way to
do that; they are not a general jq.

### Control socket

Predicate **deletion** runs inside the mount daemon, under the table mutation
lock, selecting and deleting in one critical section, so a concurrent append
cannot slip between the selection and the deletion. A standalone `select` takes
no lock and reads one snapshot. Start the daemon with a local control socket:

```bash
sassaby mount ~/data --source ~/sassaby-store \
  --control-socket /run/user/1000/sassaby.sock
```

The socket must be outside the mount point and the backing store. It is created
with mode `0600`, accepts only the mounting UID (`SO_PEERCRED`), and is removed
on clean shutdown. The predicate CLI (`select`, `delete`, `transfer`) resolves the socket from `--socket` or `SASSABY_SOCKET`; `mount` takes `--control-socket`.

### Selection grammar

A predicate is a dotted field path, an equality (`=` or `==`) or inequality
(`!=`), and a string, number, boolean or `null` literal. Comparisons combine with
`and`, `or` and parentheses. An optional `select(...)` wrapper is accepted.
Paths traverse objects only with field-name characters `[A-Za-z0-9_-]`; array
indexing, quoted keys, and keys containing dots/spaces are unsupported. Keywords
(`select`, `and`, `or`, `true`, `false`, `null`) are lowercase-only. Single- and
double-quoted strings differ in escaping: single quotes treat `\` as escaping
only the next character with no JSON escape decoding, while double quotes use
JSON decoding.

```text
.issue = "ayode-institute/codermerlin.academy-backend#8591"
.ticket = 11 and .state = "failed"
(.state = "queued" or .state = "active") and .ticket != 3
.done = true and .error = null
```

Strings accept single or double quotes; numbers compare by exact-decimal value,
so `11`, `11.0` and `1.1e1` are equal. A missing field makes `=` false and
`!=` true. There are no functions, arithmetic, regular expressions, pipes or
code execution.

### Reading

```bash
# Matching JSONL records
sassaby select --socket "$SOCK" --where '.issue = "o/p#1"' _index/@pendingLeases

# One envelope with the source version
sassaby select --socket "$SOCK" --where '.issue = "o/p#1"' --json _index/@pendingLeases
```

Plain `select` prints matching record lines only; use `select --json` to obtain
the table `version` for a conditional delete. `delete` writes deleted records to
standard output and a summary to standard error; `--quiet` suppresses only that
stderr summary, and `--json` emits `version`, `count`, and `records`.
`transfer --json` emits `version`, `count`, `transferred`, and `destination`.

### Deleting

```bash
sassaby delete --socket "$SOCK" \
  --where '.issue = "o/p#1"' \
  --if-version "$VERSION" \
  _index/@pendingLeases
```

The delete is evaluated under the table lock. A stale `--if-version` returns
`ESTALE` and changes nothing. Without `--if-version`, the current matching
records are deleted; use the versioned form when the caller selected them first.
On `delete`, `--if-version` is the table precondition; on `transfer` it is an
upfront CLI check against the just-selected snapshot and returns a generic CLI
error (not `ESTALE`, and no log is written), while the delete always uses the
selected snapshot version. `transfer` with zero matching records leaves the
destination untouched.

### Transferring to a flat issue log

```bash
sassaby transfer --socket "$SOCK" \
  --where '.issue = "o/p#1"' \
  --to ~/eland/o-p/1/logs/leases.jsonl \
  --mkdir \
  _index/@pendingLeases
```

`transfer` is **log first, delete second**:

1. select the matching records and the source version;
2. append records not already present in the destination, by canonical JSON line;
3. fsync the destination;
4. delete the selected records if the collection is still that version.

The destination is a plain file chosen by the CLI; the daemon never writes
outside the store. The daemon reports its backing and mount roots on an `info`
request, and `transfer` refuses a destination path lexically under either one, so
a typo cannot turn the flat log into a second write through the mount. There is
no cross-file transaction: a crash after the log write can leave the records in
both places, and a retry deduplicates the log before retrying the delete. A
concurrent append changes the version, so the delete is refused with `ESTALE`;
rerun the transfer.

### Protocol

The control protocol is newline-delimited JSON, version 1, one request per
connection:

```json
{"v":1,"op":"info"}
{"v":1,"op":"select","path":"_index/@pendingLeases","where":".issue=\"o/p#1\""}
{"v":1,"op":"delete","path":"_index/@pendingLeases","where":".issue=\"o/p#1\"","ifVersion":"..."}
{"v":1,"op":"transact","ops":[{"op":"get","path":"_index/@pendingLeases"}]}
```

The response carries `version` and, when non-empty, `records` and `count`
(zero-valued fields omitted; `info` carries `roots`); `transact` responses carry
ordered `results`; on failure it carries a stable `errno` (`ENOENT`, `EEXIST`,
`ESTALE`, `EINVAL`, `EACCES`, `ENOTDIR`, `EFBIG`, `EIO`) in `errno` plus a
human string in the `error` field. Requests are limited to 64 KiB (over-limit or
non-v1 requests return `EINVAL`), `transact` requests to 256 operations (over
`EFBIG`, empty `ops` `EINVAL`, null `records` rejected, empty array accepted),
and responses to 16 MiB (`EFBIG`). A `delete` control response's `version` is
the post-delete current table version, while a `transact` delete result reports
the prior version.

### Transactions

`transact` is one request/response primitive for an ordered batch of
whole-table operations. There are no `begin`, `commit`, or `abort` sessions,
snapshot handles, or streaming responses.

```json
{"v":1,"op":"transact","ops":[
  {"op":"get","path":"_index/@leases"},
  {"op":"create","path":"_index/@archive","records":[{"ticket":1}]},
  {"op":"append","path":"_index/@archive","records":[{"ticket":2}]},
  {"op":"put","path":"_index/@leases","records":[{"ticket":3}],"ifVersion":"TOKEN"},
  {"op":"delete","path":"_index/@obsolete"}
]}
```

Each operation names a whole-table path; selectors, helpers, and embedded
version tokens return `EINVAL`. Internal symlinks resolve to whole tables the
same way predicate control operations resolve them. The operations are:

- `get`: returns the table's canonical `records`, current `version`, and
  `count`; a missing table returns `ENOENT`.
- `put`: replaces all records, creating the table when absent. `records` is
  required and may be an empty array.
- `create`: creates a table; an existing table returns `EEXIST`. `records` is
  required.
- `append`: appends `records`, creating the table when absent. An empty append
  leaves an existing table unchanged and creates an empty table when absent.
- `delete`: deletes the whole table and returns its prior `version` and record
  `count`; a missing table returns `ENOENT`.
- `ifVersion`: optional on `get`, `put`, `append`, and `delete`. It checks the
  table's version at that point in the batch, including earlier in-batch
  changes. A mismatch or a versioned missing table returns `ESTALE`; it is
  rejected on `create`.
- `records`: required for `create`, `put`, and `append`; forbidden for `get`
  and `delete`. Each record is one JSON value and is canonicalized with the
  same validation as a normal write; invalid JSON, duplicate keys, reserved
  keys, and metadata records return `EINVAL`.

The response is an ordered `results` array parallel to `ops`:

```json
{"results":[
  {"op":"get","path":"_index/@leases","version":"...","records":[...],"count":3},
  {"op":"append","path":"_index/@archive","version":"...","count":2}
]}
```

`get` carries `records` when non-empty; every result carries `op`, `path`,
`version`, and `count` (empty tables and deletes report `count` as the relevant
record count).

A transaction takes the store namespace read lock across prepare and
publish/cleanup, and takes all touched table locks in sorted path order, loads
each table once, and applies operations in request order with read-your-writes
inside the batch. All operations, redaction rules, per-table byte limits, and the
full response size are validated before publication. Failures during validation
or operation application before publication leave no table changes. After the
redo journal is durable, a publication or directory-sync failure returns an
error and poisons further mutations; already-published tables remain changed and
startup recovery completes the batch on restart.

For a committed batch, final replacement files and a redo journal are staged
under the hidden `.sassaby-transactions/` directory and fsynced before the
commit point; publication then replaces or removes each table and syncs the
affected directories. Startup recovery rolls a committed journal forward
idempotently and removes incomplete pre-commit staging. Publication is
per-table atomic replacement, so existing single-table snapshots remain
consistent; a FUSE reader that opens several tables during a commit is not
covered by a cross-table read lock.

## Record count and atomic append helpers

```bash
cat ~/sassaby/alpha/bravo/@pets._count
printf '%s\n' null > ~/sassaby/alpha/bravo/'@pets[_count]'
# Checked commit errors, including version conflicts:
printf '%s\n' '{"name":"julia"}' | sassaby write ~/sassaby/alpha/bravo/'@pets[_count]'
```

`@pets._count` returns the number of data records as a JSON integer, then
metadata for the same snapshot. The metadata trailer itself is not counted. The
count is maintained in the backing file's metadata attribute, so reading it does
not read the table:

```jsonl
4
{"_metadata":{"fileVersion":"TOKEN"}}
```

An existing empty file has count zero. Reading the count of a missing file
returns `ENOENT`. Writes and deletion of `._count` return `EROFS`.

Because the count is recorded rather than counted, `._count`, `._first` and
`._last` do not parse the table and still answer when its data is malformed;
selector reads of that same table return `EIO`.

`@pets[_count]` accepts exactly one JSON value after stripping optional trailing
metadata. It resolves the end index at commit under the table's mutation lock,
so concurrent writers append separate records without overwriting each other.
A missing file starts with zero records; successful writes create the file. Parent directories must already exist
(use `mkdir -p`). No padding is needed. Empty input, multiple values,
or invalid JSON return `EINVAL` without modifying the file. Use `>` with this
helper; `>>` / `sassaby write --append` remain reserved for whole-file paths.

Reading, statting, or deleting `[_count]` returns `ENOENT`: it denotes the next
record, which does not exist yet. A repeated flush/fsync with no new writes does
not append again. Each new committed write through this helper appends at the
then-current end.

Both helpers accept `=TOKEN`. Count reads check the version of their snapshot;
append writes check the whole-file version at open and again at commit. If a
concurrent writer changes that version, the conditional append returns `ESTALE`
instead of appending. A version precondition on a missing file also returns
`ESTALE`.

These helpers apply only directly to a JSONL base filename. Nested forms such
as `@pets[0]._count` or `@pets[_count].name` are rejected with `EINVAL`.
They are synthetic paths and are not added to directory listings. Renaming
helpers and changing their permissions or timestamps are unsupported
(`EOPNOTSUPP`). User object keys beginning with `_` remain prohibited.

## First and last positions and records

`@table._first` returns the JSON integer `0`; `@table._last` returns the
zero-based position of the last data record, `count - 1`. Each includes the
normal metadata trailer for that snapshot. They return positions, not records.
Writes and deletion of these dot helpers return `EROFS`.

`@table[_first]` and `@table[_last]` select the corresponding data record.
Bracket forms compose with ordinary selectors, for example
`@table[_last].dataValue` or `@table[_first].items[0]`. Selection follows JSONL
file order, not a timestamp sort, and excludes the metadata trailer. A `null`
record still has a position. A single-record table has both positions equal
to `0`. All four forms return `ENOENT` for empty or missing tables.

Each new open resolves against the current table; existing readers retain
their data and metadata snapshot. Bracket-selector writes and deletion behave
like ordinary selectors, but resolve the position under the table's mutation lock at
commit time. They require an existing, nonempty table; use `[_count]` to append.
If the table becomes empty before a staged write commits, the commit returns
`ENOENT`. An unconditional write may target a different record after an append
or deletion. All four forms accept `=TOKEN`, with the usual snapshot and commit
version checks (`ESTALE` on mismatch, including a versioned missing table).

These helpers apply only at the table level. Dot position helpers are terminal;
`@table._last.dataValue`, `@table[0]._first`, and `@table[0][_last]` return
`EINVAL`. Synthetic helper paths are absent from directory listings; renaming
them or changing their permissions or timestamps returns `EOPNOTSUPP`.

## Writes and record creation

```bash
mkdir -p alpha/bravo
printf '%s\n' '{"name":"Kelly"}' > 'alpha/bravo/@charlie'
printf '%s\n' '"Juniper"' > 'alpha/bravo/@charlie[0].name'
```

- Whole-file writes replace all data records.
- Ordinary selector writes replace exactly one selected value; `[_count]` appends one new record.
- Missing keys and intermediate containers are created.
- Existing intermediate values are replaced with the container needed to satisfy the reference. Writing `"Alice"` to `.delta.name` over `{"delta":42}` yields `{"delta":{"name":"Alice"}}`.
- Writes beyond the end extend JSONL records or nested arrays, padding skipped entries with `null`.
- Missing backing files are created automatically. Parent directories must already exist; missing parents return `ENOENT`. Use `mkdir -p` to create them.
- If an actual regular file occupies a required parent-directory component, return `ENOTDIR`; do not replace that file with a directory.
- Input with invalid JSON, duplicate keys, or prohibited keys returns `EINVAL` without committing any changes.

Selector writes require exactly one value after metadata stripping. Two values are rejected; a single array containing two values is accepted.

### Metadata stripping and empty input

A trailing system metadata record is stripped from write input. Its version is **not** a precondition. Only the destination path's `=TOKEN` establishes a precondition.

After stripping metadata and ignoring formatting whitespace:

| Input/operation | Result |
|---|---|
| No values, whole-file replacement | Zero data records |
| No values, append to existing file | No added records |
| No values, append to nonexistent file | Create an empty versioned file; parents must exist |
| No values, selector write | `EINVAL` |

This supports reading and writing back a file without persisting duplicate metadata records.

### Padding limit

The default maximum is **1 Mi entries (1,048,576)** of implicit filler per write, configurable at mount time. This is an entry count, not a byte allowance. Count padding across the entire operation, including JSONL and all nested arrays. Exceeding the limit returns `EFBIG` and changes nothing.

### Appends

```bash
printf '%s\n' '{"name":"Kelly"}' >> '@charlie'
```

Appends are supported for whole JSONL files only. Selector appends are rejected. Parse and validate all staged values before appending anything: one invalid or incomplete value rejects the entire commit with `EINVAL`.

After a successful append `fsync`, additional writes on that handle append only newly staged input. Already committed input is not appended twice.

## Conditional operations and concurrency

Append `=TOKEN` to a file reference to require a particular whole-file version:

```bash
cat '@charlie[0].name=TOKEN'
printf '%s\n' '"Juniper"' > '@charlie[0].name=TOKEN'
printf '%s\n' '"Kelly"' >> '@charlie=TOKEN'
rm '@charlie[0]=TOKEN'
mv '@charlie=SOURCE_TOKEN' '@delta=DESTINATION_TOKEN'
```

- Read, replacement, append, deletion, and whole-file rename preconditions are supported.
- A mismatch returns `ESTALE` and changes nothing.
- A precondition on a nonexistent file also returns `ESTALE`.
- An empty token after `=` returns `EINVAL`.
- Directory version specifiers return `EINVAL` in this version.
- Validate syntax first, then version, then resolve selectors. A stale reference returns `ESTALE` even if its selected entry is now missing.
- Compare the version and perform the mutation under the same logical-file lock. Source/destination rename checks must be coordinated with the move.
- Unconditional mutations apply to the latest state at commit time. Independent key changes are preserved; conflicting changes follow commit order. Whole-file replacement replaces everything.
- Indices are positions, not stable record IDs. An unconditional indexed mutation can target a different record after a preceding deletion shifts indices. Version preconditions detect these stale-state conflicts.

A successful conditional commit advances that open handle's expected version to the version it produced. Further commits can proceed if nobody else changes the file. A failed conditional commit never silently advances the expected version: after `ESTALE`, reread and reopen with a fresh token. Preserve staged input until the failed handle closes.

If a file existed at writer-open time and is deleted before commit, reject with `ESTALE` rather than recreating it. This initial implementation also returns `ESTALE` if that logical target is renamed while a writer remains open.

## Commit lifecycle and durability

Writes may arrive in multiple chunks. Stage them privately until close or explicit `fsync`, then validate and commit the complete input.

- Failed commits that fail before publication leave existing data and namespace unchanged, including any files or padding that would otherwise have been created. A failure after the rename — for example a directory sync failure — can leave the new state visible; see the post-publication caveat under Implementation limits.
- An unsuccessful `fsync` retains staged input for correction and retry.
- A successful `fsync` marks the staged state committed. Close without additional writes does not commit again.
- Close-time errors must be surfaced using appropriate FUSE flush handling; FUSE release errors cannot serve as the commit error channel.
- Callers must check close/flush/fsync errors. Duplicated descriptors require careful lifecycle handling.
- Successful commits are durable by default: write the replacement's data and its metadata attribute, sync the temporary file, publish it with one rename, and sync affected directories before reporting success.
- `--no-fsync` explicitly disables every store fsync (replacement files, directories, namespace operations, and transaction staging/journal/publication/cleanup). Replacement, version attributes, locking, validation and the redo-journal protocol remain in place, so normal operation and process crashes while the kernel stays up retain their behavior; however an OS crash, power loss or filesystem failure may lose or reorder committed state, leave stale or partial file contents, or prevent transaction recovery. Use it only where that reduced guarantee is intended; the default remains fully fsynced.

Atomic replacement keeps the metadata and data together: the version attribute
travels on the inode that the rename publishes. Existing ownership, permission
bits, ACLs, and extended attributes are preserved, except for the version
attribute, which always describes the replacement; inability to preserve the
others aborts the update (listing xattrs on a filesystem reporting `ENOTSUP` is
skipped instead of aborting). New files and explicitly created directories honor
the caller's umask; transaction-created tables use fixed mode `0666` and
transaction directories `0700` because control-socket callers have no FUSE
caller umask.

These are intended guarantees. In particular, failures occurring after publication need an explicit commit/recovery design; a sequence of renames alone is not a general multi-file transaction.

## Deletion, rename, and touch

| Operation | Behavior |
|---|---|
| Delete JSONL record | Remove it; shift later indices down |
| Delete nested array element | Remove it; shift later indices down |
| Delete object key | Remove the key |
| Delete nonexistent selected entry | `ENOENT` |
| Rename whole file | Supported; atomically replace existing destination |
| Rename directory | Supported subject to ordinary directory constraints |
| Move/rename involving selectors | Rejected in this version |
| Missing rename destination parents | Return `ENOENT`; create parents explicitly before renaming |
| Remove nonempty directory | `ENOTEMPTY` |
| `touch` absent base file | Create empty versioned file |
| `touch` existing base file | Update timestamps; content hash unchanged |

Deleting an entry is not equivalent to writing `null`: `null` remains an existing value. Recursive removal through `rm -r` is a sequence of operations, not one atomic transaction. Unsupported hidden backing entries prevent directory deletion and are preserved.

## Symbolic and hard links

Create directory and whole-file aliases through the mount with ordinary `ln -s`:

```bash
mkdir -p ~/sassaby/alpha/bravo
cd ~/sassaby
ln -s alpha/bravo shortcut
readlink shortcut
rm shortcut                 # removes only the link; alpha/bravo remains
ln -s alpha/bravo/@pets @alias
rm @alias                   # removes only the link; @pets remains
```

Link names follow the directory or base-file naming rules. Plain names may link
to directory paths, selected values, or read-only helpers; `@` names always
link to whole tables. Plain names cannot alias whole tables, and `@` names cannot
alias selected values. Selector/helper/version paths are not supported as link
names. Selected targets may include `=TOKEN`; whole-table version targets and
the write-only `[_count]` target are unsupported. Relative targets and absolute
targets inside the current mount are accepted, including dangling targets.
Targets outside the mount are rejected with `EACCES`. Parent directories for
new links must exist. Existing names return `EEXIST`; links never overwrite them.

Links are stored as real backing symlinks, translating whole-file targets to
`.jsonl` names. Selected targets retain their virtual selector text and are
resolved through the mounted filesystem on each open. Absolute mount targets are normalized to relative backing paths;
`readlink` presents a relative virtual target. This keeps links usable after
remounting at another mount point. Directory listings report links as links,
including dangling links. Normal `mkdir`, `mkdir -p`, `ln -s`, `readlink`, `rm`,
and `rmdir` work without placeholder directories.

For a mount at `sassaby`, create a dynamic value alias with:

```bash
ln -s '@table[_last].dataValue' sassaby/mostRecentDataValue
cat sassaby/mostRecentDataValue
```

The relative target starts in the link's containing directory: do not prepend
another `sassaby/`. After appending a record, the next `cat` reads its `dataValue`
and metadata. An already-open reader keeps its earlier snapshot. Removing or
renaming the link leaves the table intact. If the table is empty or the selected
field is missing, reading the link returns `ENOENT` until the value exists again.

Backing-storage links follow these rules:

- Follow symbolic links only when resolved targets remain inside the backing root; otherwise return `EACCES`.
- Link loops return `ELOOP`.
- Aliases share target locking and version state.
- Writes through aliases update the target and preserve the symbolic link.
- Reads through dangling links return `ENOENT`.
- Unconditional writes through dangling whole-table links create the target within the backing root when its parents exist. Selected-value links follow their selector's creation rules; first/last selectors require a nonempty table. Conditional writes to a missing table return `ESTALE`.
- Deleting a whole-file alias removes only the link. Deleting through a selector modifies the target.
- A precondition on alias deletion checks the target version, then removes only the link.
- Renaming an alias moves the link itself, not the target.
- Relative link text is preserved during rename, even if resolution changes or the link becomes dangling. Access still enforces the backing-root boundary.
- Reads of backing files with multiple hard links are supported, but mutations are rejected. This includes a whole-file replacement.

Deleting directory links, dangling links, or loop links removes the link itself. Use `rm` or `unlink` for links; `rmdir` is for actual directories. Link resolution remains confined to the backing root.

## Error summary

These are errno values returned through the filesystem. The calling utility chooses its own process exit code; errno 2 (`ENOENT`) does not require a command such as `cat` to exit with code 2.

| Error | Agreed uses |
|---|---|
| `ENOENT` | Missing entries; invalid read traversal; negative indices; dangling-link reads |
| `EINVAL` | Malformed syntax; invalid names/JSON/keys; duplicate keys; selector value-count violations; empty version token; directory version specifier |
| `EEXIST` | Creating a table that already exists |
| `ESTALE` | Version mismatch or missing versioned target; previously existing write target deleted before commit |
| `EIO` | Malformed backing data encountered during selector/control/commit validation (whole-table reads trust metadata); missing or unusable attribute (`ErrUnmigrated`); non-`Errno` store errors including selected-entry secret deletion |
| `EROFS` | Writes or deletion of `._count`, `._first`, or `._last` |
| `EFBIG` | Aggregate implicit padding exceeds configured limit; an input or backing file exceeds `--max-bytes`; an index overflows; control `transact` exceeds 256 operations or a response exceeds 16 MiB |
| `ENOTDIR` | Regular backing file blocks a required directory component |
| `ENOTEMPTY` | Directory still contains entries, including hidden unsupported entries |
| `EACCES` | Symbolic link resolves outside backing root; a write/commit/predicate-delete/transaction contains a declared secret |
| `ELOOP` | Symbolic-link loop or excessive traversal |
| `EOPNOTSUPP` | Selector/helper rename, chmod or times unsupported; directory birth time or unsupported rename flags |
| `EMLINK` | Mutation of a hard-linked table is rejected |

Selector renames continue to return `EOPNOTSUPP`, selector appends `EINVAL`,
and hard-link mutation rejection `EMLINK`.

## Implementation limits and operational contract

The initial implementation has the following explicit boundaries:

- **Directories:** Missing directories return `ENOENT` and are never created by file writes, renames, or symlink creation. Create them explicitly with `mkdir -p`. There is no implicit-directory compatibility mode.
- **Close versus duplicated descriptors:** FUSE sends flush requests for individual descriptor closes, without identifying the final close of a shared open description. The adapter uses `/proc/<pid>/fd` to avoid publishing Bash's preliminary empty redirection flush. Nonempty flushes are commit boundaries. Arbitrary duplicated/forked-handle transaction boundaries are not guaranteed; use a single descriptor and explicit `fsync` for reliable commit/error handling. Unreadable procfs or several independent opens of the same path in one process can make empty-flush detection ambiguous. Release discards staging; it never silently commits unreportable errors.
- **Shell exit status:** sequential writes reject definitively invalid JSON during `write()`, so inputs such as bare `julia` produce an immediate shell error. Incomplete JSON, version conflicts, and other commit-time failures can still escape shell builtin exit-status reporting. Use `sassaby write` for checked writes. Rejected write/flush/fsync operations are logged to the daemon’s stderr even without `--debug`; consecutive identical errors on a handle are suppressed (a successful operation or a different error resets this). Identical rejection lines repeated within the same UTC minute are aggregated: the first occurrence is logged immediately, and when the minute closes a summary line carries the total count as `(x N)`.
- **Crash recovery:** replacement files are synced before rename; affected directories are synced before success. Pre-publication failures clean up temporary files. A crash can leave hidden temporary files for single-table operations; a committed `transact` batch leaves a redo journal under `.sassaby-transactions/`, and startup recovery (which runs before the store serves requests) rolls it forward or removes incomplete pre-commit staging. If a directory sync fails after publication, the new state may already be visible: the operation returns an error and further mutations are blocked until remount. It cannot truthfully promise rollback after that publication point. With `--no-fsync`, none of these fsync barriers are executed, so that recovery guarantee applies only to process crashes while the kernel remains running, not OS crash or power loss.
- **External backing edits:** edit only while unmounted, remove `user.sassaby.table`, run `sassaby-migrate --apply` to validate canonical content and record the new attribute/version, then remount; merely removing the attribute and remounting makes reads fail with `EIO`/`ErrUnmigrated`. Internal symlink resolution is constrained with root-relative filesystem operations, but concurrent external writers are outside the snapshot/locking contract. Recorded versions are trusted by design.
- **Open writers and renames:** this implementation conservatively returns `ESTALE` after a target is renamed, deleted, or replaced by a namespace rename. Reads already opened keep their snapshot. This resolves the deferred writer-rename behavior conservatively rather than silently recreating the old path.
- **Metadata/permission APIs:** ownership, mode, ACLs, and xattrs are preserved on replacements. `chmod` and timestamps are supported for base files; arbitrary ownership changes and mounted xattr editing are not exposed. Multiuser mounts are not enabled. Synthetic file ACL authorization is not advertised as a multiuser interface.
- **Performance:** a table's version, committed length and record count come from its metadata attribute, so metadata-only `stat`, directory lookups, `._count`, `._first`, `._last`, and whole-table metadata-only preconditions cost one open and one `getxattr` rather than a parse or a full read. Conditional whole-table replacement and selector operations still read/parse the current table at commit; appends rewrite the table. A mutation serializes only against mutations of the same table and against namespace operations; reads take no store lock, because a read is one open of one inode. A `transact` batch serializes against every touched table and namespace operation and holds the namespace read lock across prepare and publish/cleanup; startup journal recovery runs before requests are served.

- **Transactions:** `transact` publishes each table by atomic replacement under the sorted table locks, with the durable redo journal described under [Transactions](#transactions). It does not add a cross-table reader lock or a FUSE transaction session; readers that open several tables during a commit can observe different generations.

String encoding follows Go's JSON encoder with HTML escaping disabled (required JSON escapes and deterministic escapes for U+2028/U+2029 remain). Scientific notation uses lowercase `e`, no plus sign, no leading exponent zeros, one nonzero digit before the decimal point, and no trailing fractional zeros. Zero is `0`. The hash input is the canonical data lines including each terminating LF; zero records hash the empty byte sequence.

Multi-table atomic batches are available to control-socket clients through `transact`; the filesystem path retains per-table mutation guarantees only.

## Suggested acceptance coverage

Implemented tests cover the core cases below; crash fault injection and every possible permissions/filesystem failure are not yet exhaustively covered:

- Path mapping, naming, quoted selectors, nested traversal, missing entries, and precise error precedence.
- Every JSON value type; duplicate/reserved keys; Unicode escapes and surrogates; exact-decimal canonicalization; deterministic ordering and hashes.
- Whole-file/selector reads with metadata, zero-record files, metadata stripping, and backing metadata initialization/repair.
- Nested writes and replacement, aggregate null padding limits, pretty-printed multi-value input, and all-or-nothing validation.
- Conditional reads and mutations, concurrent independent updates, index shifts, same-content versions, and conditional rename checks.
- Snapshot reads during replacement/deletion; chunked writes; fsync retries; repeated flushes; append commits without duplication.
- Missing-parent rejection, explicit directory creation, symlink lifecycle, failed-operation cleanup, durability/recovery fault injection, and permission/mode/xattr preservation (ACL preservation is implemented but not exercised by the current tests).
- Control-socket `transact` batches: ordered read-your-writes, versioned rollback, create/append/delete combinations, canonical validation, redaction and byte-limit refusals, operation/response bounds before publication, journal replay after crashes at each publication stage, and concurrent opposite-order batches.
- Symlink boundaries and aliases, dangling links, loops, relative-link moves, and hard-link mutation rejection.
- Real shell integration using cat, redirection, append, rm, mv, touch, stat, and directory listings—not just direct callback tests.

## Background references

- [libfuse](https://github.com/libfuse/libfuse)
- [Linux FUSE documentation](https://docs.kernel.org/filesystems/fuse/fuse.html)
- [Linux rename semantics](https://man7.org/linux/man-pages/man2/rename.2.html)


## Checked writes and error diagnostics

Shell quotes are removed before data reaches Sassaby. Thus, `echo 'julia'`
sends invalid JSON; the JSON string must include double quotes:

```sh
printf '%s\n' '"julia"' | sassaby write ~/sassaby/alpha/bravo/'@pets[3].name'
printf '%s\n' '{"name":"kelly"}' | sassaby write --append ~/sassaby/alpha/bravo/'@pets'
```

`sassaby write [--append] [--max-bytes N] PATH` reads standard input,
validates it before opening the mounted path, then checks write, fsync, and
close errors. Success exits zero; a rejected operation exits nonzero with an
explanation on stderr. The default input limit is 64 MiB; the mount's own
limits also apply. Append is allowed only for whole files. Filename version
preconditions (`=VERSION`) work as with shell redirection.

Ordinary shell redirection remains supported. Sequential input is checked
as it arrives, but incomplete valid prefixes are allowed so programs can
write JSON across multiple system calls. Final validation happens at commit.
For example, a lone `{` cannot be rejected until the writer finishes.
Some shell builtins ignore close errors, so their exit status cannot reliably
confirm such a write. Seek-based edits are also validated at commit.

The daemon logs rejected write, flush, and fsync operations to stderr with
the operation, mounted path, caller PID, errno, and reason. It does not dump
the input payload. Invalid input is rejected with EINVAL; stale filename
versions use ESTALE. Rejected staging does not publish earlier valid chunks
or implicit padding. Applications using file descriptors should check
write, fsync, and close; they can correct rejected staging by truncating and
writing valid input again.

Version references now use `=TOKEN`; the former `!TOKEN` and `~TOKEN` syntaxes are rejected. Existing stored version tokens are unchanged, but the metadata location moved to the `user.sassaby.table` attribute; see [Migrating a backing tree](#migrating-a-backing-tree). Index selectors remain `[n]`; parentheses are not supported and would also require shell quoting.

## Versioning and support

Releases are tagged on `main` and the module path is
`github.com/ayode-institute/sassaby`, so `go get` resolves the latest tag and
[pkg.go.dev](https://pkg.go.dev/github.com/ayode-institute/sassaby) renders the
exported packages: the root `sassaby` package (`LicenseText`) and `redact`, the
implementation of value redaction this project shares with the rest of the fleet.
Everything under `internal/` is private and may change in any release.

The predicate and transaction control surface (`select`, `delete`, `transfer`,
the `transact` protocol operation, `--control-socket`) and per-table locking are
on `main` after `v0.5.0`; `go get`/`go install ...@latest` still yields
`v0.5.0`, so use `@main` until a release includes them.

This is an initial implementation: no long-term support series, deprecation window,
or compatibility promise is offered yet. The guarantees stated in this README are
the ones intended to hold; the explicit gaps listed under
[Implementation limits and operational contract](#implementation-limits-and-operational-contract)
are the ones knowingly not met. A file's `fileVersion` is a content hash, not a
revision sequence, so it does not order releases of Sassaby itself.

Report problems against the current `main`. [SECURITY.md](SECURITY.md) states what
is supported and how to report a vulnerability privately; [CONTRIBUTING.md](CONTRIBUTING.md)
describes the development checks.

## License and contribution policy

Sassaby is licensed under the [MIT License](LICENSE). Source headers carry the
ĀYŌDÈ notice and `SPDX-License-Identifier: MIT`.
See [CONTRIBUTING.md](CONTRIBUTING.md) for contributions and
[SECURITY.md](SECURITY.md) for private security reporting.

[THIRD-PARTY-NOTICES.txt](THIRD-PARTY-NOTICES.txt) preserves dependency notices.
The binary embeds the full project license and those notices; display them with
`sassaby --license`. Include `LICENSE` and `THIRD-PARTY-NOTICES.txt` with release
packages and preserve third-party notices when redistributing source.

`make check` validates source headers as well as code and installer checks.
The header check requires Python 3; the installer checks for it only when it
must bootstrap Go, so a host with a sufficient Go still needs Python 3 for
`make check`.

## About ĀYŌDÈ

ĀYŌDÈ is a public benefit corporation dedicated to advancing youth through
opportunities in digital education. As part of that public mission, we develop our
internal tooling in the open and release it under the [MIT License](LICENSE), so
that what we build for our own programs can be inspected, reused and improved by
anyone.

This project is one of the components we have chosen to release; our educational
platform and client applications are proprietary. Learn more at
[ayode.institute](https://ayode.institute).
