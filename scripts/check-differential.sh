#!/usr/bin/env bash
# Run the fixed regressions before spending the search budget on new actors.
set -euo pipefail
unset CDPATH

uint_le() {
    local LC_ALL=C
    local val=$1 max=$2
    (( ${#val} < ${#max} )) && return 0
    (( ${#val} > ${#max} )) && return 1
    [[ ! $val > $max ]]
}

seed=${FARI_DIFF_SEED:-1}
budget=${FARI_DIFF_BUDGET:-16}
generator=${FARI_DIFF_GENERATOR:-v2}
if [[ $generator != v1 && $generator != v2 ]]; then
    echo 'Use FARI_DIFF_GENERATOR=v2 or v1 to replay the original generator.' >&2
    exit 2
fi
if ! [[ $seed =~ ^(0|[1-9][0-9]*)$ && $budget =~ ^[1-9][0-9]*$ ]] ||
    ! uint_le "$seed" 18446744073709551615 ||
    ! uint_le "$budget" 2147483647; then
    echo 'Use an unsigned 64-bit decimal FARI_DIFF_SEED and a positive 32-bit FARI_DIFF_BUDGET.' >&2
    exit 2
fi

root=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
if [[ -n ${FARI_DIFF_OUT:-} ]]; then
    # Always start fresh so an old counterexample cannot survive a clean run.
    mkdir -p -- "$(dirname -- "$FARI_DIFF_OUT")"
    if ! mkdir -- "$FARI_DIFF_OUT"; then
        echo "FARI_DIFF_OUT must be a fresh directory path: $FARI_DIFF_OUT" >&2
        exit 2
    fi
    out=$(cd -- "$FARI_DIFF_OUT" && pwd -P)
else
    mkdir -p -- "$root/runs"
    out=$(mktemp -d "$root/runs/differential.XXXXXXXX")
fi
cd -- "$root"
export FARI_REQUIRE_OTP=1
export GOWORK=off
{
    echo "Differential check with generator $generator, seed $seed and budget $budget. Results in $out"
    for tool in go erl erlc; do
        command -v "$tool" >/dev/null || { echo "Missing $tool"; exit 1; }
    done
    if ! release=$(erl +S 2:2 -noshell -eval 'io:put_chars(erlang:system_info(otp_release)), halt().'); then
        echo "Failed to query Erlang/OTP release."
        exit 1
    fi
    if ! [[ $release =~ ^[1-9][0-9]*$ ]] || (( 10#$release < 27 )); then
        echo "Erlang/OTP 27+ required. Found $release"
        exit 1
    fi
    go -C wire version
    echo "Erlang/OTP $release"
    go -C wire test -mod=readonly -count=1 ./cmd/observation-replay ./internal/observation ./cmd/faridiff \
        ./fari4/coordinator/... ./fari4/media/... ./cmd/media-eval ./fari4/modules
    go -C wire test -mod=readonly -count=1 -run 'Async|TextLiteral|AwaitGroupAnyFirstVerified' ./cmd/faric ./fari4 ./fari4/codegen ./actor
    go -C wire run -mod=readonly ./cmd/faridiff -generator "$generator" -seed "$seed" -budget "$budget" -out "$out/witness"
} 2>&1 | tee "$out/run.log"
