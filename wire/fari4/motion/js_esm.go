package motion

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// GameStepLimit is the per-call execution tick budget enforced by all game targets.
const GameStepLimit = 2000000

// ESMOutput holds a generated ES module and its companion TypeScript declaration file.
type ESMOutput struct {
	Entry     string
	Target    string // "game", "canvas", or "animation"
	Code      []byte
	DTS       []byte
	Inputs    []string
	Outputs   []string
	StateSize int // total Float64Array snapshot length for game targets
	MaxCells  int
}

// CompileGameESM compiles a Fari 4 export game module into an ES module exporting
// createGame() (and step() when declared), snapshot()/restore(snap) Float64Array
// state snapshots, transactional rollback on the 2,000,000-tick step limit (or any
// runtime fault), and companion TypeScript declarations (.d.ts).
func CompileGameESM(src []byte) (*ESMOutput, error) {
	return CompileMotionESM(src, "game")
}

// CompileMotionESM compiles a Fari 4 motion source ("game", "canvas", or "animation")
// into a deterministic ES module with TypeScript declarations (.d.ts).
func CompileMotionESM(src []byte, target string) (*ESMOutput, error) {
	if target != "game" && target != "canvas" && target != "animation" {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "unknown motion target")
	}
	if len(src) > maxSource {
		return nil, spec.NewDiag(spec.ErrLimit, spec.Span{}, "motion source exceeds 256 KiB")
	}
	if !utf8.Valid(src) {
		return nil, spec.NewDiag(spec.ErrSyntax, spec.Span{}, "invalid UTF-8")
	}
	if target == "game" {
		b, err := buildGame(src, true)
		if err != nil {
			return nil, err
		}
		stateSize := b.snapshotSize()
		return &ESMOutput{
			Entry:     b.Entry,
			Target:    "game",
			Code:      b.JS,
			DTS:       []byte(renderGameDTS(b, stateSize)),
			Outputs:   append([]string(nil), b.functions...),
			StateSize: stateSize,
			MaxCells:  b.MaxCells,
		}, nil
	}

	prog, err := Compile(src, target)
	if err != nil {
		return nil, err
	}
	if target == "animation" {
		return &ESMOutput{
			Entry:    prog.Entry,
			Target:   "animation",
			Code:     []byte(renderAnimationESM(prog)),
			DTS:      []byte(renderAnimationDTS(prog)),
			Inputs:   append([]string(nil), prog.Inputs...),
			Outputs:  append([]string(nil), prog.Outputs...),
			MaxCells: prog.MaxCells,
		}, nil
	}
	return &ESMOutput{
		Entry:    prog.Entry,
		Target:   "canvas",
		Code:     []byte(renderCanvasESM(prog)),
		DTS:      []byte(renderCanvasDTS(prog)),
		Inputs:   append([]string(nil), prog.Inputs...),
		Outputs:  append([]string(nil), prog.Outputs...),
		MaxCells: prog.MaxCells,
	}, nil
}

func (b *gameBuilder) snapshotSize() int {
	total := len(b.stateScalars)
	for _, vec := range b.stateVectors {
		total += vec.size
	}
	return total
}

