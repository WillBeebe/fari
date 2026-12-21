# Timed media windows

A [window](../../wire/fari4/media/window.go) joins measurements from up to 64 required tracks in one scope, epoch and audience. A [checked Fari policy](../../wire/fari4/media/internal/windowpolicy/policy.fari) decides admission, replacement, backpressure, preview, commitment, abstention and effect acceptance. Go owns the bounded store, exact rational arithmetic, cancellation and capability checks. The host retains original media.

Run the tests from the Fari root with Go 1.26+ and Erlang/OTP 27+.

```sh
FARI_REQUIRE_OTP=1 go -C wire test -race -count=1 ./fari4/media/...
go -C wire run ./internal/selfhost
```

The [recorded experiment](media-eval.md) includes the source split, paired swaps and fault controls. The [evaluation driver](../../wire/cmd/media-eval/trial.go) binds a still image, timed frames, two blocks of Comlink audio and a revised caption to a [compiled Fari 5 conversation](../../examples/fari5/timing.fari). Its decision depends on the measured features and their alignment. The window's own finality check requires at least one observation per track and all watermarks. Applications with stricter sampling requirements check their own counts and overlap rules.

## Source identity and permission

The trusted host creates a window from a fixed `Config`. It verifies the source, grants the audience access to all configured tracks and issues `Permit` values to its adapters. Only the owning window can use a permit. `Read` additionally requires the current epoch and a retained sequence. Source names and opaque buffer handles may recur in another call. The full `SourceRef` includes scope, epoch, track, source, sequence, clock and interval. The host must keep each referenced buffer immutable and assign fresh epochs when a producer restarts.

The window checks the audience at permit issuance and rejects recording if any track forbids it. Each preview and final update carries the common audience, the intersection of recording rights and a copy of each source reference. Results retain their input's authority and crop or interval. The trusted adapter controls buffer access and downstream publication. The package offers in-process capabilities and does not authenticate remote callers. Only `Health()` supplies content-free aggregate counters suitable for operational diagnostics. Evidence snapshots can contain sensitive captions.

Use [`Update.Derive`](../../wire/fari4/media/lineage.go) to declare a crop, caption or summary track from a committed answer. A preview, cancellation or abstention cannot authorize a derivative. The host supplies a transform revision and the derived data. The window seals all contributing source identities separately from the editable evidence snapshot. Inspect `SourceRef.Transform` and follow `SourceRef.Parents()` through earlier transforms. The new window must keep the original scope and audience. A derived track may give up recording permission. It cannot regain permission denied by any parent.

A crop requires one visual input, keeps its original dimensions and stays inside its admitted region. A caption or summary may combine multiple inputs. Each new window admits at most 4,096 ancestral references, counting a shared branch for each track that uses it. A final update whose combined ancestry and current measurements exceed 4,096 still settles but cannot authorize a further derivation. The lineage is local to the process. Serialization drops the private authority, so adapters must use the returned track directly.

## Time and measurement

`Clock{ID, Num, Den}` describes ticks of Num/Den seconds. `Interval{Start, End}` denotes a nonempty half-open interval. `Seq` counts deliveries on one track from 1. Presentation times can arrive out of order until the producer advances its watermark.

A track inherits the destination clock by default. A distinct ID always requires an explicit `Mapping`, even for equal rates. All tracks sharing a clock ID must declare the same tick units, offset and error bound. [MapInterval](../../wire/fari4/media/clock.go) projects into destination ticks using the exact ratio of the two tick lengths and adds the declared offset. It floors the start, rounds the end up, and expands both ends by the maximum error in destination ticks. An overflowing result is rejected. A projection with nonzero uncertainty crossing a window edge forces abstention. Consumers must still check for ambiguous overlaps inside the window. This affine model assumes a fixed rate ratio and a valid error bound throughout the window.

Each update identifies its epoch, destination clock and interval. `Update.Overlap(i, j)` checks two evidence indices using the exact source endpoints. It reports whether an overlap is possible and whether every allowed alignment guarantees it. This avoids false matches when outward rounding puts adjacent observations in the same tick. Measurements on the same clock share an offset, so their relative timing is exact. Distinct clocks contribute their combined error bounds.

| Modality | What the [contract](../../wire/fari4/media/contracts.go) retains and checks |
| --- | --- |
| Text | Original UTF-8 up to 4,096 bytes, positive revision, partial flag, and up to 128 half-open byte spans. Span endpoints must be grapheme boundaries. The producer may declare raw, NFC, NFD, NFKC or NFKD. Declared forms are verified without changing bytes. |
| Image | Original width and height, EXIF orientation, color space and optional crop in original coordinates. |
| Video | Image metadata, decode order and the frame's individual presentation interval. |
| Audio | Rate, channel count, layout, frame count and sample origin. Frame count must agree exactly with the rational interval duration. |

