# 06 · Spelling and sound

## One spelling can carry several meanings

| Value | Intended type | Existing symbol sequence |
| --- | --- | --- |
| `true` | Bool | `<01>` |
| `1` | Plain integer | `<01>` |
| `1ms` | Duration | `<01>` |
| `65` | Plain integer | `<04><01>` |
| `"A"` | Printable ASCII | `<04><01>` |
| `<04><01>` | Two raw glyphs | `<04><01>` |

The same sequence can equal itself acoustically and still be the wrong answer to a typed question. Separate `eq(x,y)` for values of a common comparable type, `same_tokens` for erased words, `same_receipt` for scoped identity, and `same_source` for exact bytes. Do not resolve a missing type by inspecting the probable meaning of the tokens.

```text
Codec<T,A,L,H>
    encode : T -> Seq<A,L,H>
    decode : Seq<A,0,H> -> Result<T,DecodeFault>
    law    : decode(encode(x)) = Ok(x)
    law    : decode(w) = Ok(x) implies encode(x) = w    for canonical codecs
```

Here A is an element type such as `Glyph<16>` or Token. A codec is a closed descriptor with a size function, canonicality rules and versioned identity. Only supported primitives and checked derivations can declare these laws. A user function returning bytes is an encoder with no automatic inverse. For a preserving codec where equivalent semantic values have multiple spellings, use the separate result type `Preserved<T,D>` pairing the semantic value and original spelling under descriptor D. Require `reemit(decode_preserved(w)) = w` for accepted w and `value(decode_preserved(encode(x))) = x` for valid x, with success wrappers omitted. Re-emit that spelling only while the pairing is intact. Editing the semantic value invalidates evidence about its bytes.

**Selection rule.** Bind the descriptor and role by a trusted, agreed contract before sending or interpreting a typed message. On receipt enforce envelope and size limits, verify the signed context and exact bytes, validate the expected kind, reference and descriptor, then decode with full consumption. If the current protocol cannot establish agreement on the descriptor, expose verified raw tokens only. A locally requested interpretation may yield validated data. It cannot establish the sender's intended type. Never rewrite a signed payload to insert local type tags.

## Existing encodings

- A Fari 3 or proposed source glyph has one of 64 values. The source spelling uses two decimal digits. A glyph occupies one token. Narrowing a high glyph to a nibble is fallible. All 65,536 wire token values have a lossless spelling. A raw Token is not automatically a source glyph.
- Boolean uses exactly one nibble 0 or 1. Unsigned number and normalized unit magnitude use one through 16 hexadecimal nibbles, most significant first. Zero is a single zero. Reject leading zeroes, empty input, high symbols and overflow in a canonical number. Require the expected dimension externally.
- Printable ASCII uses two nibbles per byte, high first. Reject an odd count, any non-nibble and bytes outside 32…126. Empty text is meaningful locally. A nonempty speech act still requires a positive encoded length.
- The named ASCII input ceiling in `wire/limits/limits.go` for v1 is 65,536 bytes. Its worst spelling is 131,072 symbols. A 2,048-byte value can fit in one 4,096-symbol frame. A 32,768-byte value fills one 65,536-symbol assembled stream. The full named input requires a different application plan, such as two coordinated streams, or explicit refusal. Never silently truncate, segment a single logical turn or use a short default as its maximum.
- Nectere's `internal/coordination/grammar.go` packs two grammar bytes into each big-endian uint16 with a possible terminal zero pad. It preserves key positions, number spelling and escaped string spelling. Its descriptor needs the framing rules and stop markers to disambiguate padding. A JSON object with equivalent fields is insufficient evidence for replay.

## A derivable codec for new data

Offer one explicit local opt-in family named `Packed1` for new, mutually bound data. It is a design choice, never a fallback on an existing peer. Define its byte stream first, then select a carrier such as two nibbles per byte. Require a distinct agreed descriptor for every carrier. Do not overload Nectere's existing grammar.

| Construct | Canonical Packed1 encoding |
| --- | --- |
| Unit | Zero bytes |
| Bool | One byte, 0 or 1 |
| Quantity | Eight unsigned bytes, big-endian in the declared base dimension. Validate interval |
| Glyph, Token | One checked byte, or two bytes big-endian respectively |
| Bytes or text, even fixed-length | Minimal unsigned base-128 little-endian length followed by exactly that many bytes. Validate type and bound |
| Fixed vector, tuple | Elements in index order, no count |
| Variable sequence | Minimal length then that many canonical elements. Count zero-size elements against work even with zero payload bytes |
| Named record | Fields in explicitly assigned unique ascending natural field-ID order. No implicit defaults or omitted fields |
| Closed choice | Explicit unique natural constructor tag as minimal unsigned varint followed by that alternative's fields |
| Opaque data | Only a defining-module approved public codec with checked constructor and published stable identity |

