package codegen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/codegen/internal/codegenw5"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

type SourceMapping struct {
	GenLine int
	GenCol  int
	Source  string
	Span    spec.Span
	Name    string
}

// SourceMapV3 is the standard ECMAScript Source Map v3 JSON structure.
type SourceMapV3 struct {
	Version        int      `json:"version"`
	File           string   `json:"file,omitempty"`
	SourceRoot     string   `json:"sourceRoot,omitempty"`
	Sources        []string `json:"sources"`
	SourcesContent []string `json:"sourcesContent,omitempty"`
	Names          []string `json:"names"`
	Mappings       string   `json:"mappings"`
}

type rawMapEntry struct {
	genLine int
	genCol  int
	srcIdx  int
	srcLine int
	srcCol  int
	nameIdx int // -1 when unnamed
}

// SourceMapBuilder incrementally constructs deterministic VLQ Source Map v3
// payloads mapped from Fari spec.Span coordinates.
type SourceMapBuilder struct {
	defaultSource  string
	file           string
	sourceRoot     string
	sources        []string
	sourceIdx      map[string]int
	sourceContents map[string]string
	names          []string
	nameIdx        map[string]int
	entries        []rawMapEntry
}

// NewSourceMapBuilder creates a Source Map v3 builder with a fallback source filename.
func NewSourceMapBuilder(defaultSource string) *SourceMapBuilder {
	if defaultSource == "" {
		defaultSource = "module.fari"
	}
	return &SourceMapBuilder{
		defaultSource: defaultSource,
		sourceIdx:     make(map[string]int),
		nameIdx:       make(map[string]int),
	}
}

// SetFile records the generated output filename in the source map.
func (b *SourceMapBuilder) SetFile(file string) {
	b.file = file
}

// SetSourceRoot records an optional sourceRoot prefix.
func (b *SourceMapBuilder) SetSourceRoot(root string) {
	b.sourceRoot = root
}

// AddSourceContent attaches original source text for the given source path.
func (b *SourceMapBuilder) AddSourceContent(source, content string) {
	if source == "" {
		source = b.defaultSource
	}
	if b.sourceContents == nil {
		b.sourceContents = make(map[string]string)
	}
	b.sourceContents[source] = content
	b.internSource(source)
}

func (b *SourceMapBuilder) internSource(source string) int {
	if source == "" {
		source = b.defaultSource
	}
	if idx, ok := b.sourceIdx[source]; ok {
		return idx
	}
	idx := len(b.sources)
	b.sources = append(b.sources, source)
	b.sourceIdx[source] = idx
	return idx
}

func (b *SourceMapBuilder) internName(name string) int {
	if name == "" {
		return -1
	}
	if idx, ok := b.nameIdx[name]; ok {
		return idx
	}
	idx := len(b.names)
	b.names = append(b.names, name)
	b.nameIdx[name] = idx
	return idx
}

// AddLineSpan maps generated line (0-based), column 0 to sp.Start.
func (b *SourceMapBuilder) AddLineSpan(genLine int, sp spec.Span) {
	b.AddSpan(genLine, 0, sp, "")
}

// AddSpan records a mapping from generated 0-based (genLine, genCol) to a 1-based spec.Span.
// Spans without a positive line number are ignored.
func (b *SourceMapBuilder) AddSpan(genLine, genCol int, sp spec.Span, name string) {
	if genLine < 0 || sp.Start.Line <= 0 {
		return
	}
	if genCol < 0 {
		genCol = 0
	}
	srcCol := sp.Start.Col - 1
	if srcCol < 0 {
		srcCol = 0
	}
	srcIdx := b.internSource(sp.File)
	nameIdx := b.internName(name)
	b.entries = append(b.entries, rawMapEntry{
		genLine: genLine,
		genCol:  genCol,
		srcIdx:  srcIdx,
		srcLine: sp.Start.Line - 1,
		srcCol:  srcCol,
		nameIdx: nameIdx,
	})
}

// AddLineMapping records a 0-based source line mapping against the default source.
func (b *SourceMapBuilder) AddLineMapping(genLine, srcLine int) {
	if genLine < 0 || srcLine < 0 {
		return
	}
	srcIdx := b.internSource(b.defaultSource)
	b.entries = append(b.entries, rawMapEntry{
		genLine: genLine,
		genCol:  0,
		srcIdx:  srcIdx,
		srcLine: srcLine,
		srcCol:  0,
		nameIdx: -1,
	})
}

