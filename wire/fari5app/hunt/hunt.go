// Package hunt looks for programs on which the Fari 5 backends disagree with
// the reference evaluator. It writes random well-typed programs, runs each one
// everywhere, and reduces whatever differs to a small source file.
package hunt

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/harness"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// Schema names the report format.
const Schema = "fari.hunt/1"

const (
	unitsPerProgram = 16
	callsPerUnit    = 10
	// Step limits differ by design between the evaluator and compiled code, so
	// a hunt runs with room to spare and ignores calls that still hit one.
	header = "fari 5\nexport application hunt\n\nprofile name \"hunt\" max_loop_steps 1000000 max_alloc_bytes 67108864 max_call_depth 64 allow_float64 true\n\n"
)

// Options selects what to run. The same Seed and Programs give the same hunt.
type Options struct {
	Seed     uint64
	Programs int
	Workers  int // programs in flight; 0 means 2
	Run      harness.RunOptions

	compare func(*ir.Program, []harness.BatchCallCase, *harness.RunOptions) ([]harness.BatchCaseResult, error) // for tests
}

// Report is the outcome of a hunt.
type Report struct {
	Schema       string                                `json:"schema"`
	Seed         uint64                                `json:"seed"`
	Programs     int                                   `json:"programs"`
	Functions    int                                   `json:"functions"`
	Rejected     int                                   `json:"rejected"` // generated functions the verifier refused
	Calls        int                                   `json:"calls"`
	Compared     map[harness.TargetKind]int            `json:"compared"`     // calls each backend answered
	Unsupported  map[harness.TargetKind]map[string]int `json:"unsupported"`  // functions a backend declined, by reason
	Inconclusive int                                   `json:"inconclusive"` // calls that hit the evaluator's own limits
	Constructs   map[string]int                        `json:"constructs"`   // functions containing each construct
	Unreduced    int                                   `json:"unreduced"`    // failures left over once a kind had enough examples
	Findings     []*Finding                            `json:"findings"`
}

// Finding is one reduced disagreement.
type Finding struct {
	Targets    []harness.TargetKind  `json:"targets"`    // backends that disagree in the same way
	Kind       string                `json:"kind"`       // how the two outcomes differ
	Constructs []string              `json:"constructs"` // what is left in the reduced program
	Source     string                `json:"source"`
	Args       []eval.Value          `json:"args"`
	Call       string                `json:"call"`
	Want       harness.TargetOutcome `json:"want"`
	Got        harness.TargetOutcome `json:"got"`  // from the first target
	Seed       uint64                `json:"seed"` // of the program it was reduced from
	Function   string                `json:"function"`
	Similar    int                   `json:"similar"` // other failures of this kind with the same constructs in them
}

// job is one function with the calls to make.
type job struct {
	u     *unit
	calls [][]eval.Value
}

// failure is a call on which one target disagreed.
type failure struct {
	target harness.TargetKind
	kind   string
	args   []eval.Value
	want   harness.TargetOutcome
	got    harness.TargetOutcome

	u     *unit
	decls []string
	seed  uint64
	also  []harness.TargetKind // targets that failed the same way
}

type hunter struct {
	opts Options
	mu   sync.Mutex
	rep  *Report
}

// Run hunts until opts.Programs programs are done or ctx ends, then reduces
// what failed.
func Run(ctx context.Context, opts Options, log func(format string, args ...any)) *Report {
	if opts.Workers <= 0 {
		opts.Workers = 2
	}
	if opts.compare == nil {
		opts.compare = harness.RunDifferentialBatch
	}
	h := &hunter{opts: opts, rep: &Report{
		Schema: Schema, Seed: opts.Seed, Compared: map[harness.TargetKind]int{},
		Unsupported: map[harness.TargetKind]map[string]int{}, Constructs: map[string]int{}, Findings: []*Finding{},
	}}
	failed := make([][]*failure, opts.Programs)
	inParallel(opts.Programs, opts.Workers, func(i int) {
		if ctx.Err() == nil {
			failed[i] = h.program(opts.Seed + uint64(i))
			log("program %d of %d: %d disagreements", i+1, opts.Programs, len(failed[i]))
		}
	})

	for left := merge(slices.Concat(failed...)); len(left) > 0; {
		// Failures of one kind on one target often share a cause, so take each
		// kind in turn. The order never depends on timing: a seed gives one report.
		groups := map[string][]*failure{}
		for _, f := range left {
			key := string(f.target) + ": " + f.kind
			groups[key] = append(groups[key], f)
		}
		keys := slices.Sorted(maps.Keys(groups))
		found, again := make([][]*Finding, len(keys)), make([][]*failure, len(keys))
		inParallel(len(keys), opts.Workers*2, func(i int) {
			log("reducing %d x %s", len(groups[keys[i]]), keys[i])
			found[i], again[i] = h.reduceAll(groups[keys[i]])
		})
		h.rep.Findings = append(h.rep.Findings, slices.Concat(found...)...)
		left = slices.Concat(again...)
	}
	return h.rep
}

