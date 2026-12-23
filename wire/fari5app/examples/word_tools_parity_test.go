package examples

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/emitjs"
	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/emitpy"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/million8cat"
)

//go:embed word_tools.fari
var wordToolsSource []byte

type wordToolsReport struct {
	ABI         string               `json:"abi"`
	Example     [8]uint32            `json:"example"`
	FirstHighID uint32               `json:"first_high_id"`
	ReadAir     []wordToolsAirCase   `json:"read_air"`
	RoundTrips  []wordToolsRoundCase `json:"roundtrips"`
	Invalids    []wordToolsErrCase   `json:"invalids"`
}

type wordToolsAirCase struct {
	Name   string `json:"name"`
	Band23 uint32 `json:"band23"`
}

type wordToolsRoundCase struct {
	Name        string    `json:"name"`
	PackedHex   string    `json:"packed_hex"`
	UnpackOK    bool      `json:"unpack_ok"`
	Unpacked    [8]uint32 `json:"unpacked"`
	Spelling    string    `json:"spelling"`
	ParseOK     bool      `json:"parse_ok"`
	Parsed      [8]uint32 `json:"parsed"`
	RoundtripOK bool      `json:"roundtrip_ok"`
	Roundtrip   [8]uint32 `json:"roundtrip"`
}

type wordToolsErrCase struct {
	Name     string `json:"name"`
	Rejected bool   `json:"rejected"`
}

func assertWordToolsGoHygiene(t *testing.T, out *emitgo.Output) {
	t.Helper()
	if out == nil || len(out.Code) == 0 {
		t.Fatal("empty Go output")
	}
	if formatted, err := format.Source(out.Code); err != nil || !bytes.Equal(formatted, out.Code) {
		t.Fatalf("emitted Go is not gofmt-clean: %v", err)
	}
	af, err := parser.ParseFile(token.NewFileSet(), "word_tools.go", out.Code, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse emitted Go imports: %v", err)
	}
	for _, imp := range af.Imports {
		pkg := strings.Trim(imp.Path.Value, `"`)
		first, _, _ := strings.Cut(pkg, "/")
		if strings.Contains(first, ".") {
			t.Fatalf("emitted Go imports non-stdlib package %q", pkg)
		}
	}
	if strings.Contains(string(out.Code), "million8cat") {
		t.Fatal("emitted Go unexpectedly references million8cat")
	}
	if !strings.Contains(string(out.Code), `"`+ir.ABI2+`"`) {
		t.Fatalf("emitted Go missing FariABI %q", ir.ABI2)
	}
}

