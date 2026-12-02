#!/usr/bin/env bash
# fetch-workerd.test.sh - Offline controls for the workerd fetch
#
# Runs the real fetch-workerd.sh in a throwaway copy, with a
# stub curl that serves a local archive, and proves:
# - a pinned archive installs and the printed path is the browser binary
# - wrong bytes are refused at the digest comparison, before extraction
# - a local archive argument is held to the same pin
# - only package/bin/workerd is extracted (an entry outside it is not)
# - a failed download, an unpinned platform, a duplicated platform line, a
#   malformed digest, a malformed archive name, a non-empty destination and an
#   archive without the binary are each refused for their own reason
#
# Needs no network or real workerd.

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
cp "$here/fetch-workerd.sh" "$kit/"

# tgz ARCHIVE ENTRY=CONTENT... builds a gzipped tar with python3's tarfile.
tgz() {
    local archive="$1"
    shift
    python3 - "$archive" "$@" << 'PY'
import io, sys, tarfile
with tarfile.open(sys.argv[1], "w:gz") as t:
    for spec in sys.argv[2:]:
        name, _, content = spec.partition("=")
        data = content.encode()
        info = tarfile.TarInfo(name)
        info.size = len(data)
        info.mode = 0o755
        t.addfile(info, io.BytesIO(data))
PY
}

tgz "$work/good.tgz" "package/bin/workerd=#!/bin/sh" "package/package.json={}"
tgz "$work/bad.tgz" "package/bin/workerd=#!/bin/sh tampered"
tgz "$work/escape.tgz" "package/bin/workerd=#!/bin/sh" "../evil.txt=outside"
tgz "$work/nobinary.tgz" "package/package.json={}"
good="$(sha256 "$work/good.tgz")"
escape="$(sha256 "$work/escape.tgz")"
nobinary="$(sha256 "$work/nobinary.tgz")"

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

pins() { printf '%s\n' "# fixture pins" "$@" > "$kit/workerd.pins"; }

# Usage: fetch ARCHIVE [extra args] ; sets $rc, $dest; output in $work/out, $work/err.
fetch() {
    local archive="$1"
    shift
    dest="$(mktemp -d "$work/dest.XXXXXX")"
    : > "$work/curl.log"
    rc=0
    env PATH="$work/stub:$PATH" STUB_LOG="$work/curl.log" STUB_ARCHIVE="$archive" ${FETCH_ENV[@]+"${FETCH_ENV[@]}"} \
        "$kit/fetch-workerd.sh" linux-64 "$dest" "$@" > "$work/out" 2> "$work/err" || rc=$?
}
FETCH_ENV=()

expect_refused() {
    local label="$1" pattern="$2"
    if ((rc == 0)); then
        fail "$label: accepted"
    elif ! grep -q -- "$pattern" "$work/err"; then
        fail "$label: refused for the wrong reason: $(cat "$work/err")"
    elif [[ -e "$dest/package/bin/workerd" ]]; then
        fail "$label: refused, but a binary was extracted"
    else
        pass "$label: refused"
    fi
}

# --- positive control ---------------------------------------------------------
pins "$good  1.2.3/linux-64/workerd-linux-64-1.2.3.tgz"
fetch "$work/good.tgz"
bin="$dest/package/bin/workerd"
if ((rc != 0)); then
    fail "pinned archive: refused: $(cat "$work/err")"
elif [[ "$(cat "$work/out")" != "$(cd "$dest" && pwd -P)/package/bin/workerd" ]]; then
    fail "pinned archive: printed '$(cat "$work/out")'"
elif [[ ! -x "$bin" ]]; then
    fail "pinned archive: binary missing or not executable"
elif [[ -e "$dest/workerd-linux-64-1.2.3.tgz" ]]; then
    fail "pinned archive: archive left beside the binary"
else
    pass "pinned archive: installed"
fi
if grep -Fqx "https://registry.npmjs.org/@cloudflare/workerd-linux-64/-/workerd-linux-64-1.2.3.tgz" "$work/curl.log"; then
    pass "download URL derived from the pinned archive name"