// Build finalizes a deterministic SourceMapV3, shifting all generated lines by lineOffset.
func (b *SourceMapBuilder) Build(lineOffset int) SourceMapV3 {
	sources := make([]string, len(b.sources))
	copy(sources, b.sources)
	if len(sources) == 0 {
		sources = []string{b.defaultSource}
	}
	names := make([]string, len(b.names))
	copy(names, b.names)

	var sourcesContent []string
	if len(b.sourceContents) > 0 {
		sourcesContent = make([]string, len(sources))
		for i, src := range sources {
			sourcesContent[i] = b.sourceContents[src]
		}
	}

	sorted := make([]rawMapEntry, len(b.entries))
	copy(sorted, b.entries)
	sort.Slice(sorted, func(i, j int) bool {
		a, c := sorted[i], sorted[j]
		if a.genLine != c.genLine {
			return a.genLine < c.genLine
		}
		if a.genCol != c.genCol {
			return a.genCol < c.genCol
		}
		if a.srcIdx != c.srcIdx {
			return a.srcIdx < c.srcIdx
		}
		if a.srcLine != c.srcLine {
			return a.srcLine < c.srcLine
		}
		if a.srcCol != c.srcCol {
			return a.srcCol < c.srcCol
		}
		// Prefer named entry when identical coordinates collide.
		if (a.nameIdx >= 0) != (c.nameIdx >= 0) {
			return a.nameIdx >= 0
		}
		return a.nameIdx < c.nameIdx
	})

	// Deduplicate identical (genLine, genCol, srcIdx, srcLine, srcCol), keeping the preferred entry.
	dedup := sorted[:0]
	for _, ent := range sorted {
		if n := len(dedup); n > 0 {
			prev := dedup[n-1]
			if prev.genLine == ent.genLine && prev.genCol == ent.genCol &&
				prev.srcIdx == ent.srcIdx && prev.srcLine == ent.srcLine && prev.srcCol == ent.srcCol {
				continue
			}
		}
		dedup = append(dedup, ent)
	}

	return SourceMapV3{
		Version:        3,
		File:           b.file,
		SourceRoot:     b.sourceRoot,
		Sources:        sources,
		SourcesContent: sourcesContent,
		Names:          names,
		Mappings:       encodeSegments(dedup, lineOffset),
	}
}

func encodeSegments(dedup []rawMapEntry, lineOffset int) string {
	var mappings strings.Builder
	prevGenLine := 0
	prevGenCol := 0
	prevSrcIdx := 0
	prevSrcLine := 0
	prevSrcCol := 0
	prevNameIdx := 0
	firstInLine := true

	for _, ent := range dedup {
		gl := ent.genLine + lineOffset
		if gl < 0 {
			continue
		}
		for prevGenLine < gl {
			mappings.WriteByte(';')
			prevGenLine++
			prevGenCol = 0
			firstInLine = true
		}
		if !firstInLine {
			mappings.WriteByte(',')
		}
		encodeVLQ(&mappings, ent.genCol-prevGenCol)
		encodeVLQ(&mappings, ent.srcIdx-prevSrcIdx)
		encodeVLQ(&mappings, ent.srcLine-prevSrcLine)
		encodeVLQ(&mappings, ent.srcCol-prevSrcCol)
		prevGenCol = ent.genCol
		prevSrcIdx = ent.srcIdx
		prevSrcLine = ent.srcLine
		prevSrcCol = ent.srcCol
		if ent.nameIdx >= 0 {
			encodeVLQ(&mappings, ent.nameIdx-prevNameIdx)
			prevNameIdx = ent.nameIdx
		}
		firstInLine = false
	}
	return mappings.String()
}

// BuildJSON encodes Build(lineOffset) as canonical JSON with HTML escaping disabled.
func (b *SourceMapBuilder) BuildJSON(lineOffset int) []byte {
	sm := b.Build(lineOffset)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(sm)
	return buf.Bytes()
}

