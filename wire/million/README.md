# Million-glyph observations

Use eight ordered IDs in the range 0–999,999. A packed word uses 20 bytes, with the most significant bit of the first ID first. The six-digit spelling belongs to this package. Existing source grammars, BPE IDs, pitches, packed types and stream protocols retain their original definitions.

Each application must pin a separate meaning. Two new media packages use this format by default.

| Package | Observation | Stream v1 encoding | Session limit |
| --- | --- | --- | --- |
| [spectral](../spectral) | 24 relative audio band energies in eight triples | One signed say turn of 40 tokens | 512 observations |
| [picture](../picture) | 144 tile words in a 16 × 9 grid | Two ordered signed say turns of 2,880 tokens each | 64 frames |

Use the matching NewSender and NewReceiver with independently configured, ordered public identities. Bind the source, epoch, first hop or frame index, presentation clock, model revision and profile to a fresh unique call ID by prior agreement. Never reuse a call ID after restart. Serialize delivery on a private authenticated channel. Signatures do not encrypt the content or grant permission to act.

Do not combine the two media kinds in one segment. Only a successful Open returns a complete observation. On any error, missing turn or uncertain delivery, discard the entire result, close both endpoints and start a new segment with a newly agreed ID. Never interpret an error as silence. A word of eight zeros is valid. Keep receiver state separate from the producer's analysis history and discard incomplete frames before updating dependent state.

The audio encoder uses EncodeBands. The picture encoder uses normalized scalar levels and its own [schema](../picture/picture-v1.json). Neither the raw bytes nor the numeric IDs identify the schema. Preserve the exact schema, profile, source and timing metadata with recordings. These packages introduce no new source literals in the compiler, training weights or migration of stored conversations.

## Offline use with faric

The media subcommand works on its own, without a model or network connection.

```sh
faric media profile
word='<000000><000001><000063><000064><065535><065536><999998><999999>'
packed=$(faric media pack "$word")
faric media unpack "$packed"
```

The packed representation of this example is `00000000010003f000400ffff10000f423ef423f`. Use `faric media pin SCHEMA_SHA256` to derive the vocabulary pin from a trusted, lowercase SHA-256 digest of the exact schema bytes. The audio and video pins are available in the spectral and picture packages. The local packer does not sign messages or infer which type of observation the bytes represent.
