package view

import (
	"encoding/json"
	"testing"
)

func TestAllNullaryStateAndCommands(t *testing.T) {
	if InitialState() != PowerOff {
		t.Fatal("invalid initial state")
	}
	for _, tc := range []struct {
		state Power
		event Command
		want  Power
	}{
		{PowerOff, CommandSwitch, PowerOn}, {PowerOn, CommandSwitch, PowerOff},
		{PowerOn, CommandReset, PowerOff}, {PowerOff, CommandReset, PowerOff},
	} {
		v, err := Update(tc.state, tc.event)
		if err != nil || v != tc.want {
			t.Fatalf("update(%v,%v): %v %v", tc.state, tc.event, v, err)
		}
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeState(raw); err != nil || got != v {
			t.Fatalf("round trip: %v %v", got, err)
		}
	}
	if state, err := DecodeState([]byte(`{"tag":"On"}`)); err != nil || state != PowerOn {
		t.Fatal("bad tagged state")
	}
	if _, err := DecodeState([]byte(`"On"`)); err == nil {
		t.Fatal("untagged state accepted")
	}
	if _, err := Update(Power(0), CommandReset); err == nil {
		t.Fatal("zero state accepted")
	}
	if _, err := Update(PowerOn, Command(0)); err == nil {
		t.Fatal("zero command accepted")
	}
}
