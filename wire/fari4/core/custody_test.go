package core_test

import (
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari4/cost"
	"github.com/WillBeebe/fari/wire/fari4/sessions"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/spelling"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
	"github.com/WillBeebe/fari/wire/fari4/uses"
)

func fullCustodyDeps() spec.CheckerDeps {
	return spec.CheckerDeps{
		Bounds:   bounds.NewProver(),
		Uses:     uses.NewChecker(),
		Sessions: sessions.NewChecker(),
		Codecs:   spelling.NewRegistry(),
		Cost:     cost.NewAnalyzer(),
	}
}

func checkAndRecheckCustody(t *testing.T, src string, prof spec.Profile) (*spec.ModuleIR, spec.DiagList) {
	t.Helper()
	f, pDiags := syntax.Parse([]byte(src), "custody_test.fari", prof)
	if pDiags.HasErrors() {
		return nil, pDiags
	}
	deps := fullCustodyDeps()
	mod, cDiags := core.Check(f, deps, prof)
	if cDiags.HasErrors() {
		return mod, cDiags
	}
	rDiags := core.Recheck(mod, deps, prof)
	return mod, rDiags
}

const fullCustodyLifecycleSrc = `fari 4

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

export refrain thresholdSetupAndAbort<S: Scope>(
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

export refrain shareStepAndClose<S: Scope>(
    lease: ShareLease<S>,
    snap: CustodySnapshot<S>,
    p: CommitPermit<S>
) -> CleanReceipt ! {commit<S>}
    next = contribute(lease, snap, p)
    return closeNextLease(next)
end

export refrain shareAbort<S: Scope>(
    lease: ShareLease<S>
) -> CleanReceipt ! {commit<S>}
    return closeLease(lease)
end

export refrain verifyAndReleaseThreshold<S: Scope>(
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

export refrain singleAuthorityDecrypt<S: Scope>(
    snap: CustodySnapshot<S>,
    bundle: PublicBundle<S>,
    p1: CommitPermit<S>,
    p2: CommitPermit<S>,
    rp: ReleasePermit<S, {Auditor}>
) -> Result<PublishedTally<S> @ {Auditor}, CleanFailure> ! {read<S>, commit<S>, release<S>}
    params = checkStaticModulus::<4096>()
    return match beginTallyKey(params, p1)
        Ok(keyLease) -> match decryptTally(keyLease, snap, p2)
            Ok(plain) -> match verifyTally(plain, bundle)
                Ok(verified) -> Ok(releaseTally(verified, rp))
                Err(f) -> Err(f)
            end
            Err(f) -> Err(f)
        end
        Err(f) -> Err(f)
    end
end

export refrain directAudienceRelease<S: Scope>(
    verified: VerifiedTally<S>,
    rp: ReleasePermit<S, {Auditor}>
) -> PublishedTally<S> @ {Auditor} ! {release<S>}
    return releaseTally(verified, rp)
end

export refrain singleAuthorityAbort<S: Scope>(
    bits: Range<0, 16384>,
    p1: CommitPermit<S>
) -> Result<CleanReceipt, CleanFailure> ! {commit<S>}
    return match refineModulus(bits)
        Ok(params) -> match beginTallyKey(params, p1)
            Ok(keyLease) -> Ok(abortTallyKey(keyLease))
            Err(f) -> Err(f)
        end
        Err(f) -> Err(f)
    end
end

export refrain concreteBoundsMin<S: Scope>(p1: CommitPermit<S>, p2: CommitPermit<S>) -> Result<PublicBundle<S>, CleanFailure> ! {commit<S>}
    params = checkStaticParams::<3072, 2, 2>()
    return match beginSetup(params, p1)
        Ok(secret) -> finishSetup(secret, p2)
        Err(f) -> Err(f)
    end
end

export refrain concreteBoundsMax<S: Scope>(p1: CommitPermit<S>, p2: CommitPermit<S>) -> Result<PublicBundle<S>, CleanFailure> ! {commit<S>}
    params = checkStaticParams::<8192, 64, 64>()
    return match beginSetup(params, p1)
        Ok(secret) -> finishSetup(secret, p2)
        Err(f) -> Err(f)
    end
end
`

func TestCustodyPositiveLifecyclesAndRecheck(t *testing.T) {
	prof := spec.GoCustodyProfile()
	mod, diags := checkAndRecheckCustody(t, fullCustodyLifecycleSrc, prof)
	if diags.HasErrors() {
		t.Fatalf("expected valid custody lifecycle to pass Check+Recheck, got:\n%s", diags.Error())
	}
	if !mod.Admission.Admitted || !mod.Admission.Rechecked || !mod.Admission.ProofsOK {
		t.Fatalf("expected Admitted=true, Rechecked=true, ProofsOK=true; got %+v", mod.Admission)
	}
	if mod.Admission.Target != spec.TargetGoCustody {
		t.Fatalf("expected admission target %q, got %q", spec.TargetGoCustody, mod.Admission.Target)
	}
	if len(mod.Proofs) == 0 {
		t.Fatalf("expected ProofCerts emitted for static modulus/threshold constraints")
	}
}

