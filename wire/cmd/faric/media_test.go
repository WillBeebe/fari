package main

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestMediaOffline(t *testing.T) {
	bin := standaloneCompiler(t)
	const word = "<000000><000001><000063><000064><065535><065536><999998><999999>"
	const packed = "00000000010003f000400ffff10000f423ef423f"
	out, err := exec.Command(bin, "media", "profile").Output()
	if err != nil {
		t.Fatal(err)
	}
	var profile map[string]any
	if err := json.Unmarshal(out, &profile); err != nil ||
		profile["profile"] != "fari/million8/v1" || profile["choices_per_position"] != 1e6 ||
		profile["positions"] != 8.0 || profile["packed_bytes"] != 20.0 || profile["wire_tokens"] != 40.0 {
		t.Fatalf("unexpected profile %s (%v)", out, err)
	}
	for _, tc := range []struct{ op, in, want string }{
		{"pack", word, packed},
		{"unpack", packed, word},
		{"pin", strings.Repeat("00", 32), "0a87674679ac8855d83a06f80d6af205759dbbf00305edc04a8c049aa26bb984"},
	} {
		out, err := exec.Command(bin, "media", tc.op, tc.in).CombinedOutput()
		if err != nil || string(out) != tc.want+"\n" {
			t.Fatalf("media %s returned %q (%v)", tc.op, out, err)
		}
	}
}

func TestMediaRejected(t *testing.T) {
	for _, args := range [][]string{
		nil, {"unknown"}, {"profile", "extra"}, {"pack"}, {"pack", strings.Repeat("<00>", 8)},
		{"unpack", "00"}, {"unpack", strings.Repeat("z", 40)}, {"unpack", "f4240" + strings.Repeat("0", 35)},
		{"pin", "00"}, {"pin", strings.Repeat("A", 64)},
	} {
		var out bytes.Buffer
		if err := mediaCommand(args, &out); err == nil || out.Len() != 0 {
			t.Fatalf("media %v returned %q (%v)", args, out.Bytes(), err)
		}
	}
}
