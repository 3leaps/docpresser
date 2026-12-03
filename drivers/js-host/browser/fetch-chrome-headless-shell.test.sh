#!/usr/bin/env bash
# fetch-chrome-headless-shell.test.sh - Offline controls for the browser fetch
#
# Runs the real fetch-chrome-headless-shell.sh in a throwaway copy, with a
# stub curl that serves a local archive, and proves:
# - a pinned archive installs and the printed path is the browser binary
# - wrong bytes are refused at the digest comparison, before extraction
# - a local archive argument is held to the same pin
# - a failed download, an unpinned platform, a duplicated platform line, a
#   malformed digest, a malformed archive name, a non-empty destination and an
#   archive entry outside the expected directory are each refused for their
#   own reason
#
# Needs no network or real browser.

set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

failures=0
pass() { echo "[ok] $1"; }
fail() {
    echo "[!!] $1" >&2
    failures=$((failures + 1))
}

sha256() {
    if command -v sha256sum > /dev/null 2>&1; then
        sha256sum "$1" | awk '{print $1}'
    else
        shasum -a 256 "$1" | awk '{print $1}'
    fi
}

# --- fixture copy of the script --------------------------------------------
kit="$work/kit"
mkdir -p "$kit"
cp "$here/fetch-chrome-headless-shell.sh" "$kit/"

# zipfile ARCHIVE ENTRY=CONTENT... builds a zip with python3's zipfile.
zipfile() {
    local archive="$1"
    shift
    python3 - "$archive" "$@" << 'PY'
import sys, zipfile
with zipfile.ZipFile(sys.argv[1], "w") as z:
    for spec in sys.argv[2:]:
        name, _, content = spec.partition("=")
        info = zipfile.ZipInfo(name)
        info.external_attr = 0o755 << 16
        z.writestr(info, content)
PY
}

zipfile "$work/good.zip" "chrome-headless-shell-linux64/chrome-headless-shell=#!/bin/sh" "chrome-headless-shell-linux64/ABOUT=fixture"
zipfile "$work/bad.zip" "chrome-headless-shell-linux64/chrome-headless-shell=#!/bin/sh tampered"
zipfile "$work/escape.zip" "chrome-headless-shell-linux64/chrome-headless-shell=#!/bin/sh" "evil.txt=outside"
good="$(sha256 "$work/good.zip")"
escape="$(sha256 "$work/escape.zip")"

mkdir "$work/stub"
cat > "$work/stub/curl" << 'STUB'
#!/usr/bin/env bash
out="" url=""
while (($#)); do
    case "$1" in
        --output)
            out="$2"
            shift 2
            ;;
        https://*)
            url="$1"
            shift
            ;;
        *) shift ;;
    esac
done
echo "$url" >> "$STUB_LOG"
[[ "${STUB_FAIL:-}" != 1 ]] || {
    echo "curl: (22) The requested URL returned error: 404" >&2
    exit 22
}
cp "$STUB_ARCHIVE" "$out"
STUB
chmod 755 "$work/stub/curl"

pins() { printf '%s\n' "# fixture pins" "$@" > "$kit/chrome-headless-shell.pins"; }

# Usage: fetch ARCHIVE [extra args] ; sets $rc, $dest; output in $work/out, $work/err.
fetch() {
    local archive="$1"
    shift
    dest="$(mktemp -d "$work/dest.XXXXXX")"
    : > "$work/curl.log"
    rc=0
    env PATH="$work/stub:$PATH" STUB_LOG="$work/curl.log" STUB_ARCHIVE="$archive" ${FETCH_ENV[@]+"${FETCH_ENV[@]}"} \
        "$kit/fetch-chrome-headless-shell.sh" linux64 "$dest" "$@" > "$work/out" 2> "$work/err" || rc=$?
}
FETCH_ENV=()

expect_refused() {
    local label="$1" pattern="$2"
    if ((rc == 0)); then
        fail "$label: accepted"
    elif ! grep -q -- "$pattern" "$work/err"; then
        fail "$label: refused for the wrong reason: $(cat "$work/err")"
    elif [[ -e "$dest/chrome-headless-shell-linux64/chrome-headless-shell" ]]; then
        fail "$label: refused, but a binary was extracted"
    else
        pass "$label: refused"
    fi
}