func TestCustodyCompileFailCases(t *testing.T) {
	prof := spec.GoCustodyProfile()

	cases := []struct {
		name     string
		src      string
		wantCode spec.DiagCode // empty means any error
		wantSub  string
	}{
		{
			name: "odd_modulus_3073",
			src: `fari 4
export refrain bad() -> CustodyParams ! {}
    return checkStaticModulus::<3073>()
end
`,
			wantCode: spec.ErrBound,
		},
		{
			name: "modulus_below_min_3071",
			src: `fari 4
export refrain bad() -> CustodyParams ! {}
    return checkStaticModulus::<3071>()
end
`,
			wantCode: spec.ErrBound,
		},
		{
			name: "modulus_zero",
			src: `fari 4
export refrain bad() -> CustodyParams ! {}
    return checkStaticModulus::<0>()
end
`,
			wantCode: spec.ErrBound,
		},
		{
			name: "modulus_above_max_8193",
			src: `fari 4
export refrain bad() -> CustodyParams ! {}
    return checkStaticModulus::<8193>()
end
`,
			wantCode: spec.ErrBound,
		},
		{
			name: "generic_modulus_missing_Even",
			src: `fari 4
export refrain bad<B: Nat>() -> CustodyParams ! {} where 3072 <= B, B <= 8192
    return checkStaticModulus::<B>()
end
`,
			wantCode: spec.ErrBound,
		},
		{
			name: "threshold_below_2",
			src: `fari 4
export refrain bad() -> CustodyParams ! {}
    return checkStaticParams::<3072, 1, 3>()
end
`,
			wantCode: spec.ErrBound,
		},
		{
			name: "threshold_exceeds_authorities",
			src: `fari 4
export refrain bad() -> CustodyParams ! {}
    return checkStaticParams::<3072, 4, 3>()
end
`,
			wantCode: spec.ErrBound,
		},
		{
			name: "authorities_exceed_64",
			src: `fari 4
export refrain bad() -> CustodyParams ! {}
    return checkStaticParams::<3072, 2, 65>()
end
`,
			wantCode: spec.ErrBound,
		},
		{
			name: "swapped_nominal_ciphertext_as_shareproof",
			src: `fari 4
export refrain bad<S: Scope>(ct: Ciphertext<S>, snap: CustodySnapshot<S>, b: PublicBundle<S>) -> Result<ShareProof<S>, CleanFailure> ! {read<S>}
    return verifyShareProof(ct, snap, b)
end
`,
			wantCode: spec.ErrType,
		},
		{
			name: "swapped_nominal_plaintext_as_verified_tally",
			src: `fari 4
export refrain bad<S: Scope>(pt: PlaintextTally<S>, rp: ReleasePermit<S>) -> PublishedTally<S> ! {release<S>}
    return releaseTally(pt, rp)
end
`,
			wantCode: spec.ErrType,
		},
		{
			name: "swapped_nominal_dealer_secret_as_share_lease",
			src: `fari 4
export refrain bad<S: Scope>(s: DealerSecret<S>) -> CleanReceipt ! {commit<S>}
    return closeLease(s)
end
`,
			wantCode: spec.ErrType,
		},
		{
			name: "shadow_reserved_type_DealerSecret",
			src: `fari 4
type DealerSecret = Range<0, 10>
export refrain id(x: Range<0, 10>) -> Range<0, 10> ! {}
    return x
end
`,
			wantCode: spec.ErrAuth,
		},
		{
			name: "shadow_reserved_record_ShareLease",
			src: `fari 4
record ShareLease
    id: Range<0, 10>
end
`,
			wantCode: spec.ErrAuth,
		},
		{
			name: "shadow_reserved_choice_Ciphertext",
			src: `fari 4
choice Ciphertext
    Fake
end
`,
			wantCode: spec.ErrAuth,
		},
		{
			name: "shadow_reserved_op_finishSetup",
			src: `fari 4
export refrain finishSetup(x: Bool) -> Bool ! {}
    return x
end
`,
			wantCode: spec.ErrAuth,
		},
		{
			name: "linear_discard_DealerSecret",
			src: `fari 4
export refrain bad<S: Scope>(s: DealerSecret<S>) -> Bool ! {}
    return true
end
`,
			wantCode: spec.ErrUse,
		},
		{
			name: "linear_double_use_DealerSecret",
			src: `fari 4
export refrain bad<S: Scope>(s: DealerSecret<S>) -> CleanReceipt ! {commit<S>}
    r1 = abortSetup(s)
    return abortSetup(s)
end
`,
			wantCode: spec.ErrUse,
		},
		{
			name: "linear_discard_ShareLease",
			src: `fari 4
export refrain bad<S: Scope>(l: ShareLease<S>) -> Bool ! {}
    return false
end
`,
			wantCode: spec.ErrUse,
		},
		{
			name: "linear_discard_NextLeaseOrClosed",
			src: `fari 4
export refrain bad<S: Scope>(l: ShareLease<S>, snap: CustodySnapshot<S>, p: CommitPermit<S>) -> Bool ! {commit<S>}
    next = contribute(l, snap, p)
    return true
end
`,
			wantCode: spec.ErrUse,
		},
		{
			name: "linear_discard_TallyKeyLease",
			src: `fari 4
export refrain bad<S: Scope>(k: TallyKeyLease<S>) -> Bool ! {}
    return true
end
`,
			wantCode: spec.ErrUse,
		},
		{
			name: "linear_branch_asymmetry_DealerSecret",
			src: `fari 4
export refrain bad<S: Scope>(flag: Bool, s: DealerSecret<S>) -> Bool ! {commit<S>}
    if flag
        r = abortSetup(s)
        return true
    end
    return false
end
`,
			wantCode: spec.ErrUse,
		},
		{
			name: "linear_explicit_drop_DealerSecret",
			src: `fari 4
export refrain bad<S: Scope>(s: DealerSecret<S>) -> Unit ! {}
    return drop(s)
end
`,
			wantCode: spec.ErrUse,
		},
		{
			name: "linear_copy_DealerSecret",
			src: `fari 4
export refrain bad<S: Scope>(s: DealerSecret<S>) -> CleanReceipt ! {commit<S>}
    s2 = copy(s)
    r = abortSetup(s2)
    return abortSetup(s)
end
`,
			wantCode: spec.ErrUse,
		},
		{
			name: "try_leaks_live_DealerSecret",
			src: `fari 4
export refrain bad<S: Scope>(s: DealerSecret<S>, res: Result<Bool, CleanFailure>) -> CleanReceipt ! {commit<S>, fail<bad>}
    ok = try res
    return abortSetup(s)
end
`,
			wantCode: spec.ErrUse,
		},
		{
			name: "equality_forbidden_on_opaque_custody_handle",
			src: `fari 4
export refrain bad<S: Scope>(a: Ciphertext<S>, b: Ciphertext<S>) -> Bool ! {}
    return a == b
end
`,
			wantCode: spec.ErrType,
		},
		{
			name: "cross_scope_finishSetup",
			src: `fari 4
export refrain bad<S1: Scope, S2: Scope>(s: DealerSecret<S1>, p: CommitPermit<S2>) -> Result<PublicBundle<S1>, CleanFailure> ! {commit<S1>, commit<S2>}
    return finishSetup(s, p)
end
`,
			wantCode: spec.ErrScope,
		},
		{
			name: "cross_scope_releaseTally",
			src: `fari 4
export refrain bad<S1: Scope, S2: Scope>(v: VerifiedTally<S1>, rp: ReleasePermit<S2>) -> PublishedTally<S1> ! {release<S1>, release<S2>}
    return releaseTally(v, rp)
end
`,
			wantCode: spec.ErrScope,
		},
		{
			name: "unscoped_permit_rejected_in_custody",
			src: `fari 4
export refrain bad(p: CommitPermit) -> Bool ! {}
    return true
end
`,
			wantCode: spec.ErrScope,
		},
		{
			name: "fn_closure_captures_DealerSecret",
			src: `fari 4
export refrain bad<S: Scope>(s: DealerSecret<S>) -> Fn() -> CleanReceipt ! {commit<S>}
    return fn() -> abortSetup(s)
end
`,
			wantCode: spec.ErrFlow,
		},
		{
			name: "once_closure_captures_DealerSecret",
			src: `fari 4
export refrain bad<S: Scope>(s: DealerSecret<S>) -> Once() -> CleanReceipt ! {commit<S>}
    return once() -> abortSetup(s)
end
`,
			wantCode: spec.ErrFlow,
		},
		{
			name: "once_closure_captures_record_wrapping_PlaintextTally",
			src: `fari 4
record Box<S: Scope>
    tally: PlaintextTally<S>
end
export refrain bad<S: Scope>(b: Box<S>) -> Once() -> Bool ! {}
    return once() -> true
end
`,
			wantCode: "", // Wait: unused capture won't trigger, test actual capture below!
		},
		{
			name: "implicit_flow_secret_branch_into_releaseTally",
			src: `fari 4
export refrain bad<S: Scope>(secretFlag: Bool @ {Secret}, v1: VerifiedTally<S>, v2: VerifiedTally<S>, rp: ReleasePermit<S>) -> PublishedTally<S> ! {release<S>}
    if secretFlag
        return releaseTally(v1, rp)
    else
        return releaseTally(v2, rp)
    end
end
`,
			wantCode: spec.ErrFlow,
		},
		{
			name: "implicit_flow_secret_branch_into_fail",
			src: `fari 4
export refrain bad(secretFlag: Bool @ {Secret}) -> Bool ! {fail<denied>}
    if secretFlag
        fail denied "nope"
    end
    return true
end
`,
			wantCode: spec.ErrFlow,
		},
		{
			name: "implicit_flow_secret_branch_into_expect",
			src: `fari 4
export refrain bad(secretFlag: Bool @ {Secret}) -> Bool ! {}
    expect secretFlag
    return true
end
`,
			wantCode: spec.ErrFlow,
		},
		{
			name: "fail_message_secret_label",
			src: `fari 4
export refrain bad(msg: Utf8<1, 32> @ {Secret}) -> Bool ! {fail<denied>}
    fail denied msg
end
`,
			wantCode: spec.ErrFlow,
		},
		{
			name: "audience_mismatch_releaseTally_to_public",
			src: `fari 4
export refrain bad<S: Scope>(v: VerifiedTally<S>, rp: ReleasePermit<S, {Auditor}>) -> PublishedTally<S> ! {release<S>}
    return releaseTally(v, rp)
end
`,
			wantCode: spec.ErrFlow,
		},
		{
			name: "generic_release_banned_in_custody",
			src: `fari 4
export refrain bad<S: Scope>(rp: ReleasePermit<S>, x: Bool @ {Secret}) -> Bool ! {release<S>}
    return release(rp, x)
end
`,
			wantCode: spec.ErrTarget,
		},
		{
			name: "publish_banned_in_custody",
			src: `fari 4
export refrain bad<S: Scope>(rp: ReleasePermit<S>, x: Bool) -> Unit ! {publish<S>}
    return publish(rp, x)
end
`,
			wantCode: spec.ErrTarget,
		},
		{
			name: "play_cue_banned_in_custody",
			src: `fari 4
export refrain bad(x: Bool) -> Unit ! {play}
    return play_cue(x)
end
`,
			wantCode: spec.ErrTarget,
		},
		{
			name: "inspect_banned_in_custody",
			src: `fari 4
export refrain bad<S: Scope>(c: Ciphertext<S>) -> Bool ! {}
    x = inspect(c)
    return true
end
`,
			wantCode: spec.ErrTarget,
		},
		{
			name: "encode_banned_in_custody",
			src: `fari 4
export refrain bad(x: Bool) -> Seq<Glyph<16>, 0, 64> ! {}
    return encode(x)
end
`,
			wantCode: spec.ErrTarget,
		},
		{
			name: "checksum_banned_in_custody",
			src: `fari 4
export refrain bad(x: Bool) -> Range<0, 255> ! {}
    return checksum(x)
end
`,
			wantCode: spec.ErrTarget,
		},
		{
			name: "linear_discard_record_wrapping_DealerSecret",
			src: `fari 4
record Wrapped<S: Scope>
    sec: DealerSecret<S>
end
export refrain bad<S: Scope>(w: Wrapped<S>) -> Bool ! {}
    return true
end
`,
			wantCode: spec.ErrUse,
		},
		{
			name: "linear_discard_tuple_wrapping_DealerSecret",
			src: `fari 4
export refrain bad<S: Scope>(s: DealerSecret<S>) -> Bool ! {}
    pair = (s, true)
    return true
end
`,
			wantCode: spec.ErrUse,
		},
		{
			name: "fields_forbidden_on_record_wrapping_DealerSecret",
			src: `fari 4
record Wrapped<S: Scope>
    sec: DealerSecret<S>
end
export refrain bad<S: Scope>(w: Wrapped<S>) -> Bool ! {}
    m = fields(w)
    return true
end
`,
			wantCode: spec.ErrKind,
		},
		{
			name: "copy_field_projection_drops_sibling_DealerSecret",
			src: `fari 4
record Box<S: Scope>
    flag: Bool
    sec: DealerSecret<S>
end
export refrain bad<S: Scope>(b: Box<S>) -> Bool ! {}
    return b.flag
end
`,
			wantCode: spec.ErrUse,
		},
		{
			name: "linear_field_projection_drops_sibling_DealerSecret",
			src: `fari 4
record Pair<S: Scope>
    a: DealerSecret<S>
    b: DealerSecret<S>
end
export refrain bad<S: Scope>(p: Pair<S>) -> DealerSecret<S> ! {}
    return p.a
end
`,
			wantCode: spec.ErrUse,
		},
		{
			name: "using_cannot_close_DealerSecret",
			src: `fari 4
export refrain bad<S: Scope>(secret: DealerSecret<S>) -> Bool ! {}
    using s = secret
        return true
    end
end
`,
			wantCode: spec.ErrUse,
		},
		{
			name: "releaseTally_rejects_secret_tainted_VerifiedTally_after_branch_join",
			src: `fari 4
export refrain bad<S: Scope>(
    secretFlag: Bool @ {Secret},
    v1: VerifiedTally<S>,
    v2: VerifiedTally<S>,
    rp: ReleasePermit<S>
) -> PublishedTally<S> ! {release<S>}
    chosen = if secretFlag
        v1
    else
        v2
    end
    return releaseTally(chosen, rp)
end
`,
			wantCode: spec.ErrFlow,
		},
		{
			name: "releaseTally_rejects_widening_auditor_VerifiedTally_via_public_permit",
			src: `fari 4
export refrain bad<S: Scope>(
    v: VerifiedTally<S> @ {Auditor},
    rp: ReleasePermit<S>
) -> PublishedTally<S> ! {release<S>}
    return releaseTally(v, rp)
end
`,
			wantCode: spec.ErrFlow,
		},
		{
			name: "equality_forbidden_on_wrapped_Ciphertext_record_even_with_derives_Eq",
			src: `fari 4
record Wrap<S: Scope>
    c: Ciphertext<S>
end derives Eq
export refrain bad<S: Scope>(a: Wrap<S>, b: Wrap<S>) -> Bool ! {}
    return a == b
end
`,
			wantCode: spec.ErrType,
		},
		{
			name: "top_level_stmt_banned_in_custody",
			src: `fari 4
x = true
`,
			wantCode: spec.ErrTarget,
		},
	}

	for _, tc := range cases {
		if tc.name == "once_closure_captures_record_wrapping_PlaintextTally" {
			// Replace with an actual capture of the wrapped secret.
			tc.src = `fari 4
record Box<S: Scope>
    tally: PlaintextTally<S>
end
export refrain bad<S: Scope>(b: Box<S>, pub: PublicBundle<S>) -> Once() -> Result<VerifiedTally<S>, CleanFailure> ! {read<S>}
    return once() -> verifyTally(b.tally, pub)
end
`
			tc.wantCode = spec.ErrFlow
		}
		t.Run(tc.name, func(t *testing.T) {
			_, diags := checkAndRecheckCustody(t, tc.src, prof)
			if !diags.HasErrors() {
				t.Fatalf("expected compile error (%s) for %s, but Check+Recheck succeeded", tc.wantCode, tc.name)
			}
			if tc.wantCode != "" && !diags.HasCode(tc.wantCode) {
				t.Fatalf("expected diagnostic %s, got:\n%s", tc.wantCode, diags.Error())
			}
			if tc.wantSub != "" && !strings.Contains(diags.Error(), tc.wantSub) {
				t.Fatalf("expected %q in diagnostics, got:\n%s", tc.wantSub, diags.Error())
			}
		})
	}
}

