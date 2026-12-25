package fari4

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func compileAndRunF4C99(t *testing.T, out *C99Output, mainC string) string {
	t.Helper()
	cc, err := exec.LookPath("gcc")
	if err != nil {
		cc, err = exec.LookPath("cc")
		if err != nil {
			t.Skip("gcc/cc not installed")
		}
	}
	dir := t.TempDir()
	hdrPath := filepath.Join(dir, "f4_gen.h")
	srcPath := filepath.Join(dir, "f4_gen.c")
	objPath := filepath.Join(dir, "f4_gen.o")
	mainPath := filepath.Join(dir, "main.c")
	binPath := filepath.Join(dir, "runner")
	if err := os.WriteFile(hdrPath, out.Header, 0o600); err != nil {
		t.Fatalf("write header: %v", err)
	}
	if err := os.WriteFile(srcPath, out.Source, 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	if err := os.WriteFile(mainPath, []byte(mainC), 0o600); err != nil {
		t.Fatalf("write main: %v", err)
	}
	flags := []string{"-std=c99", "-Wall", "-Wextra", "-Werror", "-pedantic", "-O2"}
	if raw, err := exec.Command(cc, append(append([]string{}, flags...), "-I"+dir, "-c", srcPath, "-o", objPath)...).CombinedOutput(); err != nil {
		t.Fatalf("cc compile failed: %v\n--- cc ---\n%s\n--- header ---\n%s\n--- source ---\n%s",
			err, string(raw), string(out.Header), string(out.Source))
	}
	if nm, err := exec.LookPath("nm"); err == nil {
		if raw, err := exec.Command(nm, "-u", objPath).CombinedOutput(); err == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				sym := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "U "))
				if sym == "" {
					continue
				}
				switch sym {
				case "memset", "memcmp", "memcpy", "__stack_chk_fail", "__GLOBAL_OFFSET_TABLE_", "_GLOBAL_OFFSET_TABLE_":
				default:
					t.Fatalf("unexpected undefined symbol %q in f4_gen.o", sym)
				}
			}
		}
	}
	cmd := exec.Command(cc, append(append([]string{}, flags...), "-I"+dir, objPath, mainPath, "-o", binPath)...)
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cc link failed: %v\n--- cc ---\n%s\n--- header ---\n%s\n--- source ---\n%s",
			err, string(raw), string(out.Header), string(out.Source))
	}
	unityPath := filepath.Join(dir, "unity.c")
	unityObj := filepath.Join(dir, "unity.o")
	if err := os.WriteFile(unityPath, []byte("#include \"f4_gen.h\"\n#include \"f4_gen.c\"\n"), 0o600); err != nil {
		t.Fatalf("write unity.c: %v", err)
	}
	ucmd := exec.Command(cc, append(append([]string{}, flags...), "-I"+dir, "-c", unityPath, "-o", unityObj)...)
	if raw, err := ucmd.CombinedOutput(); err != nil {
		t.Fatalf("gcc unity build failed: %v\n%s", err, string(raw))
	}
	runOut, err := exec.Command(binPath).CombinedOutput()
	if err != nil {
		t.Fatalf("runner failed: %v\n%s", err, string(runOut))
	}
	return string(runOut)
}