# --- positive control ---------------------------------------------------------
pins "$good  1.2.3.4/linux64/chrome-headless-shell-linux64.zip"
fetch "$work/good.zip"
bin="$dest/chrome-headless-shell-linux64/chrome-headless-shell"
if ((rc != 0)); then
    fail "pinned archive: refused: $(cat "$work/err")"
elif [[ "$(cat "$work/out")" != "$(cd "$dest" && pwd -P)/chrome-headless-shell-linux64/chrome-headless-shell" ]]; then
    fail "pinned archive: printed '$(cat "$work/out")'"
elif [[ ! -x "$bin" ]]; then
    fail "pinned archive: binary missing or not executable"
elif [[ -e "$dest/chrome-headless-shell-linux64.zip" ]]; then
    fail "pinned archive: archive left beside the binary"
else
    pass "pinned archive: installed"
fi
if grep -Fqx "https://storage.googleapis.com/chrome-for-testing-public/1.2.3.4/linux64/chrome-headless-shell-linux64.zip" "$work/curl.log"; then
    pass "download URL derived from the pinned archive name"
else
    fail "download URL: $(cat "$work/curl.log")"
fi

# --- local archive argument -----------------------------------------------------
fetch "$work/bad.zip" "$work/good.zip"
if ((rc == 0)) && [[ ! -s "$work/curl.log" ]]; then
    pass "local pinned archive: installed without downloading"
else
    fail "local pinned archive: rc=$rc log=$(cat "$work/curl.log") err=$(cat "$work/err")"
fi
fetch "$work/good.zip" "$work/bad.zip"
expect_refused "local archive with wrong bytes" "does not match the pinned $good"

# --- wrong bytes ------------------------------------------------------------------
fetch "$work/bad.zip"
expect_refused "download with wrong bytes" "does not match the pinned $good"
if [[ -z "$(ls -A "$dest")" ]]; then
    pass "wrong bytes: destination left empty"
else
    fail "wrong bytes: destination not empty"
fi

# --- other refusals ---------------------------------------------------------------
FETCH_ENV=(STUB_FAIL=1)
fetch "$work/good.zip"
expect_refused "failed download" "404"
FETCH_ENV=()

pins "$good  1.2.3.4/mac-arm64/chrome-headless-shell-mac-arm64.zip"
fetch "$work/good.zip"
expect_refused "platform not pinned" "expected exactly one pinned archive for linux64"

pins "$good  1.2.3.4/linux64/chrome-headless-shell-linux64.zip" "$good  1.2.3.5/linux64/chrome-headless-shell-linux64.zip"
fetch "$work/good.zip"
expect_refused "platform pinned twice" "expected exactly one pinned archive for linux64"

pins "${good:0:63}  1.2.3.4/linux64/chrome-headless-shell-linux64.zip"
fetch "$work/good.zip"
expect_refused "malformed digest" "malformed digest"

pins "$good  latest/linux64/chrome-headless-shell-linux64.zip"
fetch "$work/good.zip"
expect_refused "unversioned archive name" "malformed archive name"

pins "$escape  1.2.3.4/linux64/chrome-headless-shell-linux64.zip"
fetch "$work/escape.zip"
expect_refused "entry outside the archive directory" "unexpected archive entry 'evil.txt'"

pins "$good  1.2.3.4/linux64/chrome-headless-shell-linux64.zip"
dest="$(mktemp -d "$work/dest.XXXXXX")"
touch "$dest/occupied"
rc=0
env PATH="$work/stub:$PATH" STUB_LOG="$work/curl.log" STUB_ARCHIVE="$work/good.zip" \
    "$kit/fetch-chrome-headless-shell.sh" linux64 "$dest" > "$work/out" 2> "$work/err" || rc=$?
if ((rc != 0)) && grep -q "must be empty" "$work/err"; then
    pass "non-empty destination: refused"
else
    fail "non-empty destination: rc=$rc $(cat "$work/err")"
fi

# --- the committed pin file -------------------------------------------------------
for platform in mac-arm64 linux64; do
    n="$(awk -v p="$platform" '!/^#/ && NF == 2 { n = split($2, part, "/"); if (n == 3 && part[2] == p) print }' "$here/chrome-headless-shell.pins" | wc -l | tr -d ' ')"
    if [[ "$n" == 1 ]]; then
        pass "committed pin file: exactly one $platform line"
    else
        fail "committed pin file: $n $platform lines"
    fi
done

if ((failures)); then
    echo "[!!] browser fetch controls: $failures failure(s)" >&2
    exit 1
fi
echo "[ok] browser fetch controls passed"
