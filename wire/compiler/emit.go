package compiler

import (
	"bytes"
	_ "embed"
	"fmt"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/compiler/internal/goemitpolicy"
)

//go:embed runtime.rs
var rustRuntime string

// Sources holds the two translations of one checked program.
type Sources struct {
	Go, Rust        []byte
	Actors          bool
	Source          string // Exact validated UTF-8 source, including comments and line endings.
	SourceSHA256    string // Lowercase SHA-256 of the exact source bytes, including comments.
	SourceVersion   int    // Language version from the checked header.
	RustUnsupported string // Nonempty when Rust contains a diagnostic stub.
}

// Only checked names, symbols and operators enter the backends.
type instruction struct {
	line
	op, threshold                    string
	left, test, right                string
	name, who, kind, copyName, reply string
	tokens                           []uint16
	used                             bool
	count, page                      int
	// Fari 2 Tier 1 fields (nil on fari 1 instructions).
	expr       *expr
	reason     *expr
	expectText string
	cond       *cond
	matchCols  []*expr
	matchRows  []matchRow
}

func numbers(tokens []uint16) string {
	return formatNumbers(tokens)
}

// sourceLiteral is a Go string literal or, prefixed with b, a Rust byte
// string literal. Escaping bytes keeps comments out of the generated code
// and preserves every UTF-8 byte and carriage return on both targets.
func sourceLiteral(source string) string {
	const hex = "0123456789abcdef"
	var b strings.Builder
	b.Grow(2 + 4*len(source))
	b.WriteByte('"')
	for i := 0; i < len(source); i++ {
		b.WriteString(`\x`)
		b.WriteByte(hex[source[i]>>4])
		b.WriteByte(hex[source[i]&15])
	}
	b.WriteByte('"')
	return b.String()
}

func writeGoPartsCtx(out *bytes.Buffer, parts []goemitpolicy.GoPart, literal string, toks []uint16, text string, args ...string) {
	for _, p := range parts {
		switch p.Kind {
		case goemitpolicy.GoPartKind_GoText():
			out.WriteString(p.Text)
		case goemitpolicy.GoPartKind_GoQuote():
			quoteBuf(out, p.Text)
		case goemitpolicy.GoPartKind_GoUint():
			out.WriteString(strconv.FormatUint(p.Num, 10))
		case goemitpolicy.GoPartKind_GoInt64():
			out.WriteString(strconv.FormatInt(p.Snum, 10))
		case goemitpolicy.GoPartKind_GoSpaces():
			writeSpaces(out, int(p.Num))
		case goemitpolicy.GoPartKind_GoIndent():
			writeGoIndent(out, int(p.Num))
		case goemitpolicy.GoPartKind_GoRustIndent():
			writeRustIndent(out, int(p.Num))
		case goemitpolicy.GoPartKind_GoSourceLit():
			out.WriteString(literal)
		case goemitpolicy.GoPartKind_GoRustRuntime():
			out.WriteString(rustRuntime)
		case goemitpolicy.GoPartKind_GoDefaults(), goemitpolicy.GoPartKind_GoInstTokens():
			writeNumbers(out, toks)
		case goemitpolicy.GoPartKind_GoInstText():
			quoteBuf(out, text)
		case goemitpolicy.GoPartKind_GoArg():
			out.WriteString(args[p.Num])
		case goemitpolicy.GoPartKind_GoQuoteArg():
			quoteBuf(out, args[p.Num])
		}
	}
}

func writeGoParts(out *bytes.Buffer, parts []goemitpolicy.GoPart, literal string, args ...string) {
	writeGoPartsCtx(out, parts, literal, nil, "", args...)
}

func (c *compiler) emitStream(digest, source string) (*Sources, error) {
	return c.emitStreamWithOptions(digest, source, EmitOptions{Go: true, Rust: true, Format: true, Trace: c.trace})
}

