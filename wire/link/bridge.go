package link

import (
	"bufio"
	"encoding/json"
	"io"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

// Bridge serves the original line-delimited JSON protocol under fari/stream/v0.
// Preserve the caller's salt and return individual wire fragments for client assembly.
func Bridge(bundle string, in io.Reader, out io.Writer) error {
	return bridge(WithPair, limits.V0, bundle, in, out)
}

// BridgeV1 serves the line-delimited JSON protocol under fari/stream/v1.
func BridgeV1(bundle string, in io.Reader, out io.Writer) error {
	return bridge(WithPairV1, limits.V1, bundle, in, out)
}

func bridge(open func(string, func(*Pair) error) error, lim limits.Limits, bundle string, in io.Reader, out io.Writer) error {
	return open(bundle, func(p *Pair) error {
		scanner, enc := bufio.NewScanner(in), json.NewEncoder(out)
		if lim.EnvelopeBytes > limits.V0.EnvelopeBytes {
			scanner.Buffer(make([]byte, 0, 64<<10), lim.EnvelopeBytes*2)
		}
		for scanner.Scan() {
			var t turn
			if err := decode(scanner.Bytes(), &t); err != nil {
				return err
			}
			r, err := p.s.deliver(t)
			if err != nil {
				if p.s.closed {
					return err
				}
				if err := enc.Encode(map[string]string{"rejected": err.Error()}); err != nil {
					return err
				}
				continue
			}
			if err := enc.Encode(r); err != nil {
				return err
			}
		}
		return scanner.Err()
	})
}
