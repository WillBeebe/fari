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
end
```

Compile it with `faric css dashboard.fari` to write CSS to standard output, or use `faric css -o dashboard.css dashboard.fari` to write a file. `faric check dashboard.fari` checks the module without emitting CSS. The output path must be new. Use `faric explain -json dashboard.fari` to inspect the target, rule and declaration counts, byte size and output digest.

Names in declarations and stylesheet names use lowercase snake case, beginning with a letter. A `token` declaration emits a custom property. For instance, `token fb_card = "#171925"` becomes `--fb-card: #171925;`. Ordinary properties follow the same naming convention, so `background_color` becomes `background-color`. Each declaration occupies its own line, with a double-quoted value and no source semicolon. A rule cannot repeat a property. Ordinary property names come from a compiler allowlist, including common layout, typography, background, animation, transform, outline, filter and SVG properties. The compiler rejects unsupported names. Tokens may use any valid name.

Selectors support comma-separated lists of complete compounds with descendant, `>`, `+` and `~` combinators, element names, `*`, classes, IDs, unquoted attribute selectors, and pseudo selectors. Functional pseudos are limited to `:not()`, `:is()`, `:where()`, `:has()` and the four `:nth-child()`, `:nth-last-child()`, `:nth-of-type()` and `:nth-last-of-type()` forms. The nth forms accept integers, `odd`, `even`, and An+B expressions. The `:has()` pseudo-class accepts relative combinators. Attribute selectors use unquoted names and values without whitespace or case flags. Selector strings must not have leading or trailing whitespace and are limited to 4096 bytes.

Values support colors, units, gradients, `var()`, `calc()`, transforms and other functions using letters, digits, spaces, `# . , % + - * / _` and balanced parentheses. They must be nonempty and have no leading or trailing spaces. Strings cannot contain escapes, quotes, CSS comments, braces, semicolons, `!important`, at-rules, `url()` or `expression()`. The compiler checks this syntax. The browser still determines whether a particular property accepts the value.

Media conditions are `(prefers-reduced-motion: reduce)` and `(min-width: Npx)` or `(max-width: Npx)`, where `N` is one to five decimal digits. The spaces shown are required. A `media` block contains one or more rules and cannot be nested. Raw CSS at-rules are not accepted.

The compiler limits source to 1 MiB, 4096 rules, 32768 declarations, and 4 MiB of output. Generated CSS uses LF line endings. The Go APIs `compiler.CompileCSS(src)` and `fari4.CompileCSS(src)` return CSS bytes or an error. The lower-level `fari4/stylesheet` package exposes `IsStylesheet(src)` and `Compile(src)`, whose `Program` reports `Entry`, `CSS`, `Rules` and `Declarations`.
