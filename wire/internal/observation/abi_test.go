package observation

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestAsyncPCMConsumerPinsRate(t *testing.T) {
	generated, err := filepath.Abs("internal/mediapolicy/policy_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(generated)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	replacement := filepath.Join(dir, "incompatible.go")
	if err = os.WriteFile(replacement, bytes.ReplaceAll(src, []byte("pcm,16000"), []byte("pcm,8000")), 0600); err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(dir, "overlay.json")
	raw, err := json.Marshal(map[string]map[string]string{"Replace": {generated: replacement}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(overlay, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-overlay", overlay, ".").CombinedOutput(); err == nil || !bytes.Contains(out, []byte("cannot use")) || !bytes.Contains(out, []byte("AudioBlock")) {
		t.Fatalf("expected incompatible PCM at compile time: %v\n%s", err, out)
	}
}
