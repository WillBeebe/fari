# Fari Versioning, Module SemVer, and Edition Policy

Fari keeps **four distinct versioning axes strictly separate**:

1. **Language edition** (`fari 1` .. `fari 5`) — source syntax and compile-time semantics.
2. **Product / compiler release line** (`v5.x.y` root tags) — `faric` binaries, Fari 5 release archives, and human-facing compiler releases.
3. **Go module SemVer** (`wire/v0.x.y`, `file/v0.x.y`) — Go Semantic Import Versioning (SIV) tags that match each nested `go.mod` module path.
4. **Wire, file, and ABI schemas** (`fari/stream/v0`, `fari/stream/v1`, `fari/file/v1`, `fari.conversation/1..2`, `fari.application/1..2`, `fari.table/1`, `FGI1`) — frozen, domain-separated on-wire and generated-contract identifiers.

Changing one axis does **not** implicitly renumber or rename another.

---

## 1. Go Module SemVer vs. Product `v5.x` Mapping

`wire/go.mod` declares:

```go
module github.com/WillBeebe/fari/wire
```

Because this module path has **no `/v5` major-version suffix**, Go Semantic Import Versioning accepts only `wire/v0.x.y` or `wire/v1.x.y` tags for `github.com/WillBeebe/fari/wire`.

### Historical `wire/v5.*` Tags (Archived — Do Not Retag or Delete)

Three nested tags (`wire/v5.0.1`, `wire/v5.1.0`, `wire/v5.2.0`) were published before this policy was formalized. Because `wire/go.mod` omits `/v5`, Go refuses to resolve `@v5.2.0` on `github.com/WillBeebe/fari/wire` (`invalid version: should be v0 or v1, not v5` via proxy/zip, or `invalid version: module contains a go.mod file, so module path must match major version ("github.com/WillBeebe/fari/wire/v5")` via VCS), forcing downstream Catena modules (`ada`, `ada-conversation`, `catena-labs`, `cogitamus`, `nectere`) onto `v0.0.0-<timestamp>-<sha>` pseudo-versions.

- **Never retag, overwrite, or delete published tags** (`v5.0.0-rc.1`, `v5.0.0`, `v5.0.1`, `v5.1.0`, `v5.2.0`, `wire/v5.0.1`, `wire/v5.1.0`, `wire/v5.2.0`).
- **Published Go SIV tags:** `wire/v0.1.0` (`73714867615645814789b2d6f66da2d88510a10e`), `file/v0.1.0` (`e5a3b4073d13aa880c8decddab2f4e9457aeea67`); `wire/v0.2.0` accompanies `v5.3.0`. Next unused tags: **`wire/v0.3.0`**, **`file/v0.2.0`**.
- **Future `/v5` import migration:** Moving to `github.com/WillBeebe/fari/wire/v5` is a breaking import-path migration across every downstream module and requires a separate explicit breaking-change decision.

### Exact Release-Line Mapping

| Compiler / Product Tag | Git Commit (full SHA) | Existing Nested Tag | Go SIV Status on `github.com/WillBeebe/fari/wire` | Recommended Go Module Tag (`wire/v0.x.y`) |
| :--- | :--- | :--- | :--- | :--- |
| `v5.0.0-rc.1` | `6f0bf12bd22e40c6ca4136c2826bd49ba5ee3dff` | *(none)* | Pseudo-version only (`v0.0.0-20261221054337-6f0bf12bd22e`) | Historical (do not backfill/retag) |
| `v5.0.0` | `1c2ec180d1ec6c6b8a9b65e39eff3a5c4cdc1f9e` | *(none)* | Pseudo-version only (`v0.0.0-20261221210300-1c2ec180d1ec`) | Historical (do not backfill/retag) |
| `v5.0.1` | `56c6a7a8bbb2670230676c4beeeb879e7030cd49` | `wire/v5.0.1` | Archived non-SIV (Go rejects `@v5.0.1`; pseudo-version `v0.0.0-20261222183225-56c6a7a8bbb2`) | Archived — do not retag |
| `v5.1.0` | `3c7ceace12a8166ad723539c6bc99d22eee62b61` | `wire/v5.1.0` | Archived non-SIV (Go rejects `@v5.1.0`; pseudo-version `v0.0.0-20261223010157-3c7ceace12a8`) | Archived — do not retag |
| `v5.2.0` | `598c5406e254139014807bfbed39c14a1b48dea0` | `wire/v5.2.0` | Archived non-SIV (Go rejects `@v5.2.0`; pseudo-version `v0.0.0-20261224044103-598c5406e254`) | Archived — do not retag |
| *(F01 Stage 1)* | `73714867615645814789b2d6f66da2d88510a10e` | `wire/v0.1.0` | **Published SIV** on unchanged path `github.com/WillBeebe/fari/wire` | `wire/v0.1.0` *(published)* |
| `v5.3.0` candidate (Stage 2) | Stage 2 commit | `wire/v0.2.0` *(pending tag)* | **Valid SIV** on unchanged path `github.com/WillBeebe/fari/wire` | **`wire/v0.2.0`** *(next unused after cut: `wire/v0.3.0`)* |

