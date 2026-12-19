# Fari 4 decision tables

A table is every answer a finite rule can give, written down as JSON. Write the rule once in Fari. Compile it to Go with `faric go -package`, and give the same answers to JavaScript, Python or anything else that can read JSON with `faric table`. No Fari runs in the reader.

```fari
fari 4
choice Light
    Red
    Green
end

export decision may_cross(light: Light, siren: Bool) -> Bool ! {}
    return match light | siren
        _     | true  -> false
        Red   | false -> false
        Green | false -> true
    end
end
```

Compile it with `faric table cross.fari` to write JSON to standard output, or use `faric table -o cross.json cross.fari` to write a file. The output path must be new. `faric check cross.fari` checks the module as usual, including that the match covers every case.

```json
{
  "abi": "fari.table/1",
  "source_sha256": "…",
  "tables": [
    {
      "name": "may_cross",
      "inputs": [
        {"name": "light", "type": "Light", "values": ["Red", "Green"]},
        {"name": "siren", "type": "Bool", "values": ["false", "true"]}
      ],
      "result": "Bool",
      "rows": ["false", "false", "true", "false"]
    }
  ]
}
```

The real output puts each array element on its own line.

## Read a table

Rows are in row-major order. The first input varies slowest and the last varies fastest. Each input lists its values in declaration order, with `false` before `true`. To find a row, look up the position of each argument in its input's `values`, then fold from the left.

```js
function lookup(table, ...args) {
  let row = 0
  table.inputs.forEach((input, i) => {
    const at = input.values.indexOf(args[i])
    if (at < 0) throw new RangeError(`${table.name}: unknown ${input.name}`)
    row = row * input.values.length + at
  })
  return table.rows[row]
}
```

Every cell is a string. `result` tells the reader how to take it: `Bool` cells are `true` or `false`, a choice cell is a constructor name, and a text cell is the text itself. A host that receives names from outside, such as a status string from a server, maps unknown names to an explicit alternative like `Other` before the lookup. The table has no default row.

## What can be a table

- The compiler writes one table for each exported `refrain` or `decision`, in source order. Helpers that are not exported can have any type.
- Each input is `Bool` or a `choice` whose alternatives carry no fields. Each result is `Bool`, such a choice, or printable ASCII text.
- An exported generic refrain, a numeric or text input, an alternative with fields, or an `Option` result is rejected. A module with no exports is rejected.
- Limits are 64 tables per module, 8 inputs per table and 4,096 rows per table.

The compiler fills the table by running the checked rule in the reference interpreter once per row. `source_sha256` is the SHA-256 of the exact source bytes, so a reader can pin the rule it expects. A table says what the rule returns. It grants no permission to act on the answer.

The Go APIs `compiler.CompileTables(src)` and `fari4.CompileTables(src)` return the JSON bytes or an error.
