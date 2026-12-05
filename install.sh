#!/usr/bin/env bash
# © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
# SPDX-License-Identifier: MIT
#
# Licensed under the MIT License. See LICENSE in the repository root.
# https://ayode.institute

# Install prerequisites and build Sassaby. Run as your normal user; sudo is used only for packages.
set -euo pipefail
project_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
bin_dir="${SASSABY_BIN_DIR:-$HOME/.local/bin}"
check_only=false
dry_run=false
for arg in "$@"; do
  case "$arg" in
    --check) check_only=true ;;
    --dry-run) dry_run=true ;;
    --help|-h) printf 'Usage: ./install.sh [--check | --dry-run]\nSASSABY_BIN_DIR overrides ~/.local/bin. Requires Linux and Go >= 1.26.\n'; exit 0 ;;
    *) printf 'Unknown option: %s\n' "$arg" >&2; exit 2 ;;
  esac
done
[[ $(uname -s) == Linux ]] || { echo 'Sassaby requires Linux.' >&2; exit 1; }
go_bin=$(command -v go || true)
go_ok() {
  [[ -n "$go_bin" ]] || return 1
  local version major minor
  version=$(GOTOOLCHAIN=local "$go_bin" version | awk '{print $3}')
  [[ $version =~ ^go([0-9]+)\.([0-9]+) ]] || return 1
  major=${BASH_REMATCH[1]}; minor=${BASH_REMATCH[2]}
  (( major > 1 || (major == 1 && minor >= 26) ))
}
# Reuse a toolchain previously installed by this script without changing system Go.
if ! go_ok; then
  original_go=$go_bin
  for candidate in "$HOME"/.local/lib/sassaby/go*/go/bin/go; do
    [[ -x "$candidate" ]] || continue
    go_bin=$candidate
    if go_ok; then break; fi
  done
  if ! go_ok; then go_bin=$original_go; fi
fi
missing=()
command -v fusermount3 >/dev/null || missing+=(fuse3)
command -v curl >/dev/null || missing+=(curl)
command -v tar >/dev/null || missing+=(tar)
command -v sha256sum >/dev/null || missing+=(coreutils)
if ! go_ok; then
  missing+=(go)
  command -v python3 >/dev/null || missing+=(python3)
fi
if ((${#missing[@]})); then printf 'Missing prerequisites: %s\n' "${missing[*]}"; else echo 'Build and mount tools are installed.'; fi
fuse_ready=true
if [[ ! -c /dev/fuse ]]; then
  fuse_ready=false
  echo '/dev/fuse is absent. The host must provide the FUSE device (containers need device passthrough).'
elif [[ ! -r /dev/fuse || ! -w /dev/fuse ]]; then
  fuse_ready=false
  echo '/dev/fuse exists but is not readable/writable by this user.'
fi
if $check_only; then ((${#missing[@]} == 0)) && $fuse_ready; exit $?; fi
if $dry_run; then
  echo "Would install missing prerequisites, build and test Sassaby, then install $bin_dir/sassaby."
  echo 'If distro Go is too old, would download a checksum-verified official Go toolchain into ~/.local/lib/sassaby.'
  exit 0
fi
as_root() { if (( EUID == 0 )); then "$@"; else command -v sudo >/dev/null || { echo 'sudo is required to install packages.' >&2; return 1; }; sudo "$@"; fi; }
if ((${#missing[@]})); then
  # Install runtime tools plus the distro Go compiler; upgrade Go locally below if needed.
  if command -v apt-get >/dev/null; then
    as_root apt-get update
    as_root apt-get install -y fuse3 curl ca-certificates tar coreutils golang-go python3
  elif command -v dnf >/dev/null; then
    as_root dnf install -y fuse3 curl ca-certificates tar coreutils golang python3
  elif command -v pacman >/dev/null; then
    as_root pacman -S --needed --noconfirm fuse3 curl ca-certificates tar coreutils go python
  elif command -v zypper >/dev/null; then
    as_root zypper --non-interactive install fuse3 curl ca-certificates tar coreutils go python3
  elif command -v apk >/dev/null; then
    as_root apk add fuse3 curl ca-certificates tar coreutils go python3
  else
    echo 'Unsupported package manager. Install fuse3, curl, tar, coreutils, CA certificates, and Go >= 1.26, then rerun.' >&2
    exit 1
  fi
fi
if ! go_ok; then go_bin=$(command -v go || true); fi
if ! go_ok; then
  case $(uname -m) in x86_64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) echo 'Install Go >= 1.26 manually on this architecture.' >&2; exit 1 ;; esac
  work_dir=$(mktemp -d)
  trap 'rm -rf -- "$work_dir"' EXIT
  curl --fail --silent --show-error --location 'https://go.dev/dl/?mode=json' -o "$work_dir/releases.json"
  read -r version archive checksum < <(python3 - "$arch" "$work_dir/releases.json" <<'PYTHON'
import json, sys
with open(sys.argv[2], encoding="utf-8") as source:
    releases = json.load(source)
for release in releases:
    if not release.get("stable"):
        continue
    for artifact in release["files"]:
        if artifact["os"] == "linux" and artifact["arch"] == sys.argv[1] and artifact["kind"] == "archive":
            print(release["version"], artifact["filename"], artifact["sha256"])
            sys.exit(0)
raise SystemExit("No official stable Go archive found for this platform")
PYTHON
  )
  [[ $version =~ ^go[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo 'Invalid Go version response.' >&2; exit 1; }
  [[ $archive == "$version.linux-$arch.tar.gz" ]] || { echo 'Invalid archive name.' >&2; exit 1; }
  [[ $checksum =~ ^[a-fA-F0-9]{64}$ ]] || { echo 'Invalid Go checksum response.' >&2; exit 1; }
  curl --fail --show-error --location "https://go.dev/dl/$archive" -o "$work_dir/$archive"
  printf '%s  %s\n' "$checksum" "$work_dir/$archive" | sha256sum --check -
  toolchain_dir="$HOME/.local/lib/sassaby/$version-$(date +%s)-$$"
  mkdir -p -- "$toolchain_dir"
  tar -xzf "$work_dir/$archive" -C "$toolchain_dir"
  go_bin="$toolchain_dir/go/bin/go"
  go_ok || { echo 'Downloaded Go is below the minimum version.' >&2; exit 1; }
fi
if [[ ! -c /dev/fuse ]] && command -v modprobe >/dev/null; then
  as_root modprobe fuse || echo 'Could not load the FUSE module; host configuration may be required.' >&2
fi
cd -- "$project_dir"
GOTOOLCHAIN=local "$go_bin" mod download
GOTOOLCHAIN=local "$go_bin" test ./...
mkdir -p -- "$bin_dir"
build_path=$(mktemp "$bin_dir/.sassaby-build.XXXXXX")
trap 'rm -f -- "$build_path"; if [[ -n ${work_dir:-} ]]; then rm -rf -- "$work_dir"; fi' EXIT
CGO_ENABLED=0 GOTOOLCHAIN=local "$go_bin" build -trimpath -o "$build_path" ./cmd/sassaby
chmod 0755 "$build_path"
mv -f -- "$build_path" "$bin_dir/sassaby"
printf 'Installed %s/sassaby\n' "$bin_dir"
case ":$PATH:" in *":$bin_dir:"*) ;; *) printf 'Add to your shell configuration: export PATH="%s:$PATH"\n' "$bin_dir" ;; esac
if [[ ! -c /dev/fuse || ! -r /dev/fuse || ! -w /dev/fuse ]]; then
  echo 'Build/install succeeded, but mounting is unavailable until the host provides accessible /dev/fuse.' >&2
fi
