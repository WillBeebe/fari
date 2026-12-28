package codegen_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari4/cost"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/sessions"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/spelling"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
	"github.com/WillBeebe/fari/wire/fari4/uses"
)

func custodyTestDeps() spec.CheckerDeps {
	return spec.CheckerDeps{
		Bounds:   bounds.NewProver(),
		Uses:     uses.NewChecker(),
		Sessions: sessions.NewChecker(),
		Codecs:   spelling.NewRegistry(),
		Cost:     cost.NewAnalyzer(),
	}
}

func checkRecheckCustody(t *testing.T, src string) *spec.ModuleIR {
	t.Helper()
	prof := spec.GoCustodyProfile()
	f, pDiags := syntax.Parse([]byte(src), "accord.fari", prof)
	if pDiags.HasErrors() {
		t.Fatalf("parse failed: %s", pDiags.Error())
	}
	deps := custodyTestDeps()
	mod, cDiags := core.Check(f, deps, prof)
	if cDiags.HasErrors() {
		t.Fatalf("check failed: %s", cDiags.Error())
	}
	if rDiags := core.Recheck(mod, deps, prof); rDiags.HasErrors() {
		t.Fatalf("recheck failed: %s", rDiags.Error())
	}
	return mod
}

const sampleCustodyProgram = `fari 4

choice Mode
    SingleAuthority
    LocalThreshold
    ExternalThreshold
end

export refrain thresholdSetupStatic<S: Scope, B: Nat, T: Nat, N: Nat>(
    p1: CommitPermit<S>,
    p2: CommitPermit<S>
) -> Result<PublicBundle<S>, CleanFailure> ! {commit<S>} where Even(B), 3072 <= B, B <= 8192, 2 <= T, T <= N, N <= 64
    params = checkStaticParams::<B, T, N>()
    return match beginSetup(params, p1)
        Ok(secret) -> finishSetup(secret, p2)
        Err(f) -> Err(f)
    end
end

export refrain thresholdSetupDynamic<S: Scope>(
    bits: Range<0, 16384>,
    t: Range<0, 128>,
    n: Range<0, 128>,
    p1: CommitPermit<S>,
    p2: CommitPermit<S>
) -> Result<PublicBundle<S>, CleanFailure> ! {commit<S>}
    return match refineParams(bits, t, n)
        Ok(params) -> match beginSetup(params, p1)
            Ok(secret) -> finishSetup(secret, p2)
            Err(f) -> Err(f)
        end
        Err(f) -> Err(f)
    end
end

export refrain thresholdAbort<S: Scope>(
    bits: Range<0, 16384>,
    t: Range<0, 128>,
    n: Range<0, 128>,
    p1: CommitPermit<S>
) -> Result<CleanReceipt, CleanFailure> ! {commit<S>}
    return match refineParams(bits, t, n)
        Ok(params) -> match beginSetup(params, p1)
            Ok(secret) -> Ok(abortSetup(secret))
            Err(f) -> Err(f)
        end
        Err(f) -> Err(f)
    end
end

export refrain shareStep<S: Scope>(
    lease: ShareLease<S>,
    snap: CustodySnapshot<S>,
    p: CommitPermit<S>
) -> CleanReceipt ! {commit<S>}
    next = contribute(lease, snap, p)
    return closeNextLease(next)
end

export refrain shareClose<S: Scope>(
    lease: ShareLease<S>
) -> CleanReceipt ! {commit<S>}
    return closeLease(lease)
end

export refrain verifyCombineRelease<S: Scope>(
    ct: Ciphertext<S>,
    proof: ShareProof<S>,
    snap: CustodySnapshot<S>,
    bundle: PublicBundle<S>,
    cp: CommitPermit<S>,
    rp: ReleasePermit<S>
) -> Result<PublishedTally<S>, CleanFailure> ! {read<S>, commit<S>, release<S>}
    return match verifyCiphertext(ct, bundle)
        Ok(_) -> match verifyShareProof(proof, snap, bundle)
            Ok(_) -> match combineTally(snap, bundle, cp)
                Ok(plain) -> match verifyTally(plain, bundle)
                    Ok(verified) -> Ok(releaseTally(verified, rp))
                    Err(f) -> Err(f)
                end
                Err(f) -> Err(f)
            end
            Err(f) -> Err(f)
        end
        Err(f) -> Err(f)
    end
end

export refrain singleDecryptRelease<S: Scope>(
    bits: Range<0, 16384>,
    snap: CustodySnapshot<S>,
    bundle: PublicBundle<S>,
    p1: CommitPermit<S>,
    p2: CommitPermit<S>,
    rp: ReleasePermit<S>
) -> Result<PublishedTally<S>, CleanFailure> ! {read<S>, commit<S>, release<S>}
    return match refineModulus(bits)
        Ok(params) -> match beginTallyKey(params, p1)
            Ok(keyLease) -> match decryptTally(keyLease, snap, p2)
                Ok(plain) -> match verifyTally(plain, bundle)
                    Ok(verified) -> Ok(releaseTally(verified, rp))
                    Err(f) -> Err(f)
                end
                Err(f) -> Err(f)
            end
            Err(f) -> Err(f)
        end
        Err(f) -> Err(f)
    end
end

export refrain singleAbort<S: Scope>(
    p1: CommitPermit<S>
) -> Result<CleanReceipt, CleanFailure> ! {commit<S>}
    params = checkStaticModulus::<4096>()
    return match beginTallyKey(params, p1)
        Ok(keyLease) -> Ok(abortTallyKey(keyLease))
        Err(f) -> Err(f)
    end
end

decision modeIsThreshold(m: Mode) -> Bool ! {}
    return match m
        SingleAuthority -> false
        LocalThreshold -> true
        ExternalThreshold -> true
    end
end
`