func evalWordToolsSuite(t *testing.T, prog *ir.Program) wordToolsReport {
	t.Helper()
	opts := &eval.EvalOptions{}

	exRes, err := eval.EvalFunc(prog, "example", nil, opts)
	if err != nil {
		t.Fatalf("eval example(): %v", err)
	}
	if exRes.Value.Kind != eval.ValMillion8 || len(exRes.Value.Million8IDs) != 8 {
		t.Fatalf("eval example() unexpected value: %#v", exRes.Value)
	}
	var exArr [8]uint32
	copy(exArr[:], exRes.Value.Million8IDs)

	hiRes, err := eval.EvalFunc(prog, "first_high_id", nil, opts)
	if err != nil {
		t.Fatalf("eval first_high_id(): %v", err)
	}

	airVectors := []struct {
		name string
		ids  [8]uint32
	}{
		{"zeros", [8]uint32{}},
		{"trailing_zero", [8]uint32{0, 0, 0, 0, 0, 0, 0, 65500}},
		{"first_high_id", [8]uint32{0, 0, 0, 0, 0, 0, 0, 65536}},
		{"mixed_high_91", [8]uint32{102030, 405060, 708090, 112233, 445566, 778899, 123456, 654391}},
		{"max_id_99", [8]uint32{999999, 999999, 999999, 999999, 999999, 999999, 999999, 999999}},
	}
	airCases := make([]wordToolsAirCase, 0, len(airVectors))
	for _, tc := range airVectors {
		r, err := eval.EvalFunc(prog, "read_air", []eval.Value{eval.Million8Val("AudioCausal1", tc.ids)}, opts)
		if err != nil {
			t.Fatalf("eval read_air(%s): %v", tc.name, err)
		}
		airCases = append(airCases, wordToolsAirCase{Name: tc.name, Band23: uint32(r.Value.UintVal)})
	}

	rtVectors := []struct {
		name string
		ids  [8]uint32
	}{
		{"all_zeros", [8]uint32{}},
		{"all_max", [8]uint32{999999, 999999, 999999, 999999, 999999, 999999, 999999, 999999}},
		{"golden_edge", [8]uint32{0, 1, 63, 64, 65535, 65536, 999998, 999999}},
		{"example_word", exArr},
		{"mixed_high", [8]uint32{939231, 109334, 532187, 926666, 675122, 100000, 826679, 667901}},
		{"high_65536", [8]uint32{65536, 65537, 131072, 262144, 500000, 750000, 888888, 999999}},
	}
	rtCases := make([]wordToolsRoundCase, 0, len(rtVectors))
	for _, tc := range rtVectors {
		wVal := eval.Million8Val("Raw", tc.ids)
		packRes, err := eval.EvalFunc(prog, "pack_word", []eval.Value{wVal}, opts)
		if err != nil {
			t.Fatalf("eval pack_word(%s): %v", tc.name, err)
		}
		unpackRes, err := eval.EvalFunc(prog, "unpack_word", []eval.Value{eval.BytesVal(packRes.Value.BytesVal)}, opts)
		if err != nil {
			t.Fatalf("eval unpack_word(%s): %v", tc.name, err)
		}
		spellRes, err := eval.EvalFunc(prog, "spell_word", []eval.Value{wVal}, opts)
		if err != nil {
			t.Fatalf("eval spell_word(%s): %v", tc.name, err)
		}
		parseRes, err := eval.EvalFunc(prog, "parse_word", []eval.Value{eval.StringVal(spellRes.Value.StrVal)}, opts)
		if err != nil {
			t.Fatalf("eval parse_word(%s): %v", tc.name, err)
		}
		roundRes, err := eval.EvalFunc(prog, "roundtrip_word", []eval.Value{wVal}, opts)
		if err != nil {
			t.Fatalf("eval roundtrip_word(%s): %v", tc.name, err)
		}

		rc := wordToolsRoundCase{
			Name:        tc.name,
			PackedHex:   hex.EncodeToString(packRes.Value.BytesVal),
			UnpackOK:    unpackRes.Value.IsOk,
			Spelling:    spellRes.Value.StrVal,
			ParseOK:     parseRes.Value.IsOk,
			RoundtripOK: roundRes.Value.IsOk,
		}
		if unpackRes.Value.IsOk && unpackRes.Value.Inner != nil {
			copy(rc.Unpacked[:], unpackRes.Value.Inner.Million8IDs)
		}
		if parseRes.Value.IsOk && parseRes.Value.Inner != nil {
			copy(rc.Parsed[:], parseRes.Value.Inner.Million8IDs)
		}
		if roundRes.Value.IsOk && roundRes.Value.Inner != nil {
			copy(rc.Roundtrip[:], roundRes.Value.Inner.Million8IDs)
		}
		rtCases = append(rtCases, rc)
	}

	var badPacked [20]byte
	binary.BigEndian.PutUint32(badPacked[:4], uint32(1000000)<<12)
	_, errAirReserved := eval.EvalFunc(prog, "read_air", []eval.Value{eval.Million8Val("AudioCausal1", [8]uint32{0, 0, 0, 0, 0, 0, 0, 1000000})}, opts)
	_, errPackReserved := eval.EvalFunc(prog, "pack_word", []eval.Value{eval.Million8Val("Raw", [8]uint32{1000000})}, opts)
	_, errUnpack19 := eval.EvalFunc(prog, "unpack_word", []eval.Value{eval.BytesVal(make([]byte, 19))}, opts)
	_, errUnpack21 := eval.EvalFunc(prog, "unpack_word", []eval.Value{eval.BytesVal(make([]byte, 21))}, opts)
	resUnpackReserved, errUnpackReserved := eval.EvalFunc(prog, "unpack_word", []eval.Value{eval.BytesVal(badPacked[:])}, opts)
	_, errParseShort := eval.EvalFunc(prog, "parse_word", []eval.Value{eval.StringVal("<000000>")}, opts)
	resParseReserved, errParseReserved := eval.EvalFunc(prog, "parse_word", []eval.Value{eval.StringVal("<1000000>" + strings.Repeat("<000000>", 7)[:55])}, opts)
	// Exact 64-byte string containing non-digit/delimiter corruption.
	badSpell64 := "<00000a>" + strings.Repeat("<000000>", 7)
	resParseNonDigit, errParseNonDigit := eval.EvalFunc(prog, "parse_word", []eval.Value{eval.StringVal(badSpell64)}, opts)
	badDelim64 := "[000000]" + strings.Repeat("<000000>", 7)
	resParseDelim, errParseDelim := eval.EvalFunc(prog, "parse_word", []eval.Value{eval.StringVal(badDelim64)}, opts)
	_, errRoundReserved := eval.EvalFunc(prog, "roundtrip_word", []eval.Value{eval.Million8Val("Raw", [8]uint32{0, 0, 0, 0xfffff})}, opts)

	invalids := []wordToolsErrCase{
		{Name: "read_air_reserved_id", Rejected: errAirReserved != nil},
		{Name: "pack_reserved_id", Rejected: errPackReserved != nil},
		{Name: "unpack_19_bytes", Rejected: errUnpack19 != nil},
		{Name: "unpack_21_bytes", Rejected: errUnpack21 != nil},
		{Name: "unpack_reserved_id", Rejected: errUnpackReserved != nil || !resUnpackReserved.Value.IsOk},
		{Name: "parse_short_text", Rejected: errParseShort != nil},
		{Name: "parse_64_non_digit", Rejected: errParseNonDigit != nil || !resParseNonDigit.Value.IsOk},
		{Name: "parse_64_bad_delim", Rejected: errParseDelim != nil || !resParseDelim.Value.IsOk},
		{Name: "roundtrip_reserved_id", Rejected: errRoundReserved != nil},
	}
	if errParseReserved == nil && resParseReserved.Value.IsOk {
		t.Fatal("eval parse_word unexpectedly accepted 64-char prefix of <1000000>")
	}

	return wordToolsReport{
		ABI:         ir.ABI2,
		Example:     exArr,
		FirstHighID: uint32(hiRes.Value.UintVal),
		ReadAir:     airCases,
		RoundTrips:  rtCases,
		Invalids:    invalids,
	}
}

