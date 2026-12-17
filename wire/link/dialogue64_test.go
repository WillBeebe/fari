package link

import "testing"

func TestDialogue64UsesIndependentDomain(t *testing.T) {
	pins := newDialoguePins(t)
	for _, tc := range []struct {
		wide   bool
		symbol uint16
		ok     bool
	}{
		{false, 16, false}, {true, 64, false}, {true, 63, true}, {true, 1, true}, {false, 1, true},
	} {
		makeSource, makeOther := NewDialogueV1, NewDialogue64
		if tc.wide {
			makeSource, makeOther = makeOther, makeSource
		}
		from, err := makeSource(pins.binding, true, pins.a, pins.bp)
		if err != nil {
			t.Fatal(err)
		}
		wire, _, err := from.Sign("say", []uint16{tc.symbol})
		if (err == nil) != tc.ok {
			t.Fatalf("sign %+v: %v", tc, err)
		}
		if !tc.ok {
			continue
		}
		to, err := makeOther(pins.binding, false, pins.b, pins.ap)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := to.Receive(wire); err == nil {
			t.Fatalf("accepted a cross-alphabet dialogue: %+v", tc)
		}
	}
}
