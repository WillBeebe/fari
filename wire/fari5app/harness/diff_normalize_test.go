package harness

import (
	"encoding/json"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// Go writes any slice of bytes as base64 text, also when Fari calls it a
// sequence, set or queue of UInt8.
func TestNormalizeGoOutputReadsByteItems(t *testing.T) {
	const want = `[{"kind":"int","v":"2"},{"kind":"int","v":"255"}]`
	u8 := ir.TUInt8()
	for _, tc := range []struct {
		name string
		t    *ir.Type
		raw  string
	}{
		{"seq", ir.TSeq(u8, 0, 4), `"Av8="`},
		{"seq as array", ir.TSeq(u8, 0, 4), `[2,255]`},
		{"set", ir.TSet(u8, 4), `{"items":"Av8="}`},
		{"queue", ir.TQueue(u8, 4), `{"items":"Av8="}`},
	} {
		got, err := normalizeGoOutputJSON(&ir.Program{}, tc.t, []byte(tc.raw))
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		raw, _ := json.Marshal(items(got))
		if string(raw) != want {
			t.Errorf("%s: got %s, want %s", tc.name, raw, want)
		}
	}
	for _, bad := range []string{`"?"`, `"text"`} {
		elem := u8
		if bad == `"text"` {
			elem = ir.TUInt16()
		}
		if _, err := normalizeGoOutputJSON(&ir.Program{}, ir.TSeq(elem, 0, 4), []byte(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func items(canon any) any {
	m := canon.(map[string]any)
	if v, ok := m["items"]; ok {
		return v
	}
	return m["v"]
}
