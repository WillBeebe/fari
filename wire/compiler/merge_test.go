package compiler

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
)

func TestBranchMerge96IfElse(t *testing.T) {
	var b strings.Builder
	b.WriteString("fari 2\nx = a <say><00>\n")
	for i := range 16 {
		fmt.Fprintf(&b, "q%d = b <which> @x\n", i)
	}
	for i := range limits.V1.StreamIfs {
		b.WriteString("if x == x\n")
		if i < 16 {
			// Clarify 16 independent outer questions on the then-arm (would yield 2^16 exact paths).
			fmt.Fprintf(&b, "    a%d = a <clarify><01> @q%d\n", i, i)
		} else {
			fmt.Fprintf(&b, "    lq%d = b <which> @x\n", i)
			fmt.Fprintf(&b, "    la%d = a <clarify><02> @lq%d\n", i, i)
		}
		b.WriteString("else\n")
		fmt.Fprintf(&b, "    e%d = b <echo> $x @x\n", i)
		b.WriteString("end\n")
	}
	src := []byte(b.String())
	start := time.Now()
	files, err := Generate(src)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("96 if/else fari 2 failed: %v", err)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("96 if/else compile took %v, want < 2s", elapsed)
	}
	if len(files.Go) == 0 || len(files.Rust) == 0 {
		t.Fatal("empty generated output")
	}

	// Re-answering q0 after the 96 branches must still fail via OR-joined answered state.
	b.WriteString("again = a <clarify><03> @q0\n")
	if _, err := Generate([]byte(b.String())); err == nil || !strings.Contains(err.Error(), "pending peer") {
		t.Fatalf("expected pending peer rejection after OR-join, got %v", err)
	}
}

func TestBranchEquivalenceExisting(t *testing.T) {
	var programs []string
	// Branching cases from compiler_test.go, library_test.go, dual_test.go.
	programs = append(programs,
		`fari 1
input <09><01>
type = a <say> $input
reply = b <echo><11><02> @type
if reply != type
    q = b <which> @type
    fixed = a <clarify> $type @q
    if fixed == type
        a2 = b <echo> $fixed @fixed
    end
else
    q = a <refer> @reply
end
expect input == type`,
		`fari 1
input <00>
call = a <say><01>
if call == input
    ear = b <echo> $call @call
    expect ear == call
else
    q = b <which> @call
    reply = a <clarify> $call @q
end
next = a <say><07>`,
		`fari 1
input <04><08>
begin = a <part> "H"
hello = a <end> "i" @begin
heard = b <echo> $hello @hello
reply = a <say> $input
if input == reply
    expect hello == heard
    serve / $heard
else
    guess = b <which> @reply
    repair = a <clarify> $hello @guess
end
check = b <say> "H"
expect check == reply`,
		"fari 1\nx = a <say><00>\np = b <part><01>\nif x == x\nexpect x == x\nend",
		"fari 1\nx = a <say><00>\nif x == x\np = b <part><01>\nend",
		"fari 1\nx = a <say><00>\nif x == x\nexpect x == x",
		"fari 1\nx = a <say><00>\nif x == x\nend",
		"fari 1\nx = a <say><00>\nif x == x\ny = b <say><02>\nend\nexpect x == y",
		"fari 1\nx = a <say><00>\nif x == x\ny = b <say><02>\nelse\ny = b <clarify><02> @x\nend",
		"fari 1\nx = a <say><00>\nq = b <which> @x\nif x == x\ny = a <clarify><03> @q\nend\nz = a <clarify><04> @q",
		"fari 1\nx = a <say><00>\n"+strings.Repeat("if x == x\nexpect x == x\nend\n", 7),
		"fari 1\nx = a <say><00>\nq = b <which> @x\nrepeat 2\nif x == x\nz = a <clarify><03> @q\nend\nend",
	)
	for _, pat := range []string{"../../examples/*.fari", "../../examples/*/*.fari"} {
		matches, err := filepath.Glob(pat)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range matches {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			programs = append(programs, string(data))
		}
	}
	if len(programs) < 40 {
		t.Fatalf("expected existing examples and branch tests, got %d", len(programs))
	}
	for idx, src := range programs {
		assertMergeMatchesExact(t, fmt.Sprintf("existing_%d", idx), []byte(src))
	}
}