func (c *compiler) emitStreamWithOptions(digest, source string, opt EmitOptions) (*Sources, error) {
	version, defaults, ir := c.version, c.defaults, c.ir
	if !opt.Go && !opt.Rust {
		return &Sources{SourceVersion: version}, nil
	}
	trace := c.trace || opt.Trace
	releases := lastUses(ir)
	literal := sourceLiteral(source)
	var g, r bytes.Buffer
	if opt.Go {
		g.Grow(256 + len(ir)*64 + 4*len(source) + 32)
	}
	if opt.Rust {
		r.Grow(len(rustRuntime) + 256 + len(ir)*64 + 4*len(source) + 32)
	}
	head, err := goemitpolicy.TryEmitStreamHead(int64(version), digest, defaults != nil, trace, int64(c.inputLine), opt.Go, opt.Rust)
	if err != nil {
		return nil, fmt.Errorf("emit stream head: %w", err)
	}
	if opt.Go {
		writeGoPartsCtx(&g, head.GoParts, literal, defaults, "")
	}
	if opt.Rust {
		writeGoPartsCtx(&r, head.RustParts, literal, defaults, "")
	}
	depth := head.NextDepth
	for idx, i := range ir {
		stmtDepth := depth
		if i.op == "end" || i.op == "else" {
			stmtDepth--
		}
		step, err := goemitpolicy.TryEmitStreamInst(trace, opt.Go, opt.Rust, depth, goemitpolicy.GoStreamInst{
			Op: i.op, Num: int64(i.num), Count: int64(i.count), Page: int64(i.page),
			Name: i.name, Left: i.left, Right: i.right, Who: i.who, Kind: i.kind,
			CopyName: i.copyName, Reply: i.reply, Test: i.test, Threshold: i.threshold,
			HasCond: i.cond != nil, Used: i.used,
		})
		if err != nil {
			return nil, i.err("emit stream instruction: %v", err)
		}
		depth = step.NextDepth
		if opt.Go {
			writeGoPartsCtx(&g, step.GoParts, literal, i.tokens, i.text)
		}
		if opt.Rust {
			writeGoPartsCtx(&r, step.RustParts, literal, i.tokens, i.text)
		}
		for _, rel := range releases[idx] {
			rstep, err := goemitpolicy.TryEmitStreamRelease(opt.Go, opt.Rust, stmtDepth, rel)
			if err != nil {
				return nil, i.err("emit stream release %q: %v", rel, err)
			}
			if opt.Go {
				writeGoParts(&g, rstep.GoParts, literal)
			}
			if opt.Rust {
				writeGoParts(&r, rstep.RustParts, literal)
			}
		}
	}
	tail, err := goemitpolicy.TryEmitStreamTail(opt.Go, opt.Rust)
	if err != nil {
		return nil, fmt.Errorf("emit stream tail: %w", err)
	}
	var goOut, rustOut []byte
	if opt.Go {
		writeGoParts(&g, tail.GoParts, literal)
		goOut = g.Bytes()
	}
	if opt.Rust {
		writeGoParts(&r, tail.RustParts, literal)
		rustOut = r.Bytes()
	}
	return &Sources{Go: goOut, Rust: rustOut, SourceVersion: version}, nil
}

// Block delimiters aren't executed. Conditions and loops have richer events
// emitted at the actual test or iteration, including nested and repeated runs.
func plainStep(i *instruction) bool {
	switch i.op {
	case "else", "end", "if", "expect", "repeat", "recent", "refrain", "encore", "recourse_tail":
		return false
	}
	return i.num > 0 && i.cond == nil
}

func emitRepeat(g *bytes.Buffer, depth int, i *instruction, trace bool) {
	writeGoIndent(g, depth)
	if trace {
		fmt.Fprintf(g, "for iteration := range %d {\n", i.count)
		writeGoIndent(g, depth+1)
		fmt.Fprintf(g, "stage.TraceLoop(%d, iteration+1)\n", i.num)
	} else {
		fmt.Fprintf(g, "for range %d {\n", i.count)
	}
}

type emitDecl struct {
	name     string
	last     int
	scopeLvl int
}

type emitScopeFrame struct {
	ownDecls []int
	pinned   []int
}

// lastUses finds a safe release point in the defining scope of each receipt.
// A conditional use extends through the matching end, including the other arm.
// Loop captures live through the final iteration. Each iteration owns its locals.
func lastUses(ir []*instruction) map[int][]string {
	var (
		allDecls []emitDecl
		stack    = make([]emitScopeFrame, 1, 8)
		active   = make(map[string][]int)
	)
	popOwn := func(own []int) {
		for k := len(own) - 1; k >= 0; k-- {
			dIdx := own[k]
			name := allDecls[dIdx].name
			list := active[name]
			if len(list) <= 1 {
				delete(active, name)
			} else if list[len(list)-1] == dIdx {
				active[name] = list[:len(list)-1]
			} else {
				for m, v := range list {
					if v == dIdx {
						active[name] = append(list[:m], list[m+1:]...)
						break
					}
				}
			}
		}
	}

	for j, i := range ir {
		level := len(stack) - 1
		if i.op == "else" {
			popOwn(stack[level].ownDecls)
			stack[level].ownDecls = stack[level].ownDecls[:0]
			if level == 0 {
				break
			}
			continue
		}
		if i.op == "end" {
			popOwn(stack[level].ownDecls)
			if level == 0 {
				break
			}
			pinned := stack[level].pinned
			stack = stack[:level]
			for _, dIdx := range pinned {
				if allDecls[dIdx].last < 0 {
					allDecls[dIdx].last = j
				}
			}
			continue
		}
		if i.op == "if" || i.op == "repeat" || i.op == "recent" {
			stack = append(stack, emitScopeFrame{})
		}
		if len(active) > 0 {
			curLevel := len(stack) - 1
			i.visitRefs(func(ref string) {
				list := active[ref]
				for _, dIdx := range list {
					d := &allDecls[dIdx]
					if curLevel == d.scopeLvl {
						d.last = j
					} else if d.last >= 0 {
						d.last = -1
						stack[d.scopeLvl+1].pinned = append(stack[d.scopeLvl+1].pinned, dIdx)
					}
				}
			})
		}
		if i.op == "send" && i.used {
			curLevel := len(stack) - 1
			dIdx := len(allDecls)
			allDecls = append(allDecls, emitDecl{
				name:     i.name,
				last:     j,
				scopeLvl: curLevel,
			})
			stack[curLevel].ownDecls = append(stack[curLevel].ownDecls, dIdx)
			active[i.name] = append(active[i.name], dIdx)
		}
	}

	if len(allDecls) == 0 {
		return nil
	}
	result := make(map[int][]string, len(allDecls))
	for k := range allDecls {
		d := &allDecls[k]
		result[d.last] = append(result[d.last], d.name)
	}
	return result
}