### Independent Sibling File Protocol Module (`github.com/WillBeebe/fari/file`)

Extracting `fari/file/v1` into a standalone sibling Go module uses a separate module path and tag namespace:

| Module Path | Directory | Wire Schema | Tag Line | Next Unused Tag | Dependency Rule |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `github.com/WillBeebe/fari/wire` | `wire/` | `fari/stream/v0`, `fari/stream/v1`, `fari.conversation/1..2`, `fari.application/1..2`, `fari/file/v1` compat wrapper | `wire/v0.x.y` | `wire/v0.3.0` *(after `wire/v0.2.0`)* | `wire/file` forwards to `github.com/WillBeebe/fari/file`; no committed local `replace` directives (`wire/go.sum` verified against published `file/v0.1.0` on `proxy.golang.org` + `sum.golang.org`) |
| `github.com/WillBeebe/fari/file` | `file/` | `fari/file/v1` (`.fari`, `.farib`, `.faris`, `.farix`) | `file/v0.x.y` | `file/v0.2.0` *(after `file/v0.1.0`)* | Single authoritative implementation (`file/` + `file/canonical/text.go`); must NOT import `github.com/WillBeebe/fari/wire`; zero `os/exec`, Comlink, compiler, or runtime coupling |

#### Narrow Parity-Pinned Waiver (`wire/internal/canonical/text.go`, Option 2)

- **Contract decision:** `file/canonical/text.go` in `github.com/WillBeebe/fari/file` is the **single authoritative implementation** of canonical `.fari` text normalization.
- **Why a narrow mirror exists in `wire/internal/canonical/text.go`:** The `faric` compiler builds cleanly from `wire/` with `GOWORK=off`, an empty `GOMODCACHE`, and `GOPROXY=off` ([`docs/ship.md`](ship.md), `wire/cmd/faric/offline_test.go`). Importing any external Go module (even stdlib-only `github.com/WillBeebe/fari/file/canonical`) from `wire/fari5` breaks empty-cache offline builds (`TestMediaOffline`, `TestOfflineDecisionCompiler`, and `./scripts/check-differential.sh`). Under the narrow waiver (`bb-3-21a6f692`), `wire/internal/canonical/text.go` retains the 20-line pure-stdlib (`bytes` only) mirrored `Text` helper with zero external module dependencies, while `wire/file` (and `wire/cmd/farifile`) forwards `fari/file/v1` to `github.com/WillBeebe/fari/file`.
- **Anti-drift enforcement:** `wire/internal/canonical/text_test.go` (`TestCanonicalTextVectors`, `TestCanonicalTextSourceParity`) and `wire/file/forward_test.go` (`TestCanonicalTextMirrorParity`) verify byte-for-byte behavioral identity against `github.com/WillBeebe/fari/file/canonical.Text` and normalized Go AST `func Text` source equality against `file/canonical/text.go` whenever checked out together.
- **Alternate operator choice (Option 1):** If a future operator prefers cross-module forwarding inside `wire/internal/canonical/text.go` with no mirrored function body, they must explicitly update `wire/cmd/faric/offline_test.go` (`standaloneCompiler`) and `docs/ship.md` to allow pre-cached/local-proxy resolution of the stdlib-only sibling `github.com/WillBeebe/fari/file` module (guarded against third-party compiler dependencies).

