package emitgo_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
)

const checkedParamsSource = `fari 5
export application checked_params

export record Note
    title: Utf8<0, 8>
end

export pure fn at(s: Utf8<0, 8>, i: UInt64) -> UInt8
    s.byte_at(i).unwrap_or(0u8)
end

export pure fn pair(a: Utf8<0, 8>, b: Utf8<0, 8>) -> UInt64
    a.byte_len() + b.byte_len()
end

export pure fn title_len(n: Note) -> UInt64
    n.title.byte_len()
end

export pure fn unchecked_only(s: Utf8<0, 8>) -> UInt64
    s.byte_len()
end

export pure fn passes_param(s: Utf8<0, 8>) -> UInt8
    at(s, 1u64)
end

export pure fn passes_param_in_loop(s: Utf8<0, 8>) -> UInt64
    repeat max_iters 9 with i: UInt64 = 0u64
        let b: UInt8 = at(s, i)
        if b == 0u8 then break i end
        continue(i + 1u64)
    end
end

export pure fn passes_record(n: Note) -> UInt64
    title_len(n)
end

export pure fn passes_narrower(s: Utf8<1, 4>) -> UInt8
    at(s, 0u64)
end

export pure fn passes_second_only(s: Utf8<0, 8>) -> UInt64
    pair(s.trim(), s)
end

export pure fn passes_derived(s: Utf8<0, 8>) -> UInt64
    unchecked_only(s.trim())
end

export pure fn passes_field(n: Note) -> UInt64
    unchecked_only(n.title)
end

export pure fn passes_local(s: Utf8<0, 8>) -> UInt64
    let t: Utf8<0, 8> = s.trim()
    unchecked_only(t)
end

export pure fn passes_match_binding(s: Utf8<0, 8>, o: Option<Utf8<0, 8>>) -> UInt64
    match o
        Some(s) -> unchecked_only(s)
        None -> 0u64
    end
end
`

func emitCheckedParams(t *testing.T) string {
	t.Helper()
	compiled, diags := frontend.Compile("checked_params.fari", []byte(checkedParamsSource))
	if diags.HasErrors() {
		t.Fatalf("frontend.Compile: %s", diags.Error())
	}
	out, err := emitgo.Emit(compiled.Program, emitgo.Options{Package: "checkedpkg"})
	if err != nil {
		t.Fatalf("Emit: %v", err)
	}
	return string(out.Code)
}

func TestCheckedParamsSkipOnlyProvenChecks(t *testing.T) {
	code := emitCheckedParams(t)
	body := func(fn string) string {
		t.Helper()
		re := regexp.MustCompile(`(?m)^func (?:f5Impl|f5Checked)_` + fn + `\([\s\S]*?^}`)
		return strings.Join(re.FindAllString(code, -1), "\n")
	}
	for _, tc := range []struct{ caller, want string }{
		{"passes_param", "f5Checked_at(f5Depth, 0x1, "},
		{"passes_param_in_loop", "f5Checked_at(f5Depth, 0x1, "},
		{"passes_record", "f5Checked_title_len(f5Depth, 0x1, "},
		{"passes_narrower", "f5Checked_at(f5Depth, 0x1, "},
		{"passes_second_only", "f5Checked_pair(f5Depth, 0x2, "},
		{"passes_derived", "f5Impl_unchecked_only(f5Depth, "},
		{"passes_field", "f5Impl_unchecked_only(f5Depth, "},
		{"passes_local", "f5Impl_unchecked_only(f5Depth, "},
		{"passes_match_binding", "f5Impl_unchecked_only(f5Depth, "},
	} {
		if got := body(tc.caller); !strings.Contains(got, tc.want) {
			t.Errorf("%s: want call %q in:\n%s", tc.caller, tc.want, got)
		}
	}
	// Nothing passes a checked parameter here, so there is no second entry point.
	if strings.Contains(code, "f5Checked_unchecked_only") {
		t.Error("emitted an unused f5Checked variant")
	}
}

func TestCheckedParamsStillTrapOnEntry(t *testing.T) {
	runCompiledGoPackage(t, "example.com/checked", "checkedpkg", []byte(emitCheckedParams(t)), `package checkedpkg

import (
	"strings"
	"testing"
)

func TestEntryChecks(t *testing.T) {
	// Every exported function rejects bad text, including the ones whose own
	// callers may skip the check.
	calls := map[string]func(string) error{
		"at":            func(s string) error { _, err := TryAt(s, 0); return err },
		"pair a":        func(s string) error { _, err := TryPair(s, ""); return err },
		"pair b":        func(s string) error { _, err := TryPair("", s); return err },
		"title_len":     func(s string) error { _, err := TryTitleLen(Note{Title: s}); return err },
		"param":         func(s string) error { _, err := TryPassesParam(s); return err },
		"loop":          func(s string) error { _, err := TryPassesParamInLoop(s); return err },
		"record":        func(s string) error { _, err := TryPassesRecord(Note{Title: s}); return err },
		"narrower":      func(s string) error { _, err := TryPassesNarrower(s); return err },
		"second":        func(s string) error { _, err := TryPassesSecondOnly(s); return err },
		"derived":       func(s string) error { _, err := TryPassesDerived(s); return err },
		"field":         func(s string) error { _, err := TryPassesField(Note{Title: s}); return err },
	}
	for name, call := range calls {
		if err := call("ok"); err != nil {
			t.Errorf("%s: valid input: %v", name, err)
		}
		for _, bad := range []string{"a\xff", strings.Repeat("x", 9)} {
			err := call(bad)
			if te, ok := err.(F5TrapError); !ok || te.Code != "F5-BOUND" {
				t.Errorf("%s(%q): got %v, want F5-BOUND", name, bad, err)
			}
		}
	}
	// An unproven argument is still checked when another one is skipped.
	defer func() {
		if te, ok := recover().(F5TrapError); !ok || te.Code != "F5-BOUND" {
			t.Errorf("f5Checked_pair skipped an unproven argument: %v", te)
		}
	}()
	f5Checked_pair(0, 0x2, "a\xff", "")
}

func TestResults(t *testing.T) {
	if got := PassesParam("ab"); got != 'b' {
		t.Errorf("PassesParam = %d", got)
	}
	if got := PassesParamInLoop("héllo"); got != 6 {
		t.Errorf("PassesParamInLoop = %d", got)
	}
	if got := PassesSecondOnly(" a "); got != 4 {
		t.Errorf("PassesSecondOnly = %d", got)
	}
}
`)
}
