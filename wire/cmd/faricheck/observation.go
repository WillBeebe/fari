package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

const mediaPolicy = "internal/observation/internal/mediapolicy"

// Build both actors from the same source. The overlay keeps alternate actors
// local to the replay binary and leaves the checked-in package untouched.
func buildObservation(args []string) error {
	if len(args) < 1 || len(args) > 2 || args[0] == "" {
		return errors.New("usage: faricheck observation OUTPUT_DIR [SOURCE.fari]")
	}
	out, err := filepath.Abs(args[0])
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0755); err != nil {
		return err
	}
	beam := filepath.Join(out, "beam")
	if err := os.Mkdir(beam, 0755); err != nil {
		return err
	}
	source := filepath.Join(mediaPolicy, "actor.fari")
	custom := len(args) == 2 && args[1] != ""
	if custom {
		source = args[1]
	}
	faric := filepath.Join(out, "faric")
	actor := filepath.Join(out, "actor.go")
	erl := filepath.Join(beam, "media_actor.erl")
	run := func(cmd *exec.Cmd) error {
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %w", cmd, err)
		}
		return nil
	}
	if err := run(goCommand("build", "-mod=readonly", "-trimpath", "-o", faric, "./cmd/faric")); err != nil {
		return err
	}
	if err := run(exec.Command(faric, "go", "-async", "-package", "mediapolicy", "-o", actor, source)); err != nil {
		return err
	}
	if err := run(exec.Command(faric, "erlang", "-async", "-o", erl, source)); err != nil {
		return err
	}
	if err := run(exec.Command("erlc", "-Werror", "-o", beam, erl, "cmd/observation-replay/observation_runner.erl")); err != nil {
		return err
	}
	data, err := observationOverlay(filepath.Join(mediaPolicy, "policy_gen.go"), actor, custom)
	if err != nil {
		return err
	}
	overlay := filepath.Join(out, "overlay.json")
	if err := os.WriteFile(overlay, data, 0644); err != nil {
		return err
	}
	replay := filepath.Join(out, "replay")
	if err := run(goCommand("build", "-mod=readonly", "-trimpath", "-overlay", overlay, "-o", replay, "./cmd/observation-replay")); err != nil {
		return err
	}
	const clean = `#!/usr/bin/env bash
set -euo pipefail
unset CDPATH OBSERVATION_OTP_SHA256
dir=$(cd -- "$(dirname -- "$0")" && pwd -P)
export OBSERVATION_BEAM_DIR="$dir/beam"
exec "$dir/replay"
`
	return os.WriteFile(filepath.Join(out, "clean"), []byte(clean), 0755)
}

func observationOverlay(policy, actor string, custom bool) ([]byte, error) {
	if !custom {
		generated, err := os.ReadFile(actor)
		if err != nil {
			return nil, err
		}
		checked, err := os.ReadFile(policy)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(generated, checked) {
			return nil, fmt.Errorf("generated actor %s differs from %s", actor, policy)
		}
	}
	return json.Marshal(map[string]map[string]string{"Replace": {policy: actor}})
}