func TestCompileC99AdmissionAndDeterminism(t *testing.T) {
	rejects := []struct {
		name string
		src  string
	}{
		{"fari_1", "fari 1\nx = a <say><00>\n"},
		{"web", "fari 4\nexport web app\n    page /home\n        heading \"hi\"\n    end\nend\n"},
		{"stylesheet", "fari 4\nexport stylesheet theme\nrule \":root\"\n  token a = \"#fff\"\nend\nend\n"},
		{"motion", "fari 4\nexport canvas art\n    width 320\n    height 200\n    frame\n        clear #000000\n    end\nend\n"},
		{"eff_send", "fari 4\nrefrain emit() -> Unit ! {send}\n    return ()\nend\n"},
	}
	for _, tc := range rejects {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if _, err := CompileC99([]byte(tc.src), C99Options{}); err == nil || !strings.Contains(err.Error(), string(spec.ErrTarget)) {
				t.Fatalf("expected F4-TARGET for %s, got %v", tc.name, err)
			}
		})
	}
	for _, bad := range []string{"_x", "1x", "a__b", "a-b", "__"} {
		if _, err := CompileC99([]byte(tableSource), C99Options{Prefix: bad}); err == nil || !strings.Contains(err.Error(), string(spec.ErrTarget)) {
			t.Fatalf("prefix %q: expected F4-TARGET, got %v", bad, err)
		}
	}
	o1, err := CompileC99([]byte(tableSource), C99Options{Prefix: "tbl_"})
	if err != nil {
		t.Fatalf("CompileC99 #1: %v", err)
	}
	o2, err := CompileC99([]byte(tableSource), C99Options{Prefix: "tbl"})
	if err != nil {
		t.Fatalf("CompileC99 #2: %v", err)
	}
	if !bytes.Equal(o1.Header, o2.Header) || !bytes.Equal(o1.Source, o2.Source) {
		t.Fatal("CompileC99 output is not deterministic")
	}
}

func TestCompileC99TableParity(t *testing.T) {
	tf, err := evaluateTables([]byte(tableSource), false)
	if err != nil {
		t.Fatalf("evaluateTables: %v", err)
	}
	out, err := CompileC99([]byte(tableSource), C99Options{})
	if err != nil {
		t.Fatalf("CompileC99(tableSource): %v", err)
	}

	var want strings.Builder
	for _, r := range tf.Tables[0].Rows {
		fmt.Fprintf(&want, "bucket:%s\n", r)
	}
	for _, r := range tf.Tables[1].Rows {
		fmt.Fprintf(&want, "tone:%s\n", r)
	}
	for _, r := range tf.Tables[2].Rows {
		fmt.Fprintf(&want, "hot:%s\n", r)
	}
	want.WriteString("invalid:1:1:1:0\n")

	mainC := `#include <stdio.h>
#include "f4_gen.h"
static const char *bucket_name(fari_Bucket b) {
    switch (b) {
    case fari_Bucket_Running: return "Running";
    case fari_Bucket_Stuck: return "Stuck";
    case fari_Bucket_Ok: return "Ok";
    case fari_Bucket_Pending: return "Pending";
    default: return "BAD";
    }
}
int main(void) {
    int s, a, b;
    for (s = 1; s <= 4; s++) {
        for (a = 0; a <= 1; a++) {
            fari_Bucket out = fari_Bucket_INVALID;
            if (fari_bucket((fari_Status)s, a != 0, &out) != FARI_OK) { return 2; }
            printf("bucket:%s\n", bucket_name(out));
        }
    }
    for (b = 1; b <= 4; b++) {
        fari_str out = {NULL, 0};
        if (fari_tone((fari_Bucket)b, &out) != FARI_OK) { return 3; }
        printf("tone:%.*s\n", (int)out.len, out.data);
    }
    for (b = 1; b <= 4; b++) {
        bool out = false;
        if (fari_hot((fari_Bucket)b, &out) != FARI_OK) { return 4; }
        printf("hot:%s\n", out ? "true" : "false");
    }
    {
        fari_Bucket sentinel = fari_Bucket_Pending;
        fari_status s0 = fari_bucket(fari_Status_INVALID, false, &sentinel);
        fari_status s9 = fari_bucket((fari_Status)99, true, &sentinel);
        fari_status sn = fari_bucket(fari_Status_Active, false, NULL);
        printf("invalid:%d:%d:%d:%d\n", (int)s0, (int)s9, (int)sn, (sentinel == fari_Bucket_Pending) ? 0 : 1);
    }
    return 0;
}
`
	got := compileAndRunF4C99(t, out, mainC)
	if got != want.String() {
		t.Fatalf("table parity mismatch:\n--- want ---\n%s--- got ---\n%s", want.String(), got)
	}
}

