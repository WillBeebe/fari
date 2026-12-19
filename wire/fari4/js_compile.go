package fari4

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/motion"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/stylesheet"
	"github.com/WillBeebe/fari/wire/fari4/surface"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
	"github.com/WillBeebe/fari/wire/fari4/web"
)

// CompileJS checks src and lowers it to deterministic, zero-dependency ES2022
// JavaScript (with optional .d.ts declarations, @ts-check JSDoc, packed
// TypedArray lookup tables, Packed1 codec, and Source Map v3):
//   - stylesheets (`export stylesheet`) -> ES2022 design token module
//     (entry, sourceSHA256, raw, cssVars, metrics, colors),
//   - surfaces (`export surface`) -> AOT render() + MachineStore whose
//     FARI_CONTRACT_SHA256 matches EmitGoHTML and EmitSwiftSurface byte-for-byte,
//   - pure Fari 4 modules -> BackendPlan + SwitchDAG + Packed1 ES2022 library.
func CompileJS(src []byte, opt codegen.JSOptions) (*codegen.JSOutput, error) {
	if !syntax.IsFari4(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "JS target requires a fari 4 source file")
	}
	if motion.Detect(src) != "" {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "use the declared motion target")
	}
	if web.IsWeb(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "a web app requires the web target; use faric web, faric build, or faric run")
	}
	if stylesheet.IsStylesheet(src) {
		out, err := stylesheet.CompileJS(src, stylesheet.JSOptions{
			Format:  stylesheet.JSFormat(opt.Format),
			Global:  opt.Global,
			JSDoc:   opt.JSDoc,
			EmitDTS: opt.EmitDTS,
		})
		if err != nil {
			return nil, err
		}
		codeSum := sha256.Sum256(out.Code)
		res := &codegen.JSOutput{
			Code:               out.Code,
			DTS:                out.DTS,
			SourceSHA256:       out.SourceSHA256,
			FARIContractSHA256: hex.EncodeToString(codeSum[:]),
		}
		if opt.SourceMap {
			srcName := opt.SourceFile
			if srcName == "" {
				srcName = out.Entry + ".fari"
			}
			res.SourceMap = emptyJSSourceMapV3(srcName)
		}
		return res, nil
	}
	if surface.IsSurface(src) {
		return codegen.EmitJSSurface(src, opt)
	}

	p := normalizeProfile(spec.DefaultProfile(), spec.TargetJS)
	p.Target = spec.TargetJS

	mod, err := CheckWithProfile(src, opt.SourceFile, p)
	if err != nil {
		return nil, err
	}
	if opt.SourceDigest == "" {
		opt.SourceDigest = moduleSourceDigest(mod, src)
	}
	out, diag := codegen.EmitJSLibrary(mod, opt)
	if diag != nil {
		return nil, diag
	}
	return out, nil
}

func emptyJSSourceMapV3(sourceFile string) []byte {
	payload := struct {
		Version  int      `json:"version"`
		Sources  []string `json:"sources"`
		Names    []string `json:"names"`
		Mappings string   `json:"mappings"`
	}{
		Version:  3,
		Sources:  []string{sourceFile},
		Names:    []string{},
		Mappings: "",
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
	return buf.Bytes()
}
