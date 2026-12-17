# Fari 3 and sound

Every Fari symbol has a sound. A sequence of those sounds can be read back as code. To try it, build [faric](../README.md#compiler-and-native-execution) and run these commands from the checkout root.

```sh
out=$(mktemp -d)
bin/faric check -wav "$out/source.wav" examples/fari3/answer.fari
bin/faric check -o "$out/back.fari" "$out/source.wav"
cmp examples/fari3/answer.fari "$out/back.fari"
bin/faric run "$out/source.wav" -plan -wav "$out/answer.wav"
```

The last command executes the code recovered from the sound. The fast opening spells the file and the actual turns. Then the left instrument plays the five notes and the right instrument answers.

```fari
fari 3
input <00><16><31><47><63>
call = a <say> $input
answer = b <echo> $call @call
expect answer == call
```

## Which alphabet?

| Layer | Choices | Spelling |
| --- | ---: | --- |
| Fari 1 and 2 literal | 16 | `<00>` through `<15>` |
| Fari 3 literal | 64 | `<00>` through `<63>` |
| Wire token | 65,536 | One unsigned 16-bit integer |

A Fari 3 word of length *n* has 64ⁿ distinct ordered acoustic spellings. Four symbols give 16,777,216 possibilities. Five give **1,073,741,824**. Each symbol has a distinct fixed-length waveform. At the first position where two words differ, the samples differ. A listener may have trouble telling neighboring pitches apart. The guarantee is about the samples.

The `fari 3` header opts into six-bit glyphs for literals, input, comparisons, receipts and actors. Each glyph still occupies one token. The compiler uses [Fari 2 limits](fari2.md#2-limits), a separate source identity and the existing `fari/stream/v1` transport. Source versions 1 and 2 reject `<16>`. All three reject `<64>`. Quoted text, arithmetic and timeline words keep their four-bit encodings. Use raw glyphs for the full range. A high glyph cannot be used as a hex digit or decoded as ASCII. The separate [tokenizer preview](../tokenizer/README.md) keeps its existing vocabulary.

## Listen to a decision

`check -wav` works without inputs or a selected decision for any valid source version, including programs whose execution would fail. `go -package` can emit a source WAV alongside the generated library. Calling the library has no audio side effects. A run publishes its recording only on success. Use a fresh path for every output.

```sh
program=examples/fari3/recognize.fari
bin/faric go -package policy -func Motif -wav "$out/policy.wav" -o "$out/policy.go" "$program"
bin/faric run -target go "$program" -decision recognize -wav "$out/match.wav"
bin/faric run -target go "$program" -decision recognize -set 'motif=<00><16><31><47><62>' -wav "$out/changed.wav"
bin/faric run -target go examples/fari3/choir.fari -wav "$out/choir.wav"
bin/faric run examples/fari3/alphabet.fari -plan -wav "$out/alphabet.wav"
```

The same [decision](../examples/fari3/recognize.fari) grants the first phrase and denies the second. Both produce zero wire frames. The recording carries the ruling, value, reason and ordered recourse, then closes with a four-note cadence. In the [actor example](../examples/fari3/choir.fari), two shared workers handle eight replies. The slow chord mixes up to 16 distinct responses. The event portion retains all verified replies, including voices omitted from the mix. Use Go for Fari 2 and 3 actors and decisions. Original stream instructions also run under Rust.

**Keep recordings and executables private.** Standalone Go and Rust targets and their executables embed the source, including comments. On POSIX systems the compiler writes these and WAVs with owner-only permissions. Source recordings preserve every byte. Run recordings can also reveal inputs, memory observations, proposed writes, replies and results. Audio identifies content, so byte-identical sources have the same source recording regardless of filename. Execution can change with inputs, state or scheduling. Treat a WAV as code. Review it with `check -o` before running it. A checksum detects corruption without establishing authorship. Rerunning a WAV uses the recovered source and your current inputs. Recorded events grant no authority.

## Acoustic encoding

[Notation](../wire/notation/sound.go) defines the scale and the integer oscillator. At concert pitch, `<00>` is C3, `<01>` through `<15>` follow D Dorian from D3 to D5, and the remaining 48 steps are quarter tones up to D7. Only an absent channel or a pause is silent. Each rapid symbol is a 128-sample cell (4 ms at 32 kHz), two octaves above concert pitch. `notation.SoundOf` and `Sound.Symbol` are inverses. The sustained score uses 300 ms beats.

[Source and performance WAVs](../wire/score/acoustic.go) are 16-bit little-endian stereo PCM in RIFF or RF64. The information is in the samples. Each cell occupies 512 bytes. A 1 MiB file without glyphs therefore needs about 512 MiB of audio. Keep the original WAV for decoding. Gain changes, compression with loss, resampling and microphone capture can destroy the spelling.

1. A raw byte plays its high nibble on the left and low nibble on the right simultaneously. In text, the encoder scans left to right. Each exact four-byte sequence `<00>` through `<63>` takes one cell on the left with a silent right channel, even in comments and quotes. Other bytes use the raw spelling. This preserves spacing, line endings and UTF-8.
2. The header in the samples is the raw bytes `fari`, byte 1, a little-endian uint32 source byte count, and the 32 raw SHA-256 bytes of the source. The complete source follows as text.
3. A raw unsigned varint counts the events, zero for a source recording. Each event has a field count, a kind string and that many strings. Every string starts with its original byte count. Counts use Go's `binary.PutUvarint`. Strings use the text spelling. Events record operations such as provisional parts, cancellation, references by local sequence, actor exchanges, routes and rulings. Fresh signatures and random receipt IDs stay out of the sound.
4. The [sustained score](../wire/score/score.go) and any ruling cadence follow the events. `score.ReadSource` checks only the source prefix. `score.ReadPerformance` also returns the events. Neither verifies the final mix.

For arbitrary [wire payloads](../wire/score/tokens.go), use `score.WriteTokens(w, tokens)` and `score.ReadTokens(r)`. This separate WAV contains two raw cells per token, high byte first, including leading zeroes. Every uint16 has one distinct 8 ms spelling. The [exhaustive test](../wire/score/tokens_test.go) checks all 65,536 values. A payload WAV contains no program and cannot serve as source.
