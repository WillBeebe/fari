# Compile Fari 4 to Swift 6

`faric swift` compiles Fari 4 modules, UI surfaces, state machines, and stylesheets into deterministic, zero-dependency **Swift 6** source files (`Sendable`, `Equatable`, `Hashable`, `Codable`, strict boundary validation, and guarded Apple UI adapters).

```sh
faric swift [-namespace Name] [-o file.swift] file.fari
```

The command reads a `.fari` source file (or Fari 4 `.wav`), checks it completely before emitting code, and writes Swift 6 to standard output (or `-o -`) or to a new `.swift` file via `-o file.swift`.

`faric swift` dispatches automatically by source kind:

| Fari 4 Source Kind | Backend | Default Namespace | Apple Frameworks |
| --- | --- | --- | --- |
| Pure module (`choice`, `record`, `decision`, `refrain`) | `codegen.EmitSwiftLibrary` | File scope (optional `-namespace Name`) | `Foundation` only |
| Surface / menu (`export surface ...`) | `codegen.EmitSwiftSurface` | `PascalCase(entry)` | `Foundation`, optional `Combine`, `AppKit`, `SwiftUI` |
| Stylesheet (`export stylesheet ...`) | `stylesheet.CompileSwift` | `PascalCase(entry) + "Tokens"` | Optional `CoreGraphics`, `SwiftUI` |

Motion targets (`game`, `canvas`, `animation`), `export web` apps, legacy `fari 1`–`3` sources, and modules using live effects (`send`, `await`, `supervise`, `clock`, `present`, `play`, `record`, `publish`, `propose`, `commit`, `release`, `read`) are rejected with `F4-TARGET`.

## Pure Modules

Compile any pure Fari 4 policy, domain model, or exhaustive `match` decision to Foundation-only Swift 6:

```sh
faric swift -namespace GuidePolicy -o GuidePolicy.swift policy.fari
swiftc -swift-version 6 GuidePolicy.swift main.swift -o policy_check
```

Generated declarations include:

- `sourceSHA256` binding the exact Fari 4 source bytes,
- value types (`struct`, `enum`, checked `Line`, `Verdict`, `Ruling`, `Option`, `Result`) conforming to `Sendable`, `Equatable`, `Hashable`, and `Codable`,
- `validate() throws` and strict `Codable` initializers enforcing declared `Range`, `Ascii`, `Utf8`, and `Window` bounds (`FariError`),
- Swift keyword backtick escaping and deterministic identifier lowering for `decision` and `refrain` functions.

## Surfaces, State Machines, and Menus

Compile a Fari 4 `export surface` (with or without `using <decision> from <Initial>`) to a checked Swift 6 surface namespace:

```sh
faric swift -namespace TaskSelector -o TaskSelector.swift wire/fari4/surface/testdata/selection.fari
```

Every generated surface exposes:

- **Contract metadata:** `fariTarget` (`"swift"`), `fariABI` (`"fari.html/1"` or `"fari.html/2"`), `fariProfile` (`"dashboard-v1"`), `fariContractSHA256` (matching `faric go -html` byte-for-byte), `sourceSHA256`, and `planJSON`.
- **Strict boundary codecs & rendering:** `decodeModel`, `encodeModel`, `decodeIntent`, `encodeIntent`, `render(_ m:) throws -> Frame`, `Node`, `NodeKind`, `Binding`, and `SurfaceError` (`validation`, `boundary`, `budget`, `render`, `machine`).
- **State machine (when `using` is declared):** `initialState()`, `update(_:_:) throws`, `decodeState`, `encodeState`, and `#if canImport(Combine)` `@MainActor public final class MachineStore: Combine.ObservableObject` (`state`, `lastError`, `send(_:)`, `dispatch(_:)`, `reset()`).
- **AppKit menu builder (`#if canImport(AppKit)`):** `@MainActor public static func buildNSMenu(from:title:onIntent:) -> AppKit.NSMenu`:
  - `group(class="menu-root" | "inline" | "menu")` flattens its children directly into the parent menu.
  - `group(class="section" | "menu-section", label=...)` emits a section header (unless `sr-only` or `no-header` is present) followed by flattened items.
  - Any other `group(label=...)` builds a nested submenu `NSMenuItem`.
  - `text(class="divider" | "separator" | "menu-divider" | "menu-separator")` emits `NSMenuItem.separator()`; `section-header` / `header` / `menu-header` emits a section header.
  - `button(..., pressed=..., disabled=..., title=..., activate=...)` maps `pressed` to `.on`/`.off`, `title` to `toolTip`, disables items when `disabled` is true (with no binding or action), and dispatches typed intents on click.
- **SwiftUI views (`#if canImport(SwiftUI)`):** `MenuContentView(frame:onIntent:)` (rendering `Section`, `Menu`, `Button`, `Divider`, `Text`) and `SurfaceView(frame:onIntent:)` (rendering `VStack`, `ProgressView`, `Button`, `Text`).

## Stylesheet Design Tokens

Compile an `export stylesheet` file to strongly typed Swift design tokens:

```sh
faric swift -o AuroraTokens.swift theme.fari
```

`token name = "value"` declarations inside rules are emitted as:

- `entry` and `sourceSHA256` constants,
- `Raw.<token>: String` for every declared token,
- top-level `String` constants for non-color, non-metric tokens,
- `#if canImport(CoreGraphics)` `CGFloat` (falling back to `Double`) constants and `Metrics.<token>` for `px`, `rem` (16pt root), and unitless numbers,
- `#if canImport(SwiftUI)` `Color` properties and `Colors.<token>` for `#rgb`, `#rgba`, `#rrggbb`, `#rrggbbaa`, `rgb(...)`, and `rgba(...)`.

Base rules take precedence over `media` and `container` overrides; `media` and `container` tokens not present in base rules are preserved as fallbacks.

## Go Compiler APIs

- `spec.TargetSwift` (`"swift"`)
- `fari4.CompileSwift(src []byte, opt codegen.SwiftOptions) ([]byte, error)`
- `compiler.CompileSwift(src []byte, namespace string) ([]byte, error)`
- Lower-level helpers: `codegen.EmitSwiftLibrary`, `codegen.EmitSwiftSurface`, and `stylesheet.CompileSwift`.
