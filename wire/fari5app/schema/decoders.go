package schema

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// maxReply bounds the text that an added decoder reads.
const maxReply = 1 << 16

// WithDecoders compiles src again with an exported function per entry, such as
//
//	export fn decode_bool_params(raw: Utf8<0, 65536>) -> Result<BoolParams, Unit>
//
// A program that already has a function of that name keeps its own.
func WithDecoders(file string, src []byte, entries []Entry) (*ir.Program, error) {
	res, diags := frontend.Compile(file, src)
	if diags.HasErrors() || res == nil || res.Program == nil {
		return nil, fmt.Errorf("%s: %s", file, diags.Error())
	}
	original := res.Program
	limit := uint64(maxReply)
	if m := original.Profile.MaxAllocBytes; m > 0 {
		limit = min(limit, m)
	}
	var b strings.Builder
	b.Write(src)
	for _, e := range entries {
		if original.LookupFunc("decode_"+e.Name) != nil {
			continue
		}
		fmt.Fprintf(&b, "\n\nexport fn decode_%s(raw: Utf8<0, %d>) -> Result<%s, Unit>\n  json_decode<%s, Unit>(raw)\nend\n", e.Name, limit, e.Type, e.Type)
	}
	res, diags = frontend.Compile(file, []byte(b.String()))
	if diags.HasErrors() || res == nil || res.Program == nil {
		return nil, fmt.Errorf("%s: %s", file, diags.Error())
	}
	res.Program.Source = original.Source // generated code names the file as it was written
	return res.Program, nil
}
