#!/bin/sh

set -eu

fail() {
  printf 'APT repository build: %s\n' "$*" >&2
  exit 1
}

[ "$#" -eq 2 ] || fail "usage: build-apt-repo.sh DIST_DIR REPOSITORY_DIR"

dist_dir=$1
repository_dir=$2
: "${APT_SIGNING_PRIVATE_KEY:?set the APT_SIGNING_PRIVATE_KEY secret}"
: "${APT_SIGNING_PASSPHRASE:?set the APT_SIGNING_PASSPHRASE secret}"

for command in apt-ftparchive dpkg-deb dpkg-scanpackages gpg gzip; do
  command -v "$command" >/dev/null 2>&1 || fail "required command not found: $command"
done

[ -d "$dist_dir" ] || fail "release output directory not found: $dist_dir"

gnupg_home=$(mktemp -d)
trap 'rm -rf "$gnupg_home"' EXIT
chmod 0700 "$gnupg_home"
export GNUPGHOME=$gnupg_home

printf '%s\n' "$APT_SIGNING_PRIVATE_KEY" | gpg --batch --import
fingerprint=$(gpg --batch --with-colons --list-secret-keys |
  awk -F: '$1 == "fpr" { print $10; exit }')
[ -n "$fingerprint" ] || fail "no signing key found in APT_SIGNING_PRIVATE_KEY"

passphrase_file="$gnupg_home/passphrase"
printf '%s' "$APT_SIGNING_PASSPHRASE" > "$passphrase_file"
chmod 0600 "$passphrase_file"

pool_dir="$repository_dir/pool/main/b/bloatctl"
mkdir -p "$pool_dir"

package_count=0
for package in "$dist_dir"/bloatctl_*.deb; do
  [ -f "$package" ] || continue
  architecture=$(dpkg-deb -f "$package" Architecture)
  case "$architecture" in
    amd64 | arm64) ;;
    *) fail "unsupported package architecture '$architecture': $package" ;;
  esac
  cp "$package" "$pool_dir/"
  package_count=$((package_count + 1))
done
[ "$package_count" -gt 0 ] || fail "no bloatctl Debian packages found in $dist_dir"

release_dir="$repository_dir/dists/stable"
mkdir -p "$release_dir"
for architecture in amd64 arm64; do
  index_rel="dists/stable/main/binary-$architecture"
  index_dir="$repository_dir/$index_rel"
  mkdir -p "$index_dir"
  (
    cd "$repository_dir"
    dpkg-scanpackages --arch "$architecture" pool /dev/null > "$index_rel/Packages"
    gzip --no-name --best -c "$index_rel/Packages" > "$index_rel/Packages.gz"
  )
  [ -s "$index_dir/Packages" ] || fail "no package index generated for $architecture"
done

(
  cd "$repository_dir"
  apt-ftparchive \
    -o APT::FTPArchive::Release::Origin=bloatctl \
    -o APT::FTPArchive::Release::Label=bloatctl \
    -o APT::FTPArchive::Release::Suite=stable \
    -o APT::FTPArchive::Release::Codename=stable \
    -o APT::FTPArchive::Release::Architectures="amd64 arm64" \
    -o APT::FTPArchive::Release::Components=main \
    release dists/stable > dists/stable/Release
)

gpg --batch --yes --pinentry-mode loopback \
  --passphrase-file "$passphrase_file" \
  --local-user "$fingerprint" \
  --clearsign \
  --output "$release_dir/InRelease" \
  "$release_dir/Release"
gpg --batch --yes --pinentry-mode loopback \
  --passphrase-file "$passphrase_file" \
  --local-user "$fingerprint" \
  --armor --detach-sign \
  --output "$release_dir/Release.gpg" \
  "$release_dir/Release"
gpg --batch --armor --export "$fingerprint" > "$repository_dir/archive-keyring.asc"
printf '%s\n' "$fingerprint" > "$repository_dir/KEY_FINGERPRINT"

printf 'Built signed APT repository for amd64 and arm64.\n'
printf 'APT signing key fingerprint: %s\n' "$fingerprint"
