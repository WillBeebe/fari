# Build the original Fari speech study

These standalone scripts fit the original unweighted channel and its 23 listeners. They use the Fari bridge from this checkout. Run the commands from the repository root on an MLX-compatible Apple Silicon Mac with Go 1.26+, Python 3.12 and uv. Offline mode requires cached dependencies. The smoke test uses generated values and needs no Mothers checkout, enrolled homes or model artifacts.

```sh
umask 077
export GOPROXY=off GOTOOLCHAIN=local
(cd wire && go build -mod=readonly -o wire .)
fari_python() {
    uv run --offline --no-project --python 3.12 --with numpy==2.5.5 \
      --with mlx==0.32.5 --with tokenizers==0.23.3 python -B "$@"
}
fari_python training/smoke.py
```

The smoke test imports the training stages, delivers a lesson and a cited echo, and checks a correct and a deliberately incorrect reading over two local Comlink handsets. It opens six signed frames on a single circuit and does no fitting.

## Private reproduction

Reproduction requires authorized access to the original signed cooperation series, archived Nectere handoffs, the matching Mothers scripts and public checkpoints, and two independently retained **completed marker digests**. Keep all inputs and derived artifacts outside the Fari repo. The models, learned subwords, role labels, activations, receipt summaries and generated dialogue may disclose private information.

* `MOTHERS` defaults to a sibling checkout named `mothers`. Set it explicitly for any other layout. Build its verification tool before starting.
* `FARI_SERIES` defaults to `$HOME/.local/share/mothers-cooperation/returning-100`. Each numbered round needs its completed marker, plan, verified event file and supporting receipts.
* Set `CUT24` and `CUT27` from the private study index. Each is the SHA-256 of compact UTF-8 JSON for the completed marker through that round. Plan pins identify different objects.
* Set `FARI_REDACT` to the original two project-specific proper names separated by a comma, without quotes inside the value. Keep that setting for every stage and later projection. The filter also removes roster names and common model names. Omitting the extra list changes text preprocessing.

```sh
export MOTHERS="${MOTHERS:-$PWD/../mothers}"
(cd "$MOTHERS" && go build -mod=readonly -o bin/room ./cmd/room)
: "${CUT24:?need marker 24}" "${CUT27:?need marker 27}" "${FARI_REDACT:?need private redaction list}"
export FARI_REDACT
lab="$HOME/.local/share/mothers-lab"
mkdir -p "$lab"
export STUDY="$(mktemp -d "$lab/fari.XXXXXXXX")"
fari_python training/snapshot.py "$CUT24" 24
fari_python training/models.py
fari_python training/language.py
fari_python training/exchange.py
fari_python training/conversations.py
mkdir -m 700 "$STUDY/follow"
STUDY="$STUDY/follow" fari_python training/snapshot.py "$CUT27" 27
fari_python training/follow.py
fari_python -c 'import os; from fari.speech import load; load(os.environ["STUDY"]); print("Study replay passed")'
```

Use an empty owner-only study folder outside Git. Stop on any error. The snapshot verifier reads signed public history and checks the archived outputs against their task handoffs. It never opens a signing home. The first 18 rounds train the tokenizer, shared transformer, individual copies, three-symbol channel and listeners. Rounds 19–24 test communication and provide the opening invitations for shadow conversations. The later study uses the same frozen bundle on rounds 25–27. The downstream loader checks the original cohort dimensions. Retraining can change symbols and metrics.

The [exchange](exchange.py) sends only integer utterances to listeners. The local harness supplies supervised labels separately during listener fitting. A listener's preferred echo cites its source. In the [follow-up](follow.py), each three-symbol `say` has a separate `refer` frame carrying a 16-byte salt and 32-byte reading digest as 24 big-endian unsigned words. Only the three symbols enter inference. There is one prediction per presentation. No frame authorizes work or updates a home.

For the later projection, point Fari at the scripts here after the signed series includes the required further rounds. Choose a new private output path.

```sh
fari_python -m fari.project --study "$STUDY" --fleet training --out "${FRESH:?need new projection file}"
```