// merge joins failures of one function that look the same on several targets.
// They are reduced on the target that is quickest to run.
func merge(fails []*failure) []*failure {
	quick := []harness.TargetKind{harness.TargetPython, harness.TargetJS, harness.TargetWasm, harness.TargetGo, harness.TargetOTP}
	fails = slices.Clone(fails)
	slices.SortStableFunc(fails, func(a, b *failure) int {
		return slices.Index(quick, a.target) - slices.Index(quick, b.target)
	})
	first := map[string]*failure{}
	var out []*failure
	for _, f := range fails {
		key := fmt.Sprint(f.seed, " ", f.u.entry.name, " ", f.kind, " ", f.got.ValueJSON)
		if m := first[key]; m != nil && !f.broken() {
			m.also = append(m.also, f.target)
			continue
		}
		first[key] = f
		out = append(out, f)
	}
	return out
}

// Check runs a trivial program on every target, so that a missing tool is not
// mistaken for a finding.
func Check(opts Options) error {
	prog, err := compile(nil, "export pure fn same(a: Bool) -> Bool\na\nend\n")
	if err != nil {
		return err
	}
	run := opts.Run
	run.Targets = (&hunter{opts: opts}).targets()
	results, err := harness.RunDifferentialBatch(prog, []harness.BatchCallCase{{FnName: "same", Args: []eval.Value{eval.BoolVal(true)}}}, &run)
	if err != nil {
		return err
	}
	for _, o := range results[0].Outcomes {
		if o.Status != harness.OutcomeOK {
			return fmt.Errorf("%s does not work here (use -targets to leave it out): %s", o.Target, strings.TrimSpace(clip(o.Error, 600)))
		}
	}
	return nil
}

func inParallel(n, workers int, do func(int)) {
	var wg sync.WaitGroup
	gate := make(chan struct{}, workers)
	for i := range n {
		gate <- struct{}{}
		wg.Go(func() {
			defer func() { <-gate }()
			do(i)
		})
	}
	wg.Wait()
}

// maxPerKind bounds how many failures of one kind are reduced.
const maxPerKind = 6

// reduceAll reduces failures of one kind. A tool that rejects generated code
// names the cause, so one example is enough there. Otherwise it goes on with
// the failures least like the findings it has.
// Targets that agree on the reduced program after all come back as failures.
func (h *hunter) reduceAll(fails []*failure) (out []*Finding, again []*failure) {
	rest := slices.Clone(fails)
	slices.SortStableFunc(rest, func(a, b *failure) int { return len(a.u.text()) - len(b.u.text()) })
	like := func(f *failure) *Finding {
		has := f.u.constructs()
		for _, k := range out {
			if !slices.ContainsFunc(k.Constructs, func(c string) bool { return !slices.Contains(has, c) }) {
				return k
			}
		}
		return nil
	}
	for tries := 0; len(rest) > 0 && tries < maxPerKind; tries++ {
		at := max(0, slices.IndexFunc(rest, func(f *failure) bool { return like(f) == nil }))
		f := rest[at]
		rest = slices.Delete(rest, at, at+1)
		r := &reducer{h: h, fail: f}
		small := r.reduce(f.u)
		found := &Finding{
			Targets: []harness.TargetKind{f.target}, Kind: f.kind, Constructs: small.constructs(), Source: source(f.decls, small.text()),
			Args: r.fail.args, Call: callText(small.entry, r.fail.args), Want: r.fail.want, Got: r.fail.got,
			Seed: f.seed, Function: f.u.entry.name,
		}
		for _, t := range f.also {
			got, _, _ := h.batch(f.decls, t, []*job{{u: small, calls: [][]eval.Value{found.Args}}})
			if got[0] != nil && got[0].kind == f.kind {
				found.Targets = append(found.Targets, t)
			} else {
				alone := *f
				alone.target, alone.also = t, nil
				again = append(again, &alone)
			}
		}
		if same := slices.IndexFunc(out, func(k *Finding) bool { return slices.Equal(k.Constructs, found.Constructs) }); same >= 0 {
			out[same].Similar++
		} else {
			out = append(out, found)
		}
		if f.broken() {
			break
		}
	}
	for _, f := range rest {
		if k := like(f); k != nil {
			k.Similar++
		} else if len(out) > 0 && f.broken() {
			out[0].Similar++
		} else {
			h.mu.Lock()
			h.rep.Unreduced++
			h.mu.Unlock()
		}
	}
	return out, again
}

