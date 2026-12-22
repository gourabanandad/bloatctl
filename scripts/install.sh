#!/bin/sh

set -eu

repository="gourabanandad/bloatctl"
version="${1:-${BLOATCTL_VERSION:-latest}}"
install_dir="${BLOATCTL_INSTALL_DIR:-${HOME:?HOME must be set}/.local/bin}"

fail() {
  printf 'bloatctl installer: %s\n' "$*" >&2
  exit 1
}

for command in curl tar sha256sum install mktemp; do
  command -v "$command" >/dev/null 2>&1 || fail "required command not found: $command"
done

os=$(uname -s)
[ "$os" = "Linux" ] || fail "Linux is required; this installer does not install on $os"

case "$(uname -m)" in
  x86_64 | amd64) arch="amd64" ;;
  aarch64 | arm64) arch="arm64" ;;
  *) fail "unsupported CPU architecture: $(uname -m)" ;;
esac

case "$version" in
  latest)
    release_url="https://github.com/$repository/releases/latest/download"
    ;;
  v[0-9]*)
    release_url="https://github.com/$repository/releases/download/$version"
    ;;
  *)
    fail "version must be 'latest' or a tag such as 'v1.0.0'"
    ;;
esac

archive="bloatctl_linux_${arch}.tar.gz"
temporary_dir=$(mktemp -d)
trap 'rm -rf "$temporary_dir"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

curl --fail --location --silent --show-error \
  "$release_url/$archive" \
  --output "$temporary_dir/$archive" ||
  fail "could not download $archive; check that a release exists"
curl --fail --location --silent --show-error \
  "$release_url/checksums.txt" \
  --output "$temporary_dir/checksums.txt" ||
  fail "could not download release checksums"

(
  cd "$temporary_dir"
  sha256sum --check --ignore-missing checksums.txt
) || fail "release checksum verification failed"

tar -xzf "$temporary_dir/$archive" -C "$temporary_dir" bloatctl ||
  fail "release archive does not contain the bloatctl binary"
[ -f "$temporary_dir/bloatctl" ] || fail "bloatctl binary is missing from the archive"

mkdir -p "$install_dir"
install -m 0755 "$temporary_dir/bloatctl" "$install_dir/bloatctl"
printf 'Installed bloatctl %s at %s/bloatctl\n' "$version" "$install_dir"
case ":$PATH:" in
  *":$install_dir:"*) ;;
  *) printf 'Add %s to PATH to run bloatctl.\n' "$install_dir" ;;
esac
