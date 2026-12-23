package ui

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

const boundedResultSrc = `fari 5
export application bounded_result

export choice Fault
  Full
  Broken
end

export record Note
  code: Int64
  text: Utf8<0, 40>
  short: Utf8<0, 7>
  raw: Bytes<0, 3>
end

export record Page
  nums: Seq<Int64, 0, 4>
  from: UInt64
  to: UInt64
  picked: Seq<Int64, 0, 4>
end

pure fn pick(page: Page) -> Result<Seq<Int64, 1, 2>, Fault>
  seq_slice(page.nums, page.from, page.to)
end

pure fn two_keys() -> Map<Int64, Bool, 2>
  let one: Map<Int64, Bool, 2> = map_put(map_new<Int64, Bool, 1>(), 1, true)
  one
end

pure fn holding(n: Int64) -> Set<Int64, 2>
  set_add(set_new<Int64, 1>(), n)
end

ui bounded
    interactive true
    root Root
    escape_html true
    keyboard_nav true
    reduced_motion false
    component Root
        state Page
        init Page { nums: [10, 20, 30], from: 0u64, to: 2u64, picked: [] }
        derived first_picked: Int64 = match pick(state)
          Ok(nums) -> match seq_get(nums, 0u64)
            Some(n) -> n
            None -> 0
          end
          Err(fault) -> -1
        end
        derived sliced: Result<Seq<Int64, 1, 2>, Fault> = pick(state)
        derived sliced_huge: Seq<Int64, 0, 4> = seq_slice(state.nums, 1u64, 18446744073709551615u64)
        derived appended: Result<Seq<Int64, 0, 3>, Unit> = seq_append(state.nums, 9)
        derived joined: Result<Seq<Int64, 1, 4>, Bool> = seq_concat(state.nums, state.nums)
        derived put_new: Result<Map<Int64, Bool, 1>, Note> = map_put(two_keys(), 7, true)
        derived put_same: Result<Map<Int64, Bool, 1>, Unit> = map_put(two_keys(), 1, false)
        derived added_new: Result<Set<Int64, 1>, Unit> = set_add(holding(1), 7)
        derived added_same: Result<Set<Int64, 1>, Unit> = set_add(holding(1), 1)
        derived united: Result<Set<Int64, 1>, UInt32> = set_union(holding(1), holding(2))
        derived shared: Result<Set<Int64, 1>, Unit> = set_intersect(holding(1), holding(1))
        derived left: Result<Set<Int64, 1>, Unit> = set_diff(holding(1), holding(2))
        derived pushed: Result<Queue<Int64, 1>, Unit> = queue_push(queue_new<Int64, 1>(), 5)
        derived pushed_full: Result<Queue<Int64, 1>, Unit> = queue_push(queue_push(queue_new<Int64, 1>(), 5), 6)
        on show(page: Page)
            page
        end
        on pick_plain(x: Unit)
            Page { ..state, picked: seq_slice(state.nums, state.from, state.to) }
        end
        view
            element "p" do
                text "bounded"
            end
    end
end
`

const boundedTextSrc = `fari 5
export application bounded_text

export record Page
  text: Utf8<0, 12>
  from: UInt64
  to: UInt64
  picked: Utf8<0, 12>
end

ui bounded
    interactive true
    root Root
    escape_html true
    keyboard_nav true
    reduced_motion false
    component Root
        state Page
        init Page { text: "", from: 0u64, to: 0u64, picked: "" }
        derived scalars: Result<Utf8<2, 4>, Unit> = str_scalar_slice(state.text, state.from, state.to)
        derived bytes: Result<Utf8<2, 4>, Unit> = str_byte_slice(state.text, state.from, state.to)
        derived doubled: Result<Utf8<2, 8>, Unit> = str_concat(state.text, state.text)
        derived joined: Result<Utf8<2, 9>, Int64> = str_join([state.text, state.text], "-")
        derived parts: Result<Seq<Utf8<0, 3>, 2>, Unit> = str_split(state.text, ",")
        on show(page: Page)
            page
        end
        on pick_scalars(x: Unit)
            Page { ..state, picked: str_scalar_slice(state.text, state.from, state.to) }
        end
        on pick_bytes(x: Unit)
            Page { ..state, picked: str_byte_slice(state.text, state.from, state.to) }
        end
        view
            element "p" do
                text "bounded"
            end
    end
end
`

// pageStep is one page state, the derived values it must give, and what each event must leave
// in state.picked. Expected values are JSON; boundaryTrap means the event must fail.
type pageStep struct {
	name    string
	state   map[string]Value
	derived map[string]string
	events  map[string]string
}

const boundaryTrap = "FariUIError.BOUNDARY"