func TestEmitGoCustodyDeterministicAndNarrowAPI(t *testing.T) {
	sum := sha256.Sum256([]byte(sampleCustodyProgram))
	wantDigest := hex.EncodeToString(sum[:])

	var baseline []byte
	for i := 0; i < 4; i++ {
		mod := checkRecheckCustody(t, sampleCustodyProgram)
		out, diag := codegen.EmitGoCustody(mod, codegen.CustodyOptions{
			Package:      "custody",
			SourceDigest: wantDigest,
		})
		if diag != nil {
			t.Fatalf("EmitGoCustody run %d failed: %s", i, diag.Error())
		}
		if i == 0 {
			baseline = out
		} else if !bytes.Equal(baseline, out) {
			t.Fatalf("EmitGoCustody produced non-deterministic output on run %d", i)
		}
	}

	text := string(baseline)
	lines := strings.Split(text, "\n")
	if len(lines) < 4 {
		t.Fatalf("generated output too short:\n%s", text)
	}
	if lines[0] != "// Code generated by faric from Fari source 4. DO NOT EDIT." {
		t.Fatalf("unexpected banner line 1: %q", lines[0])
	}
	if lines[1] != "// Source SHA256: "+wantDigest {
		t.Fatalf("unexpected banner line 2: %q", lines[1])
	}
	if !strings.Contains(text, `const CustodyABI = "fari.custody/1"`) {
		t.Fatalf("missing CustodyABI constant")
	}
	if !strings.Contains(text, `const CustodyProfile = "go-custody-v1"`) {
		t.Fatalf("missing CustodyProfile constant")
	}
	if strings.Contains(text, "boolIdx") || strings.Contains(text, "table_") {
		t.Fatalf("custody output must never emit switch-table lowering")
	}

	// Parse generated Go AST and enforce narrow package-private custody API:
	// - zero exported custody handle types/constructors/accessors,
	// - zero .Bytes()/.Value() accessors,
	// - closed unexported custodyHost interface with exactly 14 methods and no []byte/string/any.
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "accord_gen.go", baseline, parser.ParseComments)
	if err != nil {
		t.Fatalf("generated Go failed to parse: %v\n%s", err, text)
	}

	allowedExportedTypes := map[string]bool{"Mode": true}
	var hostIface *ast.InterfaceType
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, sp := range d.Specs {
				switch s := sp.(type) {
				case *ast.TypeSpec:
					if s.Name.Name == "custodyHost" {
						if it, ok := s.Type.(*ast.InterfaceType); ok {
							hostIface = it
						}
					}
					if s.Name.IsExported() && !allowedExportedTypes[s.Name.Name] {
						t.Errorf("unexpected exported type %q in generated custody driver", s.Name.Name)
					}
				case *ast.ValueSpec:
					for _, nm := range s.Names {
						if d.Tok == token.VAR && nm.IsExported() {
							t.Errorf("unexpected exported var %q in generated custody driver", nm.Name)
						}
					}
				}
			}
		case *ast.FuncDecl:
			if d.Recv == nil {
				if d.Name.IsExported() {
					t.Errorf("unexpected exported top-level func %q in generated custody driver", d.Name.Name)
				}
			} else {
				if d.Name.Name == "Bytes" || d.Name.Name == "Value" || d.Name.Name == "RawBytes" {
					t.Errorf("forbidden raw-byte/value accessor method %q generated", d.Name.Name)
				}
			}
		}
	}
	if hostIface == nil {
		t.Fatalf("missing unexported custodyHost interface")
	}
	if len(hostIface.Methods.List) != 14 {
		t.Fatalf("expected closed 14-method custodyHost interface, got %d methods", len(hostIface.Methods.List))
	}
	for _, m := range hostIface.Methods.List {
		ft, ok := m.Type.(*ast.FuncType)
		if !ok {
			continue
		}
		checkNoRaw := func(fl *ast.FieldList) {
			if fl == nil {
				return
			}
			for _, fld := range fl.List {
				var buf bytes.Buffer
				ast.Inspect(fld.Type, func(n ast.Node) bool {
					if id, ok := n.(*ast.Ident); ok && (id.Name == "byte" || id.Name == "string" || id.Name == "any") {
						buf.WriteString(id.Name + " ")
					}
					return true
				})
				if buf.Len() > 0 {
					t.Errorf("custodyHost method %s must not accept/return raw byte/string/any types (found %q)", m.Names[0].Name, buf.String())
				}
			}
		}
		checkNoRaw(ft.Params)
		checkNoRaw(ft.Results)
	}
}

