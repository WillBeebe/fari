# Fari 4 CSS

A stylesheet module compiles to deterministic CSS. Start with `fari 4`, then declare one exported stylesheet. Each `rule` has a quoted selector, one or more declarations, and an `end`. Close the stylesheet with another `end`.

```fari
fari 4
export stylesheet dashboard
    rule ":root"
        token fb_card = "#171925"
    end
    rule "html[data-theme=aurora] .card, html[data-theme=aurora] .panel"
        background_color = "var(--fb-card)"
        box_shadow = "0 4px 12px rgba(0, 0, 0, 0.3)"
    end
    media "(max-width: 720px)"
        rule "html[data-theme=aurora] .card"
            padding = "8px"
        end
    end
    container "(width < 452px)"
        rule ".card"
            padding_inline = "8px"
        end
    end
    keyframes "fade"
        stop "0%, 100%"
            opacity = "0.5"
        end
        stop "50%"
            opacity = "1"
        end
    end
end
```

Compile it with `faric css dashboard.fari` to write CSS to standard output, or use `faric css -o dashboard.css dashboard.fari` to write a file. `faric check dashboard.fari` checks the module without emitting CSS. The output path must be new. Use `faric explain -json dashboard.fari` to inspect the target, rule and declaration counts, byte size and output digest.

Names in declarations and stylesheet names use lowercase snake case, beginning with a letter. A `token` declaration emits a custom property. For instance, `token fb_card = "#171925"` becomes `--fb-card: #171925;`. Ordinary properties follow the same naming convention, so `background_color` becomes `background-color` (the explicit vendor properties `webkit_appearance`, `webkit_box_orient`, `webkit_font_smoothing`, and `webkit_line_clamp` emit `-webkit-appearance`, `-webkit-box-orient`, `-webkit-font-smoothing`, and `-webkit-line-clamp`). Each declaration occupies its own line, with a double-quoted value and no source semicolon. Add a trailing `important` keyword after the value on an ordinary property to emit `!important` (for example, `display = "none" important`). A rule cannot repeat a property. Ordinary property names come from a compiler allowlist, including common layout, logical, typography, background, animation, transform, outline, filter, containment, scrollbar and SVG properties. The compiler rejects unsupported names. Tokens may use any valid name.

For tables, use `border_collapse`, `border_spacing`, `table_layout`, `caption_side` and `empty_cells`. For example, `border_collapse = "collapse"` lets adjacent cells share a border.

Selectors support comma-separated lists of complete compounds with descendant, `>`, `+` and `~` combinators, element names, `*`, classes, IDs, unquoted or quoted attribute selectors (e.g. `[data-tier=\"1\"]` or `[fill^=\"url(\"]`), and pseudo selectors. Functional pseudos are limited to `:not()`, `:is()`, `:where()`, `:has()` and the four `:nth-child()`, `:nth-last-child()`, `:nth-of-type()` and `:nth-last-of-type()` forms. The nth forms accept integers, `odd`, `even`, and An+B expressions. The `:has()` pseudo-class accepts relative combinators. Selector strings must not have leading or trailing whitespace and are limited to 4096 bytes.

Fari string literals stay printable ASCII and accept only `\"`, `\uXXXX`, and `\UXXXXXXXX` (non-control, non-surrogate scalar values up to `0x10ffff`) escapes. Values support colors, units, gradients, `var()`, `calc()`, transforms, quoted CSS strings (such as `content` glyphs or font names), strict single-slash same-origin asset `url('/path/to/file')` calls (rejecting external origins, `//`, `..`, schemes, and `url (...)`), and other functions using letters, digits, spaces, `# . , % + - * / _` and balanced parentheses. They must be nonempty and have no leading or trailing spaces. Raw CSS comments, braces, semicolons, inline `!important`, at-rules, external `url()` and `expression()` are rejected. The compiler checks this syntax. The browser still determines whether a particular property accepts the value.

`media` accepts a comma-separated list of `and`-joined features from `(min-width: Npx)`, `(max-width: Npx)`, `(min-height: Npx)`, `(max-height: Npx)`, range forms `(width < Npx)` / `<=` / `>` / `>=` (and `height`), `(prefers-reduced-motion: reduce|no-preference)`, `(prefers-color-scheme: light|dark)`, `(hover: none|hover)`, and `(pointer: coarse|fine|none)`. `container` accepts an optional container name followed by `and`-joined size features. `keyframes` accepts a valid CSS animation name and contains one or more `stop` blocks with comma-separated `from`, `to`, or `0%`–`100%` offsets. `media`, `container` and `keyframes` blocks cannot be nested. Raw CSS at-rules are not accepted.

The compiler limits source to 1 MiB, 4096 rules, 32768 declarations, and 4 MiB of output. Generated CSS uses LF line endings. The Go APIs `compiler.CompileCSS(src)` and `fari4.CompileCSS(src)` return CSS bytes or an error. The lower-level `fari4/stylesheet` package exposes `IsStylesheet(src)` and `Compile(src)`, whose `Program` reports `Entry`, `CSS`, `Rules` and `Declarations`.