else
    fail "download URL: $(cat "$work/curl.log")"
fi

# --- local archive argument -----------------------------------------------------
fetch "$work/bad.tgz" "$work/good.tgz"
if ((rc == 0)) && [[ ! -s "$work/curl.log" ]]; then
    pass "local pinned archive: installed without downloading"
else
    fail "local pinned archive: rc=$rc log=$(cat "$work/curl.log") err=$(cat "$work/err")"
fi
fetch "$work/good.tgz" "$work/bad.tgz"
expect_refused "local archive with wrong bytes" "does not match the pinned $good"

# --- wrong bytes ------------------------------------------------------------------
fetch "$work/bad.tgz"
expect_refused "download with wrong bytes" "does not match the pinned $good"
if [[ -z "$(ls -A "$dest")" ]]; then
    pass "wrong bytes: destination left empty"
else
    fail "wrong bytes: destination not empty"
fi

# --- other refusals ---------------------------------------------------------------
FETCH_ENV=(STUB_FAIL=1)
fetch "$work/good.tgz"
expect_refused "failed download" "404"
FETCH_ENV=()

pins "$good  1.2.3/darwin-arm64/workerd-darwin-arm64-1.2.3.tgz"
fetch "$work/good.tgz"
expect_refused "platform not pinned" "expected exactly one pinned archive for linux-64"

pins "$good  1.2.3/linux-64/workerd-linux-64-1.2.3.tgz" "$good  1.2.4/linux-64/workerd-linux-64-1.2.4.tgz"
fetch "$work/good.tgz"
expect_refused "platform pinned twice" "expected exactly one pinned archive for linux-64"

pins "${good:0:63}  1.2.3/linux-64/workerd-linux-64-1.2.3.tgz"
fetch "$work/good.tgz"
expect_refused "malformed digest" "malformed digest"

pins "$good  1.2.3/linux-64/workerd-linux-64-1.2.4.tgz"
fetch "$work/good.tgz"
expect_refused "archive name with another version" "does not match its version"

pins "$escape  1.2.3/linux-64/workerd-linux-64-1.2.3.tgz"
fetch "$work/escape.tgz"
if ((rc == 0)) && [[ ! -e "$work/evil.txt" && ! -e "$dest/../evil.txt" ]]; then
    pass "only the binary is extracted"
else
    fail "only the binary: rc=$rc $(cat "$work/err")"
fi

pins "$nobinary  1.2.3/linux-64/workerd-linux-64-1.2.3.tgz"
fetch "$work/nobinary.tgz"
if ((rc != 0)) && [[ ! -e "$dest/package/bin/workerd" ]]; then
    pass "archive without the binary: refused"
else
    fail "archive without the binary: rc=$rc"
fi

pins "$good  1.2.3/linux-64/workerd-linux-64-1.2.3.tgz"
dest="$(mktemp -d "$work/dest.XXXXXX")"
touch "$dest/occupied"
rc=0
env PATH="$work/stub:$PATH" STUB_LOG="$work/curl.log" STUB_ARCHIVE="$work/good.tgz" \
    "$kit/fetch-workerd.sh" linux-64 "$dest" > "$work/out" 2> "$work/err" || rc=$?
if ((rc != 0)) && grep -q "must be empty" "$work/err"; then
    pass "non-empty destination: refused"
else
    fail "non-empty destination: rc=$rc $(cat "$work/err")"
fi

# --- the committed pin file -------------------------------------------------------
for platform in darwin-arm64 linux-64; do
    n="$(awk -v p="$platform" '!/^#/ && NF == 2 { n = split($2, part, "/"); if (n == 3 && part[2] == p) print }' "$here/workerd.pins" | wc -l | tr -d ' ')"
    if [[ "$n" == 1 ]]; then
        pass "committed pin file: exactly one $platform line"
    else
        fail "committed pin file: $n $platform lines"
    fi
done

if ((failures)); then
    echo "[!!] workerd fetch controls: $failures failure(s)" >&2
    exit 1
fi
echo "[ok] workerd fetch controls passed"