func TestCompileC99StreamPolicyAndPayloadParity(t *testing.T) {
	policyRaw, err := os.ReadFile(filepath.Join("..", "grammar", "stream_policy.fari"))
	if err != nil {
		t.Fatalf("read stream_policy.fari: %v", err)
	}
	out, err := CompileC99(policyRaw, C99Options{Prefix: "sp"})
	if err != nil {
		t.Fatalf("CompileC99(stream_policy): %v", err)
	}

	// Build representative CheckInput vectors and verify against fari4 interp.
	type vec struct {
		sender, kind, refStatus, refKind string
		tokensNonneg, withinLimit        bool
		tokens, frameLimit               uint64
		refSelf, refAns, pend, matchTail bool
	}
	vecs := []vec{
		{"SenderA", "Say", "RefNone", "UnknownKind", true, true, 5, 16, false, false, false, false},
		{"SenderInvalid", "Say", "RefNone", "UnknownKind", true, true, 5, 16, false, false, false, false},
		{"SenderA", "Say", "RefNone", "UnknownKind", true, true, 20, 16, false, false, false, false},
		{"SenderA", "Say", "RefNone", "UnknownKind", true, true, 0, 16, false, false, false, false},
		{"SenderA", "Part", "RefNone", "UnknownKind", true, true, 0, 16, false, false, false, false},
		{"SenderA", "Part", "RefNone", "UnknownKind", true, true, 3, 16, false, false, false, false},
		{"SenderA", "End", "RefNone", "UnknownKind", true, true, 0, 16, false, false, false, false},
		{"SenderA", "End", "RefNone", "UnknownKind", true, true, 0, 16, false, false, true, true},
		{"SenderA", "Cancel", "RefNone", "UnknownKind", true, true, 2, 16, false, false, true, true},
		{"SenderA", "Cancel", "RefNone", "UnknownKind", true, true, 0, 16, false, false, true, true},
		{"SenderB", "Which", "RefFound", "Say", true, true, 1, 16, false, false, false, false},
		{"SenderB", "Which", "RefFound", "Say", true, true, 1, 16, true, false, false, false},
		{"SenderB", "Clarify", "RefFound", "Which", true, true, 2, 16, false, false, false, false},
		{"SenderB", "Clarify", "RefFound", "Which", true, true, 2, 16, false, true, false, false},
	}

	var want strings.Builder
	var driver strings.Builder
	driver.WriteString(`#include <stdio.h>
#include "f4_gen.h"
static const char *out_name(sp_CheckOutcome o) {
    switch (o) {
    case sp_CheckOutcome_Allow: return "Allow";
    case sp_CheckOutcome_RejectInvalidFrame: return "RejectInvalidFrame";
    case sp_CheckOutcome_RejectUnknownReference: return "RejectUnknownReference";
    case sp_CheckOutcome_RejectNoPendingStream: return "RejectNoPendingStream";
    case sp_CheckOutcome_RejectExpectedLatestPart: return "RejectExpectedLatestPart";
    case sp_CheckOutcome_RejectStreamExceedsLimit: return "RejectStreamExceedsLimit";
    case sp_CheckOutcome_RejectCancelCarriesTokens: return "RejectCancelCarriesTokens";
    case sp_CheckOutcome_RejectEmptyPart: return "RejectEmptyPart";
    case sp_CheckOutcome_RejectCiteUnfinishedOrCancelled: return "RejectCiteUnfinishedOrCancelled";
    case sp_CheckOutcome_RejectEmptyUtterance: return "RejectEmptyUtterance";
    case sp_CheckOutcome_RejectMissingReference: return "RejectMissingReference";
    case sp_CheckOutcome_RejectWhichMustCitePeerUtterance: return "RejectWhichMustCitePeerUtterance";
    case sp_CheckOutcome_RejectClarifyMustAnswerPendingPeerQuestion: return "RejectClarifyMustAnswerPendingPeerQuestion";
    case sp_CheckOutcome_RejectUnknownFrameKind: return "RejectUnknownFrameKind";
    default: return "BAD";
    }
}
int main(void) {
`)
	mod, err := CheckWithProfile(policyRaw, "", spec.DefaultProfile())
	if err != nil {
		t.Fatal(err)
	}
	ctorOf := func(ch, v string) interp.Value {
		for _, c := range mod.Choices {
			if c.ID.Name == ch {
				for _, vr := range c.Variants {
					if vr.Name == v {
						return interp.CtorVal(c.ID, v, vr.Tag)
					}
				}
			}
		}
		t.Fatalf("missing %s.%s", ch, v)
		return interp.Value{}
	}
	for i, v := range vecs {
		rec := interp.RecordVal(map[string]interp.Value{
			"sender":              ctorOf("Sender", v.sender),
			"kind":                ctorOf("FrameKind", v.kind),
			"tokens_nonneg":       interp.BoolVal(v.tokensNonneg),
			"tokens":              interp.UintVal(v.tokens),
			"frame_limit":         interp.UintVal(v.frameLimit),
			"within_stream_limit": interp.BoolVal(v.withinLimit),
			"ref_status":          ctorOf("RefStatus", v.refStatus),
			"ref_kind":            ctorOf("FrameKind", v.refKind),
			"ref_from_self":       interp.BoolVal(v.refSelf),
			"ref_answered":        interp.BoolVal(v.refAns),
			"pending_open":        interp.BoolVal(v.pend),
			"matches_tail":        interp.BoolVal(v.matchTail),
		})
		irRes, err := PlayWithArgs(policyRaw, "check_frame", []interp.Value{rec}, spec.DefaultProfile())
		if err != nil {
			t.Fatalf("vec %d interp: %v", i, err)
		}
		fmt.Fprintf(&want, "v%d:%s\n", i, irRes.Value.Variant)
		fmt.Fprintf(&driver, "  { sp_CheckInput in = { sp_Sender_%s, sp_FrameKind_%s, %t, UINT64_C(%d), UINT64_C(%d), %t, sp_RefStatus_%s, sp_FrameKind_%s, %t, %t, %t, %t }; sp_CheckOutcome o = sp_CheckOutcome_INVALID; if (sp_check_frame(in, &o) != SP_OK) return %d; printf(\"v%d:%%s\\n\", out_name(o)); }\n",
			v.sender, v.kind, v.tokensNonneg, v.tokens, v.frameLimit, v.withinLimit, v.refStatus, v.refKind, v.refSelf, v.refAns, v.pend, v.matchTail, 10+i, i)
	}
	driver.WriteString("  { sp_CheckInput bad = { sp_Sender_INVALID, sp_FrameKind_Say, true, 1, 1, true, sp_RefStatus_RefNone, sp_FrameKind_Say, false, false, false, false }; sp_CheckOutcome o = sp_CheckOutcome_INVALID; printf(\"bad:%d\\n\", (int)sp_check_frame(bad, &o)); }\n  return 0;\n}\n")
	want.WriteString("bad:1\n")

	got := compileAndRunF4C99(t, out, driver.String())
	if got != want.String() {
		t.Fatalf("stream_policy parity mismatch:\n--- want ---\n%s--- got ---\n%s", want.String(), got)
	}
}