func TestCustodyRejectedByNonCustodyProfiles(t *testing.T) {
	custodySnippets := []struct {
		name string
		src  string
	}{
		{
			name: "custody_type_in_signature",
			src: `fari 4
export refrain f<S: Scope>(c: Ciphertext<S>) -> Ciphertext<S> ! {}
    return c
end
`,
		},
		{
			name: "custody_op_checkStaticModulus",
			src: `fari 4
export refrain f() -> CustodyParams ! {}
    return checkStaticModulus::<3072>()
end
`,
		},
		{
			name: "custody_op_refineParams",
			src: `fari 4
export refrain f(b: Range<0, 16384>, t: Range<0, 128>, n: Range<0, 128>) -> Result<CustodyParams, CleanFailure> ! {}
    return refineParams(b, t, n)
end
`,
		},
	}

	targets := []spec.TargetKind{
		spec.TargetCheck,
		spec.TargetGoLibrary,
		spec.TargetGoExec,
		spec.TargetSwift,
		spec.TargetJS,
		spec.TargetPython,
		spec.TargetPlay,
	}

	for _, target := range targets {
		prof := spec.DefaultProfile()
		prof.Target = target
		for _, snip := range custodySnippets {
			t.Run(string(target)+"/"+snip.name, func(t *testing.T) {
				_, diags := checkAndRecheckCustody(t, snip.src, prof)
				if !diags.HasErrors() {
					t.Fatalf("expected non-custody target %s to reject %s", target, snip.name)
				}
				if !diags.HasCode(spec.ErrTarget) {
					t.Fatalf("expected F4-TARGET for %s on %s, got:\n%s", target, snip.name, diags.Error())
				}
			})
		}
	}
}

