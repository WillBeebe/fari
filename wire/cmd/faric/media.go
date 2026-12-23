package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/WillBeebe/fari/wire/million"
)

const mediaUsage = `usage: faric media profile
       faric media pack WORD
       faric media unpack HEX
       faric media pin SCHEMA_SHA256

Convert one media observation offline using eight six-digit glyphs.
Pack prints 20 bytes as 40 hexadecimal digits. For example, run
  faric media pack '<000000><000001><000063><000064><065535><065536><999998><999999>'
Pin expects the lowercase SHA-256 digest of the exact agreed schema bytes.
Media words use their own spelling. Existing source editions are unchanged.`

func mediaCommand(args []string, out io.Writer) error {
	if len(args) == 1 {
		switch args[0] {
		case "help", "--help", "-h":
			_, err := fmt.Fprintln(out, mediaUsage)
			return err
		case "profile":
			return json.NewEncoder(out).Encode(map[string]any{
				"profile": million.Profile, "positions": million.Lanes,
				"choices_per_position": million.Count, "packed_bytes": million.Size,
				"wire_tokens": million.Tokens,
			})
		}
	}
	if len(args) != 2 {
		return errors.New(mediaUsage)
	}
	var result string
	switch args[0] {
	case "pack":
		w, err := million.Parse(args[1])
		if err != nil {
			return err
		}
		b, err := w.Pack()
		if err != nil {
			return err
		}
		result = hex.EncodeToString(b[:])
	case "unpack":
		var data [million.Size]byte
		if len(args[1]) != hex.EncodedLen(len(data)) {
			return fmt.Errorf("expected %d hexadecimal digits for one media word", hex.EncodedLen(len(data)))
		}
		if _, err := hex.Decode(data[:], []byte(args[1])); err != nil {
			return fmt.Errorf("invalid media word: %w", err)
		}
		w, err := million.Unpack(data[:])
		if err != nil {
			return err
		}
		result, err = w.Spell()
		if err != nil {
			return err
		}
	case "pin":
		pin, err := million.BundleDigest(args[1])
		if err != nil {
			return err
		}
		result = pin
	default:
		return errors.New(mediaUsage)
	}
	_, err := fmt.Fprintln(out, result)
	return err
}
