package view

import (
	"encoding/json"
	"testing"
)

func TestDisabledAndConditionalText(t *testing.T) {
	for _, busy := range []bool{false, true} {
		m, err := NewNotice("a & <b>", busy)
		if err != nil {
			t.Fatal(err)
		}
		frame, err := Render(m)
		if err != nil {
			t.Fatal(err)
		}
		if busy {
			if len(frame.Bindings) != 0 || frame.HTML != `<span>Please wait</span><button type="button" aria-label="a &amp; &lt;b&gt;" disabled="">a &amp; &lt;b&gt;</button>` {
				t.Fatal(frame)
			}
		} else {
			if len(frame.Bindings) != 1 || frame.Bindings[0].Key != "@1" || frame.Bindings[0].Intent != CommandAcknowledge || frame.HTML != `<button type="button" aria-label="a &amp; &lt;b&gt;" data-fari-slot="0">a &amp; &lt;b&gt;</button>` {
				t.Fatal(frame)
			}
			v, err := json.Marshal(frame.Bindings[0].Intent)
			if err != nil || string(v) != `{"tag":"Acknowledge"}` {
				t.Fatal(string(v), err)
			}
		}
	}
}
