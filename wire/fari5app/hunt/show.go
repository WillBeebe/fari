package hunt

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/harness"
)

// callText writes a call for people to read; Finding.Args is the exact form.
func callText(f *fn, args []eval.Value) string {
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = f.params[i].name + " = " + show(a)
	}
	return f.name + "(" + strings.Join(parts, ", ") + ")"
}

func show(v eval.Value) string {
	list := func(open string, vs []eval.Value, end string) string {
		parts := make([]string, len(vs))
		for i, e := range vs {
			parts[i] = show(e)
		}
		return open + strings.Join(parts, ", ") + end
	}
	fields := func() string {
		parts := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			parts[i] = f.Name + ": " + show(f.Value)
		}
		return strings.Join(parts, ", ")
	}
	switch v.Kind {
	case eval.ValBool:
		return strconv.FormatBool(v.BoolVal)
	case eval.ValInt:
		return strconv.FormatInt(v.IntVal, 10)
	case eval.ValUInt:
		return strconv.FormatUint(v.UintVal, 10)
	case eval.ValFixed:
		return fmt.Sprintf("fixed(%d, %d)", v.IntVal, v.Scale)
	case eval.ValTimestamp:
		return fmt.Sprintf("timestamp(%d, %s)", v.IntVal, v.TimeUnit)
	case eval.ValDuration:
		return fmt.Sprintf("duration(%d, %s)", v.IntVal, v.TimeUnit)
	case eval.ValFloat64:
		return strconv.FormatFloat(v.FloatVal, 'g', -1, 64)
	case eval.ValString:
		return strconv.QuoteToASCII(v.StrVal)
	case eval.ValBytes:
		return "b" + quoteBytes(string(v.BytesVal))
	case eval.ValOption:
		if v.Inner == nil {
			return "None"
		}
		return "Some(" + show(*v.Inner) + ")"
	case eval.ValResult:
		name := "Err("
		if v.IsOk {
			name = "Ok("
		}
		if v.Inner == nil {
			return name + "())"
		}
		return name + show(*v.Inner) + ")"
	case eval.ValSeq:
		return list("[", v.Elems, "]")
	case eval.ValSet:
		return list("{", v.Elems, "}")
	case eval.ValTuple:
		return list("(", v.Elems, ")")
	case eval.ValMap:
		parts := make([]string, len(v.Entries))
		for i, e := range v.Entries {
			parts[i] = show(e.Key) + ": " + show(e.Value)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case eval.ValRecord:
		return v.TypeName + " { " + fields() + " }"
	case eval.ValChoice:
		if len(v.Fields) == 0 {
			return v.TypeName + "." + v.Variant
		}
		return v.TypeName + "." + v.Variant + "(" + fields() + ")"
	}
	return "()"
}

// File is the reduced program with what went wrong in comments above it.
func (f *Finding) File() string {
	var b strings.Builder
	note := func(name, text string) {
		b.WriteString("# " + name + ": " + strings.Join(strings.Fields(clip(text, 600)), " ") + "\n")
	}
	note("faric hunt", fmt.Sprintf("the evaluator and %s disagree (seed %d, %s)", f.names(", "), f.Seed, f.Function))
	note("call", f.Call)
	note("eval", outcomeText(f.Want))
	note(string(f.Targets[0]), outcomeText(f.Got))
	return b.String() + f.Source
}

func (f *Finding) names(sep string) string {
	parts := make([]string, len(f.Targets))
	for i, t := range f.Targets {
		parts[i] = string(t)
	}
	return strings.Join(parts, sep)
}

// Name is a file name for the finding.
func (f *Finding) Name(n int) string { return fmt.Sprintf("%02d-%s.fari", n, f.names("-")) }

func outcomeText(o harness.TargetOutcome) string {
	if o.Status == harness.OutcomeOK {
		return o.ValueJSON
	}
	return strings.TrimSpace(string(o.Status) + " " + o.TrapCode + " " + o.Error)
}

func clip(s string, limit int) string {
	if len(s) > limit {
		s = strings.ToValidUTF8(s[:limit], "") + "..."
	}
	return s
}

// Text is the report for people to read.
func (r *Report) Text() string {
	var b strings.Builder
	for i, f := range r.Findings {
		fmt.Fprintf(&b, "--- %d. %s: %s", i+1, f.names(", "), f.Kind)
		if f.Similar > 0 {
			fmt.Fprintf(&b, " (%d similar)", f.Similar)
		}
		b.WriteString("\n" + f.File() + "\n")
	}
	fmt.Fprintf(&b, "%d programs, %d functions, %d calls from seed %d\n", r.Programs, r.Functions, r.Calls, r.Seed)
	for _, t := range slices.Sorted(maps.Keys(r.Compared)) {
		fmt.Fprintf(&b, "%-7s %d calls compared", t, r.Compared[t])
		declined := 0
		for _, n := range r.Unsupported[t] {
			declined += n
		}
		if declined > 0 {
			fmt.Fprintf(&b, ", %d functions declined", declined)
		}
		b.WriteString("\n")
	}
	if r.Inconclusive > 0 {
		fmt.Fprintf(&b, "%d calls hit the evaluator's own limits and count for nothing\n", r.Inconclusive)
	}
	if r.Unreduced > 0 {
		fmt.Fprintf(&b, "%d more failures were not reduced; run again once these are fixed\n", r.Unreduced)
	}
	fmt.Fprintf(&b, "%d disagreements\n", len(r.Findings))
	return b.String()
}