func TestCompileC99ArithmeticRangeAndPayloadChoice(t *testing.T) {
	src := `fari 4
type Score = Range<0,100>
opaque Line = Utf8<1,64> derives Data

choice Grade
    Pass(score: Score, note: Line)
    Fail(reason: Line)
end

export refrain grade(s: Score, bonus: Range<0,10>) -> Grade ! {}
    return match s
        0..49  -> Fail(line("retry"))
        50..89 -> Pass(s, line("solid"))
        _      -> Pass(s, line("top"))
    end
end

export refrain safe_div(a: UInt, b: UInt) -> UInt ! {}
    return if b == 0 then 0 else a / b
end
`
	out, err := CompileC99([]byte(src), C99Options{Prefix: "gr"})
	if err != nil {
		t.Fatalf("CompileC99: %v", err)
	}
	mainC := `#include <stdio.h>
#include "f4_gen.h"
int main(void) {
    gr_Grade g;
    uint64_t q = 0;
    if (gr_grade(40, 0, &g) != GR_OK || g.tag != gr_Grade_Fail) return 1;
    printf("40:%.*s\n", (int)g.data.Fail.reason.len, g.data.Fail.reason.data);
    if (gr_grade(75, 5, &g) != GR_OK || g.tag != gr_Grade_Pass) return 2;
    printf("75:%llu:%.*s\n", (unsigned long long)g.data.Pass.score, (int)g.data.Pass.note.len, g.data.Pass.note.data);
    if (gr_grade(95, 0, &g) != GR_OK || g.tag != gr_Grade_Pass) return 3;
    printf("95:%llu:%.*s\n", (unsigned long long)g.data.Pass.score, (int)g.data.Pass.note.len, g.data.Pass.note.data);
    printf("oob:%d\n", (int)gr_grade(101, 0, &g));
    gr_safe_div(42, 6, &q);
    printf("div:%llu\n", (unsigned long long)q);
    gr_safe_div(42, 0, &q);
    printf("div0:%llu\n", (unsigned long long)q);
    return 0;
}
`
	want := "40:retry\n75:75:solid\n95:95:top\noob:5\ndiv:7\ndiv0:0\n"
	got := compileAndRunF4C99(t, out, mainC)
	if got != want {
		t.Fatalf("grade parity mismatch:\n--- want ---\n%s--- got ---\n%s", want, got)
	}
}

