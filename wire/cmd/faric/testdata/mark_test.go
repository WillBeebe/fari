package view

import (
	"encoding/json"
	"testing"
)

func TestEnumFieldAndUnchangedState(t *testing.T) {
	m, err := NewItem(ToneAmber, "Amber")
	if err != nil {
		t.Fatal(err)
	}
	frame, err := Render(m)
	if err != nil || len(frame.Bindings) != 1 {
		t.Fatal(frame, err)
	}
	next, err := Update(InitialState(), frame.Bindings[0].Intent)
	if err != nil {
		t.Fatal(err)
	}
	if tone, ok := next.MarkedTone(); !ok || tone != ToneAmber {
		t.Fatal("enum payload was lost")
	}
	raw, err := json.Marshal(next)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeState(raw)
	if err != nil || got != next {
		t.Fatalf("invalid round trip: %q, %v", raw, err)
	}
	skip, err := NewIntentSkip()
	if err != nil {
		t.Fatal(err)
	}
	if unchanged, err := Update(next, skip); err != nil || unchanged != next {
		t.Fatal("failed to preserve state")
	}
	if _, err := DecodeIntent([]byte(`{"tag":"Mark","tone":"Unknown"}`)); err == nil {
		t.Fatal("invalid enum")
	}
}
