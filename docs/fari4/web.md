# Fari 4 Web Applications

`export web` compiles a pure-Fari web application (HTML, inline SVG, bounded state/stores, POST actions, and companion `export stylesheet` `.fari` files) into a single, self-contained, stdlib-only Go HTTP server with **zero client-side JavaScript** (`Content-Security-Policy: ... script-src 'none'`).

## Hello World

```fari
fari 4
export web hello
  title "Hello, Fari"

  page /
    main wrap
      h1 "Hello, world!"
      p "Served from a single compiled Fari 4 file with zero JavaScript."
    end
  end
end
```

Run, build, or inspect the generated Go server:

```sh
faric check web/hello.fari
faric explain -json web/hello.fari
faric web -o hello.go web/hello.fari
faric build -o hello web/hello.fari
./hello -addr 127.0.0.1:8080
```

## Todo Demo (Multi-file: `app.fari` + `theme.fari`)

See [web/todo](../../web/todo) for a complete app with zero handwritten HTML, CSS, JS, or Go (add, toggle, delete, clear completed, query-string filters, inline SVG icons, and optional JSON persistence via `-data`):

```sh
faric build -o todo web/todo/app.fari
./todo -addr 127.0.0.1:8080 -data todos.json
```

Pass `-css extra.fari` (repeatable) to embed additional Fari stylesheets beyond `style "theme.fari"` declarations. `faric run app.fari` compiles and starts the server immediately.

## Runtime & Safety Guarantees

- **Zero JavaScript & strict headers:** Every response sets `script-src 'none'`, `style-src 'self'`, `object-src 'none'`, `base-uri 'none'`, `form-action 'self'`, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, and `Referrer-Policy: no-referrer`.
- **Cross-origin protection & bounded inputs:** The server wraps routes in Go's `http.NewCrossOriginProtection()`, caps POST bodies at 16 KiB, enforces strict HTTP server timeouts, and trims/validates every `param` before mutating state.
- **Bounded storage & safe persistence:** Every `store` declares a hard `limit` (1–4,096 rows; full inserts return `409 Conflict`). When `-data <path>` is passed, state is saved atomically via temp file + rename under a `sync.RWMutex`.
- **Compile-time checks:** Forms must reference declared `action` routes; `style` paths must be relative `.fari` paths without `..`; `link`, `a`, and `redirect` targets must be single-slash local paths (redirects allow only `choice` or `int` param interpolations); SVG paths and coordinates are strictly allowlisted; all dynamic HTML output is escaped with `html.EscapeString`.
