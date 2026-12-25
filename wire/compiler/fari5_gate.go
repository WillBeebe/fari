package compiler

import (
	"fmt"

	"github.com/WillBeebe/fari/wire/fari5"
)

func generateFari5(src []byte, opt EmitOptions) (*Sources, error) {
	p, err := fari5.Compile(src, "")
	if err != nil {
		return nil, err
	}
	if opt.Trace || (opt.Rust && !opt.Go) {
		return nil, fmt.Errorf("F5-TARGET: conversations support Go replay, Go libraries and Erlang actors")
	}
	out := &Sources{SourceVersion: 5, Source: string(src), SourceSHA256: p.Explain().SourceDigest, RustUnsupported: "Fari 5 conversations (F5-TARGET)"}
	if opt.Go {
		if opt.Format {
			out.Go, err = p.GoExecutable()
		} else {
			out.Go, err = p.GoExecutableUnformatted()
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
