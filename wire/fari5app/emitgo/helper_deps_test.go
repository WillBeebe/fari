package emitgo_test

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
)

// TestEachOpCompilesOnItsOwn type-checks a program per op. The runtime helpers are emitted in
// groups that use one another's types, so a program must not need a second op to compile.
func TestEachOpCompilesOnItsOwn(t *testing.T) {
	bodies := map[string]string{
		"seq_append":     "(s: Seq<Int64, 0, 4>) -> Seq<Int64, 1, 5>\n  seq_append(s, 1)",
		"seq_slice":      "(s: Seq<Int64, 0, 4>) -> Seq<Int64, 0, 4>\n  seq_slice(s, 0u64, 2u64)",
		"seq_reverse":    "(s: Seq<Int64, 0, 4>) -> Seq<Int64, 0, 4>\n  seq_reverse(s)",
		"seq_distinct":   "(s: Seq<Int64, 0, 4>) -> Seq<Int64, 0, 4>\n  seq_distinct(s)",
		"seq_sort":       "(s: Seq<Int64, 0, 4>) -> Seq<Int64, 0, 4>\n  seq_sort(s)",
		"map_put":        "(n: Int64) -> Map<Int64, Bool, 2>\n  map_put(map_new<Int64, Bool, 1>(), n, true)",
		"map_has":        "(m: Map<Int64, Bool, 4>) -> Bool\n  map_has(m, 1)",
		"map_get":        "(m: Map<Int64, Bool, 4>) -> Option<Bool>\n  map_get(m, 1)",
		"map_len":        "(m: Map<Int64, Bool, 4>) -> UInt64\n  map_len(m)",
		"map_keys":       "(m: Map<Int64, Bool, 4>) -> Seq<Int64, 0, 4>\n  map_keys(m)",
		"set_add":        "(n: Int64) -> Set<Int64, 2>\n  set_add(set_new<Int64, 1>(), n)",
		"set_union":      "(a: Set<Int64, 4>) -> Set<Int64, 8>\n  set_union(a, a)",
		"set_items":      "(a: Set<Int64, 4>) -> Seq<Int64, 0, 4>\n  set_items(a)",
		"set_len":        "(a: Set<Int64, 4>) -> UInt64\n  set_len(a)",
		"queue_push":     "(n: Int64) -> Queue<Int64, 2>\n  queue_push(queue_new<Int64, 1>(), n)",
		"queue_len":      "(q: Queue<Int64, 4>) -> UInt64\n  queue_len(q)",
		"queue_peek":     "(q: Queue<Int64, 4>) -> Option<Int64>\n  queue_peek(q)",
		"pqueue_push":    "(n: Int64) -> PQueue<Int64, Int64, asc, 2>\n  pqueue_push(pqueue_new<Int64, Int64, asc, 1>(), n, 1)",
		"pqueue_len":     "(q: PQueue<Int64, Int64, asc, 4>) -> UInt64\n  pqueue_len(q)",
		"arena_len":      "(a: Arena<Nodes, Int64, 4>) -> UInt64\n  arena_len(a)",
		"scalar_slice":   "(t: Utf8<0, 8>) -> Utf8<0, 8>\n  str_scalar_slice(t, 0u64, 2u64)",
		"byte_slice":     "(t: Utf8<0, 8>) -> Utf8<0, 8>\n  str_byte_slice(t, 0u64, 2u64)",
		"scalar_at":      "(t: Utf8<0, 8>) -> Option<UInt32>\n  str_scalar_at(t, 0u64)",
		"byte_at":        "(t: Utf8<0, 8>) -> Option<UInt8>\n  str_byte_at(t, 0u64)",
		"str_split":      "(t: Utf8<0, 8>) -> Seq<Utf8<0, 8>, 0, 9>\n  str_split(t, \",\")",
		"bytes_slice":    "(b: Bytes<0, 8>) -> Bytes<0, 8>\n  bytes_slice(b, 0u64, 2u64)",
		"bytes_concat":   "(b: Bytes<0, 8>) -> Bytes<0, 16>\n  bytes_concat(b, b)",
		"slice_result":   "(s: Seq<Int64, 0, 4>) -> Result<Seq<Int64, 1, 2>, Unit>\n  seq_slice(s, 0u64, 2u64)",
		"map_put_result": "(m: Map<Int64, Bool, 4>) -> Result<Map<Int64, Bool, 1>, Unit>\n  map_put(m, 1, true)",
		"m8_million_id":  "(x: UInt32) -> Result<MillionID, Unit>\n  million_id(x)",
		"m8_id_value":    "(id: MillionID) -> UInt32\n  id_value(id)",
		"m8_lane":        "(w: Million8<Raw>) -> MillionID\n  lane(w, 0)",
		"m8_lane_at":     "(w: Million8<Raw>, idx: UInt32) -> Option<MillionID>\n  lane_at(w, idx)",
		"m8_pack8":       "(w: Million8<Raw>) -> Bytes<20, 20>\n  pack8(w)",
		"m8_unpack8":     "(b: Bytes<20, 20>) -> Result<Million8<Raw>, Unit>\n  unpack8(b)",
		"m8_spell8":      "(w: Million8<Raw>) -> Utf8<64, 64>\n  spell8(w)",
		"m8_parse8":      "(s: Utf8<64, 64>) -> Result<Million8<Raw>, Unit>\n  parse8(s)",
		"m8_band_bin":    "(w: Million8<AudioCausal1>) -> UInt32\n  bin_value(band_bin(w, 23))",
		"m8_feature":     "(w: Million8<NoiseCausal1>) -> UInt32\n  level_value(feature(w, \"rms\"))",
		"m8_tile":        "(fs: Seq<Million8<VideoTiles1>, 144, 144>) -> UInt32\n  level_value(tile(fs, 15, 8, \"motion\"))",
	}
	fset := token.NewFileSet()
	stdlib := importer.ForCompiler(fset, "source", nil)
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			decls := ""
			if name == "arena_len" {
				decls = "arena Nodes<Int64, 4>\n\n"
			}
			src := "fari 5\nexport application alone\n\n" + decls + "export pure fn only" + body + "\nend\n"
			compiled, diags := frontend.Compile("alone.fari", []byte(src))
			if diags.HasErrors() {
				t.Fatalf("frontend.Compile: %s\n%s", diags.Error(), src)
			}
			out, err := emitgo.Emit(compiled.Program, emitgo.Options{Package: "alone"})
			if err != nil {
				t.Fatalf("Emit: %v", err)
			}
			file, err := parser.ParseFile(fset, name+".go", out.Code, 0)
			if err != nil {
				t.Fatalf("parse emitted Go: %v", err)
			}
			conf := types.Config{Importer: stdlib}
			if _, err := conf.Check("alone", fset, []*ast.File{file}, nil); err != nil {
				t.Fatalf("emitted Go does not type-check: %v", err)
			}
		})
	}
}