// encodeVLQ encodes a signed integer as Base64 VLQ per the Source Map v3 specification.
func encodeVLQ(b *strings.Builder, v int) {
	if v >= -(1<<62)+1 && v <= (1<<62)-1 {
		res, err := codegenw5.TryVlqEncode(int64(v))
		if err == nil && res.Ok {
			b.Write(res.Out)
			return
		}
	}
	const b64 = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var vlq uint64
	if v < 0 {
		vlq = uint64((-v)<<1) | 1
	} else {
		vlq = uint64(v) << 1
	}
	for {
		digit := vlq & 31
		vlq >>= 5
		if vlq > 0 {
			digit |= 32
		}
		b.WriteByte(b64[digit])
		if vlq == 0 {
			break
		}
	}
}

// decodeVLQ decodes one Base64 VLQ integer from s starting at pos.
func decodeVLQ(s string, pos int) (int, int, error) {
	if pos >= len(s) {
		return 0, pos, fmt.Errorf("truncated VLQ sequence at offset %d", pos)
	}
	end := pos + 32
	if end > len(s) {
		end = len(s)
	}
	res, err := codegenw5.TryVlqDecodeOne([]byte(s[pos:end]), 0)
	if err != nil {
		return 0, pos, err
	}
	if !res.Ok {
		errPos := pos + int(res.ErrPos)
		nextPos := pos + int(res.NextPos)
		switch res.ErrKind {
		case 1:
			return 0, errPos, fmt.Errorf("truncated VLQ sequence at offset %d", errPos)
		case 2:
			return 0, nextPos, fmt.Errorf("invalid base64 VLQ character %q at offset %d", res.ErrByte, errPos)
		case 3:
			return 0, nextPos, fmt.Errorf("VLQ integer overflow at offset %d", errPos)
		default:
			return 0, nextPos, fmt.Errorf("VLQ decode error %d at offset %d", res.ErrKind, errPos)
		}
	}
	return int(res.Val), pos + int(res.NextPos), nil
}

// DecodeMappings parses the Base64 VLQ mappings string back into 0-based generated
// coordinates and 1-based spec.Span start positions.
func (m SourceMapV3) DecodeMappings() ([]SourceMapping, error) {
	if m.Version != 3 {
		return nil, fmt.Errorf("unsupported source map version %d", m.Version)
	}
	var out []SourceMapping
	genLine := 0
	genCol := 0
	srcIdx := 0
	srcLine := 0
	srcCol := 0
	nameIdx := 0

	if m.Mappings == "" {
		return out, nil
	}
	for pos := 0; pos < len(m.Mappings); {
		ch := m.Mappings[pos]
		if ch == ';' {
			genLine++
			genCol = 0
			pos++
			continue
		}
		if ch == ',' {
			pos++
			continue
		}
		var fields [5]int
		nf := 0
		for pos < len(m.Mappings) && m.Mappings[pos] != ';' && m.Mappings[pos] != ',' {
			if nf >= 5 {
				return nil, fmt.Errorf("source map segment has more than 5 VLQ fields at offset %d", pos)
			}
			v, next, err := decodeVLQ(m.Mappings, pos)
			if err != nil {
				return nil, err
			}
			fields[nf] = v
			nf++
			pos = next
		}
		if nf != 1 && nf != 4 && nf != 5 {
			return nil, fmt.Errorf("invalid source map segment field count %d at line %d", nf, genLine)
		}
		genCol += fields[0]
		if nf == 1 {
			continue
		}
		srcIdx += fields[1]
		srcLine += fields[2]
		srcCol += fields[3]
		if srcIdx < 0 || srcIdx >= len(m.Sources) {
			return nil, fmt.Errorf("source index %d out of range", srcIdx)
		}
		var name string
		if nf == 5 {
			nameIdx += fields[4]
			if nameIdx < 0 || nameIdx >= len(m.Names) {
				return nil, fmt.Errorf("name index %d out of range", nameIdx)
			}
			name = m.Names[nameIdx]
		}
		src := m.Sources[srcIdx]
		sp := spec.Span{
			File: src,
			Start: spec.Pos{
				Line: srcLine + 1,
				Col:  srcCol + 1,
			},
		}
		out = append(out, SourceMapping{
			GenLine: genLine,
			GenCol:  genCol,
			Source:  src,
			Span:    sp,
			Name:    name,
		})
	}
	return out, nil
}