func (b *gameBuilder) finishGameESM() error {
	total := b.snapshotSize()
	// Use $-prefixed names so internal helpers and locals are disjoint from
	// user identifiers (which are limited to [a-z][a-zA-Z0-9_]* and emitted as _<name>).
	fmt.Fprintf(&b.body, "  const $snapshotSize = %d;\n", total)
	b.body.WriteString("  function $snapshot() {\n")
	b.body.WriteString("    const $snap = new Float64Array($snapshotSize);\n")
	off := 0
	for _, name := range b.stateScalars {
		fmt.Fprintf(&b.body, "    $snap[%d] = _%s;\n", off, name)
		off++
	}
	for _, vec := range b.stateVectors {
		fmt.Fprintf(&b.body, "    for (let $i = 0; $i < %d; $i++) $snap[%d + $i] = _%s($i);\n", vec.size, off, vec.name)
		off += vec.size
	}
	b.body.WriteString("    return $snap;\n")
	b.body.WriteString("  }\n")

	b.body.WriteString("  function $restore($snap) {\n")
	b.body.WriteString("    if (!($snap instanceof Float64Array)) throw new TypeError('expected Float64Array snapshot');\n")
	b.body.WriteString("    if ($snap.length !== $snapshotSize) throw new RangeError('snapshot length ' + $snap.length + ' !== ' + $snapshotSize);\n")
	b.body.WriteString("    for (let $i = 0; $i < $snapshotSize; $i++) {\n")
	b.body.WriteString("      if (!Number.isFinite($snap[$i])) throw new RangeError('nonfinite value in snapshot');\n")
	b.body.WriteString("    }\n")
	off = 0
	for _, name := range b.stateScalars {
		fmt.Fprintf(&b.body, "    _%s = $snap[%d];\n", name, off)
		off++
	}
	for _, vec := range b.stateVectors {
		fmt.Fprintf(&b.body, "    for (let $i = 0; $i < %d; $i++) _%s.put($i, $snap[%d + $i]);\n", vec.size, vec.name, off)
		off += vec.size
	}
	b.body.WriteString("  }\n")

	hasUserSnapshot := false
	hasUserRestore := false
	for _, n := range b.functions {
		if n == "snapshot" {
			hasUserSnapshot = true
		} else if n == "restore" {
			hasUserRestore = true
		}
	}

	if c, ok := b.calls["start"]; ok && c.arity == 0 {
		b.emit("_start();")
	}
	b.emit("const $game = Object.freeze({")
	for _, n := range b.functions {
		arity := b.calls[n].arity
		fmt.Fprintf(&b.body, "    %s: (...a) => {\n", n)
		b.body.WriteString("      fuel = 0;\n")
		fmt.Fprintf(&b.body, "      if (a.length !== %d) throw new TypeError('arity');\n", arity)
		b.body.WriteString("      const $args = a.map(finite);\n")
		b.body.WriteString("      const $rollback = $snapshot();\n")
		b.body.WriteString("      try {\n")
		fmt.Fprintf(&b.body, "        return _%s(...$args);\n", n)
		b.body.WriteString("      } catch ($err) {\n")
		b.body.WriteString("        $restore($rollback);\n")
		b.body.WriteString("        throw $err;\n")
		b.body.WriteString("      }\n")
		b.body.WriteString("    },\n")
	}
	if !hasUserSnapshot {
		b.body.WriteString("    snapshot: $snapshot,\n")
	}
	if !hasUserRestore {
		b.body.WriteString("    restore: $restore,\n")
	}
	if b.scene {
		b.body.WriteString("    mount,\n")
	}
	b.emit("});")
	b.emit("$handles.set($game, { snapshot: $snapshot, restore: $restore });")
	b.emit("return $game;")
	b.body.WriteString("}\n")
	b.body.WriteString("export function snapshot(game) {\n  const $h = $handles.get(game);\n  if (!$h) throw new TypeError('expected game instance');\n  return $h.snapshot();\n}\n")
	b.body.WriteString("export function restore(game, snap) {\n  const $h = $handles.get(game);\n  if (!$h) throw new TypeError('expected game instance');\n  $h.restore(snap);\n}\n")
	fmt.Fprintf(&b.body, "export const SNAPSHOT_LENGTH = %d;\n", total)
	quotedFns := make([]string, len(b.functions))
	for i, n := range b.functions {
		quotedFns[i] = fmt.Sprintf("%q", n)
	}
	fmt.Fprintf(&b.body, "export const EXPORTS = Object.freeze([%s]);\n", strings.Join(quotedFns, ", "))
	if c, ok := b.calls["step"]; ok {
		params := make([]string, c.arity)
		for i := range params {
			params[i] = fmt.Sprintf("a%d", i)
		}
		paramList := ""
		if len(params) > 0 {
			paramList = ", " + strings.Join(params, ", ")
		}
		fmt.Fprintf(&b.body, "export function step(game%s) {\n  return game.step(%s);\n}\n", paramList, strings.Join(params, ", "))
	}
	if b.scene {
		b.body.WriteString("if (typeof document !== 'undefined' && document.body) {\n  createGame().mount(document.body);\n}\n")
	}
	b.done = true
	return nil
}

