package link

import (
	"bufio"
	"encoding/json"
	"io"
)

// Bridge serves the original line-delimited JSON protocol. Preserve the
// caller's salt and return individual wire fragments for client assembly.
func Bridge(bundle string, in io.Reader, out io.Writer) error {
	return WithPair(bundle, func(p *Pair) error {
		scanner, enc := bufio.NewScanner(in), json.NewEncoder(out)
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