func TestCompileC99StringsCheckedArithAndPercentParity(t *testing.T) {
	src := `fari 4
opaque Line = Utf8<1,32> derives Data

decision has_q(s: Utf8<0,32>) -> Bool ! {}
    return contains_question(s)
end

export refrain parse_note(s: Utf8<0,32>) -> Result<Line, RangeError> ! {}
    return parse_line(s)
end

export refrain sum_checked(a: UInt, b: UInt) -> UInt ! {}
    return match checked_add(a, b)
        Ok(v)  -> v
        Err(_) -> 0
    end
end

export refrain fee(amt: UInt) -> UInt ! {}
    return 15% of amt
end
`
	out, err := CompileC99([]byte(src), C99Options{Prefix: "ut"})
	if err != nil {
		t.Fatalf("CompileC99: %v", err)
	}
	// Check 15% of MaxUint64 via wide 128-bit intermediate matches interp without overflow.
	rFee, err := PlayWithArgs([]byte(src), "fee", []interp.Value{interp.UintVal(18446744073709551615)}, spec.DefaultProfile())
	if err != nil {
		t.Fatalf("interp fee: %v", err)
	}
	mainC := `#include <stdio.h>
#include "f4_gen.h"
int main(void) {
    bool q1 = false, q2 = false;
    ut_str sq = {"why?", 4}, sn = {"ok", 2}, sbad = {"a\nb", 3}, sutf = {"\377", 1};
    ut_res_1 r_ok, r_bad;
    uint64_t sum1 = 0, sum2 = 0, fv = 0;
    ut_has_q(sq, &q1); ut_has_q(sn, &q2);
    ut_parse_note(sn, &r_ok);
    ut_parse_note(sbad, &r_bad);
    ut_status su = ut_has_q(sutf, &q1);
    ut_sum_checked(UINT64_C(10), UINT64_C(32), &sum1);
    ut_sum_checked(UINT64_MAX, UINT64_C(1), &sum2);
    ut_fee(UINT64_MAX, &fv);
    printf("q:%d:%d ok:%d bad:%d utf:%d sum:%llu:%llu fee:%llu\n",
        q1 ? 1 : 0, q2 ? 1 : 0, r_ok.is_ok ? 1 : 0, r_bad.is_ok ? 1 : 0,
        (int)su, (unsigned long long)sum1, (unsigned long long)sum2, (unsigned long long)fv);
    return 0;
}
`
	want := fmt.Sprintf("q:1:0 ok:1 bad:0 utf:6 sum:42:0 fee:%d\n", rFee.Value.Uint)
	got := compileAndRunF4C99(t, out, mainC)
	if got != want {
		t.Fatalf("util parity mismatch:\n--- want ---\n%s--- got ---\n%s", want, got)
	}
}

