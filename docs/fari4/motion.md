# Fari 4 animation and canvas

Use an animation to advance numeric state. Use a canvas to turn that state into drawing commands. Compile both ahead of time with `faric animation -o drift.js drift.fari` and `faric canvas -o dots.js dots.fari`. Each command accepts a single source module and writes JavaScript to stdout if you omit `-o`. Output files must be new. Use `faric check` to validate a module and `faric explain -json` to inspect its interface, cost bounds and output digest.

```fari
fari 4
export animation drift
input phase
input dt
output phase = (phase + clamp(dt, 0, 0.08) * 2) % 6.283185307179586
end
```

```fari
fari 4
export canvas dots
input phase
input width
input height
grid x y (8, 8, width, height, 16, 16) limit 2048
    let radius = 2 + sin(phase + x / 40)
    when radius > 1.5
        circle(x, y, radius, 1)
    else
        rect(x, y, 1, 1, 0)
    end
end
end
```

The host supplies time in seconds for this example, the backing canvas size and a palette. Load the generated functions in the same scope as the caller.

```js
const state = { phase: 0, dt: 0 }
const colors = ['#48627a', '#99e9d5']
const pen = {
  circle(x, y, radius, ink) {
    ctx.fillStyle = colors[ink]
    ctx.beginPath()
    ctx.arc(x, y, radius, 0, 2 * Math.PI)
    ctx.fill()
  },
  rect(x, y, w, h, ink) {
    ctx.fillStyle = colors[ink]
    ctx.fillRect(x, y, w, h)
  }
}
function draw(seconds) {
  state.dt = seconds
  state.width = ctx.canvas.width
  state.height = ctx.canvas.height
  fari_drift(state, state)
  ctx.clearRect(0, 0, state.width, state.height)
  return fari_dots(state, pen)
}
```

## Execution contract

- Each file starts with `fari 4`, then a single export. Declare finite numeric inputs before any statements. Use one statement per line. Blank lines and lines beginning with `#` are ignored. Identifiers start with a lowercase ASCII letter, have up to 64 alphanumeric or underscore characters and cannot be `constructor`, `prototype` or `shaders`.
- A `let` binds an immutable local. Expressions use decimal numbers, arithmetic, comparisons, numeric logical operators, parentheses, and the functions `sin cos abs exp log floor round ceil sqrt atan2 hypot min max pow clamp choose`. Comparisons and logical operations yield 0 or 1. `choose(test, yes, no)` evaluates just the selected branch. Zero is false. There is no access to arbitrary JavaScript, the DOM, a clock or randomness.
- An animation requires at least one unique output. `fari_name(inputs, outputs)` computes and checks all results before assigning any output fields and returns the output object. Inputs and outputs may share the same plain mutable object. Each expression sees the original inputs. Missing or nonfinite inputs and nonfinite outputs raise RangeError.
- A canvas calls a host pen with `line(x1,y1,x2,y2,ink)`, `circle(x,y,radius,ink)`, `rect(x,y,w,h,ink)` or `stamp(index,x,y,scale,ink)`. Ink and glyph indices are host-defined. Drawing effects occur in source order. The host handles clipping, palette lookup and batching. A `when` block can include an `else`. Bindings stay local to each branch.
- One optional top-level `grid x y (left,top,right,bottom,dx,dy) limit N` visits cells in row order with exclusive upper bounds. Nonpositive steps or empty bounds visit zero cells. Nonfinite grid parameters raise RangeError. The canvas returns the number of visited cells, including cells that produced no commands. Without a grid it returns zero.
- Limits are 256 KiB of source, 512 statements, 8 levels of canvas blocks, 4096 cells and a conservative ceiling of 65536 drawing commands. Expressions have limits of 4096 bytes, 1024 tokens and 128 parser levels.
