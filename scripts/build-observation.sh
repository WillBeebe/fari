#!/usr/bin/env bash
# Keep paths relative to the caller when go -C enters the wire module.
set -euo pipefail
unset CDPATH
export GOWORK=off
wire=$(cd -- "$(dirname -- "$0")/../wire" && pwd -P)
paths=()
for path in "$@"; do
    if [[ -n $path && $path != /* ]]; then path="$PWD/$path"; fi
    paths+=("$path")
done
exec go -C "$wire" run -mod=readonly ./cmd/faricheck observation "${paths[@]}"