func runCompiledWordToolsSuite(t *testing.T, code []byte) wordToolsReport {
	t.Helper()
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeStandaloneGoMod(t, dir, "example.com/wordtoolsrunner")
	if err := os.WriteFile(filepath.Join(pkgDir, "word_tools.go"), code, 0o600); err != nil {
		t.Fatal(err)
	}

	mainSrc := `package main

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"

	wt "example.com/wordtoolsrunner/pkg"
)

type airCase struct {
	Name   string ` + "`json:\"name\"`" + `
	Band23 uint32 ` + "`json:\"band23\"`" + `
}

type roundCase struct {
	Name        string    ` + "`json:\"name\"`" + `
	PackedHex   string    ` + "`json:\"packed_hex\"`" + `
	UnpackOK    bool      ` + "`json:\"unpack_ok\"`" + `
	Unpacked    [8]uint32 ` + "`json:\"unpacked\"`" + `
	Spelling    string    ` + "`json:\"spelling\"`" + `
	ParseOK     bool      ` + "`json:\"parse_ok\"`" + `
	Parsed      [8]uint32 ` + "`json:\"parsed\"`" + `
	RoundtripOK bool      ` + "`json:\"roundtrip_ok\"`" + `
	Roundtrip   [8]uint32 ` + "`json:\"roundtrip\"`" + `
}

type errCase struct {
	Name     string ` + "`json:\"name\"`" + `
	Rejected bool   ` + "`json:\"rejected\"`" + `
}

type report struct {
	ABI         string      ` + "`json:\"abi\"`" + `
	Example     [8]uint32   ` + "`json:\"example\"`" + `
	FirstHighID uint32      ` + "`json:\"first_high_id\"`" + `
	ReadAir     []airCase   ` + "`json:\"read_air\"`" + `
	RoundTrips  []roundCase ` + "`json:\"roundtrips\"`" + `
	Invalids    []errCase   ` + "`json:\"invalids\"`" + `
}

func main() {
	ex := wt.Example()
	airVectors := []struct {
		name string
		ids  wt.F5Million8
	}{
		{"zeros", wt.F5Million8{}},
		{"trailing_zero", wt.F5Million8{0, 0, 0, 0, 0, 0, 0, 65500}},
		{"first_high_id", wt.F5Million8{0, 0, 0, 0, 0, 0, 0, 65536}},
		{"mixed_high_91", wt.F5Million8{102030, 405060, 708090, 112233, 445566, 778899, 123456, 654391}},
		{"max_id_99", wt.F5Million8{999999, 999999, 999999, 999999, 999999, 999999, 999999, 999999}},
	}
	var airCases []airCase
	for _, tc := range airVectors {
		airCases = append(airCases, airCase{Name: tc.name, Band23: wt.ReadAir(tc.ids)})
	}

	rtVectors := []struct {
		name string
		ids  wt.F5Million8
	}{
		{"all_zeros", wt.F5Million8{}},
		{"all_max", wt.F5Million8{999999, 999999, 999999, 999999, 999999, 999999, 999999, 999999}},
		{"golden_edge", wt.F5Million8{0, 1, 63, 64, 65535, 65536, 999998, 999999}},
		{"example_word", ex},
		{"mixed_high", wt.F5Million8{939231, 109334, 532187, 926666, 675122, 100000, 826679, 667901}},
		{"high_65536", wt.F5Million8{65536, 65537, 131072, 262144, 500000, 750000, 888888, 999999}},
	}
	var rtCases []roundCase
	for _, tc := range rtVectors {
		packed := wt.PackWord(tc.ids)
		unpacked := wt.UnpackWord(packed)
		spelled := wt.SpellWord(tc.ids)
		parsed := wt.ParseWord(spelled)
		rt := wt.RoundtripWord(tc.ids)
		rtCases = append(rtCases, roundCase{
			Name:        tc.name,
			PackedHex:   hex.EncodeToString(packed),
			UnpackOK:    unpacked.Ok,
			Unpacked:    [8]uint32(unpacked.Val),
			Spelling:    spelled,
			ParseOK:     parsed.Ok,
			Parsed:      [8]uint32(parsed.Val),
			RoundtripOK: rt.Ok,
			Roundtrip:   [8]uint32(rt.Val),
		})
	}

	var badPacked [20]byte
	binary.BigEndian.PutUint32(badPacked[:4], uint32(1000000)<<12)
	_, errAir := wt.TryReadAir(wt.F5Million8{0, 0, 0, 0, 0, 0, 0, 1000000})
	_, errPack := wt.TryPackWord(wt.F5Million8{1000000})
	_, errUnpack19 := wt.TryUnpackWord(make([]byte, 19))
	_, errUnpack21 := wt.TryUnpackWord(make([]byte, 21))
	resUnpackRes := wt.UnpackWord(badPacked[:])
	_, errParseShort := wt.TryParseWord("<000000>")
	resParseNonDigit := wt.ParseWord("<00000a>" + strings.Repeat("<000000>", 7))
	resParseBadDelim := wt.ParseWord("[000000]" + strings.Repeat("<000000>", 7))
	_, errRound := wt.TryRoundtripWord(wt.F5Million8{0, 0, 0, 0xfffff})

	rep := report{
		ABI:         wt.FariABI,
		Example:     [8]uint32(ex),
		FirstHighID: wt.FirstHighId(),
		ReadAir:     airCases,
		RoundTrips:  rtCases,
		Invalids: []errCase{
			{Name: "read_air_reserved_id", Rejected: errAir != nil},
			{Name: "pack_reserved_id", Rejected: errPack != nil},
			{Name: "unpack_19_bytes", Rejected: errUnpack19 != nil},
			{Name: "unpack_21_bytes", Rejected: errUnpack21 != nil},
			{Name: "unpack_reserved_id", Rejected: !resUnpackRes.Ok},
			{Name: "parse_short_text", Rejected: errParseShort != nil},
			{Name: "parse_64_non_digit", Rejected: !resParseNonDigit.Ok},
			{Name: "parse_64_bad_delim", Rejected: !resParseBadDelim.Ok},
			{Name: "roundtrip_reserved_id", Rejected: errRound != nil},
		},
	}
	if err := json.NewEncoder(os.Stdout).Encode(rep); err != nil {
		panic(err)
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runOfflineGo(dir, "vet", "./..."); err != nil {
		t.Fatalf("go vet emitted word_tools failed: %v\n%s", err, out)
	}
	binPath := filepath.Join(dir, "word_tools_runner")
	if out, err := runOfflineGo(dir, "build", "-buildvcs=false", "-o", binPath, "."); err != nil {
		t.Fatalf("go build emitted word_tools failed: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath)
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("execute compiled word_tools binary failed: %v\n%s", err, raw)
	}
	var rep wordToolsReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatalf("decode word_tools runner output: %v\n%s", err, raw)
	}
	return rep
}

func assertTargetRejected(t *testing.T, targetName string, outDiag bool, diags ir.DiagList, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s emission to fail with %s", targetName, ir.ErrTarget)
	}
	if !strings.Contains(err.Error(), string(ir.ErrTarget)) {
		t.Fatalf("%s error = %v, want %s", targetName, err, ir.ErrTarget)
	}
	if outDiag && !diags.HasCode(ir.ErrTarget) {
		t.Fatalf("%s diagnostics = %v, want code %s", targetName, diags, ir.ErrTarget)
	}
}

func TestWordToolsEndToEndParity(t *testing.T) {
	res, cdiags := frontend.Compile("word_tools.fari", wordToolsSource)
	if cdiags.HasErrors() || res == nil || res.Program == nil {
		t.Fatalf("frontend.Compile(word_tools.fari) failed:\n%s", cdiags.Error())
	}
	prog := res.Program
	if prog.EffectiveABI() != ir.ABI2 {
		t.Fatalf("EffectiveABI = %q, want %q", prog.EffectiveABI(), ir.ABI2)
	}

	vRes, vdiags := ir.Verify(prog)
	if vdiags.HasErrors() || vRes == nil {
		t.Fatalf("ir.Verify(word_tools.fari) failed:\n%s", vdiags.Error())
	}

	for _, okTarget := range []caps.TargetKind{caps.TargetTestRunner, caps.TargetGoLib, caps.TargetGoApp} {
		if rep, ad := caps.Admit(prog, okTarget); !rep.Admitted || ad.HasErrors() {
			t.Fatalf("caps.Admit(%s) rejected word_tools.fari: %v", okTarget, ad)
		}
	}
	for _, badTarget := range []caps.TargetKind{caps.TargetJSESM, caps.TargetPython, caps.TargetErlangOTP} {
		if rep, ad := caps.Admit(prog, badTarget); rep.Admitted || !ad.HasCode(ir.ErrTarget) {
			t.Fatalf("caps.Admit(%s) must reject with %s, got admitted=%v diags=%v", badTarget, ir.ErrTarget, rep.Admitted, ad)
		}
	}

	// Explicit F5-TARGET failures for js/python/otp emitters (default and custom permissive registries).
	permissive := caps.NewRegistry()
	jsOut, jsErr := emitjs.EmitDefault(prog)
	assertTargetRejected(t, "js(default)", jsOut != nil, jsOut.Diagnostics, jsErr)
	jsOutPerm, jsErrPerm := emitjs.Emit(prog, emitjs.Options{Registry: permissive})
	assertTargetRejected(t, "js(permissive)", jsOutPerm != nil, jsOutPerm.Diagnostics, jsErrPerm)

	pyOut, pyErr := emitpy.EmitDefault(prog)
	assertTargetRejected(t, "python(default)", pyOut != nil, pyOut.Diagnostics, pyErr)
	pyOutPerm, pyErrPerm := emitpy.Emit(prog, emitpy.Options{Registry: permissive})
	assertTargetRejected(t, "python(permissive)", pyOutPerm != nil, pyOutPerm.Diagnostics, pyErrPerm)

	_, otpErr := emitotp.Emit(prog, emitotp.Options{Module: "word_tools"})
	var otpDiags ir.DiagList
	if !errors.As(otpErr, &otpDiags) {
		otpDiags = nil
	}
	assertTargetRejected(t, "otp(emit)", otpDiags != nil, otpDiags, otpErr)
	_, _, otpBytesErr := emitotp.EmitBytes(prog, "word_tools")
	assertTargetRejected(t, "otp(emit_bytes)", false, nil, otpBytesErr)

	// Emit both GoLibrary and GoApp, verify gofmt/stdlib hygiene, compile and execute offline.
	goLib, err := emitgo.Emit(prog, emitgo.Options{Package: "wordtools", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("emitgo(TargetGoLib): %v", err)
	}
	assertWordToolsGoHygiene(t, goLib)

	goApp, err := emitgo.Emit(prog, emitgo.Options{Package: "wordtools", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("emitgo(TargetGoApp): %v", err)
	}
	assertWordToolsGoHygiene(t, goApp)

	evalRep := evalWordToolsSuite(t, prog)
	compiledLibRep := runCompiledWordToolsSuite(t, goLib.Code)
	compiledAppRep := runCompiledWordToolsSuite(t, goApp.Code)

	wantExample := [8]uint32{0, 1, 65536, 999999, 42, 1234, 0, 0}
	if evalRep.Example != wantExample {
		t.Fatalf("example() = %v, want %v", evalRep.Example, wantExample)
	}
	if evalRep.FirstHighID != 65536 {
		t.Fatalf("first_high_id() = %d, want 65536", evalRep.FirstHighID)
	}
	wantAir := map[string]uint32{
		"zeros":         0,
		"trailing_zero": 0,
		"first_high_id": 36,
		"mixed_high_91": 91,
		"max_id_99":     99,
	}
	for _, tc := range evalRep.ReadAir {
		if got, ok := wantAir[tc.Name]; !ok || tc.Band23 != got {
			t.Fatalf("read_air(%s) = %d, want %d", tc.Name, tc.Band23, got)
		}
	}
	for _, inv := range evalRep.Invalids {
		if !inv.Rejected {
			t.Fatalf("eval invalid case %q was not rejected", inv.Name)
		}
	}

	// Verify exact parity with million8cat golden fixtures and high-ID preservation.
	goldenHex := map[string]string{
		"all_zeros":   strings.Repeat("00", 20),
		"all_max":     strings.Repeat("f423f", 8),
		"golden_edge": "00000000010003f000400ffff10000f423ef423f",
		"mixed_high":  "e54df1ab1681edbe23caa4d32186a0c9d37a30fd",
	}
	for _, rc := range evalRep.RoundTrips {
		var w million8cat.Word
		for i, v := range rc.Unpacked {
			w[i] = million8cat.ID(v)
		}
		if !rc.UnpackOK || !rc.ParseOK || !rc.RoundtripOK {
			t.Fatalf("roundtrip case %q failed: %+v", rc.Name, rc)
		}
		if rc.Parsed != rc.Unpacked || rc.Roundtrip != rc.Unpacked {
			t.Fatalf("roundtrip case %q mismatch: unpack=%v parse=%v rt=%v", rc.Name, rc.Unpacked, rc.Parsed, rc.Roundtrip)
		}
		catPack, err := w.Pack()
		if err != nil {
			t.Fatalf("million8cat.Pack(%s): %v", rc.Name, err)
		}
		if gotHex := hex.EncodeToString(catPack[:]); gotHex != rc.PackedHex {
			t.Fatalf("pack mismatch %s: got %s want %s", rc.Name, rc.PackedHex, gotHex)
		}
		if wantHex, ok := goldenHex[rc.Name]; ok && rc.PackedHex != wantHex {
			t.Fatalf("golden hex %s = %s, want %s", rc.Name, rc.PackedHex, wantHex)
		}
		catSpell, err := w.Spell()
		if err != nil {
			t.Fatalf("million8cat.Spell(%s): %v", rc.Name, err)
		}
		if rc.Spelling != catSpell {
			t.Fatalf("spelling mismatch %s: got %q want %q", rc.Name, rc.Spelling, catSpell)
		}
	}

	// Verify AudioCausal1 band_bin(w, 23) matches million8cat.ExtractBandBin across all cases.
	for i, tc := range []struct {
		name string
		w    million8cat.Word
	}{
		{"zeros", million8cat.Word{}},
		{"trailing_zero", million8cat.Word{0, 0, 0, 0, 0, 0, 0, 65500}},
		{"first_high_id", million8cat.Word{0, 0, 0, 0, 0, 0, 0, 65536}},
		{"mixed_high_91", million8cat.Word{102030, 405060, 708090, 112233, 445566, 778899, 123456, 654391}},
		{"max_id_99", million8cat.Word{999999, 999999, 999999, 999999, 999999, 999999, 999999, 999999}},
	} {
		want, err := million8cat.ExtractBandBin(tc.w, 23)
		if err != nil {
			t.Fatal(err)
		}
		if compiledLibRep.ReadAir[i].Band23 != want {
			t.Fatalf("compiled read_air(%s) = %d, million8cat = %d", tc.name, compiledLibRep.ReadAir[i].Band23, want)
		}
	}

	if !reflect.DeepEqual(compiledLibRep, evalRep) {
		t.Fatalf("compiled GoLibrary parity mismatch:\ngot:  %+v\nwant: %+v", compiledLibRep, evalRep)
	}
	if !reflect.DeepEqual(compiledAppRep, evalRep) {
		t.Fatalf("compiled GoApp parity mismatch:\ngot:  %+v\nwant: %+v", compiledAppRep, evalRep)
	}
}
