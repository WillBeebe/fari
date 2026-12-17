package score

import (
	"errors"
	"fmt"
	"io"

	"github.com/WillBeebe/fari/wire/limits"
)

// WriteTokens plays any Fari wire payload, including application vocabularies
// that use all 16 bits. Every token has one 8 ms stereo sound. The first
// interval carries bits 15..12 on the left and 11..8 on the right. The second
// carries bits 7..4 and 3..0. Leading zeroes sound, so boundaries never move.
// This is a payload recording. It contains neither a program nor sender proof.
func WriteTokens(w io.Writer, tokens []uint16) error {
	if len(tokens) > limits.V1.StreamSymbols {
		return fmt.Errorf("payload exceeds %d tokens", limits.V1.StreamSymbols)
	}
	if err := header64(w, uint64(len(tokens))*2*cellBytes); err != nil {
		return err
	}
	out := cellWriter{w: w}
	for _, token := range tokens {
		out.emit(int(token >> 8))
		out.emit(int(byte(token)))
		if out.err != nil {
			return out.err
		}
	}
	return out.flush()
}

// ReadTokens recovers a payload from an unmodified WriteTokens recording.
func ReadTokens(r io.Reader) ([]uint16, error) {
	in, err := openCells(r)
	if err != nil {
		return nil, err
	}
	if in.remaining%2 != 0 || in.remaining/2 > uint64(limits.V1.StreamSymbols) {
		return nil, errors.New("invalid Fari token count")
	}
	tokens := make([]uint16, int(in.remaining/2))
	for i := range tokens {
		hi, err := in.ReadByte()
		if err != nil {
			return nil, err
		}
		lo, err := in.ReadByte()
		if err != nil {
			return nil, err
		}
		tokens[i] = uint16(hi)<<8 | uint16(lo)
	}
	return tokens, nil
}
