package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
)

func escapeModulePath(p string) string {
	var b strings.Builder
	for _, r := range p {
		if unicode.IsUpper(r) {
			b.WriteByte('!')
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func buildLocalModuleZip(t *testing.T, srcDir, modPath, version, zipOut string) {
	t.Helper()
	var files []string
	err := filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "runs" || name == "dist" || name == "node_modules" {
				return filepath.SkipDir
			}
			// Skip any nested module subtree if present.
			if p != srcDir {
				if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", srcDir, err)
	}
	sort.Strings(files)

	if err := os.MkdirAll(filepath.Dir(zipOut), 0755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(zipOut)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	prefix := modPath + "@" + version + "/"
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(srcDir, filepath.FromSlash(rel)))
		if err != nil {
			zw.Close()
			f.Close()
			t.Fatalf("read %s: %v", rel, err)
		}
		hdr := &zip.FileHeader{
			Name:     prefix + rel,
			Method:   zip.Deflate,
			Modified: time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC),
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			zw.Close()
			f.Close()
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			zw.Close()
			f.Close()
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeProxyVersion(t *testing.T, proxyRoot, modDir, modPath, version, commitHash, ref string) {
	t.Helper()
	vDir := filepath.Join(proxyRoot, filepath.FromSlash(escapeModulePath(modPath)), "@v")
	if err := os.MkdirAll(vDir, 0755); err != nil {
		t.Fatal(err)
	}
	goMod, err := os.ReadFile(filepath.Join(modDir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vDir, version+".mod"), goMod, 0644); err != nil {
		t.Fatal(err)
	}
	info := map[string]any{
		"Version": version,
		"Time":    "2026-12-26T00:00:00Z",
		"Origin": map[string]any{
			"VCS":    "git",
			"URL":    "https://github.com/WillBeebe/fari",
			"Subdir": filepath.Base(modDir),
			"Ref":    ref,
			"Hash":   commitHash,
		},
	}
	infoBytes, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vDir, version+".info"), infoBytes, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vDir, "list"), []byte(version+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	buildLocalModuleZip(t, modDir, modPath, version, filepath.Join(vDir, version+".zip"))
}

func TestLocalModuleProxyResolutionAndProvenance(t *testing.T) {
	wireDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := filepath.Dir(wireDir)

	// Locate host download cache for offline transitive deps (comlink, nexum/v3, etc.).
	hostCacheRaw, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Fatalf("go env GOMODCACHE: %v", err)
	}
	hostDownloadCache := filepath.Join(strings.TrimSpace(string(hostCacheRaw)), "cache", "download")
	if _, err := os.Stat(hostDownloadCache); err != nil {
		t.Skipf("offline host module download cache unavailable at %s: %v", hostDownloadCache, err)
	}

	commitHash := "3c3bfd188c53f2097f98066ad59bf09f921ee230"
	if _, err := os.Stat(filepath.Join(repoRoot, ".git")); err == nil {
		if out, err := exec.Command("git", "-C", repoRoot, "rev-parse", "HEAD").Output(); err == nil {
			commitHash = strings.TrimSpace(string(out))
		}
		// Tag-to-commit provenance check on present published tags, and confirm inventory next_unused_tag entries remain unused.
		wantHistorical := map[string]string{
			"v5.0.0-rc.1": "6f0bf12bd22e40c6ca4136c2826bd49ba5ee3dff",
			"v5.0.0":      "1c2ec180d1ec6c6b8a9b65e39eff3a5c4cdc1f9e",
			"v5.0.1":      "56c6a7a8bbb2670230676c4beeeb879e7030cd49",
			"v5.1.0":      "3c7ceace12a8166ad723539c6bc99d22eee62b61",
			"v5.2.0":      "598c5406e254139014807bfbed39c14a1b48dea0",
			"wire/v5.0.1": "56c6a7a8bbb2670230676c4beeeb879e7030cd49",
			"wire/v5.1.0": "3c7ceace12a8166ad723539c6bc99d22eee62b61",
			"wire/v5.2.0": "598c5406e254139014807bfbed39c14a1b48dea0",
			"wire/v0.1.0": "73714867615645814789b2d6f66da2d88510a10e",
			"file/v0.1.0": "e5a3b4073d13aa880c8decddab2f4e9457aeea67",
		}
		for tag, wantSHA := range wantHistorical {
			if gitTagExists(repoRoot, tag) {
				gotSHA, err := gitTagCommit(repoRoot, tag)
				if err != nil {
					t.Fatalf("resolve tag %s: %v", tag, err)
				}
				if gotSHA != wantSHA {
					t.Fatalf("tag %s commit = %s, want %s", tag, gotSHA, wantSHA)
				}
			}
		}
		invRaw, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(editionInventoryRelPath)))
		if err != nil {
			t.Fatalf("read edition inventory: %v", err)
		}
		var inv editionInventory
		if err := json.Unmarshal(invRaw, &inv); err != nil {
			t.Fatalf("decode edition inventory: %v", err)
		}
		for _, m := range inv.ModuleVersioning.Modules {
			if gitTagExists(repoRoot, m.NextUnusedTag) {
				t.Fatalf("expected inventory next_unused_tag %s for %s to remain unused", m.NextUnusedTag, m.Path)
			}
		}
	}

	const modPath = "github.com/WillBeebe/fari/wire"
	const fileModPath = "github.com/WillBeebe/fari/file"
	fileDir := filepath.Join(repoRoot, "file")
	posProxy := filepath.Join(t.TempDir(), "proxy-pos")
	var fileVersion string
	if _, err := os.Stat(filepath.Join(fileDir, "go.mod")); err == nil {
		// Serve the exact sibling dependency used by wire. A warm developer
		// cache can otherwise hide a missing version in this local proxy.
		cmd := exec.Command("go", "mod", "edit", "-json")
		cmd.Dir = wireDir
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local")
		raw, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		var mod struct {
			Require []struct{ Path, Version string }
		}
		if err := json.Unmarshal(raw, &mod); err != nil {
			t.Fatal(err)
		}
		for _, dep := range mod.Require {
			if dep.Path == fileModPath {
				fileVersion = dep.Version
			}
		}
		if fileVersion == "" {
			t.Fatalf("missing %s requirement in wire/go.mod", fileModPath)
		}
		writeProxyVersion(t, posProxy, fileDir, fileModPath, fileVersion, commitHash, "refs/tags/file/"+fileVersion)
	}
	writeProxyVersion(t, posProxy, wireDir, modPath, "v0.1.0", commitHash, "refs/tags/wire/v0.1.0")

	freshCache := filepath.Join(t.TempDir(), "modcache")
	t.Cleanup(func() {
		cmd := exec.Command("go", "clean", "-modcache")
		cmd.Env = append(os.Environ(), "GOMODCACHE="+freshCache, "GOWORK=off")
		_ = cmd.Run()
	})

	consumerDir := filepath.Join(t.TempDir(), "consumer")
	if err := os.MkdirAll(consumerDir, 0755); err != nil {
		t.Fatal(err)
	}
	consumerGoMod := `module example.org/fari-wire-consumer

go 1.26.0

require github.com/WillBeebe/fari/wire v0.1.0
`
	consumerTest := `package consumer

import (
	"bytes"
	"testing"

	"github.com/WillBeebe/fari/wire/file"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/stream"
	"github.com/WillBeebe/nexum/v3/nex"
)

func TestResolvedWireV010RuntimeAndSchemas(t *testing.T) {
	if limits.ProtocolV0 != "fari/stream/v0" || limits.ProtocolV1 != "fari/stream/v1" {
		t.Fatalf("unexpected stream protocols: %q %q", limits.ProtocolV0, limits.ProtocolV1)
	}

	// Verify fari/file/v1 canonical text & binary framing round-trip.
	canon, digest, err := file.CanonicalizeFari([]byte("fari 5\r\nexport application smoke\r\n"))
	if err != nil {
		t.Fatalf("CanonicalizeFari: %v", err)
	}
	if !bytes.Equal(canon, []byte("fari 5\nexport application smoke\n")) || len(digest) != 64 {
		t.Fatalf("unexpected canonical output=%q digest=%q", string(canon), digest)
	}
	encoded, err := file.EncodeBinary(file.BinaryFile{
		Flags: file.FlagFaribHasUTF8,
		Metadata: file.Metadata{
			Schema:       file.BinarySchema,
			SourceSHA256: digest,
		},
		Frames: []file.Frame{
			{Kind: file.FrameFariUTF8, Payload: canon},
		},
	})
	if err != nil {
		t.Fatalf("EncodeBinary: %v", err)
	}
	if !bytes.HasPrefix(encoded, []byte(file.MagicFarib)) {
		t.Fatalf("missing FARIB1 magic prefix")
	}
	decoded, err := file.DecodeBinary(encoded)
	if err != nil || len(decoded.Frames) != 1 || !bytes.Equal(decoded.Frames[0].Payload, canon) {
		t.Fatalf("DecodeBinary mismatch: err=%v frames=%d", err, len(decoded.Frames))
	}

	// Verify fari/stream/v1 signed exchange & domain separation from fari/stream/v0.
	a, err := nex.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	b, err := nex.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	pubA, err := a.Public()
	if err != nil {
		t.Fatal(err)
	}
	pubB, err := b.Public()
	if err != nil {
		t.Fatal(err)
	}
	bundle := nex.Hash("f01-consumer-bundle")
	sA, err := stream.NewV1("f01-call", bundle, pubA, pubB)
	if err != nil {
		t.Fatal(err)
	}
	sB, err := stream.NewV1("f01-call", bundle, pubA, pubB)
	if err != nil {
		t.Fatal(err)
	}
	sV0, err := stream.New("f01-call", bundle, pubA, pubB)
	if err != nil {
		t.Fatal(err)
	}
	env, err := sA.Sign(a, "say", []uint16{1, 2, 3}, "")
	if err != nil {
		t.Fatalf("Sign v1: %v", err)
	}
	if _, err := sB.Open(pubA.ID(), env); err != nil {
		t.Fatalf("Open v1: %v", err)
	}
	if _, err := sV0.Open(pubA.ID(), env); err == nil {
		t.Fatalf("v0 stream unexpectedly accepted v1 envelope")
	}
}
`
	if err := os.WriteFile(filepath.Join(consumerDir, "go.mod"), []byte(consumerGoMod), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(consumerDir, "consumer_test.go"), []byte(consumerTest), 0644); err != nil {
		t.Fatal(err)
	}

	proxyEnv := fmt.Sprintf("GOPROXY=file://%s,file://%s", filepath.ToSlash(posProxy), filepath.ToSlash(hostDownloadCache))
	runConsumerGo := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("go", args...)
		cmd.Dir = consumerDir
		cmd.Env = append(os.Environ(),
			"GOWORK=off",
			"GOMODCACHE="+freshCache,
			proxyEnv,
			"GOSUMDB=off",
			"GOTOOLCHAIN=local",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go %v failed: %v\n%s", args, err, string(out))
		}
		return string(out)
	}

	runConsumerGo("mod", "tidy")
	listJSON := runConsumerGo("list", "-m", "-json", modPath)
	var modMeta struct {
		Path    string
		Version string
		Dir     string
		Replace any
		Origin  *struct {
			VCS    string
			URL    string
			Subdir string
			Ref    string
			Hash   string
		}
	}
	if err := json.Unmarshal([]byte(listJSON), &modMeta); err != nil {
		t.Fatalf("decode go list -m -json: %v\n%s", err, listJSON)
	}
	if modMeta.Path != modPath || modMeta.Version != "v0.1.0" || modMeta.Replace != nil {
		t.Fatalf("unexpected resolved module: %+v", modMeta)
	}
	if !strings.HasPrefix(modMeta.Dir, freshCache) {
		t.Fatalf("resolved module dir %q is not inside fresh GOMODCACHE %q", modMeta.Dir, freshCache)
	}
	dlJSON := runConsumerGo("mod", "download", "-json", modPath+"@v0.1.0")
	var dlMeta struct {
		Path    string
		Version string
		Info    string
		GoMod   string
		Zip     string
		Dir     string
		Sum     string
		Origin  *struct {
			VCS    string
			URL    string
			Subdir string
			Ref    string
			Hash   string
		}
	}
	if err := json.Unmarshal([]byte(dlJSON), &dlMeta); err != nil {
		t.Fatalf("decode go mod download -json: %v\n%s", err, dlJSON)
	}
	if dlMeta.Dir != modMeta.Dir || dlMeta.Info == "" || !strings.HasPrefix(dlMeta.Info, freshCache) {
		t.Fatalf("download cache mismatch: dl=%+v list=%+v", dlMeta, modMeta)
	}
	infoBytes, err := os.ReadFile(dlMeta.Info)
	if err != nil {
		t.Fatalf("read cached .info %s: %v", dlMeta.Info, err)
	}
	var cachedInfo struct {
		Version string
		Origin  *struct {
			VCS    string
			URL    string
			Subdir string
			Ref    string
			Hash   string
		}
	}
	if err := json.Unmarshal(infoBytes, &cachedInfo); err != nil {
		t.Fatalf("decode cached .info: %v\n%s", err, string(infoBytes))
	}
	origin := dlMeta.Origin
	if origin == nil {
		origin = cachedInfo.Origin
	}
	if cachedInfo.Version != "v0.1.0" || origin == nil || origin.Ref != "refs/tags/wire/v0.1.0" || origin.Hash != commitHash {
		t.Fatalf("tag-to-commit provenance mismatch: dlOrigin=%+v info=%s want ref=refs/tags/wire/v0.1.0 hash=%s", dlMeta.Origin, string(infoBytes), commitHash)
	}

	if fileVersion != "" {
		if got := strings.TrimSpace(runConsumerGo("list", "-m", "-f", "{{.Version}}", fileModPath)); got != fileVersion {
			t.Fatalf("consumer resolved file %q, want %q", got, fileVersion)
		}
		fileDLJSON := runConsumerGo("mod", "download", "-json", fileModPath+"@"+fileVersion)
		var fileDLMeta struct {
			Version string
			Info    string
			Origin  *struct {
				Ref  string
				Hash string
			}
		}
		if err := json.Unmarshal([]byte(fileDLJSON), &fileDLMeta); err != nil {
			t.Fatalf("decode file go mod download -json: %v\n%s", err, fileDLJSON)
		}
		fileInfoBytes, err := os.ReadFile(fileDLMeta.Info)
		if err != nil {
			t.Fatalf("read file .info: %v", err)
		}
		var fileCachedInfo struct {
			Version string
			Origin  *struct {
				Ref  string
				Hash string
			}
		}
		if err := json.Unmarshal(fileInfoBytes, &fileCachedInfo); err != nil {
			t.Fatalf("decode file .info: %v", err)
		}
		fileOrigin := fileDLMeta.Origin
		if fileOrigin == nil {
			fileOrigin = fileCachedInfo.Origin
		}
		if fileCachedInfo.Version != fileVersion || fileOrigin == nil || fileOrigin.Ref != "refs/tags/file/"+fileVersion || fileOrigin.Hash != commitHash {
			t.Fatalf("file tag-to-commit provenance mismatch: origin=%+v info=%s", fileOrigin, string(fileInfoBytes))
		}
	}

	testOut := runConsumerGo("test", "-count=1", "-v", ".")
	if !strings.Contains(testOut, "--- PASS: TestResolvedWireV010RuntimeAndSchemas") {
		t.Fatalf("expected consumer test pass, got:\n%s", testOut)
	}

	// Source-to-generated-file provenance directly from the resolved module extracted in freshCache:
	// 1. Fari 4 selfhost policy: grammar/stream_policy.fari -> grammar/stream_policy_gen.go
	resolvedStreamSrc, err := os.ReadFile(filepath.Join(modMeta.Dir, "grammar", "stream_policy.fari"))
	if err != nil {
		t.Fatal(err)
	}
	resolvedStreamGen, err := os.ReadFile(filepath.Join(modMeta.Dir, "grammar", "stream_policy_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	rebuiltStreamGen, err := compiler.CompileGoLibrary(resolvedStreamSrc, compiler.GoLibraryOptions{Package: "grammar"})
	if err != nil {
		t.Fatalf("recompile grammar/stream_policy.fari: %v", err)
	}
	if !bytes.Equal(resolvedStreamGen, rebuiltStreamGen) {
		t.Fatalf("resolved grammar/stream_policy_gen.go does not match fresh compile of grammar/stream_policy.fari")
	}

	// 2. Fari 5 policies inside resolved wire@v0.1.0: compiler/internal/lexpolicy and cmd/faricheck/internal/editionw5
	for _, tc := range []struct {
		srcRel string
		genRel string
		pkg    string
	}{
		{"compiler/internal/lexpolicy/policy.fari", "compiler/internal/lexpolicy/policy_gen.go", "lexpolicy"},
		{"cmd/faricheck/internal/editionw5/editionw5.fari", "cmd/faricheck/internal/editionw5/editionw5_gen.go", "editionw5"},
	} {
		srcBytes, err := os.ReadFile(filepath.Join(modMeta.Dir, filepath.FromSlash(tc.srcRel)))
		if err != nil {
			t.Fatal(err)
		}
		genBytes, err := os.ReadFile(filepath.Join(modMeta.Dir, filepath.FromSlash(tc.genRel)))
		if err != nil {
			t.Fatal(err)
		}
		checkoutBytes, err := os.ReadFile(filepath.Join(wireDir, filepath.FromSlash(tc.genRel)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(genBytes, checkoutBytes) {
			t.Fatalf("resolved %s differs from checkout bytes", tc.genRel)
		}
		comp, diags := frontend.Compile(tc.srcRel, srcBytes)
		if diags.HasErrors() || comp == nil || comp.Program == nil {
			t.Fatalf("compile %s: %s", tc.srcRel, diags.Error())
		}
		emitted, err := emitgo.Emit(comp.Program, emitgo.Options{Package: tc.pkg, Target: caps.TargetGoLib})
		if err != nil {
			t.Fatalf("emitgo %s: %v", tc.srcRel, err)
		}
		if !bytes.Equal(genBytes, emitted.Code) {
			t.Fatalf("resolved %s does not reproduce byte-for-byte from %s", tc.genRel, tc.srcRel)
		}
		srcSum := sha256.Sum256(srcBytes)
		if !bytes.Contains(genBytes, []byte(hex.EncodeToString(srcSum[:]))) {
			t.Fatalf("resolved %s missing embedded FariSourceDigest %x", tc.genRel, srcSum)
		}
	}

	// Negative SIV proof: Go toolchain MUST reject github.com/WillBeebe/fari/wire@v5.2.0
	// because wire/go.mod has no /v5 major-version suffix.
	negProxy := filepath.Join(t.TempDir(), "proxy-neg")
	writeProxyVersion(t, negProxy, wireDir, modPath, "v5.2.0", "598c5406e254139014807bfbed39c14a1b48dea0", "refs/tags/wire/v5.2.0")
	negCache := filepath.Join(t.TempDir(), "modcache-neg")
	t.Cleanup(func() {
		cmd := exec.Command("go", "clean", "-modcache")
		cmd.Env = append(os.Environ(), "GOMODCACHE="+negCache, "GOWORK=off")
		_ = cmd.Run()
	})
	negCmd := exec.Command("go", "mod", "download", "-json", modPath+"@v5.2.0")
	negCmd.Dir = t.TempDir()
	negCmd.Env = append(os.Environ(),
		"GOWORK=off",
		"GOMODCACHE="+negCache,
		"GOPROXY=file://"+filepath.ToSlash(negProxy),
		"GOSUMDB=off",
		"GOTOOLCHAIN=local",
	)
	negOut, negErr := negCmd.CombinedOutput()
	if negErr == nil {
		t.Fatalf("expected Go toolchain to reject %s@v5.2.0, but command succeeded:\n%s", modPath, string(negOut))
	}
	negText := string(negOut)
	if !strings.Contains(negText, "invalid version:") || (!strings.Contains(negText, "should be v0 or v1, not v5") && !strings.Contains(negText, `module path must match major version ("github.com/WillBeebe/fari/wire/v5")`)) {
		t.Fatalf("unexpected negative SIV error for %s@v5.2.0:\n%s", modPath, string(negOut))
	}
}
