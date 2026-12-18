package view

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"
	"reflect"
	"strings"
	"testing"
)

type sink struct {
	calls int
	stamp Stamp
	err   error
}

func (s *sink) Commit(at Stamp, f Frame) error { s.calls++; s.stamp = at; return s.err }

func TestContractAndHost(t *testing.T) {
	raw, err := os.ReadFile("contract.golden")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Input    json.RawMessage
		Expected any
	}
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatal(err)
	}
	m, err := DecodeModel(contract.Input)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := Render(m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	var actual any
	if err := json.Unmarshal(got, &actual); err != nil || !reflect.DeepEqual(actual, contract.Expected) {
		t.Fatalf("different HTML or binding(s): %s", got)
	}
	if id, ok := frame.Bindings[1].Intent.ToggleTaskId(); !ok || id != "test" {
		t.Fatal("wrong typed action")
	}
	if FariTarget != "go_html" || FariProfile != "dashboard-v1" || FariABI != "fari.html/1" || !json.Valid([]byte(PlanJSON())) || fmt.Sprintf("%x", sha256.Sum256([]byte(PlanJSON()))) != FariContractSHA256 {
		t.Fatal("wrong plan identity")
	}
	if strings.Contains(PlanJSON(), "Compile & link") {
		t.Fatal("model data in static plan")
	}
	at := Stamp{"viewer", 1, 17}
	dst := new(sink)
	if err := Present(dst, at, Steps{}); err == nil || dst.calls != 0 {
		t.Fatal("committed invalid data")
	}
	if err := Present(dst, at, m); err != nil || dst.calls != 1 || dst.stamp != at {
		t.Fatal("commit or stamp failed")
	}
	dst.err = errors.New("stale mount")
	if err := Present(dst, at, m); err != dst.err || dst.calls != 2 {
		t.Fatal("host refusal ignored or retried")
	}
}

func TestClosedAndBounded(t *testing.T) {
	no := []string{
		`{"percent":0,"style":"Hatch","segments":null}`,
		`{"percent":0,"style":"Hatch","segments":[],"extra":1}`,
		`{"percent":0,"style":"Hatch","segments":[],"style":"Hatch"}`,
		`{"percent":0,"style":"Hatch","segments":[null]}`,
		`{"percent":0,"style":"Bogus","segments":[]}`,
		`{"percent":0,"style":"Hatch"}`,
		`{"percent":101,"style":"Hatch","segments":[]}`,
	}
	for _, s := range no {
		if _, err := DecodeModel([]byte(s)); err == nil {
			t.Fatalf("accepted %s", s)
		}
	}
	for _, bad := range []string{`\ud800`, `\udc00`, `\u0000`, `\r`, "\xff"} {
		src := `{"percent":0,"style":"Hatch","segments":[{"key":"x","bucket":"Done","label":"` + bad + `","selected":false,"target":{"tag":"Passive"}}]}`
		if _, err := DecodeModel([]byte(src)); err == nil {
			t.Fatalf("accepted bad scalar %q", bad)
		}
	}
	m, err := NewSteps(0, StyleHatch, nil)
	if err != nil {
		t.Fatal(err)
	}
	if f, err := Render(m); err != nil || f.HTML != "" || len(f.Bindings) != 0 {
		t.Fatal("invalid empty projection")
	}
	target, err := NewTargetTask("x", "1")
	if err != nil {
		t.Fatal(err)
	}
	passive, err := NewTargetPassive()
	if err != nil {
		t.Fatal(err)
	}
	var items []Segment
	for i := 0; i < 64; i++ {
		seg, err := NewSegment(fmt.Sprint(i), Bucket(1+i%7), strings.Repeat("&", 256), i == 0, target)
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, seg)
	}
	for style := StyleStudio; style <= StyleCharge; style++ {
		m, err := NewSteps(100, style, items)
		if err != nil {
			t.Fatal(err)
		}
		f, err := Render(m)
		if err != nil || len(f.Bindings) != 64 || !strings.Contains(f.HTML, "is-selected") || strings.Count(f.HTML, "&amp;") != 64*2*256 {
			t.Fatalf("maximum frame: %v", err)
		}
	}
	if _, err := NewSteps(100, StyleHatch, append(items, items[0])); err == nil {
		t.Fatal("accepted 65 items")
	}
	for _, bad := range []struct{ key, label string }{{"0", "duplicate"}, {"@0", "reserved"}, {"z", " "}, {"z", "x\ry"}, {"z", "x\x00y"}} {
		last, err := NewSegment(bad.key, BucketDone, bad.label, false, passive)
		if err != nil {
			t.Fatal(err)
		}
		m, err := NewSteps(0, StyleHatch, []Segment{items[0], last})
		if err != nil {
			t.Fatal(err)
		}
		if f, err := Render(m); err == nil || !reflect.DeepEqual(f, Frame{}) {
			t.Fatal("partial or invalid frame", bad)
		}
	}
	label := "\u2019 <b> & \" '"
	first, err := NewSegment("z", BucketDone, label, false, passive)
	if err != nil {
		t.Fatal(err)
	}
	m, err = NewSteps(50, StylePulse, []Segment{first, items[1]})
	if err != nil {
		t.Fatal(err)
	}
	f, err := Render(m)
	if err != nil || len(f.Bindings) != 1 || f.Bindings[0].Key != "1" || f.Bindings[0].Slot != 0 || !strings.Contains(f.HTML, "role=\"img\"") || !strings.Contains(f.HTML, html.EscapeString(label)) {
		t.Fatal(f, err)
	}
}