// checkPageSteps runs every step through both the Go engine and the generated client.
func checkPageSteps(t *testing.T, src string, steps []pageStep) {
	t.Helper()
	compiled, diags := frontend.Compile("bounded.fari", []byte(src))
	if diags.HasErrors() {
		t.Fatalf("frontend.Compile: %s", diags.Error())
	}
	opts := CompileOptions{AllowInteractive: true}
	out, err := CompileWebUI(compiled.Program, opts)
	if err != nil {
		t.Fatalf("CompileWebUI: %v", err)
	}

	type result struct {
		Derived map[string]any `json:"derived"`
		Events  map[string]any `json:"events"`
	}
	type clientStep struct {
		State  any      `json:"state"`
		Events []string `json:"events"`
	}
	client := make([]clientStep, len(steps))
	for i, st := range steps {
		client[i].State = VRecord(st.state).ToPlain()
		for ev := range st.events {
			client[i].Events = append(client[i].Events, ev)
		}
	}
	clientJSON, err := json.Marshal(client)
	if err != nil {
		t.Fatal(err)
	}
	raw := runGJSScript(t, out.ClientJS, `
import * as mod from './app.mjs';
const app = mod.createApp();
print(JSON.stringify(`+string(clientJSON)+`.map(({ state, events }) => {
  app.dispatch('show', state);
  const res = { derived: app.getViewModel().derived, events: {} };
  for (const ev of events || []) {
    app.dispatch('show', state);
    try {
      app.dispatch(ev, null);
      res.events[ev] = app.getViewModel().state.picked;
    } catch (e) {
      res.events[ev] = e.name + '.' + e.code;
    }
  }
  return res;
})));
`)
	var js []result
	if err := json.Unmarshal(raw, &js); err != nil {
		t.Fatalf("unmarshal gjs results: %v\nraw:\n%s", err, raw)
	}
	if len(js) != len(steps) {
		t.Fatalf("expected %d gjs results, got %d", len(steps), len(js))
	}

	plain := func(v any) any {
		data, isJSON := v.(string)
		if !isJSON {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			data = string(b)
		}
		var out any
		if err := json.Unmarshal([]byte(data), &out); err != nil {
			t.Fatalf("bad JSON %q: %v", data, err)
		}
		return out
	}
	for i, st := range steps {
		t.Run(st.name, func(t *testing.T) {
			eng, err := NewEngine(compiled.Program, "bounded", opts)
			if err != nil {
				t.Fatalf("NewEngine: %v", err)
			}
			show := func() {
				if err := eng.SetState(VRecord(st.state)); err != nil {
					t.Fatalf("SetState: %v", err)
				}
			}
			show()
			vm, _, err := eng.RenderViewModel()
			if err != nil {
				t.Fatalf("RenderViewModel: %v", err)
			}
			got := result{Derived: plain(vm.Derived).(map[string]any), Events: map[string]any{}}
			for ev := range st.events {
				show()
				if err := eng.Dispatch(ev, VUnit()); err == nil {
					picked, err := json.Marshal(eng.State().Record["picked"].ToPlain())
					if err != nil {
						t.Fatal(err)
					}
					got.Events[ev] = plain(string(picked))
				} else if code, ok := ir.DiagCodeOf(err); ok && code == ir.ErrBound {
					got.Events[ev] = boundaryTrap
				} else {
					t.Fatalf("%s: expected ErrBound from Go, got %v", ev, err)
				}
			}
			for target, res := range map[string]result{"go": got, "js": js[i]} {
				for name, want := range st.derived {
					if !reflect.DeepEqual(res.Derived[name], plain(want)) {
						t.Errorf("%s: %s = %v, want %s", target, name, res.Derived[name], want)
					}
				}
				for ev, want := range st.events {
					var wantVal any = boundaryTrap
					if want != boundaryTrap {
						wantVal = plain(want)
					}
					if !reflect.DeepEqual(res.Events[ev], wantVal) {
						t.Errorf("%s: %s = %v, want %s", target, ev, res.Events[ev], want)
					}
				}
			}
			if !reflect.DeepEqual(got, js[i]) {
				t.Errorf("Go and JS disagree:\n go %v\n js %v", got, js[i])
			}
		})
	}
}