func TestEmitGoCustodyCompileAndExecuteDriver(t *testing.T) {
	sum := sha256.Sum256([]byte(sampleCustodyProgram))
	wantDigest := hex.EncodeToString(sum[:])
	mod := checkRecheckCustody(t, sampleCustodyProgram)

	genGo, diag := codegen.EmitGoCustody(mod, codegen.CustodyOptions{
		Package:      "custody",
		SourceDigest: wantDigest,
	})
	if diag != nil {
		t.Fatalf("EmitGoCustody failed: %s", diag.Error())
	}

	tmpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module example.com/custodytest\n\ngo 1.24\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "accord_gen.go"), genGo, 0600); err != nil {
		t.Fatal(err)
	}

	driverTestSrc := `package custody

import (
	"encoding/json"
	"fmt"
	"testing"
)

type mockHost struct {
	calls           []string
	badReturnScope  bool
	nextSlot        uint64
}

func (m *mockHost) alloc() uint64 {
	m.nextSlot++
	return m.nextSlot + 10
}

func (m *mockHost) outScope(in uint64) uint64 {
	if m.badReturnScope {
		return in + 999
	}
	return in
}

func (m *mockHost) beginSetup(params custodyParams, permit commitPermit) (custodyResult[dealerSecret, cleanFailure], error) {
	m.calls = append(m.calls, fmt.Sprintf("beginSetup:%d/%d/%d", params.modulusBits(), params.threshold(), params.authorities()))
	sc, _, _, _ := permit.handleMeta()
	ds, err := mintDealerSecretHandle(m.outScope(sc), m.alloc(), 1)
	if err != nil {
		return custodyResult[dealerSecret, cleanFailure]{}, err
	}
	return custodyOk[dealerSecret, cleanFailure](ds), nil
}

func (m *mockHost) finishSetup(secret dealerSecret, permit commitPermit) (custodyResult[publicBundle, cleanFailure], error) {
	m.calls = append(m.calls, "finishSetup")
	sc, _, _, _ := secret.handleMeta()
	pb, err := mintPublicBundleHandle(m.outScope(sc), m.alloc(), 1)
	if err != nil {
		return custodyResult[publicBundle, cleanFailure]{}, err
	}
	return custodyOk[publicBundle, cleanFailure](pb), nil
}

func (m *mockHost) abortSetup(secret dealerSecret) (cleanReceipt, error) {
	m.calls = append(m.calls, "abortSetup")
	return mintCleanReceiptHandle(m.alloc(), 1)
}

func (m *mockHost) contribute(lease shareLease, snap custodySnapshot, permit commitPermit) (nextLeaseOrClosed, error) {
	m.calls = append(m.calls, "contribute")
	sc, _, _, _ := lease.handleMeta()
	return mintNextLeaseOrClosedHandle(m.outScope(sc), m.alloc(), 1)
}

func (m *mockHost) closeLease(lease shareLease) (cleanReceipt, error) {
	m.calls = append(m.calls, "closeLease")
	return mintCleanReceiptHandle(m.alloc(), 1)
}

func (m *mockHost) closeNextLease(next nextLeaseOrClosed) (cleanReceipt, error) {
	m.calls = append(m.calls, "closeNextLease")
	return mintCleanReceiptHandle(m.alloc(), 1)
}

func (m *mockHost) verifyCiphertext(ct ciphertext, bundle publicBundle) (custodyResult[ciphertext, cleanFailure], error) {
	m.calls = append(m.calls, "verifyCiphertext")
	return custodyOk[ciphertext, cleanFailure](ct), nil
}

func (m *mockHost) verifyShareProof(proof shareProof, snap custodySnapshot, bundle publicBundle) (custodyResult[shareProof, cleanFailure], error) {
	m.calls = append(m.calls, "verifyShareProof")
	return custodyOk[shareProof, cleanFailure](proof), nil
}

func (m *mockHost) combineTally(snap custodySnapshot, bundle publicBundle, permit commitPermit) (custodyResult[plaintextTally, cleanFailure], error) {
	m.calls = append(m.calls, "combineTally")
	sc, _, _, _ := snap.handleMeta()
	pt, err := mintPlaintextTallyHandle(m.outScope(sc), m.alloc(), 1)
	if err != nil {
		return custodyResult[plaintextTally, cleanFailure]{}, err
	}
	return custodyOk[plaintextTally, cleanFailure](pt), nil
}

func (m *mockHost) beginTallyKey(params custodyParams, permit commitPermit) (custodyResult[tallyKeyLease, cleanFailure], error) {
	m.calls = append(m.calls, fmt.Sprintf("beginTallyKey:%d", params.modulusBits()))
	sc, _, _, _ := permit.handleMeta()
	kl, err := mintTallyKeyLeaseHandle(m.outScope(sc), m.alloc(), 1)
	if err != nil {
		return custodyResult[tallyKeyLease, cleanFailure]{}, err
	}
	return custodyOk[tallyKeyLease, cleanFailure](kl), nil
}

func (m *mockHost) decryptTally(lease tallyKeyLease, snap custodySnapshot, permit commitPermit) (custodyResult[plaintextTally, cleanFailure], error) {
	m.calls = append(m.calls, "decryptTally")
	sc, _, _, _ := lease.handleMeta()
	pt, err := mintPlaintextTallyHandle(m.outScope(sc), m.alloc(), 1)
	if err != nil {
		return custodyResult[plaintextTally, cleanFailure]{}, err
	}
	return custodyOk[plaintextTally, cleanFailure](pt), nil
}

func (m *mockHost) abortTallyKey(lease tallyKeyLease) (cleanReceipt, error) {
	m.calls = append(m.calls, "abortTallyKey")
	return mintCleanReceiptHandle(m.alloc(), 1)
}

func (m *mockHost) verifyTally(tally plaintextTally, bundle publicBundle) (custodyResult[verifiedTally, cleanFailure], error) {
	m.calls = append(m.calls, "verifyTally")
	sc, _, _, _ := tally.handleMeta()
	vt, err := mintVerifiedTallyHandle(m.outScope(sc), m.alloc(), 1)
	if err != nil {
		return custodyResult[verifiedTally, cleanFailure]{}, err
	}
	return custodyOk[verifiedTally, cleanFailure](vt), nil
}

func (m *mockHost) releaseTally(tally verifiedTally, permit releasePermit) (publishedTally, error) {
	m.calls = append(m.calls, "releaseTally")
	sc, _, _, _ := tally.handleMeta()
	return mintPublishedTallyHandle(m.outScope(sc), m.alloc(), 1)
}

func TestDriverEndToEndAndRuntimeGuards(t *testing.T) {
	if CustodyABI != "fari.custody/1" {
		t.Fatalf("unexpected ABI %q", CustodyABI)
	}
	if _, err := newCustodyDriver(nil); err == nil {
		t.Fatalf("expected error on nil custodyHost")
	}

	host := &mockHost{}
	drv, err := newCustodyDriver(host)
	if err != nil {
		t.Fatalf("newCustodyDriver: %v", err)
	}

	p1, _ := mintCommitPermitHandle(7, 100, 1)
	p2, _ := mintCommitPermitHandle(7, 101, 1)
	pOther, _ := mintCommitPermitHandle(8, 102, 1)

	// 1. Static threshold setup succeeds and validates params.
	res, err := drv.ThresholdSetupStatic(3072, 2, 3, p1, p2)
	if err != nil || !res.isOk() {
		t.Fatalf("ThresholdSetupStatic(3072,2,3) failed: res=%v err=%v", res, err)
	}
	// Static guard still rejects invalid runtime Nat params.
	if _, err := drv.ThresholdSetupStatic(3073, 2, 3, p1, p2); err == nil {
		t.Fatalf("expected runtime rejection of odd modulus 3073")
	}

	// 2. Dynamic refineParams boundary matrix: valid vs invalid.
	validParams := [][3]uint64{{3072, 2, 2}, {4096, 3, 5}, {8192, 64, 64}}
	for _, vp := range validParams {
		r, err := drv.ThresholdSetupDynamic(vp[0], vp[1], vp[2], p1, p2)
		if err != nil || !r.isOk() {
			t.Fatalf("ThresholdSetupDynamic(%v) expected Ok, got err=%v", vp, err)
		}
	}
	invalidParams := [][3]uint64{
		{0, 2, 3}, {3071, 2, 3}, {3073, 2, 3}, {8193, 2, 3},
		{3072, 1, 3}, {3072, 4, 3}, {3072, 2, 65},
	}
	for _, ip := range invalidParams {
		r, err := drv.ThresholdSetupDynamic(ip[0], ip[1], ip[2], p1, p2)
		if err != nil {
			t.Fatalf("ThresholdSetupDynamic(%v) unexpected transport error: %v", ip, err)
		}
		if !r.isErr() {
			t.Fatalf("ThresholdSetupDynamic(%v) expected CleanFailure Err, got Ok", ip)
		}
	}

	// 3. Zero-value handle rejection and cross-scope rejection before host call.
	callsBefore := len(host.calls)
	if _, err := drv.ThresholdSetupDynamic(3072, 2, 3, commitPermit{}, p2); err == nil {
		t.Fatalf("expected error on zero commitPermit")
	}
	if _, err := drv.ThresholdSetupDynamic(3072, 2, 3, p1, pOther); err == nil {
		t.Fatalf("expected error on cross-scope commitPermits (7 vs 8)")
	}
	if len(host.calls) != callsBefore {
		t.Fatalf("host must not be invoked when zero-value or cross-scope check fails")
	}

	// 4. Host returning wrong scope is rejected by driver defense-in-depth.
	host.badReturnScope = true
	if _, err := drv.ThresholdSetupDynamic(3072, 2, 3, p1, p2); err == nil {
		t.Fatalf("expected error when host returns handle with mismatched scope")
	}
	host.badReturnScope = false

	// 5. Full share step, verify/combine/release, single-authority decrypt/abort.
	lease, _ := mintShareLeaseHandle(7, 200, 1)
	snap, _ := mintCustodySnapshotHandle(7, 201, 1)
	ct, _ := mintCiphertextHandle(7, 202, 1)
	proof, _ := mintShareProofHandle(7, 203, 1)
	bundle, _ := mintPublicBundleHandle(7, 204, 1)
	rp, _ := mintReleasePermitHandle(7, 205, 1)

	if rec, err := drv.ShareStep(lease, snap, p1); err != nil || rec.Validate() != nil {
		t.Fatalf("ShareStep failed: %v", err)
	}
	if rec, err := drv.ShareClose(lease); err != nil || rec.Validate() != nil {
		t.Fatalf("ShareClose failed: %v", err)
	}
	if pubRes, err := drv.VerifyCombineRelease(ct, proof, snap, bundle, p1, rp); err != nil || !pubRes.isOk() {
		t.Fatalf("VerifyCombineRelease failed: %v", err)
	}
	if singleRes, err := drv.SingleDecryptRelease(4096, snap, bundle, p1, p2, rp); err != nil || !singleRes.isOk() {
		t.Fatalf("SingleDecryptRelease failed: %v", err)
	}
	if abortRes, err := drv.SingleAbort(p1); err != nil || !abortRes.isOk() {
		t.Fatalf("SingleAbort failed: %v", err)
	}
	if isT, err := drv.ModeIsThreshold(ModeLocalThreshold); err != nil || !isT {
		t.Fatalf("ModeIsThreshold(LocalThreshold) = %v, %v", isT, err)
	}

	// 6. Redaction & serialization refusal for handles, params, results, and driver.
	ds, _ := mintDealerSecretHandle(7, 300, 1)
	params, _ := newCustodyParams(3072, 2, 3)
	for _, item := range []any{ds, lease, p1, rp, bundle, params, res, drv} {
		if got := fmt.Sprint(item); got != "<custody:redacted>" {
			t.Fatalf("expected <custody:redacted> from Sprint(%T), got %q", item, got)
		}
		if got := fmt.Sprintf("%#v", item); got != "<custody:redacted>" {
			t.Fatalf("expected <custody:redacted> from GoString(%T), got %q", item, got)
		}
		if _, err := json.Marshal(item); err == nil {
			t.Fatalf("expected json.Marshal(%T) to fail", item)
		}
	}
}
`
	if err := os.WriteFile(filepath.Join(tmpDir, "driver_test.go"), []byte(driverTestSrc), 0600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("go", "test", "-v", "-count=1", "./...")
	cmd.Dir = tmpDir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generated Go custody driver test failed: %v\n%s", err, string(out))
	}
}