func tsPascal(s string) string {
	var out strings.Builder
	upper := true
	for _, r := range s {
		if r == '_' {
			upper = true
			continue
		}
		if upper {
			out.WriteRune(unicode.ToUpper(r))
			upper = false
		} else {
			out.WriteRune(r)
		}
	}
	if out.Len() == 0 {
		return "Motion"
	}
	return out.String()
}

func renderGameDTS(b *gameBuilder, stateSize int) string {
	var out strings.Builder
	iface := tsPascal(b.Entry) + "Game"
	out.WriteString("// Code generated by faric game -format esm. DO NOT EDIT.\n\n")
	fmt.Fprintf(&out, "export declare const entry: %q;\n", b.Entry)
	out.WriteString("export declare const target: \"game\";\n")
	fmt.Fprintf(&out, "export declare const STEP_LIMIT: %d;\n", GameStepLimit)
	fmt.Fprintf(&out, "export declare const SNAPSHOT_LENGTH: %d;\n", stateSize)
	quotedFns := make([]string, len(b.functions))
	for i, n := range b.functions {
		quotedFns[i] = fmt.Sprintf("%q", n)
	}
	fmt.Fprintf(&out, "export declare const EXPORTS: readonly [%s];\n\n", strings.Join(quotedFns, ", "))
	hasUserSnapshot := false
	hasUserRestore := false
	for _, n := range b.functions {
		if n == "snapshot" {
			hasUserSnapshot = true
		} else if n == "restore" {
			hasUserRestore = true
		}
	}
	fmt.Fprintf(&out, "export interface %s {\n", iface)
	for _, n := range b.functions {
		params := b.fnParams[n]
		sig := make([]string, len(params))
		for i, p := range params {
			sig[i] = safeTSParam(p, i) + ": number"
		}
		fmt.Fprintf(&out, "  readonly %s: (%s) => number;\n", n, strings.Join(sig, ", "))
	}
	if !hasUserSnapshot {
		out.WriteString("  readonly snapshot: () => Float64Array;\n")
	}
	if !hasUserRestore {
		out.WriteString("  readonly restore: (snap: Float64Array) => void;\n")
	}
	if b.scene {
		out.WriteString("  readonly mount: (root: HTMLElement) => () => void;\n")
	}
	out.WriteString("}\n\n")
	fmt.Fprintf(&out, "export declare function createGame(): %s;\n", iface)
	fmt.Fprintf(&out, "export declare function snapshot(game: %s): Float64Array;\n", iface)
	fmt.Fprintf(&out, "export declare function restore(game: %s, snap: Float64Array): void;\n", iface)
	if _, ok := b.calls["step"]; ok {
		params := b.fnParams["step"]
		sig := make([]string, 0, len(params)+1)
		sig = append(sig, "game: "+iface)
		for i, p := range params {
			sig = append(sig, safeTSParam(p, i)+": number")
		}
		fmt.Fprintf(&out, "export declare function step(%s): number;\n", strings.Join(sig, ", "))
	}
	return out.String()
}

func safeTSParam(p string, idx int) string {
	switch p {
	case "break", "case", "catch", "class", "const", "continue", "debugger", "default", "delete",
		"do", "else", "enum", "export", "extends", "false", "finally", "for", "function", "if",
		"import", "in", "instanceof", "let", "new", "null", "return", "static", "super", "switch",
		"this", "throw", "true", "try", "typeof", "var", "void", "while", "with", "yield", "implements",
		"interface", "package", "private", "protected", "public":
		return fmt.Sprintf("p_%s_%d", p, idx)
	}
	return p
}

