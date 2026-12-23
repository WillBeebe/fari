package modules

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari5"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
)

func TestApplicationPinsAndDisjointABIs(t *testing.T) {
	const appID = "example.org/apps/health_fold"
	appSrc, err := os.ReadFile("../../fari5app/examples/health_fold.fari")
	if err != nil {
		t.Fatal(err)
	}
	res, diags := frontend.Compile(appID+".fari", appSrc)
	if diags.HasErrors() || res == nil || res.Program == nil {
		t.Fatalf("frontend.Compile failed: %s", diags.Error())
	}
	iface, err := DescribeApplication(appID, res.Program)
	if err != nil {
		t.Fatalf("DescribeApplication failed: %v", err)
	}
	if iface.ABI != ApplicationABI || iface.ABI == "fari.conversation/1" || iface.ABI == ABI {
		t.Fatalf("expected distinct fari.application/1 ABI, got %q", iface.ABI)
	}
	appJSON, err := json.MarshalIndent(iface, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(appJSON, []byte("uses_million8")) || bytes.Contains(appJSON, []byte("million8_schemas")) {
		t.Fatalf("fari.application/1 descriptor unexpectedly includes Million8 fields:\n%s", appJSON)
	}

	root := fstest.MapFS{
		appID + ".json": {Data: appJSON},
		appID + ".fari": {Data: appSrc},
	}

	// 1. Valid application loads cleanly.
	loaded, err := LoadApplication(root, "example.org/apps/consumer", iface.Pin)
	if err != nil {
		t.Fatalf("LoadApplication failed: %v", err)
	}
	if loaded.Module != "health_fold" || loaded.ABI != ApplicationABI {
		t.Fatalf("unexpected loaded program: module=%q abi=%q", loaded.Module, loaded.ABI)
	}

	// 2. Comment and interface-compatible private constant edits stay loadable under pinned interface digest.
	commentSrc := append([]byte("# interface-compatible comment\n"), appSrc...)
	root[appID+".fari"].Data = commentSrc
	if _, err := LoadApplication(root, "example.org/apps/consumer", iface.Pin); err != nil {
		t.Fatalf("comment edit unexpectedly invalidated application pin: %v", err)
	}

	// Private literal change in empty_summary / checked_score keeps InterfaceDigest stable.
	bodyEdit := bytes.Replace(appSrc, []byte("base + delta"), []byte("delta + base"), 1)
	if bytes.Equal(bodyEdit, appSrc) {
		t.Fatal("failed to construct body edit fixture")
	}
	root[appID+".fari"].Data = bodyEdit
	if _, err := LoadApplication(root, "example.org/apps/consumer", iface.Pin); err != nil {
		t.Fatalf("interface-compatible body edit unexpectedly rejected: %v", err)
	}

	// 3. Interface-breaking edits MUST be rejected.
	for _, tc := range []struct {
		name, from, to string
	}{
		{"return_type", ") -> Int64 ! {fail}", ") -> Int32 ! {fail}"},
		{"profile_step", "max_loop_steps 4096", "max_loop_steps 2048"},
		{"effect_row", "-> Int64 ! {fail}", "-> Int64 ! {pure}"},
	} {
		badSrc := bytes.Replace(appSrc, []byte(tc.from), []byte(tc.to), 1)
		if bytes.Equal(badSrc, appSrc) {
			t.Fatalf("bad replacement for %s", tc.name)
		}
		root[appID+".fari"].Data = badSrc
		if _, err := LoadApplication(root, "example.org/apps/consumer", iface.Pin); err == nil {
			t.Fatalf("interface edit %s was not rejected", tc.name)
		}
	}
	root[appID+".fari"].Data = appSrc

	// 4. Tampered descriptor metadata (PlanDigest / ProfileDigest / ABI) MUST be rejected.
	var tampered ApplicationInterface
	_ = json.Unmarshal(appJSON, &tampered)
	tampered.Profile.MaxCallDepth++
	badJSON, _ := json.Marshal(tampered)
	root[appID+".json"].Data = badJSON
	if _, err := LoadApplication(root, "example.org/apps/consumer", iface.Pin); err == nil {
		t.Fatal("accepted descriptor with tampered profile")
	}
	root[appID+".json"].Data = appJSON

	// 5. Cross-ABI substitution MUST fail in all directions:
	//    - LoadApplication rejects fari.conversation/1 and fari.go_library/1 descriptors/sources
	//    - LoadConversation rejects fari.application/1 descriptors
	//    - Pure library loader rejects fari.application/1 descriptors
	convSrc, err := os.ReadFile("../../../examples/fari5/caption.fari")
	if err != nil {
		t.Fatal(err)
	}
	convProg, err := fari5.Compile(convSrc, "caption.fari")
	if err != nil {
		t.Fatal(err)
	}
	const convID = "example.org/media/caption"
	convIface, err := DescribeConversation(convID, convProg)
	if err != nil {
		t.Fatal(err)
	}
	convJSON, _ := json.Marshal(convIface)

	libSrc := fixture(t, "policy.fari")
	libRes, err := Compile([]byte(libSrc), "policy.fari", Options{Module: "example.org/replay/policy", Package: "policy"})
	if err != nil {
		t.Fatal(err)
	}
	libJSON, _ := json.Marshal(libRes.Interface)

	crossRoot := fstest.MapFS{
		appID + ".json":                  {Data: appJSON},
		appID + ".fari":                  {Data: appSrc},
		convID + ".json":                 {Data: convJSON},
		convID + ".fari":                 {Data: convSrc},
		"example.org/replay/policy.json": {Data: libJSON},
		"example.org/replay/policy.fari": {Data: []byte(libSrc)},
	}
	if _, err := LoadApplication(crossRoot, "example.org/client", convIface.Pin); err == nil {
		t.Fatal("LoadApplication must reject fari.conversation/1 descriptor")
	}
	if _, err := LoadApplication(crossRoot, "example.org/client", Pin{Module: "example.org/replay/policy", Digest: libRes.Interface.InterfaceDigest}); err == nil {
		t.Fatal("LoadApplication must reject fari.go_library/1 descriptor")
	}
	cache := core.NewDeclInterfaceCache()
	if _, err := LoadConversation(crossRoot, "example.org/client", iface.Pin, cache); err == nil {
		t.Fatal("LoadConversation must reject fari.application/1 descriptor")
	}
	libImporter := "fari 4\nexport go library\nimport \"" + appID + "\" sha256:" + iface.Pin.Digest + "\n"
	if _, err := Compile([]byte(libImporter), "importer.fari", Options{Module: "example.org/replay/importer", Package: "importer", Root: crossRoot}); err == nil {
		t.Fatal("pure library loader must reject fari.application/1 import")
	}

	// 6. Internal visibility and pin mismatch checks.
	const internalMod = "example.org/apps/internal/secret_app"
	crossRoot[internalMod+".json"] = &fstest.MapFile{Data: appJSON}
	crossRoot[internalMod+".fari"] = &fstest.MapFile{Data: appSrc}
	if _, err := LoadApplication(crossRoot, "example.org/other/caller", iface.Pin); err != nil {
		t.Fatalf("public app load failed unexpectedly: %v", err)
	}
	if _, err := LoadApplication(crossRoot, "example.org/other/caller", Pin{Module: internalMod, Digest: iface.Pin.Digest}); err == nil || !strings.Contains(err.Error(), "internal") {
		t.Fatalf("expected internal visibility rejection, got: %v", err)
	}
}

func TestApplicationTransitiveAndSourcePins(t *testing.T) {
	leafID := "example.org/apps/leaf"
	midID := "example.org/apps/mid"
	leafSrc := []byte("fari 5\nexport application leaf\nexport pure fn leaf_fn(x: Int64) -> Int64\n  x + 1\nend\n")
	leafRes, diags := frontend.Compile(leafID+".fari", leafSrc)
	if diags.HasErrors() || leafRes == nil || leafRes.Program == nil {
		t.Fatalf("compile leaf: %s", diags.Error())
	}
	leafIface, err := DescribeApplication(leafID, leafRes.Program)
	if err != nil {
		t.Fatal(err)
	}
	leafJSON, err := json.MarshalIndent(leafIface, "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	midSrc := []byte("fari 5\nexport application mid\nimport \"" + leafID + "\" interface \"sha256:" + leafIface.Pin.Digest + "\"\nexport pure fn mid_fn(x: Int64) -> Int64\n  x + 2\nend\n")
	midRes, diags := frontend.Compile(midID+".fari", midSrc)
	if diags.HasErrors() || midRes == nil || midRes.Program == nil {
		t.Fatalf("compile mid: %s", diags.Error())
	}
	midIface, err := DescribeApplication(midID, midRes.Program)
	if err != nil {
		t.Fatal(err)
	}
	midJSON, err := json.MarshalIndent(midIface, "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	makeRoot := func() fstest.MapFS {
		return fstest.MapFS{
			leafID + ".json": {Data: append([]byte(nil), leafJSON...)},
			leafID + ".fari": {Data: append([]byte(nil), leafSrc...)},
			midID + ".json":  {Data: append([]byte(nil), midJSON...)},
			midID + ".fari":  {Data: append([]byte(nil), midSrc...)},
		}
	}

	// Valid transitive dependency resolves cleanly in both full and interface-only modes.
	root := makeRoot()
	if _, err := LoadApplication(root, "example.org/apps/consumer", midIface.Pin); err != nil {
		t.Fatalf("LoadApplication transitive failed: %v", err)
	}
	if _, err := VerifyApplicationInterface(root, "example.org/apps/consumer", midIface.Pin); err != nil {
		t.Fatalf("VerifyApplicationInterface transitive failed: %v", err)
	}

	// Removing transitive descriptor MUST fail closed in BOTH modes.
	missingDescRoot := makeRoot()
	delete(missingDescRoot, leafID+".json")
	if _, err := VerifyApplicationInterface(missingDescRoot, "example.org/apps/consumer", midIface.Pin); err == nil {
		t.Fatal("VerifyApplicationInterface must fail closed when transitive .json is missing")
	}
	if _, err := LoadApplication(missingDescRoot, "example.org/apps/consumer", midIface.Pin); err == nil {
		t.Fatal("LoadApplication must fail closed when transitive .json is missing")
	}

	// Removing transitive source MUST allow VerifyApplicationInterface but fail LoadApplication.
	missingSrcRoot := makeRoot()
	delete(missingSrcRoot, leafID+".fari")
	if _, err := VerifyApplicationInterface(missingSrcRoot, "example.org/apps/consumer", midIface.Pin); err != nil {
		t.Fatalf("VerifyApplicationInterface should allow missing provider .fari: %v", err)
	}
	if _, err := LoadApplication(missingSrcRoot, "example.org/apps/consumer", midIface.Pin); err == nil {
		t.Fatal("LoadApplication must fail closed when transitive .fari is missing")
	}

	// Tampered explain metadata or canonical_source_digest MUST fail even in interface-only mode,
	// and tampered explain.module MUST fail in LoadApplication.
	var badLeafCanon ApplicationInterface
	_ = json.Unmarshal(leafJSON, &badLeafCanon)
	badLeafCanon.Explain.CanonicalSourceDigest = strings.Repeat("a", 64)
	badLeafCanonJSON, _ := json.Marshal(badLeafCanon)
	tamperedCanonRoot := makeRoot()
	tamperedCanonRoot[leafID+".json"] = &fstest.MapFile{Data: badLeafCanonJSON}
	if _, err := VerifyApplicationInterface(tamperedCanonRoot, "example.org/apps/consumer", midIface.Pin); err == nil {
		t.Fatal("VerifyApplicationInterface must reject tampered transitive explain.canonical_source_digest")
	}

	var badLeaf ApplicationInterface
	_ = json.Unmarshal(leafJSON, &badLeaf)
	badLeaf.Explain.Module = "other_module"
	badLeafJSON, _ := json.Marshal(badLeaf)
	tamperedRoot := makeRoot()
	tamperedRoot[leafID+".json"] = &fstest.MapFile{Data: badLeafJSON}
	if _, err := LoadApplication(tamperedRoot, "example.org/apps/consumer", midIface.Pin); err == nil {
		t.Fatal("LoadApplication must reject tampered transitive explain.module")
	}

	// Exact source pin succeeds on untouched leaf, rejects even comment-only edit.
	pinnedMidID := "example.org/apps/pinned_mid"
	pinnedMidSrc := []byte("fari 5\nexport application pinned_mid\nimport \"" + leafID + "\" interface \"sha256:" + leafIface.Pin.Digest + "\" source \"sha256:" + leafIface.SourceDigest + "\"\nexport pure fn pinned_fn(x: Int64) -> Int64\n  x + 3\nend\n")
	pMidRes, pDiags := frontend.Compile(pinnedMidID+".fari", pinnedMidSrc)
	if pDiags.HasErrors() || pMidRes == nil {
		t.Fatalf("compile pinned_mid: %s", pDiags.Error())
	}
	pMidIface, err := DescribeApplication(pinnedMidID, pMidRes.Program)
	if err != nil {
		t.Fatal(err)
	}
	pMidJSON, _ := json.MarshalIndent(pMidIface, "", "  ")
	srcPinRoot := makeRoot()
	srcPinRoot[pinnedMidID+".json"] = &fstest.MapFile{Data: pMidJSON}
	srcPinRoot[pinnedMidID+".fari"] = &fstest.MapFile{Data: pinnedMidSrc}
	if _, err := LoadApplication(srcPinRoot, "example.org/apps/consumer", pMidIface.Pin); err != nil {
		t.Fatalf("LoadApplication exact source pin failed: %v", err)
	}
	srcPinRoot[leafID+".fari"] = &fstest.MapFile{Data: append([]byte("# comment edits source digest\n"), leafSrc...)}
	if _, err := LoadApplication(srcPinRoot, "example.org/apps/consumer", pMidIface.Pin); err == nil {
		t.Fatal("LoadApplication must fail when source-pinned dependency source changes")
	}
}

func TestApplicationV2PinsAndMixedGraph(t *testing.T) {
	const wordToolsID = "example.org/apps/word_tools"
	wtSrc, err := os.ReadFile("../../fari5app/examples/word_tools.fari")
	if err != nil {
		t.Fatal(err)
	}
	wtRes, diags := frontend.Compile(wordToolsID+".fari", wtSrc)
	if diags.HasErrors() || wtRes == nil || wtRes.Program == nil {
		t.Fatalf("frontend.Compile word_tools.fari failed: %s", diags.Error())
	}
	wtIface, err := DescribeApplication(wordToolsID, wtRes.Program)
	if err != nil {
		t.Fatalf("DescribeApplication word_tools failed: %v", err)
	}
	if wtIface.ABI != ApplicationABI2 || wtIface.Explain.ABI != ApplicationABI2 || !wtIface.Explain.Work.UsesMillion8 {
		t.Fatalf("expected fari.application/2 descriptor for word_tools, got abi=%q explain=%+v", wtIface.ABI, wtIface.Explain)
	}
	if strings.Join(wtIface.Explain.Million8Schemas, ",") != "AudioCausal1,Raw" {
		t.Fatalf("unexpected million8_schemas for word_tools: %v", wtIface.Explain.Million8Schemas)
	}
	wtJSON, err := json.MarshalIndent(wtIface, "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	root := fstest.MapFS{
		wordToolsID + ".json": {Data: wtJSON},
		wordToolsID + ".fari": {Data: wtSrc},
	}

	loaded, err := LoadApplication(root, "example.org/apps/consumer", wtIface.Pin)
	if err != nil {
		t.Fatalf("LoadApplication word_tools failed: %v", err)
	}
	if loaded.EffectiveABI() != ApplicationABI2 {
		t.Fatalf("loaded EffectiveABI = %q, want %q", loaded.EffectiveABI(), ApplicationABI2)
	}
	if verified, err := VerifyApplicationInterface(root, "example.org/apps/consumer", wtIface.Pin); err != nil || verified.ABI != ApplicationABI2 {
		t.Fatalf("VerifyApplicationInterface word_tools failed: iface=%+v err=%v", verified, err)
	}

	// Comment-only edit preserves fari.application/2 interface pin.
	root[wordToolsID+".fari"] = &fstest.MapFile{Data: append([]byte("# interface-preserving comment\n"), wtSrc...)}
	if _, err := LoadApplication(root, "example.org/apps/consumer", wtIface.Pin); err != nil {
		t.Fatalf("comment edit invalidated fari.application/2 pin: %v", err)
	}

	// Schema drift and ABI-downgrading edits MUST fail closed.
	for _, tc := range []struct {
		name, from, to string
	}{
		{"schema_drift", "Million8<AudioCausal1>", "Million8<SpectralCenteredV1>"},
		{"return_type_drift", "-> UInt32\n  bin_value", "-> UInt64\n  bin_value"},
	} {
		bad := bytes.Replace(wtSrc, []byte(tc.from), []byte(tc.to), 1)
		if bytes.Equal(bad, wtSrc) {
			t.Fatalf("failed to mutate %s", tc.name)
		}
		root[wordToolsID+".fari"] = &fstest.MapFile{Data: bad}
		if _, err := LoadApplication(root, "example.org/apps/consumer", wtIface.Pin); err == nil {
			t.Fatalf("expected failure on %s", tc.name)
		}
	}
	root[wordToolsID+".fari"] = &fstest.MapFile{Data: wtSrc}

	// Tampered descriptor metadata (ABI downgrade, missing uses_million8, bogus schema) MUST fail.
	for _, tc := range []struct {
		name   string
		mutate func(*ApplicationInterface)
	}{
		{"abi_downgrade_to_v1", func(a *ApplicationInterface) { a.ABI = ApplicationABI }},
		{"explain_abi_mismatch", func(a *ApplicationInterface) { a.Explain.ABI = ApplicationABI }},
		{"missing_uses_million8", func(a *ApplicationInterface) { a.Explain.Work.UsesMillion8 = false }},
		{"unknown_schema", func(a *ApplicationInterface) { a.Explain.Million8Schemas = []string{"AudioCausal1", "BogusSchema9"} }},
		{"unsorted_schemas", func(a *ApplicationInterface) { a.Explain.Million8Schemas = []string{"Raw", "AudioCausal1"} }},
	} {
		var tampered ApplicationInterface
		_ = json.Unmarshal(wtJSON, &tampered)
		tc.mutate(&tampered)
		badJSON, _ := json.Marshal(tampered)
		root[wordToolsID+".json"] = &fstest.MapFile{Data: badJSON}
		if _, err := VerifyApplicationInterface(root, "example.org/apps/consumer", wtIface.Pin); err == nil {
			t.Fatalf("VerifyApplicationInterface accepted tampered descriptor %s", tc.name)
		}
		if _, err := LoadApplication(root, "example.org/apps/consumer", wtIface.Pin); err == nil {
			t.Fatalf("LoadApplication accepted tampered descriptor %s", tc.name)
		}
	}
	root[wordToolsID+".json"] = &fstest.MapFile{Data: wtJSON}

	// Cross-ABI substitution between fari.conversation/2 and fari.application/2 MUST fail.
	avSrc, err := os.ReadFile("../../../examples/fari5/av_check.fari")
	if err != nil {
		t.Fatal(err)
	}
	avProg, err := fari5.Compile(avSrc, "av_check.fari")
	if err != nil {
		t.Fatal(err)
	}
	const convV2ID = "example.org/media/av_check"
	convV2Iface, err := DescribeConversation(convV2ID, avProg)
	if err != nil {
		t.Fatal(err)
	}
	convV2JSON, _ := json.Marshal(convV2Iface)
	crossRoot := fstest.MapFS{
		wordToolsID + ".json": {Data: wtJSON},
		wordToolsID + ".fari": {Data: wtSrc},
		convV2ID + ".json":    {Data: convV2JSON},
		convV2ID + ".fari":    {Data: avSrc},
	}
	if _, err := LoadApplication(crossRoot, "example.org/apps/consumer", convV2Iface.Pin); err == nil {
		t.Fatal("LoadApplication must reject fari.conversation/2 descriptor")
	}
	if _, err := LoadConversation(crossRoot, "example.org/apps/consumer", wtIface.Pin, core.NewDeclInterfaceCache()); err == nil {
		t.Fatal("LoadConversation must reject fari.application/2 descriptor")
	}

	// Transitive mixed graph: v1 leaf + v2 mid imported by consumer.
	v1LeafID := "example.org/apps/v1_leaf"
	v1LeafSrc := []byte("fari 5\nexport application v1_leaf\nexport pure fn leaf_ok(x: Int64) -> Int64\n  x + 1\nend\n")
	v1LeafRes, v1Diags := frontend.Compile(v1LeafID+".fari", v1LeafSrc)
	if v1Diags.HasErrors() {
		t.Fatalf("compile v1 leaf: %s", v1Diags.Error())
	}
	v1LeafIface, err := DescribeApplication(v1LeafID, v1LeafRes.Program)
	if err != nil {
		t.Fatal(err)
	}
	if v1LeafIface.ABI != ApplicationABI {
		t.Fatalf("v1 leaf ABI = %q, want %q", v1LeafIface.ABI, ApplicationABI)
	}
	v1LeafJSON, _ := json.MarshalIndent(v1LeafIface, "", "  ")

	v2MidID := "example.org/apps/v2_mid"
	v2MidSrc := []byte("fari 5\nexport application v2_mid\n" +
		"import \"" + v1LeafID + "\" interface \"sha256:" + v1LeafIface.Pin.Digest + "\"\n" +
		"import \"" + wordToolsID + "\" interface \"sha256:" + wtIface.Pin.Digest + "\"\n" +
		"export pure fn mid_id() -> Result<MillionID, Unit>\n  million_id(7u32)\nend\n")
	v2MidRes, v2Diags := frontend.Compile(v2MidID+".fari", v2MidSrc)
	if v2Diags.HasErrors() {
		t.Fatalf("compile v2 mid: %s", v2Diags.Error())
	}
	v2MidIface, err := DescribeApplication(v2MidID, v2MidRes.Program)
	if err != nil {
		t.Fatal(err)
	}
	if v2MidIface.ABI != ApplicationABI2 || len(v2MidIface.Imports) != 2 {
		t.Fatalf("unexpected v2 mid interface: %+v", v2MidIface)
	}
	v2MidJSON, _ := json.MarshalIndent(v2MidIface, "", "  ")

	mixedRoot := fstest.MapFS{
		wordToolsID + ".json": {Data: wtJSON},
		wordToolsID + ".fari": {Data: wtSrc},
		v1LeafID + ".json":    {Data: v1LeafJSON},
		v1LeafID + ".fari":    {Data: v1LeafSrc},
		v2MidID + ".json":     {Data: v2MidJSON},
		v2MidID + ".fari":     {Data: v2MidSrc},
	}
	if _, err := LoadApplication(mixedRoot, "example.org/apps/top", v2MidIface.Pin); err != nil {
		t.Fatalf("LoadApplication mixed v1/v2 graph failed: %v", err)
	}
	if _, err := VerifyApplicationInterface(mixedRoot, "example.org/apps/top", v2MidIface.Pin); err != nil {
		t.Fatalf("VerifyApplicationInterface mixed v1/v2 graph failed: %v", err)
	}
}
