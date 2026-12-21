#!/usr/bin/env bash
# Compatibility entry point for existing callers outside the wire module.
set -euo pipefail
unset CDPATH
export GOWORK=off
root=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
if [[ -n ${FARI_DIFF_OUT:-} && $FARI_DIFF_OUT != /* ]]; then
    export FARI_DIFF_OUT="$PWD/$FARI_DIFF_OUT"
fi
# Preserve exit status 2 for invalid options. go run maps it to 1.
tmp=$(mktemp -d)
tmp=$(cd -- "$tmp" && pwd -P)
trap 'rm -f "$tmp/faricheck"; rmdir "$tmp"' EXIT
go -C "$root/wire" build -mod=readonly -o "$tmp/faricheck" ./cmd/faricheck
(cd "$root/wire" && "$tmp/faricheck" differential)