func TestCustodyRecheckMalformedIR(t *testing.T) {
	prof := spec.GoCustodyProfile()
	deps := fullCustodyDeps()

	baseSrc := `fari 4
export refrain setup<S: Scope>(p1: CommitPermit<S>, p2: CommitPermit<S>) -> Result<PublicBundle<S>, CleanFailure> ! {commit<S>}
    params = checkStaticParams::<3072, 2, 3>()
    return match beginSetup(params, p1)
        Ok(secret) -> finishSetup(secret, p2)
        Err(f) -> Err(f)
    end
end
`
	buildValid := func(t *testing.T) *spec.ModuleIR {
		t.Helper()
		mod, diags := checkAndRecheckCustody(t, baseSrc, prof)
		if diags.HasErrors() {
			t.Fatalf("baseline failed: %s", diags.Error())
		}
		return mod
	}

	t.Run("tampered_nominal_lineage", func(t *testing.T) {
		mod := buildValid(t)
		// Forge wrong lineage on DealerSecret in a new refrain param.
		forged := &spec.TNominal{
			ID:     spec.NominalID{Module: spec.CustodyIssuerModule, Name: "DealerSecret", Lineage: 999},
			Opaque: true,
			Use:    spec.UseLinear,
			Args:   []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindScope}, Scope: "S"}},
		}
		mod.Refrains = append(mod.Refrains, spec.RefrainIR{
			Name:    "forgedLineage",
			Params:  []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
			Args:    []spec.ParamIR{{Name: "s", Type: forged}},
			Ret:     forged,
			Effects: spec.PureEffects(),
			Body:    &spec.IRMove{Name: "s", Origin: "param#s", Type: forged},
		})
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrAuth) {
			t.Fatalf("expected F4-AUTH for tampered lineage, got:\n%s", rd.Error())
		}
	})

	t.Run("tampered_nominal_use_reusable", func(t *testing.T) {
		mod := buildValid(t)
		forged := &spec.TNominal{
			ID:     spec.NominalID{Module: spec.CustodyIssuerModule, Name: "DealerSecret", Lineage: 1},
			Opaque: true,
			Use:    spec.UseReusable, // tampered from UseLinear!
			Args:   []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindScope}, Scope: "S"}},
		}
		mod.Refrains = append(mod.Refrains, spec.RefrainIR{
			Name:    "forgedUse",
			Params:  []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
			Args:    []spec.ParamIR{{Name: "s", Type: forged}},
			Ret:     &spec.TPrim{Kind: spec.PrimBool},
			Effects: spec.PureEffects(),
			Body:    &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: &spec.TPrim{Kind: spec.PrimBool}},
		})
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrAuth) {
			t.Fatalf("expected F4-AUTH for tampered UseDiscipline, got:\n%s", rd.Error())
		}
	})

	t.Run("tampered_nominal_derives_Copy", func(t *testing.T) {
		mod := buildValid(t)
		forged := &spec.TNominal{
			ID:      spec.NominalID{Module: spec.CustodyIssuerModule, Name: "ShareLease", Lineage: 2},
			Opaque:  true,
			Use:     spec.UseLinear,
			Derives: map[spec.PredicateKind]bool{spec.PredCopy: true},
			Args:    []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindScope}, Scope: "S"}},
		}
		mod.Refrains = append(mod.Refrains, spec.RefrainIR{
			Name:    "forgedDerives",
			Params:  []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
			Args:    []spec.ParamIR{{Name: "l", Type: forged}},
			Ret:     forged,
			Effects: spec.PureEffects(),
			Body:    &spec.IRMove{Name: "l", Origin: "param#l", Type: forged},
		})
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrAuth) {
			t.Fatalf("expected F4-AUTH for tampered Derives, got:\n%s", rd.Error())
		}
	})

	t.Run("stripped_proof_certs_on_checkStaticParams", func(t *testing.T) {
		mod := buildValid(t)
		mod.Proofs = nil
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF when ProofCerts stripped, got:\n%s", rd.Error())
		}
	})

	t.Run("forged_odd_modulus_in_IR_checkStaticParams", func(t *testing.T) {
		mod := buildValid(t)
		// Mutate the IRLet value's IRPrim("checkStaticParams") static Nat from 3072 to 3073.
		letIR, ok := mod.Refrains[0].Body.(*spec.IRLet)
		if !ok {
			t.Fatalf("expected IRLet body, got %T", mod.Refrains[0].Body)
		}
		prim, ok := letIR.Value.(*spec.IRPrim)
		if !ok || prim.Op != "checkStaticParams" {
			t.Fatalf("expected checkStaticParams IRPrim, got %#v", letIR.Value)
		}
		prim.TypeArgs[0].Nat = spec.NatConst(3073)
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrProof) {
			t.Fatalf("expected F4-PROOF for forged odd modulus 3073 in IR, got:\n%s", rd.Error())
		}
	})

	t.Run("missing_primitive_cost_entry", func(t *testing.T) {
		mod := buildValid(t)
		badProf := spec.GoCustodyProfile()
		delete(badProf.Primitives, "beginSetup")
		rd := core.Recheck(mod, deps, badProf)
		if !rd.HasCode(spec.ErrTarget) {
			t.Fatalf("expected F4-TARGET for missing primitive cost entry, got:\n%s", rd.Error())
		}
	})

	t.Run("injected_unknown_primitive_in_profile", func(t *testing.T) {
		mod := buildValid(t)
		badProf := spec.GoCustodyProfile()
		badProf.Primitives["evil_backdoor"] = spec.PrimitiveCost{Steps: 1}
		rd := core.Recheck(mod, deps, badProf)
		if !rd.HasCode(spec.ErrTarget) {
			t.Fatalf("expected F4-TARGET for injected unknown primitive, got:\n%s", rd.Error())
		}
	})

	t.Run("wrong_profile_name_rejected", func(t *testing.T) {
		mod := buildValid(t)
		badProf := spec.GoCustodyProfile()
		badProf.Name = "reference-v1"
		rd := core.Recheck(mod, deps, badProf)
		if !rd.HasCode(spec.ErrTarget) {
			t.Fatalf("expected F4-TARGET for wrong profile name, got:\n%s", rd.Error())
		}
	})

	t.Run("forged_IRFail_payload_with_DealerSecret", func(t *testing.T) {
		mod := buildValid(t)
		secretTy, _ := spec.CustodyNominalType("DealerSecret", "S")
		mod.Refrains = append(mod.Refrains, spec.RefrainIR{
			Name:    "leakFailPayload",
			Params:  []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
			Args:    []spec.ParamIR{{Name: "s", Type: secretTy}},
			Ret:     &spec.TPrim{Kind: spec.PrimBool},
			Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffFail, Index: "boom"}}, ""),
			Body: &spec.IRFail{
				Code:    "boom",
				Payload: &spec.IRMove{Name: "s", Origin: "param#s", Type: secretTy},
				Type:    &spec.TPrim{Kind: spec.PrimNever},
			},
		})
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrFlow) {
			t.Fatalf("expected F4-FLOW for IRFail payload containing DealerSecret, got:\n%s", rd.Error())
		}
	})

	t.Run("forged_IRDrop_on_linear_DealerSecret", func(t *testing.T) {
		mod := buildValid(t)
		secretTy, _ := spec.CustodyNominalType("DealerSecret", "S")
		unitTy := &spec.TPrim{Kind: spec.PrimUnit}
		mod.Refrains = append(mod.Refrains, spec.RefrainIR{
			Name:    "forgedDrop",
			Params:  []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
			Args:    []spec.ParamIR{{Name: "s", Type: secretTy}},
			Ret:     unitTy,
			Effects: spec.PureEffects(),
			Body:    &spec.IRDrop{Name: "s", Origin: "param#s", Type: unitTy},
		})
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE for IRDrop on linear DealerSecret, got:\n%s", rd.Error())
		}
	})

	t.Run("forged_cross_scope_IRPrim_finishSetup", func(t *testing.T) {
		mod := buildValid(t)
		secretTy, _ := spec.CustodyNominalType("DealerSecret", "S1")
		bundleTy, _ := spec.CustodyNominalType("PublicBundle", "S1")
		failTy, _ := spec.CustodyNominalType("CleanFailure", "")
		permitTy := &spec.TPermit{Kind: "CommitPermit", Scope: "S2"}
		resTy := &spec.TResult{Ok: bundleTy, Err: failTy}
		mod.Refrains = append(mod.Refrains, spec.RefrainIR{
			Name: "crossScopeIR",
			Params: []spec.Binder{
				{Name: "S1", Kind: spec.Kind{Tag: spec.KindScope}},
				{Name: "S2", Kind: spec.Kind{Tag: spec.KindScope}},
			},
			Args: []spec.ParamIR{
				{Name: "s", Type: secretTy},
				{Name: "p", Type: permitTy},
			},
			Ret: resTy,
			Effects: spec.NewEffectRow([]spec.Effect{
				{Kind: spec.EffCommit, Index: "S1"},
				{Kind: spec.EffCommit, Index: "S2"},
			}, ""),
			Body: &spec.IRPrim{
				Op: "finishSetup",
				Args: []spec.ExprIR{
					&spec.IRMove{Name: "s", Origin: "param#s", Type: secretTy},
					&spec.IRMove{Name: "p", Origin: "param#p", Type: permitTy},
				},
				Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffCommit, Index: "S1"}}, ""),
				Type:    resTy,
			},
		})
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrScope) {
			t.Fatalf("expected F4-SCOPE for forged cross-scope finishSetup IR, got:\n%s", rd.Error())
		}
	})

	t.Run("forged_fields_on_custody_secret_rejected_by_Recheck", func(t *testing.T) {
		mod := buildValid(t)
		secretTy, _ := spec.CustodyNominalType("DealerSecret", "S")
		recOut := &spec.TRecord{Fields: []spec.RowField{{Name: "raw", Type: &spec.TPrim{Kind: spec.PrimBool}}}}
		mod.Refrains = append(mod.Refrains, spec.RefrainIR{
			Name:    "forgedFields",
			Params:  []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
			Args:    []spec.ParamIR{{Name: "s", Type: secretTy}},
			Ret:     recOut,
			Effects: spec.PureEffects(),
			Body: &spec.IRPrim{
				Op:      "fields",
				Args:    []spec.ExprIR{&spec.IRMove{Name: "s", Origin: "param#s", Type: secretTy}},
				Effects: spec.PureEffects(),
				Type:    recOut,
			},
		})
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrAuth) {
			t.Fatalf("expected F4-AUTH for forged fields() on DealerSecret, got:\n%s", rd.Error())
		}
	})

	t.Run("forged_IRField_copy_and_linear_sibling_drop_rejected_by_Recheck", func(t *testing.T) {
		mod := buildValid(t)
		secretTy, _ := spec.CustodyNominalType("DealerSecret", "S")
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		boxID := spec.NominalID{Module: mod.Module, Name: "Box", Lineage: 700}
		boxTy := &spec.TNominal{
			ID:   boxID,
			Use:  spec.UseLinear,
			Args: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindScope}, Scope: "S"}},
		}
		mod.Records = append(mod.Records, spec.RecordDefIR{
			ID:     boxID,
			Params: []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
			Fields: []spec.FieldIR{{Name: "flag", Type: boolTy}, {Name: "sec", Type: secretTy}},
			Use:    spec.UseLinear,
		})
		mod.Refrains = append(mod.Refrains, spec.RefrainIR{
			Name:    "forgedCopyFieldDrop",
			Params:  []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
			Args:    []spec.ParamIR{{Name: "b", Type: boxTy}},
			Ret:     boolTy,
			Effects: spec.PureEffects(),
			Body: &spec.IRField{
				Target: &spec.IRMove{Name: "b", Origin: "param#b", Type: boxTy},
				Field:  "flag",
				Type:   boolTy,
			},
		})
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE for IRField Copy projection dropping sibling DealerSecret, got:\n%s", rd.Error())
		}
	})

	t.Run("forged_try_leaking_live_DealerSecret_rejected_by_Recheck", func(t *testing.T) {
		mod := buildValid(t)
		secretTy, _ := spec.CustodyNominalType("DealerSecret", "S")
		failTy, _ := spec.CustodyNominalType("CleanFailure", "")
		receiptTy, _ := spec.CustodyNominalType("CleanReceipt", "")
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		resTy := &spec.TResult{Ok: boolTy, Err: failTy}
		mod.Refrains = append(mod.Refrains, spec.RefrainIR{
			Name:   "forgedTryLeak",
			Params: []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
			Args:   []spec.ParamIR{{Name: "s", Type: secretTy}, {Name: "r", Type: resTy}},
			Ret:    receiptTy,
			Effects: spec.NewEffectRow([]spec.Effect{
				{Kind: spec.EffCommit, Index: "S"},
				{Kind: spec.EffFail, Index: "CleanFailure"},
			}, ""),
			Body: &spec.IRLet{
				Name:   "ok",
				BindTy: boolTy,
				Value: &spec.IRPrim{
					Op:      "try",
					Args:    []spec.ExprIR{&spec.IRVar{Name: "r", Type: resTy}},
					Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffFail, Index: "CleanFailure"}}, ""),
					Type:    boolTy,
				},
				Body: &spec.IRPrim{
					Op:      "abortSetup",
					Args:    []spec.ExprIR{&spec.IRMove{Name: "s", Origin: "param#s", Type: secretTy}},
					Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffCommit, Index: "S"}}, ""),
					Type:    receiptTy,
				},
				Type: receiptTy,
			},
		})
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE for try leaking live DealerSecret in Recheck, got:\n%s", rd.Error())
		}
	})

	t.Run("forged_try_discarding_linear_Err_rejected_by_Recheck", func(t *testing.T) {
		mod := buildValid(t)
		secretTy, _ := spec.CustodyNominalType("DealerSecret", "S")
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		resTy := &spec.TResult{Ok: boolTy, Err: secretTy}
		mod.Refrains = append(mod.Refrains, spec.RefrainIR{
			Name:    "forgedTryLinErr",
			Params:  []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
			Args:    []spec.ParamIR{{Name: "r", Type: resTy}},
			Ret:     boolTy,
			Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffFail, Index: "DealerSecret"}}, ""),
			Body: &spec.IRPrim{
				Op:      "try",
				Args:    []spec.ExprIR{&spec.IRMove{Name: "r", Origin: "param#r", Type: resTy}},
				Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffFail, Index: "DealerSecret"}}, ""),
				Type:    boolTy,
			},
		})
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE for try discarding linear Err payload in Recheck, got:\n%s", rd.Error())
		}
	})

	t.Run("forged_expect_leaking_live_DealerSecret_rejected_by_Recheck", func(t *testing.T) {
		mod := buildValid(t)
		secretTy, _ := spec.CustodyNominalType("DealerSecret", "S")
		receiptTy, _ := spec.CustodyNominalType("CleanReceipt", "")
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		unitTy := &spec.TPrim{Kind: spec.PrimUnit}
		mod.Refrains = append(mod.Refrains, spec.RefrainIR{
			Name:   "forgedExpectLeak",
			Params: []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
			Args:   []spec.ParamIR{{Name: "s", Type: secretTy}, {Name: "ok", Type: boolTy}},
			Ret:    receiptTy,
			Effects: spec.NewEffectRow([]spec.Effect{
				{Kind: spec.EffCommit, Index: "S"},
				{Kind: spec.EffFail, Index: "ExpectFailed"},
			}, ""),
			Body: &spec.IRSeq{
				Steps: []spec.ExprIR{
					&spec.IRPrim{
						Op:      "expect",
						Args:    []spec.ExprIR{&spec.IRVar{Name: "ok", Type: boolTy}},
						Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffFail, Index: "ExpectFailed"}}, ""),
						Type:    unitTy,
					},
					&spec.IRPrim{
						Op:      "abortSetup",
						Args:    []spec.ExprIR{&spec.IRMove{Name: "s", Origin: "param#s", Type: secretTy}},
						Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffCommit, Index: "S"}}, ""),
						Type:    receiptTy,
					},
				},
				Type: receiptTy,
			},
		})
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE for expect leaking live DealerSecret in Recheck, got:\n%s", rd.Error())
		}
	})

	t.Run("forged_IRAbort_with_live_DealerSecret_rejected_by_Recheck", func(t *testing.T) {
		mod := buildValid(t)
		secretTy, _ := spec.CustodyNominalType("DealerSecret", "S")
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		mod.Refrains = append(mod.Refrains, spec.RefrainIR{
			Name:    "forgedAbort",
			Params:  []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
			Args:    []spec.ParamIR{{Name: "s", Type: secretTy}},
			Ret:     boolTy,
			Effects: spec.PureEffects(),
			Body:    &spec.IRAbort{Type: &spec.TPrim{Kind: spec.PrimNever}},
		})
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrUse) || !rd.HasCode(spec.ErrTarget) {
			t.Fatalf("expected F4-USE and F4-TARGET for IRAbort with live DealerSecret, got:\n%s", rd.Error())
		}
	})

	t.Run("forged_IRCase_WildPat_and_omitted_binding_on_DealerSecret_rejected_by_Recheck", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			pat  spec.Pattern
		}{
			{"WildPat", &spec.CtorPat{Name: "Ok", Args: []spec.Pattern{&spec.WildPat{}}}},
			{"OmittedBinding", &spec.CtorPat{Name: "Ok", Args: []spec.Pattern{&spec.VarPat{Name: "secret"}}}},
			{"TruncatedCtorArgs", &spec.CtorPat{Name: "Ok", Args: nil}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				mod := buildValid(t)
				secretTy, _ := spec.CustodyNominalType("DealerSecret", "S")
				failTy, _ := spec.CustodyNominalType("CleanFailure", "")
				boolTy := &spec.TPrim{Kind: spec.PrimBool}
				resTy := &spec.TResult{Ok: secretTy, Err: failTy}
				mod.Refrains = append(mod.Refrains, spec.RefrainIR{
					Name:    "forgedCaseDrop_" + tc.name,
					Params:  []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
					Args:    []spec.ParamIR{{Name: "r", Type: resTy}},
					Ret:     boolTy,
					Effects: spec.PureEffects(),
					Body: &spec.IRCase{
						Scrutinees: []spec.ExprIR{&spec.IRMove{Name: "r", Origin: "param#r", Type: resTy}},
						Arms: []spec.IRCaseArm{
							{
								Patterns: []spec.Pattern{tc.pat},
								// Bindings intentionally omitted!
								Body: &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy},
							},
							{
								Patterns: []spec.Pattern{&spec.CtorPat{Name: "Err", Args: []spec.Pattern{&spec.WildPat{}}}},
								Body:     &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy},
							},
						},
						Type: boolTy,
					},
				})
				rd := core.Recheck(mod, deps, prof)
				if !rd.HasCode(spec.ErrUse) {
					t.Fatalf("expected F4-USE for IRCase %s dropping DealerSecret, got:\n%s", tc.name, rd.Error())
				}
			})
		}
	})

	t.Run("forged_IRUsing_on_DealerSecret_rejected_by_Recheck", func(t *testing.T) {
		mod := buildValid(t)
		secretTy, _ := spec.CustodyNominalType("DealerSecret", "S")
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		mod.Refrains = append(mod.Refrains, spec.RefrainIR{
			Name:    "forgedUsing",
			Params:  []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
			Args:    []spec.ParamIR{{Name: "s", Type: secretTy}},
			Ret:     boolTy,
			Effects: spec.PureEffects(),
			Body: &spec.IRUsing{
				Name:   "u",
				Origin: "using#1",
				Value:  &spec.IRMove{Name: "s", Origin: "param#s", Type: secretTy},
				Body:   &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy},
				Type:   boolTy,
			},
		})
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrUse) {
			t.Fatalf("expected F4-USE for IRUsing on DealerSecret, got:\n%s", rd.Error())
		}
	})

	t.Run("forged_IREncore_retry_consuming_entry_secret_on_fail_exit_rejected_by_Recheck", func(t *testing.T) {
		mod := buildValid(t)
		secretTy, _ := spec.CustodyNominalType("DealerSecret", "S")
		receiptTy, _ := spec.CustodyNominalType("CleanReceipt", "")
		boolTy := &spec.TPrim{Kind: spec.PrimBool}
		mod.Refrains = append(mod.Refrains, spec.RefrainIR{
			Name:   "forgedEncoreRetry",
			Params: []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
			Args:   []spec.ParamIR{{Name: "s", Type: secretTy}, {Name: "flag", Type: boolTy}},
			Ret:    boolTy,
			Effects: spec.NewEffectRow([]spec.Effect{
				{Kind: spec.EffCommit, Index: "S"},
				{Kind: spec.EffFail, Index: "transient"},
			}, ""),
			Body: &spec.IREncore{
				Retries: 1,
				Body: &spec.IRIf{
					Cond: &spec.IRVar{Name: "flag", Type: boolTy},
					Then: &spec.IRSeq{
						Steps: []spec.ExprIR{
							&spec.IRPrim{
								Op:      "abortSetup",
								Args:    []spec.ExprIR{&spec.IRMove{Name: "s", Origin: "param#s", Type: secretTy}},
								Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffCommit, Index: "S"}}, ""),
								Type:    receiptTy,
							},
							&spec.IRFail{Code: "transient", Type: &spec.TPrim{Kind: spec.PrimNever}},
						},
						Type: &spec.TPrim{Kind: spec.PrimNever},
					},
					Else: &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy},
					Type: boolTy,
				},
				Handler: &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy},
				Type:    boolTy,
			},
		})
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrRetry) {
			t.Fatalf("expected F4-RETRY for IREncore consuming DealerSecret before fail exit, got:\n%s", rd.Error())
		}
	})

	t.Run("forged_releaseTally_with_secret_labeled_VerifiedTally_rejected_by_Recheck", func(t *testing.T) {
		mod := buildValid(t)
		vtTy, _ := spec.CustodyNominalType("VerifiedTally", "S")
		vtSecret := spec.WrapLabel(vtTy, spec.SetLabel("Secret"))
		pubTy, _ := spec.CustodyNominalType("PublishedTally", "S")
		rpTy := &spec.TPermit{Kind: "ReleasePermit", Scope: "S", Audience: spec.PublicLabel()}
		mod.Refrains = append(mod.Refrains, spec.RefrainIR{
			Name:    "forgedReleaseLabel",
			Params:  []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
			Args:    []spec.ParamIR{{Name: "v", Type: vtSecret}, {Name: "rp", Type: rpTy}},
			Ret:     pubTy,
			Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffRelease, Index: "S"}}, ""),
			Body: &spec.IRPrim{
				Op: "releaseTally",
				Args: []spec.ExprIR{
					&spec.IRMove{Name: "v", Origin: "param#v", Type: vtSecret},
					&spec.IRMove{Name: "rp", Origin: "param#rp", Type: rpTy},
				},
				Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffRelease, Index: "S"}}, ""),
				Type:    pubTy,
			},
		})
		rd := core.Recheck(mod, deps, prof)
		if !rd.HasCode(spec.ErrFlow) {
			t.Fatalf("expected F4-FLOW for releaseTally with Secret-labeled VerifiedTally, got:\n%s", rd.Error())
		}
	})

	t.Run("forged_equality_on_wrapped_handles_and_permits_rejected_by_Recheck", func(t *testing.T) {
		ctTy, _ := spec.CustodyNominalType("Ciphertext", "S")
		pbTy, _ := spec.CustodyNominalType("PublicBundle", "S")
		pmTy := &spec.TPermit{Kind: "CommitPermit", Scope: "S"}
		boolTy := &spec.TPrim{Kind: spec.PrimBool}

		wrappedCases := []struct {
			name string
			ty   spec.Type
		}{
			{"Option_Ciphertext", &spec.TOption{Elem: ctTy}},
			{"Tuple_PublicBundle_Bool", &spec.TTuple{Elems: []spec.Type{pbTy, boolTy}}},
			{"CommitPermit", pmTy},
		}
		for _, wc := range wrappedCases {
			t.Run(wc.name, func(t *testing.T) {
				mod := buildValid(t)
				argA := spec.ExprIR(&spec.IRVar{Name: "a", Type: wc.ty})
				argB := spec.ExprIR(&spec.IRVar{Name: "b", Type: wc.ty})
				if wc.name == "CommitPermit" {
					argA = &spec.IRMove{Name: "a", Origin: "param#a", Type: wc.ty}
					argB = &spec.IRMove{Name: "b", Origin: "param#b", Type: wc.ty}
				}
				mod.Refrains = append(mod.Refrains, spec.RefrainIR{
					Name:    "forgedEq_" + wc.name,
					Params:  []spec.Binder{{Name: "S", Kind: spec.Kind{Tag: spec.KindScope}}},
					Args:    []spec.ParamIR{{Name: "a", Type: wc.ty}, {Name: "b", Type: wc.ty}},
					Ret:     boolTy,
					Effects: spec.PureEffects(),
					Body: &spec.IRPrim{
						Op:      "==",
						Args:    []spec.ExprIR{argA, argB},
						Effects: spec.PureEffects(),
						Type:    boolTy,
					},
				})
				rd := core.Recheck(mod, deps, prof)
				if !rd.HasCode(spec.ErrAuth) {
					t.Fatalf("expected F4-AUTH for == on %s, got:\n%s", wc.name, rd.Error())
				}
			})
		}
	})

	t.Run("custody_IR_rechecked_under_go_library_rejected", func(t *testing.T) {
		mod := buildValid(t)
		libProf := spec.DefaultProfile()
		libProf.Target = spec.TargetGoLibrary
		rd := core.Recheck(mod, deps, libProf)
		if !rd.HasCode(spec.ErrTarget) {
			t.Fatalf("expected F4-TARGET when rechecking custody IR under go_library, got:\n%s", rd.Error())
		}
	})
}
