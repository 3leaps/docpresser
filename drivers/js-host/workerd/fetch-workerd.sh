#!/usr/bin/env bash
# fetch-workerd.sh - Install the pinned workerd binary
#
# Downloads the npm package archive @cloudflare/workerd-<platform> for one
# platform, requires its SHA-256 to equal the single matching line in
# workerd.pins, extracts only package/bin/workerd, and prints the absolute
# path of the binary, for the js-host driver's --workerd argument. The pinned
# digest is the trust root: nothing is extracted or run before it matches.
#
# Usage: fetch-workerd.sh PLATFORM DEST_DIR [ARCHIVE]
#   PLATFORM is darwin-arm64 or linux-64. DEST_DIR must be an existing, empty
#   directory. ARCHIVE, when given, is a local copy of the archive to use
#   instead of downloading it; it is checked against the same pin.

set -euo pipefail

die() {
    echo "error: $*" >&2
    exit 1
}

[[ $# -eq 2 || $# -eq 3 ]] || die "usage: fetch-workerd.sh PLATFORM DEST_DIR [ARCHIVE]"
platform="$1"
dest="$2"
local_archive="${3:-}"
[[ "$platform" =~ ^[a-z0-9]+-[a-z0-9]+$ ]] || die "invalid platform '$platform'"
[[ -d "$dest" && ! -L "$dest" ]] || die "destination $dest must exist"
[[ -z "$(ls -A "$dest")" ]] || die "destination $dest must be empty"
dest="$(cd "$dest" && pwd -P)"

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
pins="$here/workerd.pins"
[[ -f "$pins" && ! -L "$pins" ]] || die "missing $pins"

matches="$(awk -v p="$platform" '!/^#/ && NF == 2 { n = split($2, part, "/"); if (n == 3 && part[2] == p) print }' "$pins")"
[[ -n "$matches" && "$matches" != *$'\n'* ]] || die "expected exactly one pinned archive for $platform"
read -r digest object <<< "$matches"
[[ "$digest" =~ ^[0-9a-f]{64}$ ]] || die "malformed digest for $object"
[[ "$object" =~ ^([0-9]+\.[0-9]+\.[0-9]+)/${platform}/workerd-${platform}-([0-9]+\.[0-9]+\.[0-9]+)\.tgz$ ]] ||
    die "malformed archive name '$object'"
version="${BASH_REMATCH[1]}"
[[ "${BASH_REMATCH[2]}" == "$version" ]] || die "archive name '$object' does not match its version"
archive="$dest/workerd-${platform}-${version}.tgz"

if [[ -n "$local_archive" ]]; then
    [[ -f "$local_archive" ]] || die "archive $local_archive not found"
    cp "$local_archive" "$archive"
else
    curl --proto '=https' --tlsv1.2 --fail --silent --show-error --location \
        "https://registry.npmjs.org/@cloudflare/workerd-${platform}/-/workerd-${platform}-${version}.tgz" \
        --output "$archive"
fi
if command -v sha256sum > /dev/null 2>&1; then
    actual="$(sha256sum "$archive" | awk '{print $1}')"
else
    actual="$(shasum -a 256 "$archive" | awk '{print $1}')"
fi
if [[ "$actual" != "$digest" ]]; then
    rm -f "$archive"
    die "$object digest $actual does not match the pinned $digest"
fi

# Extract only the binary.
tar -xzf "$archive" -C "$dest" package/bin/workerd
rm -f "$archive"
bin="$dest/package/bin/workerd"
[[ -f "$bin" && ! -L "$bin" ]] || die "archive did not yield a regular workerd binary"
chmod 755 "$bin"
printf '%s\n' "$bin"
