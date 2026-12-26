// Command faricheck runs native, media, edition/versioning, and differential
// checks and builds observation replay tools from the wire module.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
)

type usageError struct{ error }

func main() {
	args := os.Args[1:]
	var err error
	switch {
	case len(args) == 2 && args[0] == "native":
		err = native(args[1], os.Stdout)
	case len(args) == 1 && args[0] == "media":
		err = media(os.Stdout)
	case len(args) >= 1 && len(args) <= 2 && args[0] == "editions":
		err = editions(args[1:], os.Stdout)
	case len(args) == 1 && args[0] == "differential":
		err = differential(os.Stdout)
	case len(args) >= 2 && len(args) <= 3 && args[0] == "observation":
		err = buildObservation(args[1:])
	default:
		fmt.Fprintln(os.Stderr, "usage: faricheck native linux|macos | faricheck media | faricheck editions [REPO_ROOT] | faricheck differential | faricheck observation OUTPUT_DIR [SOURCE.fari]")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "faricheck:", err)
		var usage usageError
		if errors.As(err, &usage) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func goCommand(args ...string) *exec.Cmd {
	cmd := exec.Command("go", args...)
	cmd.Env = append(os.Environ(), "GOWORK=off")
	return cmd
}

func runGo(out io.Writer, args ...string) error {
	cmd := goCommand(args...)
	cmd.Env = append(cmd.Env, "FARI_REQUIRE_OTP=1")
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", cmd, err)
	}
	return nil
}