func TestCompileC99SignalExampleParity(t *testing.T) {
	sigPath := filepath.Join("..", "..", "examples", "fari4", "signal.fari")
	raw, err := os.ReadFile(sigPath)
	if err != nil {
		t.Fatalf("read signal.fari: %v", err)
	}
	out, err := CompileC99(raw, C99Options{})
	if err != nil {
		t.Fatalf("CompileC99(signal.fari): %v", err)
	}
	sum := sha256.Sum256(raw)
	wantDigest := fmt.Sprintf(`#define FARI_SOURCE_SHA256 "%s"`, hex.EncodeToString(sum[:]))
	if !strings.Contains(string(out.Header), wantDigest) {
		t.Fatalf("signal header missing %s:\n%s", wantDigest, string(out.Header))
	}
	if strings.Contains(string(out.Source), "<string.h>") {
		t.Fatalf("fari4 C99 source must stay freestanding (no <string.h>)")
	}

	tf, err := evaluateTables(raw, false)
	if err != nil {
		t.Fatalf("evaluateTables(signal.fari): %v", err)
	}
	mod, err := CheckWithProfile(raw, "", spec.DefaultProfile())
	if err != nil {
		t.Fatalf("CheckWithProfile(signal.fari): %v", err)
	}
	sigChoice := mod.Choices[0]
	var want strings.Builder
	rowIdx := 0
	for _, v := range sigChoice.Variants {
		for _, reply := range []bool{false, true} {
			res, err := PlayWithArgs(raw, "advance", []interp.Value{
				interp.CtorVal(sigChoice.ID, v.Name, v.Tag),
				interp.BoolVal(reply),
			}, spec.DefaultProfile())
			if err != nil {
				t.Fatalf("PlayWithArgs(%s, %t): %v", v.Name, reply, err)
			}
			if res.Value.Variant != tf.Tables[0].Rows[rowIdx] {
				t.Fatalf("row %d: interp=%s table=%s", rowIdx, res.Value.Variant, tf.Tables[0].Rows[rowIdx])
			}
			fmt.Fprintf(&want, "%s:%t->%s\n", v.Name, reply, res.Value.Variant)
			rowIdx++
		}
	}
	want.WriteString("invalid:1:1:1:ok\n")

	mainC := `#include <stdio.h>
#include "f4_gen.h"
static const char *sig_name(fari_Signal s) {
    switch (s) {
    case fari_Signal_Quiet: return "Quiet";
    case fari_Signal_Heard: return "Heard";
    case fari_Signal_Answered: return "Answered";
    default: return "BAD";
    }
}
int main(void) {
    int s, r;
    for (s = 1; s <= 3; s++) {
        for (r = 0; r <= 1; r++) {
            fari_Signal out = fari_Signal_INVALID;
            if (fari_advance((fari_Signal)s, r != 0, &out) != FARI_OK) { return 2; }
            printf("%s:%s->%s\n", sig_name((fari_Signal)s), r ? "true" : "false", sig_name(out));
        }
    }
    {
        fari_Signal sent = fari_Signal_Heard;
        fari_status s0 = fari_advance(fari_Signal_INVALID, false, &sent);
        fari_status s9 = fari_advance((fari_Signal)99, true, &sent);
        fari_status sn = fari_advance(fari_Signal_Quiet, true, NULL);
        printf("invalid:%d:%d:%d:%s\n", (int)s0, (int)s9, (int)sn, sent == fari_Signal_Heard ? "ok" : "clobbered");
    }
    return 0;
}
`
	got := compileAndRunF4C99(t, out, mainC)
	if got != want.String() {
		t.Fatalf("signal.fari parity mismatch:\n--- want ---\n%s--- got ---\n%s", want.String(), got)
	}
}
