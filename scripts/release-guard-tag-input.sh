#!/usr/bin/env bash
# The release tag is an explicit input: refuse the generic RELEASE_TAG alias
# whenever it is set, even to an empty value, and require a canonical
# DOCPRESSER_RELEASE_TAG. Never derives a tag. Run, or source, before any
# loader, fetch, message or tag side effect.
release_guard_tag_input() {
    if [[ -n "${RELEASE_TAG+set}" ]]; then
        echo 'error: generic RELEASE_TAG alias is forbidden; unset it and use DOCPRESSER_RELEASE_TAG' >&2
        return 1
    fi
    [[ -n "${DOCPRESSER_RELEASE_TAG:-}" ]] || {
        echo 'error: DOCPRESSER_RELEASE_TAG is required (no default is derived)' >&2
        return 1
    }
    [[ "$DOCPRESSER_RELEASE_TAG" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] || {
        echo 'error: DOCPRESSER_RELEASE_TAG must be canonical vX.Y.Z' >&2
        return 1
    }
}
if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
    set -euo pipefail
    release_guard_tag_input
fi
