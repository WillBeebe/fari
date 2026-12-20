# Compile a Fari surface to HTML

The experimental `go_html` target generates a Go package that uses only the standard library. A surface describes what the viewer sees and which actions a host can handle. The host supplies the model and decides whether to accept each action.

## Render a button

In the [notice example](../../wire/cmd/faric/testdata/notice.fari), the button shows the supplied message. While the host is busy the button is disabled, has no action binding and displays a separate “Please wait” message.

```fari
export surface notice(note: Notice) emits Command
    when note.busy
        text(value="Please wait")
    end
    button(label=note.message, text=note.message,
           disabled=note.busy, activate=Acknowledge)
end
```

Run this from the Fari repository root with Go installed. The example writes the compiler and a standalone program to a temporary directory.

```sh
out=$(mktemp -d)
mkdir "$out/view"
go -C wire build -mod=readonly -o "$out/faric" ./cmd/faric
src=wire/cmd/faric/testdata/notice.fari
"$out/faric" check "$src"
"$out/faric" explain "$src"
"$out/faric" go -html -package view -o "$out/view/notice_gen.go" "$src"
go -C "$out" mod init example.org/demo
cat > "$out/main.go" <<'GO'
package main

import (
    "fmt"
    "log"
    "example.org/demo/view"
)

func main() {
    m, err := view.NewNotice("Review A & B", false)
    if err != nil {
        log.Fatal(err)
    }
    frame, err := view.Render(m)
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println(frame.HTML)
    fmt.Println(frame.Bindings[0].Intent == view.CommandAcknowledge)
}
GO
go -C "$out" run .
```

The program prints the fragment below followed by `true`.

```html
<button type="button" aria-label="Review A &amp; B" data-fari-slot="0">Review A &amp; B</button>
```

## Reuse a component

Declare typed components after the pure declarations and before the exported surface. Pass model paths or loop variables to `use`. For example, the same notice can appear in two places.

```fari
component message(note: Notice)
    text(value=note.message)
end

export surface notice(note: Notice) emits Command
    use message(note)
    button(label=note.message, text=note.message,
           disabled=note.busy, activate=Acknowledge)
    use message(note)
end
```

The compiler expands each call in a fresh scope and checks argument types. Components share the surface’s intent type. There is no browser component registry or additional runtime node. Expansion rejects recursion and limits nesting to 32 levels and total calls to 4,096.

## Connect a host

- Construct the model with generated constructors or pass JSON bytes to `DecodeModel`. Supply every declared field and use integer literals for ranges. Text limits count UTF-8 bytes.
- `Render` returns a complete frame or an error. Each enabled button's slot indexes that frame's `Bindings`. A static HTML export has no event handlers. Use only current bindings and recheck authorization before acting.
- `Present(sink, stamp, model)` renders and calls `sink.Commit(stamp, frame)` once on success. Check scope, mount and revision at commit. A refusal propagates to the caller.
- `PlanJSON()` returns the same surface structure for a compatible browser host. Verify `FariContractSHA256` against the plan bytes. Keep model data and bindings private. Plan literals are public.

## Keep selection in Fari

Add `using update from Empty` to opt into a state machine. The [selection example](../../wire/fari4/surface/testdata/selection.fari) starts with no selected task. Pressing a different task selects it. Pressing the same task again clears selection.

```fari
decision update(state: Selection, event: Intent) -> Selection ! {}
    return match state | event
        _             | ClearSelection    -> Empty
        Empty         | ToggleTask(id, _) -> Selected(id)
        Selected(old) | ToggleTask(id, _) -> if old == id then Empty else Selected(id)
    end
end

export surface task(t: Task) emits Intent using update from Empty
    button(label=t.label, text=t.label, activate=ToggleTask(t.id, t.generation))
end
```

Build it in a separate package using the compiler from the first example.

```sh
mkdir "$out/selection"
src=wire/fari4/surface/testdata/selection.fari
"$out/faric" explain "$src"
"$out/faric" go -html -package selection -o "$out/selection/task_gen.go" "$src"
go -C wire test -run '^TestHTMLSelectionPackage$' ./cmd/faric
```

