# Spectral v1 (`cogitamus/spectral-24-million/v1`)

Package `spectral` carries 24 relative audio band levels per observation over [`fari/million8/v1`](../million/README.md), using one signed `stream/v1` say turn of 40 tokens per hop (`MaxTurns = 512`).

- **Schema file (immutable):** [`spectral-v1.json`](spectral-v1.json) (`1061` bytes, UTF-8 with terminal newline)
- **Schema SHA-256:** `09e4f9ec7ad95d4a73899cf2dd534cc10b3ebee4181a71e3fc038d4bb4e0941f`
- **Bundle digest (`spectral.Bundle`):** `f4610d135203c8d3c254a30449d5ec1fe024e156216c08319954a0abd29431ac`

## Centered v1 Compatibility Note

`spectral-v1.json` defines the centered 2048-point analysis contract with:

- `"padding_samples": [1024, 1025]`
- `"window": "2048-point symmetric Hann"`
- `"hop_samples": 512`
- `"count": "floor(unpadded_stereo_frame_count/512) + 1"`

For interoperability across independent encoders and decoders, the following rules are authoritative for `cogitamus/spectral-24-million/v1`:

1. **The explicit `count` controls.** For any non-empty input of `N >= 1` unpadded 44.1 kHz stereo float32 frames, an encoder MUST emit exactly `floor(N / 512) + 1` observations, indexed `h = 0, 1, ..., floor(N / 512)`.
2. **Last centered support ends no later than `N + 1024` (exclusive).** In unpadded input coordinates (where real input frames occupy `[0, N)` and silence pads `< 0` and `>= N`), hop `h` is centered at sample `512 * h` with half-open 2048-frame support `[512*h - 1024, 512*h + 1024)`. For the final hop `h_last = floor(N / 512)`:
   - `last_center = 512 * floor(N / 512) <= N` (centered at EOF `N` iff `N % 512 == 0`).
   - `last_support = [last_center - 1024, last_center + 1024)`, so the exclusive upper bound satisfies `last_center + 1024 <= N + 1024` (equality iff `N % 512 == 0`).
   - In padded coordinates shifted by the `1024`-frame left pad, hop `h` spans `[512*h, 512*h + 2048)`. Even at `h_last`, the end `512*h_last + 2048 <= N + 2048 < N + 2049`, so `1024` trailing zero-pad frames suffice and the 1025th trailing pad frame is never read by any valid v1 hop.
3. **Explaining the `N = 511` / `N = 1023` naive-window-count discrepancy.** Padding `N` frames with `[1024, 1025]` yields `N + 2049` padded frames. A naive implementation that ignores `"count"` and emits every 2048-frame window fitting inside `[0, N + 2049)` at hop `512` emits `floor((N + 1) / 512) + 1` observations instead of `floor(N / 512) + 1`:
   - For `N = 511`: naive count is `2` instead of `1` (phantom hop `1` centered at `512 = N + 1`, support `[-512, 1536)` with exclusive end `1536 = N + 1025 > N + 1024`).
   - For `N = 1023`: naive count is `3` instead of `2` (phantom hop `2` centered at `1024 = N + 1`, support `[0, 2048)` with exclusive end `2048 = N + 1025 > N + 1024`).
   - Generally, whenever `N % 512 == 511` (e.g., `511`, `1023`, `2559`), naive sliding-window counting produces one spurious trailing hop whose center lies past EOF (`N + 1`) and whose exclusive support end reaches `N + 1025`.
   - This is an **interoperability ambiguity** in reading `padding_samples: [1024, 1025]` without applying `"count"`, not an extra hop in the reference centered analyzer (`cogitamus/media/spectral.Analyze` and `StreamAnalyzer` in `ModeCentered`), which already implement `floor(N / 512) + 1`.
4. **Do not equate with the causal streaming EOF bug (Item A).** Low-delay causal streaming (`ModeCausal` in `cogitamus/media/spectral`) uses zero future lookahead, right-aligns each 2048-frame window to end at hop/EOF boundaries (`ceil(N / 512)` observations), and does not implement the centered `spectral-v1` padding/count contract. The causal EOF flush defect fixed separately in Item A is unrelated to this centered v1 specification ambiguity.
5. **Immutable v1 schema bytes and versioning policy.** `spectral-v1.json` bytes and `spectral.Bundle` MUST remain unchanged so all existing v1 pins and signed transcripts stay valid. Any change to the JSON schema text (including changing `padding_samples`) alters its SHA-256 and `Bundle` digest and therefore requires publishing a separately identified schema version (for example `cogitamus/spectral-24-million/v2`).

## Centered v1 Golden Vectors

### Boundary Geometry (`N` unpadded stereo frames)