func TestBranchEquivalenceCorpus(t *testing.T) {
	const corpusSize = 3000
	rng := rand.New(rand.NewPCG(0x20261216, 0xf3a00001))
	var accepted, rejected int
	for idx := range corpusSize {
		src := generateCorpusProgram(rng, idx)
		ok := assertMergeMatchesExact(t, fmt.Sprintf("corpus_%d", idx), src)
		if ok {
			accepted++
		} else {
			rejected++
		}
	}
	if accepted < 500 || rejected < 500 {
		t.Fatalf("corpus insufficiently balanced: accepted=%d rejected=%d", accepted, rejected)
	}
	t.Logf("corpus=%d accepted=%d rejected=%d (100%% parity between OR-join and exact-path oracle)", corpusSize, accepted, rejected)
}

func assertMergeMatchesExact(t *testing.T, label string, src []byte) bool {
	t.Helper()
	got, gotErr := generateWithExactPaths(src, false)
	want, wantErr := generateWithExactPaths(src, true)
	if (gotErr == nil) != (wantErr == nil) {
		t.Fatalf("%s: accept/reject mismatch\nOR-join err: %v\nexact err:   %v\nsource:\n%s", label, gotErr, wantErr, src)
	}
	if gotErr != nil {
		if gotErr.Error() != wantErr.Error() {
			t.Fatalf("%s: error mismatch\nOR-join: %v\nexact:   %v\nsource:\n%s", label, gotErr, wantErr, src)
		}
		return false
	}
	if !bytes.Equal(got.Go, want.Go) || !bytes.Equal(got.Rust, want.Rust) {
		t.Fatalf("%s: generated code differs between OR-join and exact-path oracle\nsource:\n%s", label, src)
	}
	return true
}

type corpusBuilder struct {
	rng        *rand.Rand
	buf        strings.Builder
	seq        int
	ifs        int
	maxIfs     int
	outerQs    []corpusQuestion
	utterances []corpusUtterance
	answered   map[string]bool
}

type corpusQuestion struct {
	name     string
	answerer string // peer who can clarify ("a" or "b")
}

type corpusUtterance struct {
	name string
	from string // "a" or "b"
}

func (cb *corpusBuilder) nextName(prefix string) string {
	cb.seq++
	return fmt.Sprintf("%s%d", prefix, cb.seq)
}