Start each mount with `state := selection.InitialState()`. On a real activation, check that the binding belongs to the active mount, revision and task generation. Then call `next, err := selection.Update(state, binding.Intent)` and retain `next` only on success. The host supplies the next render model and resets state when the scope changes. In this example the decision compares only IDs, so the generation check belongs in the host.

Machine surfaces emit `fari.html/2`. The plan carries the initial state and a finite transition table for the browser. Go compiles the same pure decision to typed code. `DecodeState` and `DecodeIntent` accept tagged JSON, including `{"tag":"Empty"}` and `{"tag":"ToggleTask","id":"test","generation":"2"}`. Surfaces without a machine retain `fari.html/1`.

Use distinct state and event choices, a starting variant with no fields and an exhaustive match over both arguments. An arm may keep state, construct a state from matched fields or compare two fields for equality. The compiler limits the table to 256 state/event pairs and eight nested comparisons. Each state or event may occupy at most 32 KiB.

## Supported subset

Use one final `export surface` with a record input and a closed intent choice. The [task strip](../../wire/fari4/surface/testdata/task_steps.fari) demonstrates a keyed window, a choice match and pure enum helpers for CSS classes. The elements are `group`, `progress`, `button`, `image` and `text`. The image element is a labeled span for a CSS glyph. The compiler rejects raw markup, inline handlers and effectful helpers.

The `dashboard-v1` profile permits one loop, up to 64 items and actions, 80 elements and depth 8. Use unique ASCII keys of 1–96 bytes without an initial `@`. Run `faric explain -json` for the plan, inferred effects and work bounds. Ordinary executable and library targets reject surfaces. The HTML target requires an importable package and rejects `-route`, `-func` and `-trace`.

## Opt-in `surface-v3` profile (`fari.html/3`)

Add `profile "surface-v3"` at the end of the `export surface` header (after `emits <Intent>` and any optional `using <dec> from <Init>`) to opt in to `fari.html/3` while keeping `dashboard-v1` (`fari.html/1` and `fari.html/2`) unchanged when omitted:

```fari
export surface archive_v3(model: Model) emits Intent using reduce from Closed profile "surface-v3"
```

The `surface-v3` profile expands compile-time and runtime budgets to:

- `512` emitted elements, depth `16`, and `256` action bindings
- `512 KiB` rendered HTML, `128 KiB` bindings JSON, `64 KiB` plan JSON, and `256 KiB` / `16,384` model JSON values
- Keyed window limit `64` and up to `8` sequential non-nested `each` loops (bindings qualify item keys with the zero-based loop ordinal `${loopOrdinal}:${itemKey}`)
- Accessible labels up to `256` bytes, long text up to `4,096` bytes (`Ascii` or `Utf8` on `text`, `pre`, and `code`), and up to `64` children inside each `svg` element

It also enables sixteen semantic element families beyond `dashboard-v1`:

- Structure and text: `landmark`, `heading`, `pre`, `code`, `status`, `disclosure`, and composition `slot` (with optional `expanded` on `button`)
- Navigation and forms: `link`, `form`, `label`, `input`, `select`, `checkbox`, and `dialog`
- Tables and inline vector graphics: `table` (`thead`, `tbody`, `tr`, `th`, `td`) and `svg` (`svg_g`, `svg_rect`, `svg_circle`, `svg_line`, `svg_path`, `svg_text`)

Interactive controls may emit typed value events (`input`, `change`, `submit`, `dismiss`) alongside `activate`. A handler binding the live control value passes `value` in its intent constructor, which generated ESM code records as `valueField` on the binding and resolves at runtime with `resolveBinding(binding, rawValue)`. In causal effect graphs, event external roots are namespaced as `"event:input"`, `"event:change"`, `"event:submit"`, and `"event:dismiss"` so they remain distinct from the top-level `"input"` model root.