func TestCustodyIRRejectedByOtherBackendsAndUnrechecked(t *testing.T) {
	mod := checkRecheckCustody(t, sampleCustodyProgram)

	t.Run("EmitGoCustody_rejects_unrechecked_IR", func(t *testing.T) {
		unrechecked := *mod
		unrechecked.Admission.Rechecked = false
		if _, d := codegen.EmitGoCustody(&unrechecked, codegen.CustodyOptions{Package: "custody"}); d == nil {
			t.Fatalf("expected EmitGoCustody to reject un-rechecked IR")
		} else if d.Code != spec.ErrProof {
			t.Fatalf("expected F4-PROOF, got %s", d.Error())
		}
	})

	t.Run("EmitGoCustody_rejects_bad_package_names", func(t *testing.T) {
		for _, pkg := range []string{"", "_", "main", "123bad"} {
			if _, d := codegen.EmitGoCustody(mod, codegen.CustodyOptions{Package: pkg}); d == nil {
				t.Fatalf("expected EmitGoCustody to reject package %q", pkg)
			}
		}
	})

	t.Run("EmitGoCustody_rejects_user_opaque_type", func(t *testing.T) {
		src := `fari 4
opaque BadSecret = Bytes<1, 32>
export refrain id(x: BadSecret) -> BadSecret ! {}
    return x
end
`
		badMod := checkRecheckCustody(t, src)
		if _, d := codegen.EmitGoCustody(badMod, codegen.CustodyOptions{Package: "custody"}); d == nil {
			t.Fatalf("expected EmitGoCustody to reject user opaque type")
		} else if d.Code != spec.ErrTarget {
			t.Fatalf("expected F4-TARGET, got %s", d.Error())
		}
	})

	t.Run("EmitGoLibrary_rejects_custody_IR", func(t *testing.T) {
		if _, d := codegen.EmitGoLibrary(mod, codegen.LibraryOptions{Package: "lib"}); d == nil {
			t.Fatalf("expected EmitGoLibrary to reject custody IR")
		} else if d.Code != spec.ErrTarget {
			t.Fatalf("expected F4-TARGET, got %s", d.Error())
		}
	})

	t.Run("EmitGoExec_rejects_custody_IR", func(t *testing.T) {
		if _, d := codegen.EmitGoExec(mod, []byte(sampleCustodyProgram), ""); d == nil {
			t.Fatalf("expected EmitGoExec to reject custody IR")
		} else if d.Code != spec.ErrTarget {
			t.Fatalf("expected F4-TARGET, got %s", d.Error())
		}
	})

	t.Run("BuildBackendPlan_rejects_custody_IR_and_target", func(t *testing.T) {
		for _, target := range []spec.TargetKind{
			spec.TargetGoCustody,
			spec.TargetGoLibrary,
			spec.TargetSwift,
			spec.TargetJS,
			spec.TargetPython,
		} {
			if _, d := codegen.BuildBackendPlan(mod, codegen.PlanOptions{Target: target}); d == nil {
				t.Fatalf("expected BuildBackendPlan(%s) to reject custody IR", target)
			} else if d.Code != spec.ErrTarget {
				t.Fatalf("expected F4-TARGET for %s, got %s", target, d.Error())
			}
		}
	})

	t.Run("interp_rejects_custody_IR", func(t *testing.T) {
		if _, err := interp.Eval(mod, "modeIsThreshold", nil, interp.Config{}); err == nil {
			t.Fatalf("expected interp.Eval to reject custody IR")
		}
		if _, err := interp.EvalModule(mod, interp.Config{}); err == nil {
			t.Fatalf("expected interp.EvalModule to reject custody IR")
		}
	})

	t.Run("EmitGoCustody_rejects_IRAbort_and_IRUsing", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body spec.ExprIR
		}{
			{"IRAbort", &spec.IRAbort{Type: &spec.TPrim{Kind: spec.PrimNever}}},
			{"IRUsing", &spec.IRUsing{
				Name:   "u",
				Origin: "u#1",
				Value:  &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: &spec.TPrim{Kind: spec.PrimBool}},
				Body:   &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: &spec.TPrim{Kind: spec.PrimBool}},
				Type:   &spec.TPrim{Kind: spec.PrimBool},
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				bad := *mod
				bad.Refrains = append([]spec.RefrainIR(nil), mod.Refrains...)
				bad.Refrains = append(bad.Refrains, spec.RefrainIR{
					Name:    "bad_" + tc.name,
					Ret:     &spec.TPrim{Kind: spec.PrimBool},
					Effects: spec.PureEffects(),
					Body:    tc.body,
				})
				if _, d := codegen.EmitGoCustody(&bad, codegen.CustodyOptions{Package: "custody"}); d == nil {
					t.Fatalf("expected EmitGoCustody to reject %s", tc.name)
				} else if d.Code != spec.ErrTarget {
					t.Fatalf("expected F4-TARGET for %s, got %s", tc.name, d.Error())
				}
			})
		}
	})
}