func (cb *corpusBuilder) emitStmt(indent string, allowNested bool, qPool []corpusQuestion) map[string]bool {
	answeredHere := make(map[string]bool)
	// Keep total branches <= 6 so exact-path oracle stays <= 64 paths.
	if allowNested && cb.ifs < cb.maxIfs && cb.rng.IntN(10) < 3 {
		return cb.emitBranch(indent, qPool)
	}
	if cb.ifs < cb.maxIfs && cb.rng.IntN(20) == 0 && len(cb.utterances) > 0 {
		cb.emitLoopWithBranch(indent, qPool)
		return answeredHere
	}
	var avail []corpusQuestion
	for _, q := range qPool {
		if !cb.answered[q.name] {
			avail = append(avail, q)
		}
	}
	n := cb.rng.IntN(100)
	if n < 30 && len(qPool) > 0 && (len(avail) > 0 || cb.rng.IntN(12) == 0) {
		var q corpusQuestion
		if len(avail) > 0 {
			q = avail[cb.rng.IntN(len(avail))]
		} else {
			q = qPool[cb.rng.IntN(len(qPool))]
		}
		who := q.answerer
		if cb.rng.IntN(40) == 0 {
			// Occasional wrong-peer clarify.
			if who == "a" {
				who = "b"
			} else {
				who = "a"
			}
		}
		name := cb.nextName("c")
		fmt.Fprintf(&cb.buf, "%s%s = %s <clarify><02> @%s\n", indent, name, who, q.name)
		cb.answered[q.name] = true
		answeredHere[q.name] = true
		return answeredHere
	}
	switch {
	case n < 62:
		// Arm-local which + optional clarify.
		u := cb.utterances[cb.rng.IntN(len(cb.utterances))]
		asker, answerer := "b", "a"
		if u.from == "b" {
			asker, answerer = "a", "b"
		}
		if cb.rng.IntN(40) == 0 {
			// Occasional wrong-sender which.
			asker = u.from
		}
		lq := cb.nextName("lq")
		fmt.Fprintf(&cb.buf, "%s%s = %s <which> @%s\n", indent, lq, asker, u.name)
		if cb.rng.IntN(3) != 0 {
			la := cb.nextName("la")
			fmt.Fprintf(&cb.buf, "%s%s = %s <clarify><03> @%s\n", indent, la, answerer, lq)
		}
	case n < 82:
		// Complete part/end or part/cancel stream inside the arm.
		who := "a"
		if cb.rng.IntN(2) == 0 {
			who = "b"
		}
		p := cb.nextName("p")
		fmt.Fprintf(&cb.buf, "%s%s = %s <part><04>\n", indent, p, who)
		if cb.rng.IntN(50) == 0 {
			// Occasional unclosed part inside arm to verify finish error parity.
			return answeredHere
		}
		endName := cb.nextName("e")
		if cb.rng.IntN(3) == 0 {
			fmt.Fprintf(&cb.buf, "%s%s = %s <cancel> @%s\n", indent, endName, who, p)
		} else {
			fmt.Fprintf(&cb.buf, "%s%s = %s <end><05> @%s\n", indent, endName, who, p)
		}
	case n < 93:
		ref := cb.utterances[cb.rng.IntN(len(cb.utterances))].name
		who := "b"
		if cb.rng.IntN(2) == 0 {
			who = "a"
		}
		name := cb.nextName("r")
		fmt.Fprintf(&cb.buf, "%s%s = %s <echo> $%s @%s\n", indent, name, who, ref, ref)
	case n < 98:
		ref := cb.utterances[cb.rng.IntN(len(cb.utterances))].name
		fmt.Fprintf(&cb.buf, "%sexpect %s == %s\n", indent, ref, ref)
	default:
		// Occasional invalid clarify against non-which or duplicate name.
		if cb.rng.IntN(2) == 0 {
			name := cb.nextName("badc")
			ref := cb.utterances[cb.rng.IntN(len(cb.utterances))].name
			fmt.Fprintf(&cb.buf, "%s%s = b <clarify><01> @%s\n", indent, name, ref)
		} else {
			dup := cb.utterances[0].name
			fmt.Fprintf(&cb.buf, "%s%s = a <say><09>\n", indent, dup)
		}
	}
	return answeredHere
}

func (cb *corpusBuilder) emitBranch(indent string, qPool []corpusQuestion) map[string]bool {
	if cb.ifs >= cb.maxIfs {
		return cb.emitStmt(indent, false, qPool)
	}
	cb.ifs++
	op := "=="
	if cb.rng.IntN(2) == 0 {
		op = "!="
	}
	left := cb.utterances[cb.rng.IntN(len(cb.utterances))].name
	right := cb.utterances[cb.rng.IntN(len(cb.utterances))].name
	fmt.Fprintf(&cb.buf, "%sif %s %s %s\n", indent, left, op, right)

	saved := make(map[string]bool, len(cb.answered))
	for k, v := range cb.answered {
		saved[k] = v
	}
	thenCount := 1 + cb.rng.IntN(2)
	thenAns := make(map[string]bool)
	for range thenCount {
		for k := range cb.emitStmt(indent+"    ", true, qPool) {
			thenAns[k] = true
		}
	}
	elseAns := make(map[string]bool)
	if cb.rng.IntN(3) != 0 {
		cb.buf.WriteString(indent + "else\n")
		cb.answered = make(map[string]bool, len(saved))
		for k, v := range saved {
			cb.answered[k] = v
		}
		elseCount := 1 + cb.rng.IntN(2)
		for range elseCount {
			for k := range cb.emitStmt(indent+"    ", true, qPool) {
				elseAns[k] = true
			}
		}
	}
	cb.buf.WriteString(indent + "end\n")
	cb.answered = saved
	joined := make(map[string]bool)
	for k := range thenAns {
		cb.answered[k] = true
		joined[k] = true
	}
	for k := range elseAns {
		cb.answered[k] = true
		joined[k] = true
	}
	return joined
}

