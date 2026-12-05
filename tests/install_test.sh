#!/usr/bin/env bash
# © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
# SPDX-License-Identifier: MIT
#
# Licensed under the MIT License. See LICENSE in the repository root.
# https://ayode.institute

# Exercise the missing/old-Go installer path without sudo, network, or real package changes.
set -euo pipefail
project_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
mkdir -p "$work/mock" "$work/home" "$work/archive/go/bin"
export SASSABY_TEST_FIXTURES="$work" SASSABY_TEST_LOG="$work/log"
cat > "$work/archive/go/bin/go" <<'SCRIPT'
#!/usr/bin/env bash
set -euo pipefail
printf 'go %s\n' "$*" >> "$SASSABY_TEST_LOG"
case "$1" in
version) echo 'go version go1.26.0 linux/amd64' ;;
mod|test) exit 0 ;;
build)
  shift
  while (($#)); do
    if [[ $1 == -o ]]; then shift; printf '#!/bin/sh\necho sassaby-test\n' > "$1"; exit 0; fi
    shift
  done
  exit 1 ;;
*) exit 1 ;;
esac
SCRIPT
chmod +x "$work/archive/go/bin/go"
case $(uname -m) in x86_64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) echo 'SKIP: installer bootstrap supports amd64/arm64'; exit 0 ;; esac
archive="go1.26.0.linux-$arch.tar.gz"
tar -czf "$work/$archive" -C "$work/archive" go
checksum=$(sha256sum "$work/$archive"); checksum=${checksum%% *}
printf '[{"version":"go1.26.0","stable":true,"files":[{"os":"linux","arch":"%s","kind":"archive","filename":"%s","sha256":"%s"}]}]\n' "$arch" "$archive" "$checksum" > "$work/releases.json"
cat > "$work/mock/go" <<'SCRIPT'
#!/bin/sh
echo 'go version go1.20.0 linux/amd64'
SCRIPT
cat > "$work/mock/apt-get" <<'SCRIPT'
#!/bin/sh
printf 'packages %s\n' "$*" >> "$SASSABY_TEST_LOG"
SCRIPT
cat > "$work/mock/sudo" <<'SCRIPT'
#!/bin/sh
exec "$@"
SCRIPT
cat > "$work/mock/modprobe" <<'SCRIPT'
#!/bin/sh
exit 0
SCRIPT
cat > "$work/mock/fusermount3" <<'SCRIPT'
#!/bin/sh
exit 0
SCRIPT
cat > "$work/mock/curl" <<'SCRIPT'
#!/usr/bin/env bash
set -eu
url='' out=''
while (($#)); do
 case "$1" in
  https://*) url=$1 ;;
  -o) shift; out=$1 ;;
 esac
 shift
done
printf 'download %s\n' "$url" >> "$SASSABY_TEST_LOG"
case "$url" in
 'https://go.dev/dl/?mode=json') cp "$SASSABY_TEST_FIXTURES/releases.json" "$out" ;;
 https://go.dev/dl/go1.26.0.linux-*.tar.gz) cp "$SASSABY_TEST_FIXTURES/${url##*/}" "$out" ;;
 *) exit 1 ;;
esac
SCRIPT
chmod +x "$work/mock/"*
export PATH="$work/mock:$PATH"
HOME="$work/home" SASSABY_BIN_DIR="$work/bin" "$project_dir/install.sh" > "$work/output" 2>&1
[[ $("$work/bin/sassaby") == sassaby-test ]]
grep -q '^packages install ' "$work/log"
grep -q '^go test ./...' "$work/log"
# A second install must reuse the private toolchain, with no packages or downloads.
: > "$work/log"
HOME="$work/home" SASSABY_BIN_DIR="$work/bin" "$project_dir/install.sh" > "$work/output" 2>&1
if grep -Eq '^(download|packages) ' "$work/log"; then cat "$work/log"; exit 1; fi
# Corrupt download checksum must prevent installation.
python3 - "$work/releases.json" <<'PY'
import json,sys
p=sys.argv[1]
with open(p) as f: data=json.load(f)
data[0]['files'][0]['sha256']='0'*64
with open(p,'w') as f: json.dump(data,f)
PY
if HOME="$work/fresh-home" SASSABY_BIN_DIR="$work/fail-bin" "$project_dir/install.sh" > "$work/output" 2>&1; then
 echo 'Corrupt archive was accepted' >&2; exit 1
fi
[[ ! -e "$work/fail-bin/sassaby" ]]
echo 'PASS: missing prerequisites, verified bootstrap, cached reuse, checksum rejection'