func TestEmitGoCustodyPrivacyBoundariesAndCheckedArith(t *testing.T) {
	const src = `fari 4

record PermitBox<S: Scope>
    p: CommitPermit<S>
end

type MyPermit<S: Scope> = CommitPermit<S>
type BoxAlias<S: Scope> = PermitBox<S>

export refrain genericWrap<T: Data, S: Scope>(x: T, p: MyPermit<S>) -> (T, BoxAlias<S>) ! {}
    return (x, PermitBox(p))
end

export refrain useGeneric<S: Scope>(v: Range<0, 100>, p: MyPermit<S>) -> (Range<0, 100>, BoxAlias<S>) ! {}
    return genericWrap::<Range<0, 100>, S>(v, p)
end

export refrain safeAdd(a: UInt, b: UInt) -> Result<UInt, RangeError> ! {}
    return checked_add(a, b)
end

export refrain safeSub(a: UInt, b: UInt) -> Result<UInt, RangeError> ! {}
    return checked_sub(a, b)
end

export refrain safeMul(a: UInt, b: UInt) -> Result<UInt, RangeError> ! {}
    return checked_mul(a, b)
end

export refrain safeDiv(a: UInt, b: UInt) -> Result<UInt, RangeError> ! {}
    return checked_div(a, b)
end
`
	mod := checkRecheckCustody(t, src)
	genGo, diag := codegen.EmitGoCustody(mod, codegen.CustodyOptions{
		Package:      "custody",
		SourceDigest: strings.Repeat("a", 64),
	})
	if diag != nil {
		t.Fatalf("EmitGoCustody failed: %s", diag.Error())
	}

	// Verify ZERO exported types or top-level funcs leak private handles/permits/driver.
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "privacy_gen.go", genGo, parser.ParseComments)
	if err != nil {
		t.Fatalf("generated Go failed to parse: %v\n%s", err, string(genGo))
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, sp := range d.Specs {
				if ts, ok := sp.(*ast.TypeSpec); ok && ts.Name.IsExported() {
					t.Errorf("private alias/record leaked as exported type %q", ts.Name.Name)
				}
			}
		case *ast.FuncDecl:
			if d.Recv == nil && d.Name.IsExported() {
				t.Errorf("generic refrain leaked as exported top-level func %q", d.Name.Name)
			}
		}
	}

	// Compile & execute generated code to verify checked_add/sub/mul/div and genericWrap.
	tmpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module example.com/custodypriv\n\ngo 1.24\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "privacy_gen.go"), genGo, 0600); err != nil {
		t.Fatal(err)
	}
	testSrc := `package custody

import (
	"math"
	"testing"
)

type stubHost struct{}

func (stubHost) beginSetup(custodyParams, commitPermit) (custodyResult[dealerSecret, cleanFailure], error) { panic("unused") }
func (stubHost) finishSetup(dealerSecret, commitPermit) (custodyResult[publicBundle, cleanFailure], error) { panic("unused") }
func (stubHost) abortSetup(dealerSecret) (cleanReceipt, error) { panic("unused") }
func (stubHost) contribute(shareLease, custodySnapshot, commitPermit) (nextLeaseOrClosed, error) { panic("unused") }
func (stubHost) closeLease(shareLease) (cleanReceipt, error) { panic("unused") }
func (stubHost) closeNextLease(nextLeaseOrClosed) (cleanReceipt, error) { panic("unused") }
func (stubHost) verifyCiphertext(ciphertext, publicBundle) (custodyResult[ciphertext, cleanFailure], error) { panic("unused") }
func (stubHost) verifyShareProof(shareProof, custodySnapshot, publicBundle) (custodyResult[shareProof, cleanFailure], error) { panic("unused") }
func (stubHost) combineTally(custodySnapshot, publicBundle, commitPermit) (custodyResult[plaintextTally, cleanFailure], error) { panic("unused") }
func (stubHost) beginTallyKey(custodyParams, commitPermit) (custodyResult[tallyKeyLease, cleanFailure], error) { panic("unused") }
func (stubHost) decryptTally(tallyKeyLease, custodySnapshot, commitPermit) (custodyResult[plaintextTally, cleanFailure], error) { panic("unused") }
func (stubHost) abortTallyKey(tallyKeyLease) (cleanReceipt, error) { panic("unused") }
func (stubHost) verifyTally(plaintextTally, publicBundle) (custodyResult[verifiedTally, cleanFailure], error) { panic("unused") }
func (stubHost) releaseTally(verifiedTally, releasePermit) (publishedTally, error) { panic("unused") }

func TestCheckedArithAndPrivateAliases(t *testing.T) {
	drv, err := newCustodyDriver(stubHost{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := mintCommitPermitHandle(3, 11, 1)
	if err != nil {
		t.Fatal(err)
	}
	wrapped, err := drv.UseGeneric(42, p)
	if err != nil || wrapped.F0 != 42 || wrapped.F1.Validate() != nil {
		t.Fatalf("UseGeneric failed: %v, %v", wrapped, err)
	}

	if r, err := drv.SafeAdd(10, 20); err != nil {
		t.Fatal(err)
	} else if v, ok := r.okValue(); !ok || v != 30 {
		t.Fatalf("SafeAdd(10,20) = (%d, %v)", v, ok)
	}
	if r, err := drv.SafeAdd(math.MaxUint64, 1); err != nil || !r.isErr() {
		t.Fatalf("SafeAdd(MaxUint64,1) expected RangeError Err, got err=%v", err)
	}
	if r, err := drv.SafeSub(20, 5); err != nil {
		t.Fatal(err)
	} else if v, ok := r.okValue(); !ok || v != 15 {
		t.Fatalf("SafeSub(20,5) = (%d, %v)", v, ok)
	}
	if r, err := drv.SafeSub(5, 20); err != nil || !r.isErr() {
		t.Fatalf("SafeSub(5,20) expected RangeError Err, got err=%v", err)
	}
	if r, err := drv.SafeMul(6, 7); err != nil {
		t.Fatal(err)
	} else if v, ok := r.okValue(); !ok || v != 42 {
		t.Fatalf("SafeMul(6,7) = (%d, %v)", v, ok)
	}
	if r, err := drv.SafeMul(math.MaxUint64, 2); err != nil || !r.isErr() {
		t.Fatalf("SafeMul(MaxUint64,2) expected RangeError Err, got err=%v", err)
	}
	if r, err := drv.SafeDiv(42, 6); err != nil {
		t.Fatal(err)
	} else if v, ok := r.okValue(); !ok || v != 7 {
		t.Fatalf("SafeDiv(42,6) = (%d, %v)", v, ok)
	}
	if r, err := drv.SafeDiv(42, 0); err != nil || !r.isErr() {
		t.Fatalf("SafeDiv(42,0) expected RangeError Err, got err=%v", err)
	}
}
`
	if err := os.WriteFile(filepath.Join(tmpDir, "privacy_test.go"), []byte(testSrc), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-v", "-count=1", "./...")
	cmd.Dir = tmpDir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated privacy & checked-arith driver test failed: %v\n%s", err, string(out))
	}
}
