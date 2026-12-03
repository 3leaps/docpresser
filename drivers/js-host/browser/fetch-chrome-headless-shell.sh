#!/usr/bin/env bash
# fetch-chrome-headless-shell.sh - Install the pinned chrome-headless-shell
#
# Downloads the Chrome for Testing chrome-headless-shell archive for one
# platform, requires its SHA-256 to equal the single matching line in
# chrome-headless-shell.pins, extracts only the archive's own top-level
# directory, and prints the absolute path of the browser binary, for the
# js-host driver's --browser argument. The pinned digest is the trust root:
# nothing is extracted or run before it matches.
#
# Usage: fetch-chrome-headless-shell.sh PLATFORM DEST_DIR [ARCHIVE]
#   PLATFORM is mac-arm64 or linux64. DEST_DIR must be an existing, empty
#   directory. ARCHIVE, when given, is a local copy of the archive to use
#   instead of downloading it; it is checked against the same pin.

set -euo pipefail

die() {
    echo "error: $*" >&2
    exit 1
}

[[ $# -eq 2 || $# -eq 3 ]] || die "usage: fetch-chrome-headless-shell.sh PLATFORM DEST_DIR [ARCHIVE]"
platform="$1"
dest="$2"
local_archive="${3:-}"
[[ "$platform" =~ ^[a-z0-9]+(-[a-z0-9]+)?$ ]] || die "invalid platform '$platform'"
[[ -d "$dest" && ! -L "$dest" ]] || die "destination $dest must exist"
[[ -z "$(ls -A "$dest")" ]] || die "destination $dest must be empty"
dest="$(cd "$dest" && pwd -P)"

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
pins="$here/chrome-headless-shell.pins"
[[ -f "$pins" && ! -L "$pins" ]] || die "missing $pins"

matches="$(awk -v p="$platform" '!/^#/ && NF == 2 { n = split($2, part, "/"); if (n == 3 && part[2] == p) print }' "$pins")"
[[ -n "$matches" && "$matches" != *$'\n'* ]] || die "expected exactly one pinned archive for $platform"
read -r digest object <<< "$matches"
[[ "$digest" =~ ^[0-9a-f]{64}$ ]] || die "malformed digest for $object"
[[ "$object" =~ ^([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+)/${platform}/chrome-headless-shell-${platform}\.zip$ ]] ||
    die "malformed archive name '$object'"
top="chrome-headless-shell-${platform}"
archive="$dest/$top.zip"

if [[ -n "$local_archive" ]]; then
    [[ -f "$local_archive" ]] || die "archive $local_archive not found"
    cp "$local_archive" "$archive"
else
    curl --proto '=https' --tlsv1.2 --fail --silent --show-error --location \
        "https://storage.googleapis.com/chrome-for-testing-public/${object}" \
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

# Extract only the archive's top-level directory; refuse any other entry.
while IFS= read -r entry; do
    [[ "$entry" == "$top/"* && "$entry" != *"/../"* && "$entry" != *"/.." ]] ||
        die "unexpected archive entry '$entry'"
done < <(unzip -Z1 "$archive")
unzip -q "$archive" "$top/*" -d "$dest"
rm -f "$archive"
bin="$dest/$top/chrome-headless-shell"
[[ -f "$bin" && ! -L "$bin" ]] || die "archive did not yield a regular chrome-headless-shell binary"
chmod 755 "$bin"
printf '%s\n' "$bin"
