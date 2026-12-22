// Checks of the website that need the real compiler and stream.
//
// Run with go -C wire test ../site/nectere_test.go ../site/site_test.go from the repository root.
package site_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"regexp"
	"testing"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/grammar"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/stream"
	"github.com/WillBeebe/nexum/v3/nex"
)

// The stylesheets are Fari files. Compile each one and compare it with the CSS that ships.
func TestStylesheetsMatchTheirSource(t *testing.T) {
	for _, name := range []string{"tokens", "shell", "blueprint", "identity", "style"} {
		src, err := os.ReadFile("../site/" + name + ".fari")
		if err != nil {
			t.Fatal(err)
		}
		want, err := compiler.CompileCSS(src)
		if err != nil {
			t.Fatalf("%s.fari: %v", name, err)
		}
		got, err := os.ReadFile("../site/" + name + ".css")
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s.css is out of date: faric css ../site/%s.fari", name, name)
		}
	}
}

// Every message on the page was signed by the real stream. Open them all again.
func TestRecordedConversations(t *testing.T) {
	src, err := os.ReadFile("../site/site.js")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`(?s)const CALLS = (\{.*?\n\});\n`).FindSubmatch(src)
	if found == nil {
		t.Fatal("site.js has no CALLS")
	}
	var calls map[string]struct {
		Protocol, Call, Bundle string
		Authors                []nex.Public
		Turns                  []struct {
			ID, Root string
			Envelope json.RawMessage
		}
	}
	if err := json.Unmarshal(found[1], &calls); err != nil {
		t.Fatal(err)
	}
	total := 0
	for name, call := range calls {
		open := stream.New
		if call.Protocol == limits.ProtocolV1 {
			open = stream.NewV1
		}
		if len(call.Authors) != 2 {
			t.Fatalf("%s: got %d authors", name, len(call.Authors))
		}
		side, err := open(call.Call, call.Bundle, call.Authors[0], call.Authors[1])
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for i, turn := range call.Turns {
			var from struct{ From string }
			if err := json.Unmarshal(turn.Envelope, &from); err != nil || (from.From != "a" && from.From != "b") {
				t.Fatalf("%s message %d: bad sender %q (%v)", name, i+1, from.From, err)
			}
			frame, err := side.Open(call.Authors[from.From[0]-'a'].ID(), turn.Envelope)
			if err != nil {
				t.Fatalf("%s message %d: %v", name, i+1, err)
			}
			if frame.ID != turn.ID || frame.Root != turn.Root {
				t.Fatalf("%s message %d: recorded receipt differs", name, i+1)
			}
			total++
		}
	}
	// nectere_test.go replays the other three.
	if total != 22 {
		t.Fatalf("replayed %d messages, want 22", total)
	}
}

type turn struct {
	From, Kind string
	Count      int
	Reply, ID  string
	Said       string
}

type talk struct {
	Protocol string
	Turns    []turn
	Finish   string
}

const browser = `
const { Checker } = require("./verify.js");
const lines = require("node:fs").readFileSync(0, "utf8").trim().split("\n");
let seen = 0, wrong = 0;
for (const line of lines) {
  const talk = JSON.parse(line), checker = new Checker(talk.Protocol);
  for (const t of talk.Turns) {
    const said = checker.accept(t.From, t.Kind, t.Count, t.Reply, t.ID);
    seen++;
    if (said !== t.Said && wrong++ < 5) console.error(JSON.stringify(t), "browser says", JSON.stringify(said));
  }
  if (checker.finish() !== talk.Finish && wrong++ < 5) console.error("finish", talk.Finish, checker.finish());
}
console.log(seen);
process.exit(wrong ? 1 : 0);`

// The page checks grammar in the browser. Send random conversations through Go
// and through the page's own script, and compare every answer word for word.
func TestBrowserGrammarMatchesGo(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node")
	}
	const talks, turns = 1500, 24
	r := rand.New(rand.NewPCG(7, 11))
	kinds := []string{"say", "part", "part", "end", "cancel", "which", "clarify", "echo", "refer", "teach", "shout"}
	counts := []int{0, 0, 0, 1, 2, 3, 5, 9, 256, 257, limits.FrameV1, limits.FrameV1 + 1}
	var input bytes.Buffer
	out := bufio.NewWriter(&input)
	enc := json.NewEncoder(out)
	for c := range talks {
		checker, protocol := grammar.Checker{}, limits.ProtocolV0
		if c%3 == 0 {
			checker, protocol = grammar.NewCheckerV1(), limits.ProtocolV1
		}
		var ids []string
		talk := talk{Protocol: protocol}
		for i := range turns {
			s := turn{
				From: []string{"a", "b", "a", "b", "a", "b", "a", "b", "c"}[r.IntN(9)],
				Kind: kinds[r.IntN(len(kinds))], Count: counts[r.IntN(len(counts))],
				ID: fmt.Sprintf("%064x", c*turns+i+1),
			}
			switch k := r.IntN(10); {
			case k < 2 || len(ids) == 0:
			case k == 2:
				s.Reply = fmt.Sprintf("%064x", 1<<40)
			case k == 3:
				s.Reply = "ABC"
			case k < 8:
				s.Reply = ids[len(ids)-1-r.IntN(min(3, len(ids)))]
			default:
				s.Reply = ids[r.IntN(len(ids))]
			}
			if err := checker.Accept(s.From, s.Kind, s.Count, s.Reply, s.ID); err != nil {
				s.Said = err.Error()
			} else {
				ids = append(ids, s.ID)
			}
			talk.Turns = append(talk.Turns, s)
		}
		if err := checker.Finish(); err != nil {
			talk.Finish = err.Error()
		}
		if err := enc.Encode(talk); err != nil {
			t.Fatal(err)
		}
	}
	if err := out.Flush(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "-e", browser)
	cmd.Dir, cmd.Stdin = "../site", &input
	got, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the page's checker disagrees with Go: %v\n%s", err, got)
	}
	if want := fmt.Sprintf("%d\n", talks*turns); string(got) != want {
		t.Fatalf("compared %q frames, want %q", got, want)
	}
}
