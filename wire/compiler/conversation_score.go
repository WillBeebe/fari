package compiler

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"html"
	"strings"

	"github.com/WillBeebe/fari/wire/compiler/internal/codepolicy"
	"github.com/WillBeebe/fari/wire/score"
)

type conversationFrame struct {
	line, parent  int
	speaker, kind string
	word          []uint16
}
type conversationTrace struct {
	frames []conversationFrame
	ids    map[string]int // one-based frame number
}

func (t *conversationTrace) frame(line int, speaker, kind string, word []uint16, id, reply string) {
	t.frames = append(t.frames, conversationFrame{line, t.ids[reply], speaker, kind, word})
	if id != "" {
		t.ids[id] = len(t.frames)
	}
}

// ConversationScore renders the bounded local player's actual conversation as
// a standalone SVG. References identify executed frames even inside a loop.
func ConversationScore(src []byte, decision string) ([]byte, error) {
	t := conversationTrace{ids: make(map[string]int)}
	if _, err := play(src, decision, &t); err != nil {
		return nil, err
	}
	if len(t.frames) == 0 {
		return nil, fmt.Errorf("program produced no local conversation frames")
	}
	lanes := map[string]int{}
	var speakers []string
	var symbols int
	for _, f := range t.frames {
		symbols += len(f.word)
		if _, ok := lanes[f.speaker]; !ok {
			lanes[f.speaker] = len(speakers)
			speakers = append(speakers, f.speaker)
		}
	}
	if symbols > 16384 {
		return nil, fmt.Errorf("score audio exceeds 16384 tokens")
	}
	lines := strings.Split(string(src), "\n")
	const laneWidth = 168
	x := func(f conversationFrame) uint64 { return uint64(24 + lanes[f.speaker]*laneWidth) }
	y := func(idx int) uint64 { return uint64(108 + idx*48) }
	sourceX := uint64(len(lanes)*laneWidth + 32)
	w, h := sourceX+640, y(len(t.frames))+12
	var out bytes.Buffer
	var g tier1Go
	var emitErr error
	emit := func(stage uint8, a, b, c, d, e, f uint64, args ...string) {
		if emitErr != nil {
			return
		}
		parts, err := codepolicy.TryEmitScoreSection(stage, a, b, c, d, e, f)
		if err != nil {
			emitErr = err
			return
		}
		emitErr = g.writeEmitParts(&out, parts, args...)
	}
	emit(0, w, h, sourceX, 0, 0, 0)
	for i, s := range speakers {
		emit(1, uint64(24+i*laneWidth), h-12, 0, 0, 0, 0, html.EscapeString(s))
	}
	for i, f := range t.frames {
		if f.parent != 0 {
			emit(2, uint64(f.parent), uint64(i+1), x(t.frames[f.parent-1]), y(f.parent-1), x(f), y(i))
		}
	}
	for i, f := range t.frames {
		if f.line < 1 || f.line > len(lines) {
			return nil, fmt.Errorf("frame %d has no source location", i+1)
		}
		snippet := lines[f.line-1]
		if len(snippet) > 240 {
			snippet = snippet[:240] + "…"
		}
		detail := strings.Map(func(r rune) rune {
			if r < 32 || r == 0xfffe || r == 0xffff {
				return ' '
			}
			return r
		}, fmt.Sprintf("L%d · %s", f.line, strings.TrimSpace(snippet)))
		var wav bytes.Buffer
		if err := score.WriteTokens(&wav, f.word); err != nil {
			return nil, err
		}
		emit(3, x(f), y(i), uint64(i+1), sourceX, 0, 0, html.EscapeString(detail), base64.StdEncoding.EncodeToString(wav.Bytes()), html.EscapeString(f.kind), html.EscapeString(fmt.Sprintf("%.78s", detail)))
	}
	emit(4, 0, 0, 0, 0, 0, 0)
	return out.Bytes(), emitErr
}

// ConversationMIDI includes one editable track per executed speaker, beside
// the independent exact-source spelling.
func ConversationMIDI(src []byte, decision string) ([]byte, error) {
	t := conversationTrace{ids: make(map[string]int)}
	if _, err := play(src, decision, &t); err != nil {
		return nil, err
	}
	if len(t.frames) == 0 {
		return nil, fmt.Errorf("program produced no local conversation frames")
	}
	turns := make([]score.MIDITurn, 0, len(t.frames))
	for _, f := range t.frames {
		turns = append(turns, score.MIDITurn{Speaker: f.speaker, Tokens: f.word})
	}
	return score.WriteMIDI(src, turns)
}
