package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strconv"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
)

//go:embed cogito.model
var weights []byte

const currentGenerator = "v2"

type distribution map[string]int

type model struct {
	Format                           string
	Names, Numbers, Texts, Operators distribution
	Next                             map[string]distribution
}

type sampler struct {
	model
	r         *rand.Rand
	generator string
	// Beta(1,1) posteriors for the chance that an expression makes
	// both decisions on one conversation. No native results enter here.
	visits, mixed [4]int
}

func newSampler(seed uint64) *sampler {
	s := &sampler{r: rand.New(rand.NewPCG(seed, 1)), generator: currentGenerator}
	if err := json.Unmarshal(weights, &s.model); err != nil || s.Format != "cogito.fari/1" {
		panic("invalid embedded Cogito model")
	}
	for name := range s.Names {
		t, d := syntax.Lex(spec.NewSourceFile("", []byte(name)), spec.DefaultProfile())
		if d.HasErrors() || len(t) != 2 || t[0].Kind != spec.TokIdentLower {
			delete(s.Names, name)
		}
	}
	return s
}

func (s *sampler) draw(d distribution) string {
	total := 0
	for _, count := range d {
		total += count
	}
	n := s.r.IntN(total)
	for _, token := range slices.Sorted(maps.Keys(d)) {
		n -= d[token]
		if n < 0 {
			return token
		}
	}
	panic("empty distribution")
}

func (s *sampler) name(after string, used map[string]bool) string {
	if s.r.IntN(2) == 0 {
		d := distribution{}
		for name, weight := range s.Next[after] {
			if !used[name] && s.Names[name] > 0 {
				d[name] = weight
			}
		}
		if len(d) > 0 {
			return s.draw(d)
		}
	}
	for {
		if name := s.draw(s.Names); !used[name] {
			return name
		}
	}
}

type event struct {
	Value uint64 `json:"value"`
	Flag  bool   `json:"flag"`
	Text  string `json:"text"`
}

type trial struct {
	Source   string  `json:"source"`
	Control  string  `json:"control"`
	Epoch    uint64  `json:"epoch"`
	Events   []event `json:"events"`
	expected []reply // Independently evaluated from the unrendered expression.
}

type expr struct {
	op, left, right string
	kids            []expr
}

func (e expr) render(a, b string, control bool) string {
	term := func(x string) string {
		switch x {
		case "old":
			return a
		case "value", "flag", "text":
			return b + "." + x
		case "length":
			return "len(" + b + ".text)"
		}
		return x
	}
	sub := func(i int) string { return e.kids[i].render(a, b, control) }
	switch e.op {
	case "not":
		return "(not " + sub(0) + ")"
	case "and", "or":
		return "(" + sub(0) + " " + e.op + " " + sub(1) + ")"
	case "if":
		return "(if " + sub(0) + " then " + sub(1) + " else " + sub(2) + ")"
	case "guardAnd", "guardOr":
		test := "((" + b + ".value / " + a + ") > 1)"
		if control {
			return "(if " + a + " == 0 then " + strconv.FormatBool(e.op == "guardOr") + " else " + test + ")"
		}
		if e.op == "guardAnd" {
			return "((" + a + " != 0) and " + test + ")"
		}
		return "((" + a + " == 0) or " + test + ")"
	case "ordinal":
		if control {
			return b + ".flag"
		}
		return "((if " + b + ".flag then Zulu else Alpha) < Alpha)"
	case "capture":
		if control {
			return "(" + a + " == " + b + ".value)"
		}
		// Distinct source binders can have identical camel-case spellings.
		binder := a + "_"
		if binder == b {
			binder += "_"
		}
		return "(match " + b + ".value\n        " + binder + " -> " + a + " == " + binder + "\n    end)"
	case "match":
		if !control {
			return "(match " + term(e.left) + "\n        " + e.right + " -> true\n        _ -> false\n    end)"
		}
		return "(" + term(e.left) + " == " + e.right + ")"
	case "":
		return term(e.left)
	default:
		return "(" + term(e.left) + " " + e.op + " " + term(e.right) + ")"
	}
}

func (e expr) hasOrdinal() bool {
	return e.op == "ordinal" || slices.ContainsFunc(e.kids, expr.hasOrdinal)
}

type program struct {
	names [7]string
	body  expr
}

var canonical = [7]string{"decide0", "past0", "event0", "result0", "slot0", "state0", "input0"}