func renderAnimationESM(p *Program) string {
	var out strings.Builder
	out.WriteString("// Code generated by faric animation -format esm. DO NOT EDIT.\n'use strict';\n\n")
	fmt.Fprintf(&out, "export const entry = %q;\n", p.Entry)
	out.WriteString("export const target = \"animation\";\n")
	fmt.Fprintf(&out, "export const inputs = Object.freeze([%s]);\n", quoteStringSlice(p.Inputs))
	fmt.Fprintf(&out, "export const outputs = Object.freeze([%s]);\n\n", quoteStringSlice(p.Outputs))
	out.Write(p.JS)
	fmt.Fprintf(&out, "\nexport function step(state, out = {}) {\n  return fari_%s(state, out);\n}\n", p.Entry)
	return out.String()
}

func renderAnimationDTS(p *Program) string {
	var out strings.Builder
	prefix := tsPascal(p.Entry)
	out.WriteString("// Code generated by faric animation -format esm. DO NOT EDIT.\n\n")
	fmt.Fprintf(&out, "export declare const entry: %q;\n", p.Entry)
	out.WriteString("export declare const target: \"animation\";\n")
	fmt.Fprintf(&out, "export declare const inputs: readonly [%s];\n", quoteStringSlice(p.Inputs))
	fmt.Fprintf(&out, "export declare const outputs: readonly [%s];\n\n", quoteStringSlice(p.Outputs))
	fmt.Fprintf(&out, "export interface %sInput {\n", prefix)
	for _, in := range p.Inputs {
		fmt.Fprintf(&out, "  readonly %s: number;\n", in)
	}
	out.WriteString("}\n\n")
	fmt.Fprintf(&out, "export interface %sOutput {\n", prefix)
	for _, o := range p.Outputs {
		fmt.Fprintf(&out, "  %s: number;\n", o)
	}
	out.WriteString("}\n\n")
	fmt.Fprintf(&out, "export declare function step<T extends Partial<%sOutput> = %sOutput>(state: %sInput, out?: T): T & %sOutput;\n", prefix, prefix, prefix, prefix)
	return out.String()
}

func renderCanvasESM(p *Program) string {
	var out strings.Builder
	out.WriteString("// Code generated by faric canvas -format esm. DO NOT EDIT.\n'use strict';\n\n")
	fmt.Fprintf(&out, "export const entry = %q;\n", p.Entry)
	out.WriteString("export const target = \"canvas\";\n")
	fmt.Fprintf(&out, "export const inputs = Object.freeze([%s]);\n", quoteStringSlice(p.Inputs))
	fmt.Fprintf(&out, "export const MAX_CELLS = %d;\n\n", p.MaxCells)
	out.Write(p.JS)
	fmt.Fprintf(&out, "\nexport function draw(state, pen) {\n  return fari_%s(state, pen);\n}\n", p.Entry)
	return out.String()
}

func renderCanvasDTS(p *Program) string {
	var out strings.Builder
	prefix := tsPascal(p.Entry)
	out.WriteString("// Code generated by faric canvas -format esm. DO NOT EDIT.\n\n")
	fmt.Fprintf(&out, "export declare const entry: %q;\n", p.Entry)
	out.WriteString("export declare const target: \"canvas\";\n")
	fmt.Fprintf(&out, "export declare const inputs: readonly [%s];\n", quoteStringSlice(p.Inputs))
	fmt.Fprintf(&out, "export declare const MAX_CELLS: %d;\n\n", p.MaxCells)
	fmt.Fprintf(&out, "export interface %sInput {\n", prefix)
	for _, in := range p.Inputs {
		fmt.Fprintf(&out, "  readonly %s: number;\n", in)
	}
	out.WriteString("}\n\n")
	out.WriteString("export interface CanvasPen {\n")
	out.WriteString("  line(x1: number, y1: number, x2: number, y2: number, style: number): void;\n")
	out.WriteString("  stamp(x: number, y: number, w: number, h: number, style: number): void;\n")
	out.WriteString("  rect(x: number, y: number, w: number, h: number, style: number): void;\n")
	out.WriteString("  circle(x: number, y: number, r: number, style: number): void;\n")
	out.WriteString("}\n\n")
	fmt.Fprintf(&out, "export declare function draw(state: %sInput, pen: CanvasPen): number;\n", prefix)
	return out.String()
}

func quoteStringSlice(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(quoted, ", ")
}
