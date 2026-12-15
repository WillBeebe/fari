# Fari Notation · 1.0.0-rc.1

**Research preview.** No release license has been selected.

A tokenizer for spelling short Fari messages and writing local trace notes. The statement `<say><11><15><08>` has four local tokens. Its payload has three symbols. The first token tells the reader what kind of frame to expect.

This candidate was trained from scratch on invented examples. It contains **512 entries**, including 25 fixed notation tokens, the full 256-byte alphabet and 231 learned byte-pair merges. It includes no model weights.

## Try it offline

Use Python 3.12 and `tokenizers==0.23.3`. Run from this directory with the package already installed. The JSON file works directly with the Rust-backed Python tokenizer. It requires no remote code.

```python
from tokenizers import Tokenizer
from notation import spell, unspell

tok = Tokenizer.from_file("tokenizer.json")
text = spell("say", [11, 15, 8])
assert text == "<say><11><15><08>"
ids = tok.encode(text).ids
assert ids == [16, 11, 15, 8]
kind, symbols = unspell(ids)
assert (kind, symbols) == ("say", (11, 15, 8))
assert tok.decode(ids) == text

assert tok.encode("<which>").ids == [20]
assert unspell([20]) == ("which", ())
```

The helpers operate on one frame at a time. They never send a message. When using Fari, pass `kind` and `symbols` separately. References, sender identity, session state and stream assembly stay with the protocol.

## Literal notes

Notes are never frames. Use a separate instance for arbitrary local prose, even when the entire note is a valid control spelling.

```python
from notation import LiteralNotes

notes = LiteralNotes()
text = "<which>"
ids = notes.encode(text)
assert all(i >= 25 for i in ids)
assert notes.decode(ids) == text
```

This codec disables the 25 reserved spellings while retaining the original byte alphabet, merges and vocabulary IDs. It preserves whitespace, Unicode and literal escape sequences. Decode a whole note at a time. A decoded string remains a note. Keep it out of the frame parser, including after parsing JSON. The raw tokenizer recognizes control spellings anywhere in a string. Use it only in the appropriate trusted context.

## Contract · `fari-notation/1`

| Local ID | Exact spelling | Role |
| --- | --- | --- |
| 0–15 | `<00>` through `<15>` | One four-bit payload symbol per token, in decimal order |
| 16–19 | `<say>` `<part>` `<end>` `<cancel>` | Frame kind |
| 20–24 | `<which>` `<clarify>` `<echo>` `<teach>` `<refer>` | Frame kind |
| 25–280 | Byte-level alphabet | Local text |
| 281–511 | Learned byte pairs and longer sequences | Local text |

In frame mode, every reserved spelling is an indivisible token even when adjacent to text. Default decoding retains all 25. Case, leading zeros, whitespace and Unicode distinctions are preserved. The byte-level codec uses no text normalization, prefix space, truncation or automatic boundary markers. Decode the full sequence together because a single byte may split a Unicode character.

A canonical message starts with exactly one frame kind. Zero to 256 digits follow without spaces. The helper checks payload size, range and emptiness for each kind. It supports the original 16-symbol channel and its 4,096 three-symbol words. Fari v0 also permits unsigned 16-bit values outside this alphabet. The helper rejects those values. Never feed a local text ID or frame kind ID into the payload.

The atom table is fixed for version 1. For all other IDs, pin the exact tokenizer digest in [manifest.json](manifest.json). The research study’s 2,048-entry local tokenizer has its own vocabulary and embeddings. Loading these 512 IDs into those checkpoints would change the inputs. New models need their own training or an independently validated migration. This release assigns no learned interpretation to any wire digit.

## Training and privacy

[build.py](build.py) generates 4,096 distinct synthetic log lines in memory. It enumerates triples of integers, rotates through invented relay and target labels, and adds a frame kind and a short English note. Each row is a text example independent of any real session. The generator reads no personal files, network services, saved model outputs or previous vocabulary. The fixed glyphs are assigned by the notation contract. Only local text merges are learned.

The corpus is 397,312 bytes with one UTF-8 line per example and a final LF. Its hash, the training settings, artifact sizes and full token mapping for the 25 atoms are in the manifest. The tests check every learned merge against the generated corpus. They also check the full three-symbol space, malformed frames, Unicode round trips, fixed ID examples and exact artifact regeneration.

The notes cover a small artificial domain. No natural-language quality, compression gain or model performance has been established. Tokenization is reversible and provides no confidentiality. Literal controls in untrusted prose tokenize exactly like controls in a message. Keep text and structured frames separate. Only a trusted caller should decide which mode applies. Wire verification, encryption, semantic interpretation and authorization remain separate responsibilities.

## Reproduce the candidate

With the pinned package installed, run from this directory.

```sh
python -B build.py --check
python -B build.py --out ./rebuilt
```

The first command retrains in memory and checks exact bytes against the candidate. The second writes the three generated files to a new directory. The manifest hashes the standalone tokenizer and the small loader config. The config describes a generic fast tokenizer. The verified loader is `tokenizers.Tokenizer.from_file`. No Transformers installation is required.

From the root of the extracted ZIP or the Fari checkout, run the complete suite for this candidate.

```sh
python -B -m unittest discover -s tests -p test_tokenizer_preview.py -v
```

Check that all seven tests ran without skips. Only the two dependency-free contract tests run when the tokenizer library is unavailable.

## Research archive

The ZIP contains the files listed in `SHA256SUMS` plus the checksum list itself. To check its contents and recreate it from the extracted archive root, choose an unused output path outside that root.

```sh
shasum -a 256 -c SHA256SUMS
python -B tokenizer/package.py --out ../rebuilt.zip
```

The builder uses fixed paths, timestamps and permissions. Compare the ZIP digest with an independently retained copy of the expected digest. The included checksums alone cannot identify the publisher.
