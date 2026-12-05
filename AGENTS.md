<!--
© 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
SPDX-License-Identifier: MIT

Licensed under the MIT License. See LICENSE in the repository root.
https://ayode.institute
-->

# Sassaby contributor and agent conventions

Use the public MIT conventions: the ĀYŌDÈ copyright notice and `SPDX-License-Identifier: MIT`.
That document is authoritative; this project adopts its 2024–2026 notice, exact
`https://ayode.institute` URL, and comment placement rules. Do not apply the
private proprietary policy or the conventions of unrelated sibling projects.

- Preserve the standard public header at the start of Go and documentation
  sources; in shell scripts place it immediately after the shebang. Use the
  matching comment syntax for other source types covered by the policy.
- Keep the full MIT text in root `LICENSE`. Do not insert headers into JSON,
  binaries, or configuration formats without comment support.
- Preserve third-party attribution. Update `THIRD-PARTY-NOTICES.txt` when
  dependencies change; it and `LICENSE` are embedded in the binary and exposed
  by `sassaby --license`. Include both text files with release packages.
- Keep README behavior and examples aligned with implementation. Preserve
  atomic mutations, version checks, and rejection of invalid JSON.
- Run `make check` and `make test` after changes. For filesystem behavior, run
  `make test-fuse` on Linux with accessible `/dev/fuse`; report skipped checks.
- Never test against a user's mounted filesystem or backing store. Use
  temporary mounts and directories. Do not remount or reinstall without a
  task that calls for it.

Header conformance is checked by `tests/check_headers.sh` through `make check`.
Make policy changes in `meta` first and synchronize this file and that check.