// TestBoundedCollectionResultsGoVsJS checks that every collection op the UI layer supports
// honors a Result<T, E> output type in both the Go engine and the generated client: Ok holds
// the collection, and a broken bound is Err instead of an unwrapped or oversized collection.
func TestBoundedCollectionResultsGoVsJS(t *testing.T) {
	step := func(name string, nums []int64, from, to uint64, derived map[string]string, picked string) pageStep {
		vs := make([]Value, len(nums))
		for i, n := range nums {
			vs[i] = VInt(n)
		}
		// These do not depend on the page, so they hold in every step.
		for name, want := range map[string]string{
			"put_new":   `{"err":{"code":-1,"text":"map_put out of bounds","short":"map_put","raw":"6d6170"}}`,
			"put_same":  `{"ok":{"1":false}}`,
			"added_new": `{"err":null}`, "added_same": `{"ok":[1]}`,
			"united": `{"err":1}`, "shared": `{"ok":[1]}`, "left": `{"ok":[1]}`,
			"pushed": `{"ok":[5]}`, "pushed_full": `{"err":null}`,
		} {
			derived[name] = want
		}
		return pageStep{
			name:    name,
			state:   map[string]Value{"nums": VSeq(vs...), "from": VUint(from), "to": VUint(to), "picked": VSeq()},
			derived: derived,
			events:  map[string]string{"pick_plain": picked},
		}
	}
	fault := `{"err":{"_variant":"Full"}}`
	checkPageSteps(t, boundedResultSrc, []pageStep{
		step("inside", []int64{10, 20, 30}, 0, 2, map[string]string{
			"sliced": `{"ok":[10,20]}`, "first_picked": `10`, "sliced_huge": `[20,30]`,
			"appended": `{"err":null}`, "joined": `{"err":false}`,
		}, `[10,20]`),
		step("end past the list", []int64{10, 20}, 1, 99, map[string]string{
			"sliced": `{"ok":[20]}`, "first_picked": `20`, "sliced_huge": `[20]`,
			"appended": `{"ok":[10,20,9]}`, "joined": `{"ok":[10,20,10,20]}`,
		}, `[20]`),
		step("longer than Max", []int64{10, 20, 30}, 0, 3,
			map[string]string{"sliced": fault, "first_picked": `-1`}, `[10,20,30]`),
		step("shorter than Min", nil, 0, 2,
			map[string]string{"sliced": fault, "first_picked": `-1`, "sliced_huge": `[]`, "joined": `{"err":false}`}, `[]`),
		step("inverted", []int64{10, 20, 30}, 3, 1,
			map[string]string{"sliced": fault, "first_picked": `-1`}, boundaryTrap),
		step("inverted past the list", []int64{10}, 9, 5,
			map[string]string{"sliced": fault, "first_picked": `-1`}, boundaryTrap),
	})
}

// TestBoundedTextResultsGoVsJS is the same check for the text ops. Lengths are UTF-8 bytes.
func TestBoundedTextResultsGoVsJS(t *testing.T) {
	step := func(name, text string, from, to uint64, scalars, bytes, pickScalars, pickBytes string, more map[string]string) pageStep {
		derived := map[string]string{"scalars": scalars, "bytes": bytes}
		for name, want := range more {
			derived[name] = want
		}
		return pageStep{
			name:    name,
			state:   map[string]Value{"text": VStr(text), "from": VUint(from), "to": VUint(to), "picked": VStr("")},
			derived: derived,
			events:  map[string]string{"pick_scalars": pickScalars, "pick_bytes": pickBytes},
		}
	}
	fail := `{"err":null}`
	checkPageSteps(t, boundedTextSrc, []pageStep{
		step("inside", "abcd", 1, 3, `{"ok":"bc"}`, `{"ok":"bc"}`, `"bc"`, `"bc"`,
			map[string]string{"doubled": `{"ok":"abcdabcd"}`, "joined": `{"ok":"abcd-abcd"}`, "parts": fail}),
		step("end past the text", "abcd", 2, 99, `{"ok":"cd"}`, `{"ok":"cd"}`, `"cd"`, `"cd"`, nil),
		step("shorter than Min", "a", 0, 1, fail, fail, `"a"`, `"a"`,
			map[string]string{"doubled": `{"ok":"aa"}`, "joined": `{"ok":"a-a"}`, "parts": `{"ok":["a"]}`}),
		step("longer than Max", "abcde", 0, 5, fail, fail, `"abcde"`, `"abcde"`,
			map[string]string{"doubled": fail, "joined": `{"err":-1}`}),
		step("empty", "", 0, 2, fail, fail, `""`, `""`,
			map[string]string{"doubled": fail, "joined": `{"err":-1}`, "parts": `{"ok":[""]}`}),
		step("inverted", "abcd", 3, 1, fail, fail, boundaryTrap, boundaryTrap, nil),
		step("inverted past the text", "abcd", 9, 5, fail, fail, boundaryTrap, boundaryTrap, nil),
		step("splits a character", "a\u00e9", 0, 2, `{"ok":"a\u00e9"}`, fail, `"a\u00e9"`, boundaryTrap, nil),
		step("two parts", "ab,cde", 0, 2, `{"ok":"ab"}`, `{"ok":"ab"}`, `"ab"`, `"ab"`,
			map[string]string{"parts": `{"ok":["ab","cde"]}`}),
		step("too many parts", "a,b,c", 0, 2, `{"ok":"a,"}`, `{"ok":"a,"}`, `"a,"`, `"a,"`, map[string]string{"parts": fail}),
	})
}
