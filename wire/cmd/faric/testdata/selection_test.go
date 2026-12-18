package view

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestRenderedActionAndDecision(t *testing.T) {
	var plan struct {
		ABI     string
		Machine struct {
			Update, State string
			Initial       Selection
			Cases         map[string]map[string][]any
		}
	}
	if err := json.Unmarshal([]byte(PlanJSON()), &plan); err != nil {
		t.Fatal(err)
	}
	machine := plan.Machine
	if FariABI != "fari.html/2" || FariABI != plan.ABI || fmt.Sprintf("%x", sha256.Sum256([]byte(PlanJSON()))) != FariContractSHA256 {
		t.Fatal("invalid machine ABI or plan digest")
	}
	if machine.State != "Selection" || machine.Update != "update" || machine.Initial != InitialState() || machine.Initial.Tag() != SelectionTagEmpty {
		t.Fatal("plan and Go initial state disagree")
	}
	// This is the full browser program for these two choices. Compare the
	// independent lowering with the cases exercised below by typed Go.
	expected := `{
       "Empty":{
           "ClearSelection":["make","Empty",{}],
           "ToggleTask":["make","Selected",{"id":["get","event.id"]}]
       },
       "Selected":{
           "ClearSelection":["make","Empty",{}],
           "ToggleTask":["ifEq",["get","state.id"],["get","event.id"],
               ["make","Empty",{}],["make","Selected",{"id":["get","event.id"]}]]
       }
    }`
	var want map[string]map[string][]any
	if err := json.Unmarshal([]byte(expected), &want); err != nil || !reflect.DeepEqual(machine.Cases, want) {
		t.Fatal(machine.Cases, err)
	}
	toggle := func(id, attempt string) Intent {
		t.Helper()
		task, err := NewTask(id, attempt, "Review")
		if err != nil {
			t.Fatal(err)
		}
		frame, err := Render(task)
		if err != nil || len(frame.Bindings) != 1 {
			t.Fatalf("missing toggle: %v", err)
		}
		action := frame.Bindings[0].Intent
		raw, err := json.Marshal(action)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeIntent(raw); err != nil || got != action {
			t.Fatalf("intent round trip: %v", err)
		}
		return action
	}
	clear, err := NewIntentClearSelection()
	if err != nil {
		t.Fatal(err)
	}
	current := InitialState()
	for _, step := range []struct {
		event    Intent
		selected string
	}{
		{clear, ""}, {toggle("task-1", "1"), "task-1"}, {toggle("task-2", "2"), "task-2"},
		{toggle("task-2", "3"), ""}, {toggle("task-1", "2"), "task-1"}, {clear, ""},
	} {
		next, err := Update(current, step.event)
		if err != nil {
			t.Fatal(err)
		}
		if step.selected == "" && next != InitialState() {
			t.Fatal("selection survived reset")
		}
		if id, selected := next.SelectedId(); id != step.selected || selected != (id != "") {
			t.Fatalf("want %q, got %q", step.selected, id)
		}
		raw, err := json.Marshal(next)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeState(raw); err != nil || got != next {
			t.Fatalf("state round trip: %v", err)
		}
		current = next
	}
}

func TestRejectStateAndIntent(t *testing.T) {
	for _, bad := range []string{
		`{"tag":"Unknown"}`, `{"tag":"Empty","id":"x"}`, `{"tag":"Empty","tag":"Selected"}`,
		`{"tag":"Selected","id":""}`, `{"tag":"Selected","id":"\u0000"}`, `{"tag":"Selected"}`,
		`{"tag":"Selected","id":"` + strings.Repeat("a", 97) + `"}`, strings.Repeat(" ", 32768) + `{"tag":"Empty"}`,
	} {
		if _, err := DecodeState([]byte(bad)); err == nil {
			t.Fatal("accepted invalid state")
		}
	}
	for _, bad := range []string{
		`{"tag":"ToggleTask","id":"x"}`, `{"tag":"ClearSelection","id":"x"}`,
		`{"tag":"ToggleTask","id":"x","generation":"\ud800"}`, `{"tag":"ToggleTask","id":"x","generation":1}`,
	} {
		if _, err := DecodeIntent([]byte(bad)); err == nil {
			t.Fatal("accepted invalid intent")
		}
	}
	clear, err := NewIntentClearSelection()
	if err != nil {
		t.Fatal(err)
	}
	if v, err := Update(Selection{}, clear); err == nil || v != (Selection{}) {
		t.Fatal("invalid state in wildcard arm")
	}
	if v, err := Update(InitialState(), Intent{}); err == nil || v != (Selection{}) {
		t.Fatal("invalid intent")
	}
	malformed, err := NewIntentToggleTask("x", "\r")
	if err == nil {
		if _, err := Update(InitialState(), malformed); err == nil {
			t.Fatal("unsafe data ignored by wildcard")
		}
	}
}