func (f *failure) broken() bool { return strings.HasPrefix(f.kind, "backend broken: ") }

// program generates one program and runs it on every target.
func (h *hunter) program(seed uint64) []*failure {
	rng := harness.NewRNG(seed)
	g := newGen(rng, h.small(seed))
	var jobs []*job
	rejected := 0
	for i := 0; len(jobs) < unitsPerProgram && i < 20*unitsPerProgram; i++ {
		u := g.unit(fmt.Sprintf("t%d", i))
		prog, err := compile(g.decls, u.text())
		if err != nil {
			rejected++
			continue
		}
		in := inputs{prog: prog, rng: rng}
		j := &job{u: u}
		for range callsPerUnit {
			var args []eval.Value
			for _, p := range prog.LookupFunc(u.entry.name).Params {
				args = append(args, in.value(p.Type, 0))
			}
			j.calls = append(j.calls, args)
		}
		if constant(prog, j.calls, u.entry.name) && rng.Uint64n(5) > 0 {
			continue
		}
		jobs = append(jobs, j)
	}

	h.mu.Lock()
	h.rep.Programs++
	h.rep.Functions += len(jobs)
	h.rep.Rejected += rejected
	h.rep.Calls += len(jobs) * callsPerUnit
	for _, j := range jobs {
		for _, op := range j.u.constructs() {
			h.rep.Constructs[op]++
		}
	}
	h.mu.Unlock()

	targets := h.targets()
	fails := make([][]*failure, len(targets))
	inParallel(len(targets), len(targets), func(i int) { fails[i] = h.run(g.decls, targets[i], jobs) })
	out := slices.DeleteFunc(slices.Concat(fails...), func(f *failure) bool { return f == nil })
	for _, f := range out {
		f.seed = seed
	}
	return out
}

// small reports whether a program should stay within what WebAssembly
// compiles, which is a small part of the language. With other targets to
// compare as well, every second program does.
func (h *hunter) small(seed uint64) bool {
	targets := h.targets()
	return slices.Contains(targets, harness.TargetWasm) && (len(targets) == 1 || seed%2 == 0)
}

// constant reports whether every call gives the same answer, as when the
// arguments never reach the result. Such a function has little to tell.
func constant(prog *ir.Program, calls [][]eval.Value, name string) bool {
	var first string
	for i, args := range calls {
		res, err := eval.EvalFunc(prog, name, args, nil)
		answer := "trap"
		if err == nil {
			answer = show(res.Value)
		}
		if i == 0 {
			first = answer
		} else if answer != first {
			return false
		}
	}
	return true
}

