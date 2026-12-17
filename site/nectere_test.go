// Run with go -C wire test ../site/nectere_test.go from the repository root.
package site_test

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"

	"github.com/WillBeebe/fari/wire/stream"
	"github.com/WillBeebe/nexum/v3/nex"
)

// Replay the original post-decryption envelopes against the public pins of a
// disposable local Comlink call. No private identity or live handset is needed.
func TestNectereDialogue(t *testing.T) {
	const call = "04242be8723f0a88e89df2a8597b34fbd254ff2a7fd8d24e3518cbe577f0656d"
	const pins = `[
  {
    "signing_key": "LXwYDN8o2l+rQUTf/F5heK/50/X5SWwXxa9aI8YnhJo=",
    "encryption_key": "owxK/pyWt1RtJW6NuQOaPzTS5lwRtb0AKzwZBGsbLTo="
  },
  {
    "signing_key": "0a1QZptiXg/Id1OMC6+zTXpOCrx0117YRJPNMzEreno=",
    "encryption_key": "Wl1j8s5/RJkhqc5qgBLY72eTTMKyrvYVxsxY22xp6X0="
  }
]`
	var authors [2]nex.Public
	if err := json.Unmarshal([]byte(pins), &authors); err != nil {
		t.Fatal(err)
	}

	// Match Nectere's general pair conversation for swarm S.
	type scope struct {
		Writers  [2]string `json:"writers"`
		Draft    string    `json:"draft"`
		Decision string    `json:"decision"`
	}
	bundle := nex.Hash(struct {
		Dialect, Swarm string
		Scope          scope
	}{"nectere/fari/utf8-fd00/v1", "S", scope{Writers: [2]string{authors[0].ID(), authors[1].ID()}}})
	s, err := stream.NewV1(call, bundle, authors[0], authors[1])
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile("../site/site.js")
	if err != nil {
		t.Fatal(err)
	}
	capture := regexp.MustCompile(`(?s)const NECTERE_CAPTURE = (\[.*?\]);`).FindSubmatch(src)
	if capture == nil {
		t.Fatal("missing Nectere capture")
	}
	var turns []struct {
		ID, Root string
		Envelope json.RawMessage
	}
	if err := json.Unmarshal(capture[1], &turns); err != nil {
		t.Fatal(err)
	}
	text := []string{"Retry in 250.", "ms or seconds?", "250 ms."}
	kinds := []string{"say", "which", "clarify"}
	if len(turns) != len(text) {
		t.Fatalf("got %d turns", len(turns))
	}
	var reply string
	for i, turn := range turns {
		frame, err := s.Open(authors[i%2].ID(), turn.Envelope)
		if err != nil {
			t.Fatalf("F%d: %v", i+1, err)
		}
		if frame.ID != turn.ID || frame.Root != turn.Root || frame.ReplyTo != reply || frame.Kind != kinds[i] {
			t.Fatalf("F%d: incorrect turn or receipt", i+1)
		}
		if len(frame.Tokens) != len(text[i]) {
			t.Fatalf("F%d: wrong byte count", i+1)
		}
		for j, b := range []byte(text[i]) {
			if frame.Tokens[j] != 0xfd00+uint16(b) {
				t.Fatalf("F%d: incorrect token at byte %d", i+1, j)
			}
		}
		reply = frame.ID
	}
}
