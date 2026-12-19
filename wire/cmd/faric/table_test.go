package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/WillBeebe/fari/wire/compiler"
)

const tableSource = `fari 4
choice Light
    Red
    Green
end

export decision may_cross(light: Light, siren: Bool) -> Bool ! {}
    return match light | siren
        _     | true  -> false
        Red   | false -> false
        Green | false -> true
    end
end
`

func TestTableCompilerFacadeAndCLI(t *testing.T) {
	src := []byte(tableSource)
	want, err := compiler.CompileTables(src)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		ABI    string `json:"abi"`
		Tables []struct {
			Name string   `json:"name"`
			Rows []string `json:"rows"`
		} `json:"tables"`
	}
	if err := json.Unmarshal(want, &doc); err != nil {
		t.Fatal(err)
	}
	// Rows: Red/false, Red/true, Green/false, Green/true.
	if doc.ABI != "fari.table/1" || len(doc.Tables) != 1 || doc.Tables[0].Name != "may_cross" ||
		len(doc.Tables[0].Rows) != 4 || doc.Tables[0].Rows[2] != "true" || doc.Tables[0].Rows[3] != "false" {
		t.Fatalf("unexpected table:\n%s", want)
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "cross.fari")
	if err := os.WriteFile(input, src, 0600); err != nil {
		t.Fatal(err)
	}
	stdout, err := captureCommandStdout(t, []string{"table", input})
	if err != nil || stdout != string(want) {
		t.Fatalf("faric table stdout = %q, %v", stdout, err)
	}
	output := filepath.Join(dir, "cross.json")
	if err := command([]string{"table", "-o", output, input}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(output)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("faric table -o = %q, %v", got, err)
	}
	if err := command([]string{"table", "-o", output, input}); err == nil {
		t.Fatal("faric table overwrote existing output")
	}
	if err := command([]string{"table", "-o", filepath.Join(dir, "cross.js"), input}); err == nil {
		t.Fatal("faric table accepted a non-JSON output path")
	}
	// The same source still checks and compiles as an ordinary Go library.
	if err := command([]string{"check", input}); err != nil {
		t.Fatal(err)
	}
	if _, err := compiler.CompileGoLibrary(src, compiler.GoLibraryOptions{Package: "cross"}); err != nil {
		t.Fatal(err)
	}
}