---

## 2. Orthogonal Wire, File, and ABI Schemas

Wire schemas and generated ABIs stay frozen and domain-separated across Go module versions and compiler releases:

| Identifier | Scope | Stability Rule |
| :--- | :--- | :--- |
| `fari/stream/v0` | Fari 1 signed stream envelopes (`wire/limits`, `wire/stream`, `wire/link`) | Frozen and byte-compatible; never renamed |
| `fari/stream/v1` | Fari 2/3/hedge 16x signed stream envelopes | Domain-separated from `v0`; never cross-verifies with `v0` |
| `fari/pair/v0` | Seat-label & bundle-digest pairing hash | Frozen pairing domain |
| `fari/file/v1` | `.fari`, `.farib` (`FARIB1\x00\x01`), `.faris` (`FARIS1\x00\x01`), `.farix` (`FARIX1\x00\x01`) | Byte-compatible across `fari/wire/file`, `fari/file`, and `speculum/farifile` |
| `fari.conversation/1`, `fari.conversation/2` | Fari 5 conversation module descriptors (`fari/conversation/v1\x00`, `v2\x00`) | Interface digest pinned; v1 never carries Million8 fields |
| `fari.application/1`, `fari.application/2` | Fari 5 application profile descriptors (`wire/fari5app/ir`) | Embedded in generated Go constants (`FariABI`, `FariSourceDigest`, `FariPlanDigest`) |
| `fari.table/1` | Finite deterministic lookup table JSON (`faric table`) | Includes source SHA-256 digest |
| `FGI1` (`.ftm`) | Gorilla XOR compressed timeline format (`wire/timeline`) | Versioned binary header; independent of Go module tags |
| Fari Notation `1.0.0-rc.1` | 512-entry BPE tokenizer preview (`tokenizer/`) | Separate preview archive |

---

## 3. Provenance Verification Gates

Before publishing a `wire/v0.x.y` (or future `file/v0.x.y`) tag, verify both provenance links:

1. **Tag-to-commit provenance:** Confirm `git rev-parse refs/tags/<tag>^{commit}` equals the candidate commit SHA, confirm the resolved module `.info` Origin/Revision matches that commit, and verify clean downstream resolution with `GOWORK=off` and no local `replace` directives (first against an authorized local `GOPROXY=file://...` fixture; public `proxy.golang.org` resolution remains explicitly **unpublished / pending** until an operator cuts and pushes the tag).
2. **Source-to-generated-file provenance:** Recompile generated artifacts offline (`go -C wire run -mod=readonly ./internal/selfhost`, `faric`, `go -C wire test -mod=readonly ./cmd/faricheck`, `go -C wire test -mod=readonly ../site/site_test.go`) and confirm checked-in generated files and embedded `FariSourceDigest` / `Source SHA256` headers reproduce byte-for-byte from their `.fari` sources.

---

## 4. Fari 5 Default Edition Policy & Exceptions

- **Default for new supported executable logic:** All new supported executable behavior, decision policies, state transitions, and validation verdicts **MUST** be authored in **`fari 5`** (`export application` or `export conversation`).
- **Host language boundary:** Keep Go for I/O, orchestration, CLI entry points, transport, and build/test tooling (zero new Python).
- **Explicit owner-attributed exceptions:** Existing non-Fari-5 `.fari` files—including required Fari 4 stylesheets (`export stylesheet`), historical Fari 1–4 guides/examples, conformance test fixtures, quarantined Python SDK bindings (`fari/*.fari`), legacy web/game surface demos, Fari 5 selfhost generator spec DSL files, and SHA-256-pinned selfhost Fari 4 policies—are tracked file-by-file in [`docs/fari-edition-inventory.json`](fari-edition-inventory.json) with an explicit `category`, `owner`, `reason`, and `exit_criteria`.
- **CI enforcement:** `go -C wire run -mod=readonly ./cmd/faricheck editions` evaluates every `.fari` file and module tag rule using the checked Fari 5 policy in `wire/cmd/faricheck/internal/editionw5` and fails closed on any undocumented non-Fari-5 file, missing exception metadata, edition mismatch, stale exception on a migrated Fari 5 file, orphaned exception path, or invalid Go SIV module tag.
