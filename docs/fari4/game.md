# Browser games in Fari 4

Compile a game with `faric game -o counter.js counter.fari`. Load that script at the end of an HTML body. A game with a scene replaces the body contents on startup. Use `faric css` for the matching stylesheet. See [Checkers](../../games/checkers) for a complete offline game and a trainer using the same rules.

For a headless game without `scene` or `durable` storage, compile an importable stdlib-only Go package with `faric game -package counter -o counter_gen.go counter.fari`. `counter.New()` initializes the machine and runs `start()` if declared; each `fn` becomes an exported method returning `(float64, error)`.

```fari
fari 4
export game counter
state points = 0
fn score()
    set points = points + 1
end
scene
    node button counter
        text "Score {points}"
        click score()
    end
end
end
```

Each factory call creates independent state. The optional zero-argument function `start()` runs once. In CommonJS, `require("./counter.js")()` returns a headless instance with one method per function. A scene also exposes `mount(element)`, which returns a timer cleanup function. The browser script emits a global `fari_counter` factory and starts one instance. No source parser runs at play time.

## State and control flow

- Declare a scalar with `state turn = 1` or a zero-filled array with `state board[64]`. Read with `board(i)`, write with `set board(i) = value`. Array indices must be integers in range.
- Use `fn name(a, b)`, `let` for immutable bindings, `var` for mutable locals, `set`, `call`, and `return`. The default return is zero. Functions can reference previously declared state and functions. Calls have fixed arity. There is no recursion.
- Use `when condition` with optional `else`, or `repeat i 64` to visit indices 0 through 63. Close blocks with `end`. Expressions use the [motion](motion.md) numeric operators. Zero is false. Comparisons return 0 or 1. Only the chosen arm of `choose(test, yes, no)` runs.
- Limits include 256 KiB of source, 4096 statements, 16 parameters, 65536 array cells, 4096 iterations per repeat, 8192 scene elements and text nodes, and 32768 scene bindings. A step throws after two million function entries and loop iterations. Errors do not roll back earlier mutations.

## Scene

Place one optional `scene` at the end. Nest `node tag class-name` blocks, optionally inside repeats. Tags are restricted to a built-in list of layout, text and button elements. Bind `text`, `title` and `label` to quoted strings with numeric expressions in braces. Text is inserted as text nodes. Use `flag selected condition`, `show condition`, `disabled condition`, `pressed condition`, and `live` for class, visibility, button and accessibility updates.

Use `click score()` for a user action. A single scene-level `after 500 step() running` schedules a new action in milliseconds while its condition holds. The delay is 16 to 60000 ms and the action expression must contain no spaces. Bindings refresh after an action, cancelling the previous timer and reusing mounted nodes. Keep reads free of side effects.