## Publication and loss

1. Submit an observation with its permit. The owner copies admitted metadata. The first complete set of tracks produces a preview. A caption with a higher revision for the same interval replaces its predecessor. A newer update revision revokes the earlier preview.
2. Each track advances an exclusive watermark in its own ticks. Later observations starting below that time are late. Only the lower bound of a projected watermark counts toward finality.
3. `Update.RequestMore` lists the open tracks for which the checked policy requests missing, complete or more certain evidence. An adapter decides when to respond and must continue to respect the watermark.
4. When the last watermark reaches the window end, the window refuses new work and waits for pending effects. The owner emits one final update. Missing tracks, gaps, unresolved partial captions and excessive uncertainty yield `Abstain`. A terminal update releases the store and retires permits. `Cancel` also revokes the preview and signals pending workers.

`MaxEvents` bounds retained measurements from 1 to 4,096. `MaxBytes` limits referenced host payload bytes, using the producer's byte charge or the caption length, whichever is greater. `PeakBytes` measures this logical payload high-water mark. It excludes Go metadata, caller-held snapshots, codec working space and the OTP VM. Labels, spans, text, track count, effects and measurement count have separate bounds.

A preview can replace an older frame on the same track to reclaim space. A skipped delivery, coalesced frame or dropped observation counts as a gap. A dropped caption correction also invalidates the old caption. The window keeps the latest dropped revision for up to `MaxEvents` caption intervals. Replaying that or an older revision fails. A newer fitting caption can restore a preview, and the gap still forces final abstention. If that history fills and a further interval needs a record, the affected track drops subsequent captions for the rest of the window.

A recording returns `ErrBackpressure` on overload and `ErrSequence` for missing deliveries. The caller must retry or call `Gap` for every outstanding sequence in order, through the highest refused delivery, before advancing. The window binds each refused delivery to its track, epoch, sequence, interval and a fingerprint of the validated measurement. Changing the buffer reference, revision, caption content or other metadata during a retry returns `ErrRetryMismatch`. A gap for a known refusal must match its original interval.

The window keeps at most `MaxEvents` retry fingerprints across all tracks. It releases each when the exact retry or gap succeeds and clears the table on close. If this table fills, the track returns `ErrBackpressure` and requires explicit gaps for untracked deliveries through the overflow sequence. A text gap revokes every caption for that interval until the next window. If the missing interval cannot be identified after retry overflow, all retained captions on that track are revoked. If the bounded revision history fills, further intervals requiring a record trigger backpressure on that track. Every recorded gap remains visible at finality.

## Cancellable perception

[Perceive](../../wire/fari4/media/effects.go) runs a worker outside the lock on the caller's goroutine. It reserves a slot before dispatch, caps concurrent operations at `MaxEvents` and admits at most one successful result per effect kind and source. The worker must honor its context. Cancelling the window or replacing an observation cancels associated work. A result for an obsolete source cannot attach to a newer revision. Cancellation cannot undo work already performed.

A result names its scoped source, interval or region, requested model revision, uncertainty in parts per million, cost and bounded numeric value. Wrong revisions, failed workers and over-budget results expose a gap. `MaxUncertaintyPPM` can force abstention below the default ceiling of one million. Consume the returned update even on an effect error, since the last pending worker can release a final decision.

The [OTP pool](../../wire/fari4/media/otp/pool.go) runs one local [Fari brightness model](../../wire/fari4/media/otp/level.fari) at revision `brightness-v1`. It takes an image or video observation whose value is the mean 8-bit brightness of its admitted region. The `Level` request must use the entire admitted region because its input is already aggregated over that region. A score of 128 or greater returns 1. Uncertainty is a fixed margin heuristic with no probability calibration. Cost is one model evaluation. Each request receives a temporary, supervised actor. A crash fails that request and frees the slot without retry. A cancel retains capacity until the broker acknowledges worker termination. The pool has 1–32 slots and rejects additional submissions immediately.

```go
pool, err := otp.New(ctx, 2)
if err != nil {
    return err
}
defer pool.Close()
update, err := window.Perceive(ctx, permit, media.Request{
    Epoch: 7, Seq: 1, Kind: media.Level,
    ModelRevision: otp.Revision, Budget: 1,
}, pool.Work)
```

The private pipe transmits a correlation number and a single feature. The [native tests](../../wire/fari4/media/otp/pool_test.go) cover all 256 inputs, a blocked child, overload, cancellation, a crashing child and successful subsequent work. OCR, speech recognition, object tracking and learned-model inference are host worker interfaces. No recognition models or remote services ship with this package.
