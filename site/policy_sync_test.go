// Sync and GJS differential parity checks for embedded Fari 5 policies in fari/site.
//
// Run with go -C wire test -v ../site/policy_sync_test.go from the fari repo root.
package site_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/grammar"
	"github.com/WillBeebe/fari/wire/limits"
)

type gjsTurn struct {
	From, Kind string
	Count      int
	Reply, ID  string
	Said       string
}

type gjsTalk struct {
	Protocol string
	Turns    []gjsTurn
	Finish   string
}

func TestFariEmbeddedPoliciesAndGJSParity(t *testing.T) {
	for _, tc := range []struct {
		fari   string
		js     string
		global string
	}{
		{"../site/verify_policy.fari", "../site/verify.js", "__fariVerifyPolicy"},
		{"../site/player/sound_policy.fari", "../site/player/sound.js", "__fariSoundPolicy"},
	} {
		fariRaw, err := os.ReadFile(tc.fari)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(fariRaw)
		wantHeader := "// Source SHA256: " + hex.EncodeToString(sum[:])
		jsRaw, err := os.ReadFile(tc.js)
		if err != nil {
			t.Fatal(err)
		}
		jsStr := string(jsRaw)
		if !strings.Contains(jsStr, "/* BEGIN faric app -experimental-app -profile js -global "+tc.global+" ") ||
			!strings.Contains(jsStr, wantHeader) ||
			!strings.Contains(jsStr, "/* END faric app */") {
			t.Fatalf("%s embedded block out of sync with %s (want %s)", tc.js, tc.fari, wantHeader)
		}
	}
	memJS, err := os.ReadFile("../site/memoria/site.js")
	if err != nil {
		t.Fatal(err)
	}
	memStr := string(memJS)
	if !strings.Contains(memStr, "/* BEGIN faric app -experimental-app -profile js -global __memoriaSitePolicy site_policy.fari */") ||
		!strings.Contains(memStr, "/* END faric app */") {
		t.Fatal("../site/memoria/site.js missing embedded __memoriaSitePolicy markers")
	}
	if memFari, err := os.ReadFile("../../memoria/site/site_policy.fari"); err == nil {
		memSum := sha256.Sum256(memFari)
		wantMemHdr := "// Source SHA256: " + hex.EncodeToString(memSum[:])
		if !strings.Contains(memStr, wantMemHdr) {
			t.Fatalf("../site/memoria/site.js out of sync with ../../memoria/site/site_policy.fari (want %s)", wantMemHdr)
		}
	}

	gjs, err := exec.LookPath("gjs")
	if err != nil {
		t.Skip("needs gjs")
	}

	// 1. Differential grammar check: 500 random talks x 24 turns (12,000 frames) + boundary/non-ASCII/surrogate cases.
	const talks, turns = 500, 24
	r := rand.New(rand.NewPCG(7, 11))
	kinds := []string{"say", "part", "part", "end", "cancel", "which", "clarify", "echo", "refer", "teach", "shout", "café"}
	counts := []int{0, 0, 1, 2, 5, 256, 257, limits.FrameV1, limits.FrameV1 + 1}
	var lines []gjsTalk
	for c := range talks {
		checker, protocol := grammar.Checker{}, limits.ProtocolV0
		if c%3 == 0 {
			checker, protocol = grammar.NewCheckerV1(), limits.ProtocolV1
		}
		var ids []string
		tk := gjsTalk{Protocol: protocol}
		for i := range turns {
			s := gjsTurn{
				From:  []string{"a", "b", "a", "b", "a", "b", "c", "café"}[r.IntN(8)],
				Kind:  kinds[r.IntN(len(kinds))],
				Count: counts[r.IntN(len(counts))],
				ID:    fmt.Sprintf("%064x", c*turns+i+1),
			}
			switch k := r.IntN(10); {
			case k < 2 || len(ids) == 0:
			case k == 2:
				s.Reply = fmt.Sprintf("%064x", 1<<40)
			case k == 3:
				s.Reply = "ABC"
			case k < 8:
				s.Reply = ids[len(ids)-1-r.IntN(min(3, len(ids)))]
			default:
				s.Reply = ids[r.IntN(len(ids))]
			}
			if err := checker.Accept(s.From, s.Kind, s.Count, s.Reply, s.ID); err != nil {
				s.Said = err.Error()
			} else {
				ids = append(ids, s.ID)
			}
			tk.Turns = append(tk.Turns, s)
		}
		if err := checker.Finish(); err != nil {
			tk.Finish = err.Error()
		}
		lines = append(lines, tk)
	}
	payloadJSON, err := json.Marshal(lines)
	if err != nil {
		t.Fatal(err)
	}
	verifyJS, err := os.ReadFile("../site/verify.js")
	if err != nil {
		t.Fatal(err)
	}
	soundJS, err := os.ReadFile("../site/player/sound.js")
	if err != nil {
		t.Fatal(err)
	}
	tmpScript := t.TempDir() + "/check_fari_site.js"
	scriptBody := `
function assert(c, m) { if (!c) throw new Error("FAIL: " + m); }
globalThis.window = globalThis;
globalThis.module = { exports: {} };
` + string(verifyJS) + `
const { Checker } = globalThis.module.exports;
const talks = ` + string(payloadJSON) + `;
let seen = 0;
for (const tk of talks) {
  const ch = new Checker(tk.Protocol);
  for (const t of tk.Turns) {
    const got = ch.accept(t.From, t.Kind, t.Count, t.Reply, t.ID);
    seen++;
    if (got !== t.Said) throw new Error("grammar mismatch: " + JSON.stringify(t) + " got=" + JSON.stringify(got));
  }
  if (ch.finish() !== tk.Finish) throw new Error("finish mismatch: want=" + tk.Finish + " got=" + ch.finish());
}
// Adversarial checks (lone surrogate, oversized UTF-8, 2^32+1 count, float count)
const adv = new Checker("fari/stream/v0");
assert(adv.check("\ud800", "say", 1, "") === "invalid frame", "surrogate from");
assert(adv.check("a", "é".repeat(40), 1, "") === "unknown Fari frame kind", "oversized utf8 kind");
assert(adv.check("a", "say", 4294967297, "") === "invalid frame", "2^32+1 count");
assert(adv.check("a", "say", 1.5, "") === "invalid frame", "float count rejected");
assert(globalThis.__fariVerifyPolicy.verify_boundaries_ok() === true, "verify boundaries");

// 2. Sound policy checks
globalThis.document = { querySelector: () => null, querySelectorAll: () => [], addEventListener: () => {} };
` + string(soundJS) + `
const SP = globalThis.__fariSoundPolicy;
assert(SP.sound_boundaries_ok() === true, "sound boundaries");
assert(SP.sound_midi(63, true) === 98, "sound cap 63");
assert(SP.sound_midi(64, true) === 0, "sound cap+1 64");
assert(SP.pulse_accent(1, -0.5) === 7, "round_i32(-1.5) matches Math.round");
assert(FariSound.hz(4294967296) === 0, "hz 32-bit wrap rejected");
assert(FariSound.hz(0) > 130 && FariSound.hz(63) > 2000, "hz valid range");
print("GJS_FARI_SITE_OK:" + seen);
`
	if err := os.WriteFile(tmpScript, []byte(scriptBody), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(gjs, tmpScript).CombinedOutput()
	if err != nil {
		t.Fatalf("gjs fari/site parity failed: %v\n%s", err, out)
	}
	wantTag := fmt.Sprintf("GJS_FARI_SITE_OK:%d", talks*turns)
	if !strings.Contains(string(out), wantTag) {
		t.Fatalf("unexpected gjs output: %q (want %q)", string(out), wantTag)
	}
}
