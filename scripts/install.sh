#!/usr/bin/env bash
# One-line installer for the goal toolchain on macOS:
#
#   curl -fsSL https://raw.githubusercontent.com/2bit-software/goal/main/scripts/install.sh | bash
#
# Downloads the latest published GitHub release archive for the host
# architecture, verifies it against the release checksums, and installs the
# `goal` and `goalc` binaries. Override the destination with GOAL_INSTALL_DIR
# or pin a version with GOAL_VERSION (e.g. GOAL_VERSION=v0.3.0).
#
# macOS/darwin only for now; linux and windows archives exist but this script
# deliberately refuses them until they are tested.
set -euo pipefail

REPO="2bit-software/goal"
INSTALL_DIR="${GOAL_INSTALL_DIR:-/usr/local/bin}"

TMP=""
cleanup() { [ -n "$TMP" ] && rm -rf "$TMP"; }
trap cleanup EXIT

err() { echo "install: $*" >&2; exit 1; }

require() { command -v "$1" >/dev/null 2>&1 || err "required tool not found: $1"; }

detect_arch() {
  case "$(uname -m)" in
    arm64|aarch64) echo "arm64" ;;
    x86_64|amd64)  echo "amd64" ;;
    *) err "unsupported architecture: $(uname -m)" ;;
  esac
}

# The GitHub "latest" release redirect resolves to the newest non-prerelease
# tag without needing an API token or jq.
latest_version() {
  curl -fsSLI -o /dev/null -w '%{url_effective}' \
    "https://github.com/${REPO}/releases/latest" | sed 's#.*/tag/##'
}

main() {
  require curl
  require tar
  require shasum

  [ "$(uname -s)" = "Darwin" ] || err "this installer supports macOS only; got $(uname -s)"

  local arch version tag archive base_url
  arch="$(detect_arch)"
  tag="${GOAL_VERSION:-$(latest_version)}"
  [ -n "$tag" ] || err "could not determine the latest release tag"

  # Release archives drop the leading v from the tag: v0.3.0 -> goal_0.3.0_...
  version="${tag#v}"
  archive="goal_${version}_darwin_${arch}.tar.gz"
  base_url="https://github.com/${REPO}/releases/download/${tag}"

  TMP="$(mktemp -d)"

  echo "==> downloading ${archive} (${tag})"
  curl -fsSL -o "${TMP}/${archive}" "${base_url}/${archive}" \
    || err "download failed — no ${arch} macOS archive for ${tag}?"
  curl -fsSL -o "${TMP}/checksums.txt" "${base_url}/checksums.txt" \
    || err "could not download checksums.txt for ${tag}"

  echo "==> verifying checksum"
  ( cd "$TMP" && grep " ${archive}\$" checksums.txt | shasum -a 256 -c - ) \
    || err "checksum verification failed for ${archive}"

  echo "==> extracting"
  tar -xzf "${TMP}/${archive}" -C "$TMP" goal goalc

  echo "==> installing to ${INSTALL_DIR}"
  install_binaries "$TMP"

  echo "==> installed goal and goalc to ${INSTALL_DIR}"
  "${INSTALL_DIR}/goal" version 2>/dev/null || true
}

# Use sudo only when we cannot write the destination ourselves, so an install
# into a user-owned dir (e.g. ~/.local/bin) never prompts for a password. For a
# not-yet-created dir, writability is decided by its nearest existing ancestor.
install_binaries() {
  local tmp="$1" sudo="" probe="$INSTALL_DIR"
  while [ ! -e "$probe" ] && [ "$probe" != "/" ]; do probe="$(dirname "$probe")"; done
  if [ ! -w "$probe" ]; then
    command -v sudo >/dev/null 2>&1 || err "cannot write ${INSTALL_DIR} and sudo is unavailable"
    sudo="sudo"
  fi
  $sudo mkdir -p "$INSTALL_DIR"
  $sudo install -m 0755 "${tmp}/goal" "${tmp}/goalc" "$INSTALL_DIR/"
}

main "$@"
