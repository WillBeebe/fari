package compiler

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"html"
	"strings"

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
	x := func(f conversationFrame) int { return 24 + lanes[f.speaker]*laneWidth }
	y := func(idx int) int { return 108 + idx*48 }
	sourceX := len(lanes)*laneWidth + 32
	w, h := sourceX+640, y(len(t.frames))+12
	var out bytes.Buffer
	fmt.Fprintf(&out, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" aria-labelledby="title desc">
<title id="title">Fari conversation score</title>
<desc id="desc">Turns run from top to bottom. Lines connect replies to earlier turns. Activate a turn to hear its tokens and inspect its source.</desc>
<style>svg{background:#faf8f3;color:#232922;font:14px system-ui,sans-serif}text{fill:currentColor}.lane{stroke:#c6ccc5}.link{stroke:#597d77;fill:none;stroke-width:1.5}.turn{cursor:pointer}.turn rect{fill:#edf2ed;stroke:#7a9285}.turn:focus rect,.turn[aria-pressed="true"] rect{fill:#f9dc9d;stroke:#43391d;stroke-width:2}.source{font:12px monospace;fill:#506258}.turn[aria-pressed="true"] .source,.turn:focus .source{font-weight:bold;fill:#212c22}</style>
<text x="24" y="28" font-size="20" font-weight="600">Conversation score</text>
<text id="detail" x="24" y="51">Select a turn to hear its tokens. Curves connect replies to earlier turns.</text>
`, w, h, w, h)
	fmt.Fprintf(&out, `<text x="%d" y="80">Executed source</text>`, sourceX)
	for i, s := range speakers {
		lx := 24 + i*laneWidth
		fmt.Fprintf(&out, `<text x="%d" y="80">%s</text><path class="lane" d="M%d 88 V%d"/>`+"\n", lx, html.EscapeString(s), lx, h-12)
	}
	for i, f := range t.frames {
		if f.parent == 0 {
			continue
		}
		px, py := x(t.frames[f.parent-1]), y(f.parent-1)
		tx, ty := x(f), y(i)
		fmt.Fprintf(&out, `<path class="link" data-from="%d" data-to="%d" d="M%d %d C%d %d %d %d %d %d"/>`+"\n", f.parent, i+1, px, py, px-22, py, tx-22, ty, tx, ty)
	}
	for i, f := range t.frames {
		if f.line < 1 || f.line > len(lines) {
			return nil, fmt.Errorf("frame %d has no source location", i+1)
		}
		snippet := lines[f.line-1]
		if len(snippet) > 240 {
			snippet = snippet[:240] + "…"
		}
		detail := fmt.Sprintf("L%d · %s", f.line, strings.TrimSpace(snippet))
		// XML 1.0 cannot contain literal ASCII control characters from comments.
		detail = strings.Map(func(r rune) rune {
			if r < 32 || r == 0xfffe || r == 0xffff {
				return ' '
			}
			return r
		}, detail)
		escaped := html.EscapeString(detail)
		var wav bytes.Buffer
		if err := score.WriteTokens(&wav, f.word); err != nil {
			return nil, err
		}
		fmt.Fprintf(&out, `<g class="turn" tabindex="0" role="button" aria-pressed="false" aria-label="%s" data-wav="%s"><title>%s</title><rect x="%d" y="%d" width="140" height="30" rx="5"/><text x="%d" y="%d">%d · %s</text><text class="source" x="%d" y="%d">%s</text></g>`+"\n", escaped, base64.StdEncoding.EncodeToString(wav.Bytes()), escaped, x(f), y(i)-15, x(f)+9, y(i)+5, i+1, html.EscapeString(f.kind), sourceX, y(i)+5, html.EscapeString(fmt.Sprintf("%.78s", detail)))
	}
	out.WriteString(`<script><![CDATA[
let selected, sound;
function activate(turn) {
  if (selected) selected.setAttribute('aria-pressed','false');
  if (sound) sound.pause();
  selected = turn;
  turn.setAttribute('aria-pressed','true');
  document.getElementById('detail').textContent = turn.getAttribute('aria-label');
  sound = new Audio('data:audio/wav;base64,' + turn.dataset.wav);
  sound.play().catch(() => {});
}
document.addEventListener('click', e => { const t=e.target.closest('.turn'); if(t) activate(t); });
document.addEventListener('keydown', e => { if(e.target.matches('.turn') && (e.key==='Enter'||e.key===' ')){ e.preventDefault(); activate(e.target); } });
]]></script></svg>
`)
	return out.Bytes(), nil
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