func (cb *corpusBuilder) emitLoopWithBranch(indent string, qPool []corpusQuestion) {
	cb.buf.WriteString(indent + "repeat 2\n")
	cb.ifs++
	left := cb.utterances[0].name
	fmt.Fprintf(&cb.buf, "%s    if %s == %s\n", indent, left, left)
	if len(qPool) > 0 && cb.rng.IntN(4) == 0 {
		// Occasionally tests loop outside-clarify rejection inside a branch.
		q := qPool[cb.rng.IntN(len(qPool))]
		name := cb.nextName("lc")
		fmt.Fprintf(&cb.buf, "%s        %s = %s <clarify><07> @%s\n", indent, name, q.answerer, q.name)
	} else {
		base := cb.utterances[0].name
		lq := cb.nextName("lq")
		la := cb.nextName("la")
		fmt.Fprintf(&cb.buf, "%s        %s = b <which> @%s\n", indent, lq, base)
		fmt.Fprintf(&cb.buf, "%s        %s = a <clarify><07> @%s\n", indent, la, lq)
	}
	cb.buf.WriteString(indent + "    else\n")
	fmt.Fprintf(&cb.buf, "%s        expect %s == %s\n", indent, left, left)
	cb.buf.WriteString(indent + "    end\n")
	cb.buf.WriteString(indent + "end\n")
}

func generateCorpusProgram(rng *rand.Rand, idx int) []byte {
	cb := &corpusBuilder{
		rng:      rng,
		maxIfs:   4 + rng.IntN(3), // 4..6 ifs -> <= 64 exact paths
		answered: make(map[string]bool),
	}
	if idx%2 == 0 {
		cb.buf.WriteString("fari 1\n")
	} else {
		cb.buf.WriteString("fari 2\n")
	}
	cb.buf.WriteString("x = a <say><00>\ny = b <echo><01> @x\n")
	cb.utterances = []corpusUtterance{{name: "x", from: "a"}, {name: "y", from: "b"}}

	numQs := 2 + rng.IntN(2)
	for i := range numQs {
		qname := fmt.Sprintf("q%d", i)
		if i%2 == 0 {
			fmt.Fprintf(&cb.buf, "%s = b <which> @x\n", qname)
			cb.outerQs = append(cb.outerQs, corpusQuestion{name: qname, answerer: "a"})
		} else {
			fmt.Fprintf(&cb.buf, "%s = a <which> @y\n", qname)
			cb.outerQs = append(cb.outerQs, corpusQuestion{name: qname, answerer: "b"})
		}
	}

	// Emit 1..3 top-level branches.
	topBranches := 1 + rng.IntN(3)
	for range topBranches {
		if cb.ifs < cb.maxIfs {
			cb.emitBranch("", cb.outerQs)
		}
	}

	// Post-branch checks: exercise both clean and double-clarified outer questions.
	var avail []corpusQuestion
	for _, q := range cb.outerQs {
		if !cb.answered[q.name] {
			avail = append(avail, q)
		}
	}
	switch rng.IntN(4) {
	case 0, 1:
		var q corpusQuestion
		if len(avail) > 0 && rng.IntN(2) == 0 {
			q = avail[rng.IntN(len(avail))]
		} else {
			q = cb.outerQs[rng.IntN(len(cb.outerQs))]
		}
		name := cb.nextName("postc")
		fmt.Fprintf(&cb.buf, "%s = %s <clarify><06> @%s\n", name, q.answerer, q.name)
	case 2:
		if cb.ifs < cb.maxIfs {
			cb.emitBranch("", cb.outerQs)
		}
	default:
		ref := cb.utterances[rng.IntN(len(cb.utterances))].name
		fmt.Fprintf(&cb.buf, "tail = a <say> $%s\n", ref)
	}
	return []byte(cb.buf.String())
}