// Rendering a second time with canonical binders and simple equality
// instead of literal matches also checks the interpreter.
func (p program) render(control bool) string {
	n := p.names
	if control {
		n = canonical
	}
	decls := ""
	if !control && p.body.hasOrdinal() {
		decls = "choice Rank derives Data, Eq, Ord\n    Zulu\n    Alpha\nend\n\n"
	}
	return fmt.Sprintf(`fari 4

%[9]srecord State
    %[5]s : UInt
end
record Event
    value : UInt
    flag : Bool
    text : Utf8<0,48>
end
record Reply
    value : UInt
    flag : Bool
end
record Step
    state : State
    reply : Reply
end

refrain %[1]s(%[2]s: UInt, %[3]s: Event) -> Bool ! {}
    return %[8]s
end

export refrain initial(epoch: UInt) -> State ! {}
    return State { %[5]s: epoch }
end

export decision next_turn(%[6]s: State, %[7]s: Event) -> Step ! {}
    let %[4]s = %[1]s(%[6]s.%[5]s, %[7]s)
    let updated = if %[4]s then %[7]s.value else %[6]s.%[5]s
    return Step {
        state: State { %[5]s: updated },
        reply: Reply { value: updated, flag: %[4]s }
    }
end
`, n[0], n[1], n[2], n[3], n[4], n[5], n[6], p.body.render(n[1], n[2], control), decls)
}

func (s *sampler) generate() (int, program, trial) {
	var p program
	// Keep the original draw sequence available for replay of the published
	// v1 sweep. New probes are explicit additions to the learned vocabulary.
	extended := s.generator != "v1"
	used := map[string]bool{"updated": true, "initial": true, "next_turn": true}
	if extended {
		// A parameter or refrain called len shadows the builtin used below.
		used["len"] = true
	}
	for i, after := range []string{"refrain", "", "", "let", "record", "next_turn", ""} {
		if after == "" {
			after = p.names[i-1]
		}
		p.names[i] = s.name(after, used)
		used[p.names[i]] = true
	}
	// Favor productions that exercise both branches in the reference
	// machine. Continue exploring even after repeated misses.
	policy := distribution{}
	for i := range s.visits {
		policy[strconv.Itoa(i)] = 1 + 100*(s.mixed[i]+1)/(s.visits[i]+2)
	}
	arm, _ := strconv.Atoi(s.draw(policy))
	ops := maps.Clone(s.Operators)
	for _, op := range []string{"not", "and", "or"} {
		delete(ops, op)
	}
	number := s.draw(s.Numbers)
	text := s.draw(s.Texts)
	n, _ := strconv.ParseUint(number, 10, 64)
	pick := func(ss ...string) string { return ss[s.r.IntN(len(ss))] }
	var unicodeProbe string
	if extended {
		unicodeProbe = pick("é", "e\u0301", "音", "🎵")
		if s.r.IntN(3) == 0 {
			text = unicodeProbe
		}
	}
	var tree func(int, int) expr
	tree = func(depth, kind int) expr {
		if depth == 0 {
			if extended && s.r.IntN(4) == 0 {
				return expr{op: pick("capture", "guardAnd", "guardOr", "ordinal")}
			}
			switch s.r.IntN(4) {
			case 0:
				return expr{left: "flag"}
			case 1:
				return expr{op: pick("==", "!="), left: "text", right: strconv.QuoteToASCII(text)}
			default:
				return expr{op: s.draw(ops), left: pick("value", "old", "length"), right: pick("value", "old", number)}
			}
		}
		child := func() expr { return tree(depth-1, s.r.IntN(4)) }
		switch kind {
		case 0:
			if s.r.IntN(2) == 0 {
				return expr{op: "match", left: "text", right: strconv.QuoteToASCII(text)}
			}
			return expr{op: "match", left: pick("old", "value"), right: number}
		case 1:
			return expr{op: "if", kids: []expr{child(), child(), child()}}
		case 2:
			return expr{op: s.draw(distribution{"and": s.Operators["and"], "or": s.Operators["or"]}), kids: []expr{child(), child()}}
		default:
			return expr{op: "not", kids: []expr{child()}}
		}
	}
	p.body = tree(1+s.r.IntN(3), arm)
	epoch := s.r.Uint64()
	var events []event
	for _, value := range []uint64{n, n - 1, n + 1, 0, ^uint64(0), s.r.Uint64()} {
		for _, flag := range []bool{false, true} {
			events = append(events, event{value, flag, pick(text, "", s.draw(s.Texts))})
		}
	}
	if extended {
		events[0].Text = unicodeProbe
		if s.r.IntN(2) == 0 {
			epoch = 0
		}
	}
	s.r.Shuffle(len(events), func(i, j int) { events[i], events[j] = events[j], events[i] })
	return arm, p, buildTrial(p, epoch, events)
}
