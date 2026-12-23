#!/usr/bin/env bash
# Run the same application-profile gate locally and in CI. Pre-cache the pinned
# dependencies with `go -C wire mod download` before going offline.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off GOPROXY=off FARI_REQUIRE_OTP=1
export ERL_FLAGS="${ERL_FLAGS:-+S 2:2 +SDcpu 1 +SDio 1 +sbwt none}"
unset FARI_EXPERIMENTAL_APP
for tool in go rustc erl erlc gjs python3; do
  command -v "$tool" >/dev/null || { echo "Missing application check prerequisite: $tool" >&2; exit 1; }
done

out=$(mktemp -d)
trap 'rm -rf -- "$out"' EXIT
faric="$out/faric"
examples=wire/fari5app/examples
spec="$examples/retry_budget.fari"
service="$examples/job_service.fari"
go -C wire build -mod=readonly -trimpath -o "$faric" ./cmd/faric

# Test the installed command surface, not just the underlying Go packages.
"$faric" check examples/fari5/caption.fari
if "$faric" check "$spec" >"$out/check.log" 2>&1; then
  echo 'application accepted without opt-in' >&2
  exit 1
fi
if [[ $(<"$out/check.log") != *experimental-app* ]]; then
  cat "$out/check.log" >&2
  echo 'expected a diagnostic explaining how to opt in' >&2
  exit 1
fi
"$faric" app -experimental-app -caps-json -o "$out/caps.json"
export FARI_EXPERIMENTAL_APP=1
"$faric" check "$spec"
"$faric" test -seed 42 -targets eval,go,js,python -json -o "$out/report.json" "$spec"
if "$faric" test -json -o "$out/empty.json" "$examples/health_fold.fari"; then
  echo 'a program without executable specifications was reported as passing' >&2
  exit 1
fi
"$faric" app -profile go -target go_lib -outdir "$out/health" "$examples/health_fold.fari"
"$faric" app -profile bundle -outdir "$out/bundle" "$service"
"$faric" app -profile ui -interactive -outdir "$out/ui" "$service"
"$faric" app -profile otp -o "$out/quorum_orch.erl" "$examples/quorum_orch.fari"
erlc -Werror -o "$out" "$out/quorum_orch.erl" "$out/quorum_orch_sup.erl"

# Check the manifest against the actual artifacts, including the files referenced
# from the HTML. This catches both missing siblings and partially emitted builds.
python3 - "$out" <<'PY'
import hashlib
from html.parser import HTMLParser
import json
from pathlib import Path
import sys

out = Path(sys.argv[1])

def require(condition, message):
    if not condition:
        raise SystemExit(message)

caps = json.loads((out / 'caps.json').read_text())
require(caps['abi'] == 'fari.application/1' and caps['targets'], 'missing capability matrix')
empty = json.loads((out / 'empty.json').read_text())
require(empty['status'] == 'no_tests' and not empty['passed'], 'unexpected empty suite result')
report = json.loads((out / 'report.json').read_text())
require(report['passed'] and report['seed'] == 42, 'unexpected test outcome')
require([s['scenario'] for s in report['scenarios']] == ['last_attempt'], 'scenario not executed')
checks = report['scenarios'][0]['assertions']
require(len(checks) == 2 and all(c['passed'] for c in checks), 'missing or failing assertions')
require([p['cases_run'] for p in report['properties']] == [32], 'property not exercised')
for result in report['scenarios'] + report['properties']:
    outcomes = result['target_outcomes']
    require({o['target'] for o in outcomes} == {'eval', 'go', 'js', 'python'}, 'target omitted')
    require(all(o['status'] == 'ok' for o in outcomes), 'target execution failed')

bundle = out / 'bundle'
manifest = json.loads((bundle / 'manifest.json').read_text())
profiles = {'service', 'workflow', 'store', 'protocol', 'client', 'cli'}
require(set(manifest['profiles']) == profiles, 'incomplete profile set')
files = {f['path']: f for f in manifest['files']}
require({p + '.go' for p in profiles} | {'types.go'} <= files.keys(), 'incomplete Go bundle')
for name, meta in files.items():
    data = (bundle / name).read_bytes()
    require(len(data) == meta['bytes'] and hashlib.sha256(data).hexdigest() == meta['sha256'],
            f'bundle mismatch: {name}')

class Resources(HTMLParser):
    def __init__(self):
        super().__init__()
        self.assets = {}

    def handle_starttag(self, tag, attrs):
        attrs = dict(attrs)
        if tag == 'script':
            self.assets['script'] = attrs['src']
        elif tag == 'link' and attrs.get('rel') == 'stylesheet':
            self.assets['style'] = attrs['href']

page = Resources()
page.feed((out / 'ui' / 'index.html').read_text())
require(page.assets.keys() == {'script', 'style'}, 'UI missing required assets')
for uri in page.assets.values():
    path = out / 'ui' / uri.lstrip('/')
    require(path.is_file() and path.stat().st_size, f'missing UI file: {uri}')
PY

# Exercise both pure and effectful outputs outside the compiler's module.
for module in health bundle; do
  (
    cd "$out/$module"
    go mod init "example.org/$module"
    go vet -mod=readonly ./...
    go build -mod=readonly ./...
  )
done
unset FARI_EXPERIMENTAL_APP
go -C wire run -mod=readonly ./cmd/faricheck media
pkgs=(./cmd/faric/... ./cmd/faricheck ./fari5/... ./fari5app/... ./fari4/modules/... ./internal/selfhost/...)
go -C wire vet -mod=readonly "${pkgs[@]}"
go -C wire test -mod=readonly -race -count=1 "${pkgs[@]}"
