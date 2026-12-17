// Command runner is the native-only comparison adapter for faric run.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/WillBeebe/fari/wire/internal/compare"
	"github.com/WillBeebe/fari/wire/stage"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "faric:", err)
		os.Exit(1)
	}
}

func run(argv []string) error {
	if len(argv) < 3 {
		return errors.New("expected mode, Go program and Rust program")
	}
	goExe, rustExe, args := argv[1], argv[2], argv[3:]
	switch argv[0] {
	case "stream":
		return compare.Streams(goExe, rustExe, args, os.Stdout, os.Stderr, stage.Listen)
	case "actors", "actors-v1":
		if len(args) == 0 {
			return errors.New("expected compiled actor source file")
		}
		source, err := os.ReadFile(args[0])
		if err != nil {
			return err
		}
		return compare.ActorsWithSource(goExe, rustExe, string(source), argv[0] == "actors-v1", args[1:], os.Stdout, os.Stderr)
	default:
		return fmt.Errorf("unknown comparison mode %q", argv[0])
	}
}