| `N` | Authoritative `floor(N/512)+1` | Naive `[1024,1025]` `floor((N+1)/512)+1` | Last hop | Last center | Last support `[start, end)` | Bound `N+1024` | Naive diverges? |
|---:|---:|---:|---:|---:|---|---:|---|
| `1` | `1` | `1` | `0` | `0` | `[-1024, 1024)` | `1025` | No |
| `511` | `1` | `2` | `0` | `0` | `[-1024, 1024)` | `1535` | Yes (`+1`, naive end `1536 > 1535`) |
| `512` | `2` | `2` | `1` | `512` | `[-512, 1536)` | `1536` | No (centered at EOF `512`) |
| `1023` | `2` | `3` | `1` | `512` | `[-512, 1536)` | `2047` | Yes (`+1`, naive end `2048 > 2047`) |
| `1024` | `3` | `3` | `2` | `1024` | `[0, 2048)` | `2048` | No (centered at EOF `1024`) |
| `2048` | `5` | `5` | `4` | `2048` | `[1024, 3072)` | `3072` | No (centered at EOF `2048`) |
| `2049` | `5` | `5` | `4` | `2048` | `[1024, 3072)` | `3073` | No |
| `2559` | `5` | `6` | `4` | `2048` | `[1024, 3072)` | `3583` | Yes (`+1`, naive end `3584 > 3583`) |
| `2560` | `6` | `6` | `5` | `2560` | `[1536, 3584)` | `3584` | No (centered at EOF `2560`) |

### Deterministic Reference Words

For interleaved stereo float32 PCM generated by `L[i] = float32(i*43%257 - 128) / 128` and `R[i] = float32(i*109%113 - 56) / 64` for `0 <= i < N`, the authoritative centered v1 observation sequences (verified identically in `fari/wire/spectral/centered_compat_test.go` and `cogitamus/media/spectral/centered_compat_test.go`) are:

- **`N = 1` (1 word):**
  - hop `0`: `{999999, 999999, 999999, 999999, 999999, 999999, 999999, 999999}`
- **`N = 511` (1 word):**
  - hop `0`: `{857372, 706868, 707499, 996956, 598880, 578074, 728397, 716965}`
- **`N = 512` (2 words):**
  - hop `0`: `{857372, 706868, 707499, 996957, 598880, 578074, 728397, 716965}`
  - hop `1`: `{857372, 686667, 677399, 997159, 598880, 598074, 728397, 716965}`
- **`N = 1023` (2 words):**
  - hop `0`: `{857373, 706867, 697299, 996755, 588880, 568074, 728297, 706865}`
  - hop `1`: `{867273, 696564, 636699, 996255, 578979, 568073, 728297, 706865}`
- **`N = 1024` (3 words):**
  - hop `0`: `{857373, 706867, 697299, 996755, 588880, 568074, 728297, 706865}`
  - hop `1`: `{867273, 686464, 636699, 996255, 588979, 568073, 718297, 706865}`
  - hop `2`: `{857272, 686465, 657199, 996962, 648980, 628074, 728297, 716965}`
- **`N = 2048` (5 words):**
  - hop `0`: `{857373, 706867, 697299, 996755, 588880, 568074, 728297, 706865}`
  - hop `1`: `{867273, 696463, 626499, 996154, 568879, 548073, 718197, 706865}`
  - hop `2`: `{867274, 686463, 596299, 995954, 558979, 548073, 718197, 706865}`
  - hop `3`: `{867273, 686463, 616499, 996156, 588979, 558073, 718197, 706865}`
  - hop `4`: `{857272, 686466, 677399, 996863, 668979, 588073, 728297, 716865}`
- **`N = 2049` (5 words):**
  - hop `0`: `{857373, 706867, 697299, 996755, 588880, 568074, 728297, 706865}`
  - hop `1`: `{867273, 696463, 626499, 996154, 568879, 548073, 718197, 706865}`
  - hop `2`: `{867274, 686463, 596299, 995954, 558979, 548073, 718197, 706865}`
  - hop `3`: `{867273, 686463, 616499, 996156, 588979, 558073, 718197, 706865}`
  - hop `4`: `{857272, 686466, 677399, 996862, 668979, 588073, 728297, 716965}`
- **`N = 2559` (5 words):**
  - hop `0`: `{857373, 706867, 697299, 996755, 588880, 568074, 728297, 706865}`
  - hop `1`: `{867273, 696463, 626499, 996154, 568879, 548073, 718197, 706865}`
  - hop `2`: `{867274, 686463, 596299, 995954, 558979, 548073, 718197, 706865}`
  - hop `3`: `{867274, 686463, 596299, 995954, 558979, 548073, 718197, 706865}`
  - hop `4`: `{867274, 686463, 606399, 996256, 578979, 558073, 718197, 706865}`
- **`N = 2560` (6 words):**
  - hop `0`: `{857373, 706867, 697299, 996755, 588880, 568074, 728297, 706865}`
  - hop `1`: `{867273, 696463, 626499, 996154, 568879, 548073, 718197, 706865}`
  - hop `2`: `{867274, 686463, 596299, 995954, 558979, 548073, 718197, 706865}`
  - hop `3`: `{867274, 686463, 596299, 995954, 558979, 548073, 718197, 706865}`
  - hop `4`: `{867274, 686463, 606399, 996256, 578979, 558073, 718197, 706865}`
  - hop `5`: `{857374, 686466, 657099, 997163, 648979, 578074, 728297, 716865}`