For Seq, normalize equal endpoints to a fixed vector. A Seq with different endpoints always carries a count, regardless of actual length. Bytes and textual primitives have their own descriptor and always carry the byte count. Option uses tags 0 for None and 1 for Some. Result uses 0 for Ok and 1 for Err. Reject open rows, arbitrary functions, capabilities, unconstrained lengths, unknown tags, duplicate IDs, trailing bytes and non-minimal integers. Derive only when the concrete field types all have the required codec. Restrict tags, field IDs and counts to unsigned 32 bits, lengths to their smaller target limits. Reject unrepresentable size sums before allocating. Descriptor fields include normalized concrete schema, representation version, alphabet, framing, tags, field order, units, constraints and nominal identities. A receiver checks the exact agreed descriptor. Changing a bound or adding a constructor requires an explicit checked bridge. There is no implicit schema negotiation.

Example using the nibble carrier. A choice with tag 0 for `Closed` and tag 1 for `Open(Ascii<1,8>)` occupies 1…10 bytes. `Open("A")` becomes bytes `01 01 41` and glyphs `<00><01><00><01><04><01>`. A frame containing a `Window` of 32 such values costs at most `2*(1+32*10) = 642` symbols. Count transport overhead separately. The same sequence without its descriptor shows nothing about whether two parties agreed to call it Open.

## Audio is typed evidence

Model four nominal products. `SourceScore` preserves source bytes. `Performance` adds an ordered event spelling and a sustained ending. `PayloadScore` represents raw tokens. `Mix` is what a listener hears through a selected arrangement. `PCM<Rate,Channels,Frames>` describes physical layout, never semantic origin. Force the caller to select the decoder. Some streams can be read under more than one interpretation.

The Go library and executable targets represent a fixed PCM chunk as a value with `Frames[frame][channel]` of signed 16-bit samples. The field tag includes the rate in Hz. For example, `type AudioBlock = PCM<16000,1,320>` generates a Go alias with a `[320][1]int16` field tagged `fari:"pcm,16000"`. Different rates have distinct Go types even at equal size. All three parameters must be positive constants fitting in uint64. The Go target caps each chunk at 32,768 samples (64 KiB), rejecting unsupported layouts with `F4-TARGET`. This is a limit on individual by-value arguments, independent of the file and score limits below. The host is responsible for checking the actual device format, converting byte order and chunking longer recordings.

```text
B = number of UTF-8 source bytes
G = number of nonoverlapping literal byte matches <00> through <63>
text cells          = B − 3G
source-only cells   = 41 + text cells + 1
payload-only cells  = 2N     for N unsigned 16-bit tokens
PCM frames          = 128 × cells
PCM bytes           = 512 × cells
duration            = 4 ms × cells
```

These equalities describe the canonical current 32,000 Hz stereo 16-bit cell spelling. The 41 cells cover magic, byte length and source digest. The single extra cell encodes zero events. Container headers are separate. An actual performance has a variable event-count prefix, event fields and mix. The source-only formula does not size it. The token score supports up to 65,536 tokens. At the maximum it occupies 67,108,864 PCM bytes and lasts 524,288 ms. A source byte spelling and a wire-token spelling can denote the same human idea at different durations.

`examples/fari3/answer.fari` has 189 bytes and five matches. Its measured source-only PCM size is 110,592 bytes, exactly 216 cells, or 864 ms. Type syntax, comments and whitespace all remain part of the original bytes. The glyph-shaped suffix in `Text<32>` occupies a single acoustic cell even when the parser reads a size. Never regenerate canonicalized source from an AST for reversible playback.

Decoding a source prefix recovers bytes and checks its checksum. A performance reader can recover event fields without validating the sustained mix. Neither provides authorship, liveness, execution privileges or proof that an event really happened. A lossy choir may retain at most 16 distinct simultaneous response voices while the event spelling retains all recorded replies. A replay output with the original timestamps is a separate claim from exact token recovery. The label of any rendering must cover every contribution, including source, metadata, timing and silent gaps.

**Key design consequence.** Erasing types from runtime data can be sound. Erasing them from the exact source that the user wants to hear would break Fari.
