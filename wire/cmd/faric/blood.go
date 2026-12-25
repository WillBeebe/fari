package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/WillBeebe/fari/wire/compiler"
)

// writeBlood prints the Blood program, or with -o writes the whole package and
// its C host into a new directory.
func writeBlood(file string, src []byte, output string) error {
	out, err := compiler.CompileBlood(src)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if output == "" || output == "-" {
		_, err := os.Stdout.Write(out.Program)
		return err
	}
	// Mkdir refuses an existing path, so nothing is overwritten.
	if err := os.Mkdir(output, 0700); err != nil {
		return err
	}
	// The host carries the exact source, including comments.
	for _, f := range []struct {
		name string
		data []byte
	}{{"package.blood", out.Manifest}, {"program.blood", out.Program}, {"host.c", out.Host}} {
		if err := writeNew(filepath.Join(output, f.name), f.data, 0600); err != nil {
			return err
		}
	}
	return nil
}
