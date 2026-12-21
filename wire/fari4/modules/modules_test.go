package modules

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

const base = "example.org/replay/"
const policy = base + "policy"

func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func build(t *testing.T, src, name string, root fs.FS) *Result {
	t.Helper()
	result, err := Compile([]byte(src), name+".fari", Options{Module: base + name, Package: name, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func artifact(t *testing.T, iface Interface) []byte {
	t.Helper()
	data, err := json.MarshalIndent(iface, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func repository(t *testing.T, src string) (*Result, fstest.MapFS) {
	t.Helper()
	result := build(t, src, "policy", nil)
	return result, fstest.MapFS{
		policy + ".json": {Data: artifact(t, result.Interface)},
		policy + ".fari": {Data: []byte(src)},
	}
}

func put(t *testing.T, dir, path string, data []byte) {
	t.Helper()
	file := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func native(t *testing.T, dir string, shouldPass bool) string {
	t.Helper()
	cmd := exec.Command("go", "run", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOFLAGS=-buildvcs=false")
	out, err := cmd.CombinedOutput()
	if (err == nil) != shouldPass {
		t.Fatalf("native replay: %v\n%s", err, out)
	}
	return string(out)
}

func cleanBuild(t *testing.T) (string, map[string][]byte) {
	t.Helper()
	dir := t.TempDir()
	src := fixture(t, "policy.fari")
	provider, err := Compile([]byte(src), filepath.Join(dir, "src", "policy.fari"), Options{Module: policy, Package: "policy"})
	if err != nil {
		t.Fatal(err)
	}
	artifacts := map[string][]byte{
		"go.mod":                   []byte("module example.org/replay\n\ngo 1.26.0\n"),
		"main.go":                  []byte(fixture(t, "replay.go")),
		"policy/policy.go":         provider.Go,
		"deps/" + policy + ".fari": []byte(src),
		"deps/" + policy + ".json": artifact(t, provider.Interface),
	}
	for name, data := range artifacts {
		put(t, dir, name, data)
	}
	root := os.DirFS(filepath.Join(dir, "deps"))
	for _, name := range []string{"votes", "audio"} {
		// Each invocation starts with a new loader. Neither consumer can see
		// the other consumer's source or a shared in-memory symbol table.
		res, err := Compile([]byte(fixture(t, name+".fari")), filepath.Join(dir, name+".fari"), Options{Module: base + name, Package: name, Root: root})
		if err != nil {
			t.Fatal(err)
		}
		path := name + "/" + name + ".go"
		artifacts[path] = res.Go
		artifacts[name+"/interface.json"] = artifact(t, res.Interface)
		put(t, dir, path, res.Go)
		put(t, dir, name+"/interface.json", artifacts[name+"/interface.json"])
	}
	decisions := native(t, dir, true)
	if want := fixture(t, "decisions.txt"); decisions != want {
		t.Fatalf("decisions differ:\n%s", decisions)
	}
	artifacts["decisions.txt"] = []byte(decisions)
	return dir, artifacts
}

func TestAsyncModulesCleanRebuildAndReplacement(t *testing.T) {
	dir, first := cleanBuild(t)
	_, second := cleanBuild(t)
	for path, data := range first {
		if !bytes.Equal(data, second[path]) {
			t.Errorf("clean builds differ for %s", path)
		}
	}
	// Rebuild only the provider, leaving both old callers byte-for-byte
	// unchanged. A changed decision demonstrates an actual package call.
	src := fixture(t, "policy.fari")
	changed := strings.Replace(src, ">= 2", ">= 3", 1)
	put(t, dir, "policy/policy.go", build(t, changed, "policy", nil).Go)
	want := strings.Replace(fixture(t, "decisions.txt"), "votes=2 which=false empty=true counted=true", "votes=2 which=false empty=true counted=false", 1)
	if got := native(t, dir, true); got != want {
		t.Fatalf("replacement replay:\n%s", got)
	}
	// Protocol-only changes keep the same Go function signatures. A stale
	// caller must still fail before entering main.
	changed = strings.ReplaceAll(src, "Asked", "Waiting")
	put(t, dir, "policy/policy.go", build(t, changed, "policy", nil).Go)
	if out := native(t, dir, false); !strings.Contains(out, "FariInterface_") {
		t.Fatalf("stale dependency: %s", out)
	}
}

func TestAsyncModulesReplacementAddsPrelude(t *testing.T) {
	const initial = `fari 4
export decision option(x: Bool) -> Bool ! {}
    return x
end
`
	first, root := repository(t, initial)
	caller := fmt.Sprintf(`fari 4
import %q %q
export decision choose(x: Bool) -> Bool ! {}
    return option(x)
end
`, policy, first.Interface.InterfaceDigest)
	old := build(t, caller, "caller", root)
	dir := t.TempDir()
	put(t, dir, "go.mod", []byte("module example.org/replay\n\ngo 1.26.0\n"))
	put(t, dir, "caller/caller.go", old.Go)
	put(t, dir, "policy/policy.go", first.Go)
	put(t, dir, "main.go", []byte(`package main
import "example.org/replay/caller"
func main() {
    for _, x := range []bool{false, true} {
        if got, err := caller.Choose(x); err != nil || got != x { panic("wrong result") }
    }
}
`))
	native(t, dir, true)

	next := strings.Replace(initial, "return x", `return match Some(x)
        Some(flag) -> flag
        None -> false
    end`, 1)
	replacement := build(t, next, "policy", nil)
	if replacement.Interface.InterfaceDigest != first.Interface.InterfaceDigest || replacement.Interface.SourceDigest == first.Interface.SourceDigest {
		t.Fatal("expected a body change with an unchanged pin")
	}
	root[policy+".fari"].Data = []byte(next)
	if !bytes.Equal(build(t, caller, "caller", root).Go, old.Go) {
		t.Fatal("provider implementation affected caller")
	}
	put(t, dir, "policy/policy.go", replacement.Go)
	native(t, dir, true)
}

func TestAsyncModulesRoundPolicyReplay(t *testing.T) {
	// Use exactly the production source, including the adapter-only decisions
	// with choice results. Only the scalar API may cross a module boundary.
	const wire = "github.com/WillBeebe/fari/wire"
	const path = wire + "/internal/roundpolicy"
	src, err := os.ReadFile("../../internal/roundpolicy/policy.fari")
	if err != nil {
		t.Fatal(err)
	}
	rebuild := func() map[string][]byte {
		dir := t.TempDir()
		provider, err := Compile(src, filepath.Join(dir, "policy.fari"), Options{Module: path, Package: "roundpolicy"})
		if err != nil {
			t.Fatal(err)
		}
		var exports []string
		for _, fn := range provider.Interface.Contract.Functions {
			exports = append(exports, fn.Name)
		}
		if strings.Join(exports, ",") != "abstains,has_veto,meets_threshold" || bytes.Contains(provider.Go, []byte("func EvaluateVote(")) {
			t.Fatalf("unexpected round policy boundary: %v\n%s", exports, provider.Go)
		}
		artifacts := map[string][]byte{
			"go.mod":                         []byte("module " + wire + "\n\ngo 1.26.0\n"),
			"main.go":                        []byte(fixture(t, "round/replay.go")),
			"internal/roundpolicy/policy.go": provider.Go,
			"deps/" + path + ".fari":         src,
			"deps/" + path + ".json":         artifact(t, provider.Interface),
		}
		for name, data := range artifacts {
			put(t, dir, name, data)
		}
		for _, name := range []string{"legacy", "checked"} {
			caller := []byte(fixture(t, "round/"+name+".fari"))
			opts := Options{Module: wire + "/" + name, Package: name, Root: os.DirFS(filepath.Join(dir, "deps"))}
			result, err := Compile(caller, filepath.Join(dir, name+".fari"), opts)
			if err != nil {
				t.Fatal(err)
			}
			artifacts[name+"/policy.go"] = result.Go
			artifacts[name+"/interface.json"] = artifact(t, result.Interface)
			put(t, dir, name+"/policy.go", result.Go)
		}
		artifacts["decisions.txt"] = []byte(native(t, dir, true))
		return artifacts
	}
	first, second := rebuild(), rebuild()
	if !reflect.DeepEqual(first, second) || bytes.Count(first["decisions.txt"], []byte("\n")) != 134 {
		t.Fatal("round policy artifacts or replay decisions differ between clean builds")
	}
}

func TestAsyncModulesInterfaceAndBodyFreeCheck(t *testing.T) {
	src := fixture(t, "policy.fari")
	p, root := repository(t, src)
	iface := p.Interface
	c := iface.Contract
	if iface.SourceDigest != fmt.Sprintf("%x", sha256.Sum256([]byte(src))) || c.Module != policy || c.Target != spec.TargetGoLibrary || c.ProfileDigest == "" || c.Ownership != "reusable" || c.ABI != ABI {
		t.Fatalf("incomplete interface: %+v", iface)
	}
	if len(c.Protocols) != 1 || c.Protocols[0].Transitions[0].CodecID == "" || c.Protocols[0].Transitions[1].RefLabel != "ask" || c.Types[0].Type.Args[0] != 16000 {
		t.Fatalf("lost protocol or PCM: %+v", c)
	}
	if strings.Contains(string(root[policy+".json"].Data), "threshold") {
		t.Fatal("private implementation leaked into interface")
	}
	audio := fixture(t, "audio.fari")
	built := build(t, audio, "audio", root)
	if bytes.Contains(built.Go, []byte("type Clip ")) || bytes.Contains(built.Go, []byte("type Vote ")) {
		t.Fatal("caller accidentally re-exported its provider's types")
	}
	if built.Explain.Imports[policy] != iface.InterfaceDigest || built.Explain.InterfaceDigest != built.Interface.InterfaceDigest || built.Explain.InferredEffects["has_pair"] != "{}" || !strings.Contains(built.Explain.CostContributors["has_pair"], "steps<=2") {
		t.Fatalf("incomplete explain report: %+v", built.Explain)
	}
	if got := built.Interface.Contract.Functions[1].Cost.Cumulative["steps"]; got == nil || got.Int64() != 2 {
		t.Fatalf("imported resource use lost: %v", got)
	}
	delete(root, policy+".fari")
	editor, err := Compile([]byte(audio), "audio.fari", Options{Module: base + "audio", Root: root, InterfacesOnly: true})
	if err != nil || len(editor.Go) != 0 || editor.Interface.InterfaceDigest != built.Interface.InterfaceDigest || !reflect.DeepEqual(editor.Explain, built.Explain) {
		t.Fatalf("body-free check: %+v %v", editor, err)
	}
	if _, err = Compile([]byte(audio), "audio.fari", Options{Module: base + "audio", Root: root}); err == nil {
		t.Fatal("full build accepted absent dependency source")
	}
	for _, changed := range []string{
		src + "\n# provenance only\n",
		strings.Replace(src, "export type Clip", "type Internal = Bool\nexport type Clip", 1),
		strings.Replace(src, ">= 2", ">= 3", 1),
	} {
		replacement := build(t, changed, "policy", nil)
		if replacement.Interface.SourceDigest == iface.SourceDigest || replacement.Interface.InterfaceDigest != iface.InterfaceDigest {
			t.Fatal("implementation-only change invalidated interface or lost provenance")
		}
		root[policy+".fari"] = &fstest.MapFile{Data: []byte(changed)}
		if !bytes.Equal(build(t, audio, "audio", root).Go, built.Go) {
			t.Fatal("implementation-only change rebuilt the caller differently")
		}
	}
}

func TestAsyncModulesPrivateDeclarations(t *testing.T) {
	result := build(t, `fari 4
type Internal = Bool
opaque Identifier = Bytes<1,16> derives Data, Eq
record Flag
    active: Internal
end
choice Outcome
    Seen(flag: Flag)
    Pending
end
decision hidden(input_value: Internal) -> Outcome ! {}
    return Seen(Flag { active: input_value })
end
export decision check_flag(enabled: Bool) -> Bool ! {}
    return match hidden(enabled)
        Seen(flag) -> flag.active
        Pending -> false
    end
end
`, "policy", nil)
	for _, leaked := range []string{"type Internal ", "type Identifier ", "type Flag ", "type Outcome ", "func New", "func Hidden("} {
		if bytes.Contains(result.Go, []byte(leaked)) {
			t.Fatalf("private Go declaration %q leaked", leaked)
		}
	}
	dir := t.TempDir()
	put(t, dir, "go.mod", []byte("module example.org/replay\n\ngo 1.26.0\n"))
	put(t, dir, "policy/policy.go", result.Go)
	put(t, dir, "main.go", []byte(`package main
import "example.org/replay/policy"
func main() {
    for _, want := range []bool{false, true} {
        if got, err := policy.CheckFlag(want); err != nil || got != want {
            panic("private call or constructor failed")
        }
    }
}
`))
	native(t, dir, true)
}

func TestAsyncModulesRejectIncompatibleSource(t *testing.T) {
	src := fixture(t, "policy.fari")
	_, root := repository(t, src)
	caller := []byte(fixture(t, "votes.fari"))
	for _, tc := range []struct{ before, after, want string }{
		{"Asked", "Waiting", "changed interface"},
		{"Text<32>", "Text<16>", "changed interface"},
		{"16000,1,320", "48000,1,320", "changed interface"},
		{"16000,1,320", "16000,2,160", "changed interface"},
		{"Range<0,9>", "Range<0,8>", "changed interface"},
		{"len(text) > 0", "true", "changed interface"},
		{"! {}", "! {fail}", "F4-EFFECT"},
	} {
		root[policy+".fari"].Data = []byte(strings.ReplaceAll(src, tc.before, tc.after))
		_, err := Compile(caller, "caller.fari", Options{Module: base + "votes", Root: root})
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "caller.fari:2:1") {
			t.Errorf("%s -> %s: %v", tc.before, tc.after, err)
		}
	}
}

func TestAsyncModulesAdmissionAndDiagnostics(t *testing.T) {
	p, root := repository(t, fixture(t, "policy.fari"))
	caller := fixture(t, "votes.fari")
	pin := p.Interface.InterfaceDigest
	for _, tc := range []struct{ before, after, want, loc string }{
		{pin, "", "pinned", "2:1"},
		{pin, strings.Repeat("0", 64), "digest mismatch", "2:1"},
		{policy, "../policy", "invalid module path", "2:1"},
		{policy, base + "vendor/policy", "invalid module path", "2:1"},
		{policy, "example.org/other/internal/policy", "internal package", "2:1"},
		{policy + "\"", policy + "\" as p", "aliases", "2:1"},
		{policy, base + "votes", "cyclic", "2:1"},
		{"accepts(votes)", "threshold(votes)", "unbound", "5:"},
		{"accepts(votes)", "accepts(10)", "F4-BOUND", "5:"},
		{"accepts(votes)", "accepts(false)", "F4-TYPE", "5:"},
	} {
		bad := strings.Replace(caller, tc.before, tc.after, 1)
		_, err := Compile([]byte(bad), "bad.fari", Options{Module: base + "votes", Root: root})
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "bad.fari:"+tc.loc) {
			t.Errorf("replacement %q: %v", tc.after, err)
		}
	}
	for _, decl := range []string{
		"export type Bad = PCM<8000,2,32768>",
		"export type Bad = Vec<Bool,4>",
		"export type Bool = UInt",
		"export record Bad\n    value: Bool\nend",
		"export choice Bad\n    Thing\nend",
		"input fallback: UInt",
		"export refrain wrong(x: Bool) -> Bool ! {fail}\n    return x\nend",
	} {
		_, err := Compile([]byte("fari 4\n"+decl+"\n"), "unsupported.fari", Options{Module: base + "unsupported"})
		if err == nil || !strings.Contains(err.Error(), "unsupported.fari:2:") {
			t.Errorf("%s: %v", decl, err)
		}
	}
}

func TestAsyncModulesRejectInvalidPinnedMetadata(t *testing.T) {
	for name, mutate := range map[string]func(*Contract){
		"wrong module":          func(c *Contract) { c.Module = base + "elsewhere" },
		"wrong profile":         func(c *Contract) { c.ProfileDigest = strings.Repeat("0", 64) },
		"wrong abi":             func(c *Contract) { c.ABI = "future" },
		"unsupported ownership": func(c *Contract) { c.Ownership = "linear" },
		"effect":                func(c *Contract) { c.Functions[0].Effects.Tail = "open" },
		"oversized PCM":         func(c *Contract) { c.Types[0].Type.Args[2] = 32769 },
		"wrong payload codec":   func(c *Contract) { c.Protocols[0].Transitions[0].CodecID = strings.Repeat("0", 64) },
		"missing payload codec": func(c *Contract) { c.Protocols[0].Transitions[0].CodecID = "" },
		"oversized identifier":  func(c *Contract) { c.Functions[0].Name = strings.Repeat("a", spec.DefaultMaxIdentLen+1) },
		"zero work":             func(c *Contract) { c.Functions[0].Cost.Cumulative["steps"] = big.NewInt(0) },
		"over budget": func(c *Contract) {
			c.Functions[0].Cost.Cumulative["steps"] = new(big.Int).SetUint64(spec.DefaultProfile().MaxExpandedSteps + 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, root := repository(t, fixture(t, "policy.fari"))
			iface := p.Interface
			mutate(&iface.Contract)
			iface.InterfaceDigest = digest(iface.Contract)
			root[policy+".json"].Data = artifact(t, iface)
			src := strings.Replace(fixture(t, "votes.fari"), p.Interface.InterfaceDigest, iface.InterfaceDigest, 1)
			_, err := Compile([]byte(src), "bad.fari", Options{Module: base + "votes", Root: root, InterfacesOnly: true})
			if err == nil || !strings.Contains(err.Error(), "bad.fari:2:1") {
				t.Fatalf("%s accepted or misplaced diagnostic: %v", name, err)
			}
		})
	}
}

func TestAsyncModulesTransitivePins(t *testing.T) {
	_, root := repository(t, fixture(t, "policy.fari"))
	votes := fixture(t, "votes.fari")
	upstream := build(t, votes, "votes", root)
	root[base+"votes.fari"] = &fstest.MapFile{Data: []byte(votes)}
	root[base+"votes.json"] = &fstest.MapFile{Data: artifact(t, upstream.Interface)}
	caller := fmt.Sprintf(`fari 4
import "example.org/replay/votes" "%s"
export decision result() -> Bool ! {}
    return counted(2, false, true)
end
`, upstream.Interface.InterfaceDigest)
	build(t, caller, "final", root)
	for _, editor := range []bool{false, true} {
		opts := Options{Module: base + "final", Root: root, InterfacesOnly: editor}
		data := root[policy+".json"].Data
		root[policy+".json"].Data = bytes.Replace(data, []byte("16000"), []byte("16001"), 1)
		_, err := Compile([]byte(caller), "final.fari", opts)
		if err == nil || !strings.Contains(err.Error(), "digest mismatch") || !strings.Contains(err.Error(), "final.fari:2:1") {
			t.Errorf("transitive tamper, editor=%v: %v", editor, err)
		}
		root[policy+".json"].Data = data
	}
}

func TestAsyncModulesUnderscoreExport(t *testing.T) {
	p, root := repository(t, `fari 4
export decision _valid(x: Bool) -> Bool ! {}
    return x
end
`)
	caller := fmt.Sprintf(`fari 4
import %q %q
export decision result() -> Bool ! {}
    return _valid(true)
end
`, policy, p.Interface.InterfaceDigest)
	r := build(t, caller, "caller", root)
	if !bytes.Contains(r.Go, []byte("f4_dep_0.Valid(true)")) {
		t.Fatal("call does not resolve to exported Go function")
	}
}

func TestAsyncModulesChargeCallsBeforeAdmission(t *testing.T) {
	p, root := repository(t, fixture(t, "policy.fari"))
	iface := p.Interface
	for i := range iface.Contract.Functions {
		fn := &iface.Contract.Functions[i]
		if fn.Name == "present" {
			// A single imported call is admissible. Two calls in the same
			// decision violate the caller's budget.
			fn.Cost.Cumulative["steps"] = new(big.Int).SetUint64(spec.DefaultProfile().MaxExpandedSteps)
		}
	}
	iface.InterfaceDigest = digest(iface.Contract)
	root[policy+".json"].Data = artifact(t, iface)
	src := strings.Replace(fixture(t, "audio.fari"), p.Interface.InterfaceDigest, iface.InterfaceDigest, 1)
	opts := Options{Module: base + "audio", Root: root, InterfacesOnly: true}
	if _, err := Compile([]byte(src), "audio.fari", opts); err == nil || !strings.Contains(err.Error(), "F4-BUDGET") || !strings.Contains(err.Error(), "audio.fari:8:") {
		t.Fatalf("combined resource admission: %v", err)
	}
}

func TestAsyncModulesGuardBudget(t *testing.T) {
	p, root := repository(t, fixture(t, "policy.fari"))
	check := func(levels int, editor bool) (*Result, error) {
		// Repeated calls form a small shared graph. Do not expand it into a
		// call tree, and charge both guards when the first one fails.
		var src strings.Builder
		fmt.Fprintf(&src, "fari 4\nimport %q %q\n", policy, p.Interface.InterfaceDigest)
		callee := "present"
		for i := range levels {
			fmt.Fprintf(&src, "refrain via%d(x: Ascii<0,8>) -> Bool ! {}\n    return %s(x) and %s(x)\nend\n", i, callee, callee)
			callee = fmt.Sprintf("via%d", i)
		}
		fmt.Fprintf(&src, `export decision guarded(x: Ascii<0,8>, y: Ascii<0,8>) -> Bool ! {}
    return match true
        _ if %s(x) -> true
        _ if %s(y) -> true
        _ -> false
    end
end
`, callee, callee)
		return Compile([]byte(src.String()), "guards.fari", Options{Module: base + "guards", Root: root, InterfacesOnly: editor})
	}
	var diagnostic string
	for _, editor := range []bool{false, true} {
		result, err := check(11, editor)
		if err != nil {
			t.Fatal(err)
		}
		if steps := result.Interface.Contract.Functions[0].Cost.Cumulative["steps"]; steps == nil || steps.Uint64() != 4096 {
			t.Fatalf("lost match guard work: %v", steps)
		}
		_, err = check(12, editor)
		if err == nil || !strings.Contains(err.Error(), "F4-BUDGET") || !strings.Contains(err.Error(), "8192 > 4096") || !strings.Contains(err.Error(), "guards.fari:39:1") {
			t.Fatalf("over-budget guards: %v", err)
		}
		if diagnostic != "" && err.Error() != diagnostic {
			t.Fatalf("editor and build disagree: %s vs %s", diagnostic, err)
		}
		diagnostic = err.Error()
	}
}

func TestAsyncModulesBoundPrimitiveFreeCalls(t *testing.T) {
	var src strings.Builder
	src.WriteString("fari 4\nrefrain yes() -> Bool ! {}\n    return true\nend\n")
	prev := "yes"
	for i := range 35 {
		fmt.Fprintf(&src, "refrain via%d() -> Bool ! {}\n    return %s() and %s()\nend\n", i, prev, prev)
		prev = fmt.Sprintf("via%d", i)
	}
	fmt.Fprintf(&src, "export decision run() -> Bool ! {}\n    return %s()\nend\n", prev)
	_, err := Compile([]byte(src.String()), "work.fari", Options{Module: base + "work"})
	if err == nil || !strings.Contains(err.Error(), "F4-BUDGET") || !strings.Contains(err.Error(), "work.fari:41:1") {
		t.Fatalf("expected refusal at first over-budget helper: %v", err)
	}
}

func TestAsyncModulesDepthIndependentOfOrder(t *testing.T) {
	root := fstest.MapFS{}
	chain := []string{""}
	for i := 1; i <= maxDepth; i++ {
		name := fmt.Sprintf("level%d", i)
		src := "fari 4\n" + chain[i-1] + fmt.Sprintf("export decision f%d() -> Bool ! {}\n    return true\nend\n", i)
		iface := build(t, src, name, root).Interface
		root[base+name+".fari"] = &fstest.MapFile{Data: []byte(src)}
		root[base+name+".json"] = &fstest.MapFile{Data: artifact(t, iface)}
		chain = append(chain, fmt.Sprintf("import %q %q\n", base+name, iface.InterfaceDigest))
	}
	for _, editor := range []bool{false, true} {
		opts := Options{Module: base + "root", Root: root, InterfacesOnly: editor}
		// The deeply referenced subtree may already be in the cache. The
		// depth bound applies to every branch of the import graph.
		for _, order := range []string{chain[1] + chain[maxDepth], chain[4] + chain[maxDepth], chain[maxDepth] + chain[4]} {
			src := "fari 4\n" + order
			if _, err := Compile([]byte(src), "root.fari", opts); err == nil || !strings.Contains(err.Error(), "levels") {
				t.Errorf("depth limit lost for editor=%v, imports=%q: %v", editor, order, err)
			}
		}
	}
}
