package spectral_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/WillBeebe/fari/wire/million"
	subject "github.com/WillBeebe/fari/wire/spectral"
)

func TestSchemaPin(t *testing.T) {
	body := []byte(subject.Schema())
	var s struct {
		Profile string
		Schema  string
	}
	if err := json.Unmarshal(body, &s); err != nil || s.Profile != subject.Profile || s.Schema != "cogitamus/spectral-24-million/v1" {
		t.Fatal("wrong media contract", err)
	}
	pin, err := million.BundleDigest(fmt.Sprintf("%x", sha256.Sum256(body)))
	if err != nil || pin != subject.Bundle {
		t.Fatal("schema differs from the configured pin", pin, err)
	}
}