func (h *hunter) targets() []harness.TargetKind {
	all := h.opts.Run.Targets
	if len(all) == 0 {
		all = append(harness.AllSupportedTargets(), harness.TargetWasm)
	}
	var out []harness.TargetKind
	for _, t := range all {
		if t != harness.TargetEval && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// run makes every job's calls on one target and returns each job's first
// failure. One function a backend cannot build spoils the whole program, so a
// program that fails as a whole is split until the culprit is alone.
func (h *hunter) run(decls []string, target harness.TargetKind, jobs []*job) []*failure {
	fails, counts, whole := h.batch(decls, target, jobs)
	if whole && len(jobs) > 1 {
		mid := len(jobs) / 2
		return append(h.run(decls, target, jobs[:mid]), h.run(decls, target, jobs[mid:])...)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.rep.Compared[target] += counts.compared
	h.rep.Inconclusive += counts.inconclusive
	if counts.unsupported != "" {
		if h.rep.Unsupported[target] == nil {
			h.rep.Unsupported[target] = map[string]int{}
		}
		h.rep.Unsupported[target][counts.unsupported]++
	}
	return fails
}

type counts struct {
	compared, inconclusive int
	unsupported            string
}

// batch runs the jobs as one program. whole reports that no call got through.
func (h *hunter) batch(decls []string, target harness.TargetKind, jobs []*job) (fails []*failure, n counts, whole bool) {
	fails = make([]*failure, len(jobs))
	var text strings.Builder
	var cases []harness.BatchCallCase
	var owner []int
	for i, j := range jobs {
		tag := fmt.Sprintf("_%d", i)
		j.u.write(&text, tag)
		for _, args := range j.calls {
			name := j.u.entry.name + tag
			cases = append(cases, harness.BatchCallCase{Name: name, FnName: name, Args: args})
			owner = append(owner, i)
		}
	}
	prog, err := compile(decls, text.String())
	if err != nil { // each function compiled alone, so the program is too big
		return fails, n, true
	}
	opts := h.opts.Run
	opts.Targets = []harness.TargetKind{harness.TargetEval, target}
	results, err := h.opts.compare(prog, cases, &opts)
	if err != nil {
		return fails, n, true
	}
	whole = true
	for ci, r := range results {
		want, got := r.Outcomes[0], r.Outcomes[1]
		if got.Status != harness.OutcomeInfraError && got.Status != harness.OutcomeUnsupported {
			whole = false
		}
		switch i := owner[ci]; {
		case got.Status == harness.OutcomeUnsupported:
			n.unsupported = normal(got.Error)
		case limitTrap(want) || limitTrap(got):
			n.inconclusive++
		default:
			n.compared++
			if !r.Matched && fails[i] == nil {
				fails[i] = &failure{target: target, kind: kindOf(want, got), args: r.Case.Args, want: want, got: got, u: jobs[i].u, decls: decls}
			}
		}
	}
	return fails, n, whole
}

func limitTrap(o harness.TargetOutcome) bool { return o.TrapCode == "F5-EVAL-STEPS" }

func kindOf(want, got harness.TargetOutcome) string {
	side := func(o harness.TargetOutcome) string {
		switch o.Status {
		case harness.OutcomeTrap:
			return "trap " + o.TrapCode
		case harness.OutcomeInfraError:
			return "broken: " + normal(o.Error)
		}
		return string(o.Status)
	}
	if want.Status == harness.OutcomeOK && got.Status == harness.OutcomeOK {
		return "different values"
	}
	if got.Status == harness.OutcomeInfraError { // whatever the evaluator said, nothing ran
		return "backend " + side(got)
	}
	return "evaluator " + side(want) + ", backend " + side(got)
}

var (
	noise   = regexp.MustCompile("0x[0-9a-f]+|[0-9]+|\"[^\"]*\"|'[^']*'|`[^`]*`|/[^ :]+")
	nested  = regexp.MustCompile(`\[[^\[\]]*\]|\([^()]*\)`)
	problem = regexp.MustCompile(`\.(go|erl):\d+:|(?i)error:|exception|panic:`)
)

// normal keeps the telling line of a tool's message, without the names, types
// and numbers that vary from program to program.
func normal(msg string) string {
	lines := strings.Split(strings.TrimSpace(msg), "\n")
	line := lines[0]
	for _, l := range lines[1:] {
		if problem.MatchString(l) {
			line = l
			break
		}
	}
	line = noise.ReplaceAllString(line, "_")
	for before := ""; line != before; {
		before, line = line, nested.ReplaceAllString(line, "")
	}
	line = strings.Join(strings.Fields(line), " ")
	if len(line) > 90 {
		line = strings.ToValidUTF8(line[:90], "")
	}
	return line
}

func compile(decls []string, body string) (*ir.Program, error) {
	prog, _, _, err := harness.CompileFariSource("hunt.fari", []byte(header+strings.Join(decls, "\n")+"\n"+body))
	return prog, err
}

// source is a whole file holding body and only the declarations it needs.
func source(decls []string, body string) string {
	used := make([]bool, len(decls))
	for again := true; again; {
		again = false
		for i, d := range decls {
			name := strings.Fields(d)[2]
			if !used[i] && regexp.MustCompile(`\b`+name+`\b`).MatchString(body) {
				used[i], again = true, true
				body = d + "\n" + body
			}
		}
	}
	text := header + strings.TrimRight(body, "\n") + "\n"
	if tidy, diags := frontend.Format([]byte(text)); !diags.HasErrors() {
		return string(tidy)
	}
	return text
}

func (u *unit) constructs() []string {
	var out []string
	for _, f := range u.fns() {
		f.body.walk(func(n *node) {
			if n.op != "var" && n.op != "literal" && n.op != "block" && !slices.Contains(out, n.op) {
				out = append(out, n.op)
			}
		})
	}
	slices.Sort(out)
	return out
}
