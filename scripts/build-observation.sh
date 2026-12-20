#!/usr/bin/env bash
# Build both native actors in a fresh output directory. An optional source
# lets differential studies replay an equivalent spelling through both.
set -euo pipefail
wire=$(cd "$(dirname "$0")/../wire" && pwd)
dir=internal/observation/internal/mediapolicy
mkdir -p "${1:?usage: build-observation.sh OUTPUT_DIR [SOURCE.fari]}"
out=$(cd "$1" && pwd)
source_file=${2:-$wire/$dir/actor.fari}
mkdir "$out/beam"
go -C "$wire" build -mod=readonly -trimpath -o "$out/faric" ./cmd/faric
"$out/faric" go -async -package mediapolicy "$source_file" > "$out/actor.go"
"$out/faric" erlang -async -o "$out/beam/media_actor.erl" "$source_file"
erlc -Werror -o "$out/beam" "$out/beam/media_actor.erl" "$wire/cmd/observation-replay/observation_runner.erl"
if [[ $# == 1 ]]; then
    cmp "$out/actor.go" "$wire/$dir/policy_gen.go"
fi
# Replace only the generated actor for this build. Do not edit either checkout.
escaped=${out//\\/\\\\}
escaped=${escaped//\"/\\\"}
printf '{"Replace":{"%s/policy_gen.go":"%s/actor.go"}}\n' "$dir" "$escaped" > "$out/overlay.json"
go -C "$wire" build -mod=readonly -trimpath -overlay "$out/overlay.json" -o "$out/replay" ./cmd/observation-replay
cat > "$out/clean" <<'RUN'
#!/usr/bin/env bash
set -euo pipefail
dir=$(cd "$(dirname "$0")" && pwd)
unset OBSERVATION_OTP_SHA256
export OBSERVATION_BEAM_DIR="$dir/beam"
exec "$dir/replay"
RUN
chmod +x "$out/clean"
