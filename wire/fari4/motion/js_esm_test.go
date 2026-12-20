package motion

import (
	"bytes"
	"encoding/base64"
	"os/exec"
	"strings"
	"testing"
)

func TestMotionESMAnimationAndCanvas(t *testing.T) {
	animSrc := []byte("fari 4\nexport animation spring_step\ninput x\ninput v\noutput x = x + v\noutput v = v * 0.9\nend\n")
	anim, err := CompileMotionESM(animSrc, "animation")
	if err != nil {
		t.Fatal(err)
	}
	anim2, err := CompileMotionESM(animSrc, "animation")
	if err != nil || !bytes.Equal(anim.Code, anim2.Code) || !bytes.Equal(anim.DTS, anim2.DTS) {
		t.Fatalf("nondeterministic animation ESM: %v", err)
	}
	for _, want := range []string{"export function step(state, out = {})", `export const entry = "spring_step"`, `export const target = "animation"`} {
		if !strings.Contains(string(anim.Code), want) {
			t.Errorf("animation ESM missing %q", want)
		}
	}
	for _, want := range []string{"export interface SpringStepInput", "export interface SpringStepOutput", "export declare function step<"} {
		if !strings.Contains(string(anim.DTS), want) {
			t.Errorf("animation .d.ts missing %q", want)
		}
	}

	canvasSrc := []byte("fari 4\nexport canvas dots\ninput w\ngrid x y (0,0,w,4,1,1) limit 16\ncircle(x,y,1,1)\nend\nend\n")
	canvas, err := CompileMotionESM(canvasSrc, "canvas")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"export function draw(state, pen)", `export const target = "canvas"`, "export const MAX_CELLS = 16;"} {
		if !strings.Contains(string(canvas.Code), want) {
			t.Errorf("canvas ESM missing %q", want)
		}
	}
	for _, want := range []string{"export interface DotsInput", "export interface CanvasPen", "export declare function draw(state: DotsInput, pen: CanvasPen): number;"} {
		if !strings.Contains(string(canvas.DTS), want) {
			t.Errorf("canvas .d.ts missing %q", want)
		}
	}
	if _, err := CompileMotionESM(animSrc, "invalid"); err == nil {
		t.Fatal("accepted unknown motion target")
	}
}

func TestGameESMTransactionalRollbackAndDTS(t *testing.T) {
	src := []byte(`fari 4
export game arena
state score = 10
state board[3]
fn start()
  set board(0) = 5
end
fn step(delta)
  set score = score + delta
  set board(1) = score
  return score
end
fn read(i)
  return board(i)
end
fn mutate_then_timeout()
  set score = 999
  set board(0) = 777
  set board(2) = 555
  repeat i 4096
    repeat j 4096
    end
  end
  return score
end
fn mutate_then_oob()
  set score = 123
  set board(0) = board(9)
end
end
`)
	out, err := CompileGameESM(src)
	if err != nil {
		t.Fatal(err)
	}
	out2, err := CompileGameESM(src)
	if err != nil || !bytes.Equal(out.Code, out2.Code) || !bytes.Equal(out.DTS, out2.DTS) {
		t.Fatalf("nondeterministic game ESM: %v", err)
	}
	if out.StateSize != 4 {
		t.Fatalf("StateSize = %d, want 4 (1 scalar + 3 vector cells)", out.StateSize)
	}
	code := string(out.Code)
	for _, want := range []string{
		"export const STEP_LIMIT = 2000000;",
		"export const SNAPSHOT_LENGTH = 4;",
		"export function createGame()",
		"export function step(game, a0)",
		"function _snapshot()",
		"new Float64Array(_snapshotSize)",
		"function _restore(_snap)",
		"if (!(_snap instanceof Float64Array)) throw new TypeError",
		"const _rollback = _snapshot();",
		"_restore(_rollback);",
		"snapshot: _snapshot,",
		"restore: _restore,",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("game ESM missing %q", want)
		}
	}
	dts := string(out.DTS)
	for _, want := range []string{
		"export interface ArenaGame {",
		"readonly snapshot: () => Float64Array;",
		"readonly restore: (snap: Float64Array) => void;",
		"export declare function createGame(): ArenaGame;",
		"export declare function step(game: ArenaGame, delta: number): number;",
		"export declare const STEP_LIMIT: 2000000;",
		"export declare const SNAPSHOT_LENGTH: 4;",
	} {
		if !strings.Contains(dts, want) {
			t.Errorf("game .d.ts missing %q", want)
		}
	}

	// Ensure CJS Compile(src, "game") remains completely untouched (no ESM exports).
	cjs, err := Compile(src, "game")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cjs.JS), "export function createGame") {
		t.Fatal("Compile(src, \"game\") unexpectedly emitted ESM exports")
	}

	if node, err := exec.LookPath("node"); err == nil {
		dataURL := "data:text/javascript;base64," + base64.StdEncoding.EncodeToString(out.Code)
		script := `
			import assert from 'node:assert/strict';
			import { createGame, step, SNAPSHOT_LENGTH, STEP_LIMIT } from '` + dataURL + `';
			assert.equal(SNAPSHOT_LENGTH, 4);
			assert.equal(STEP_LIMIT, 2000000);
			const g = createGame();
			const s0 = g.snapshot();
			assert.ok(s0 instanceof Float64Array);
			assert.equal(s0.length, 4);
			assert.equal(step(g, 5), 15);
			assert.equal(g.read(1), 15);
			const s1 = g.snapshot();
			// Transactional rollback on 2,000,000-tick step limit:
			assert.throws(() => g.mutate_then_timeout(), /game step limit/);
			assert.deepEqual(g.snapshot(), s1);
			// Transactional rollback on out-of-bounds fault:
			assert.throws(() => g.mutate_then_oob(), RangeError);
			assert.deepEqual(g.snapshot(), s1);
			// Restore validation & exact rollback:
			assert.throws(() => g.restore([1,2,3,4]), TypeError);
			assert.throws(() => g.restore(new Float64Array(2)), RangeError);
			const bad = new Float64Array(s1);
			bad[1] = NaN;
			assert.throws(() => g.restore(bad), RangeError);
			assert.deepEqual(g.snapshot(), s1);
			g.restore(s0);
			assert.deepEqual(g.snapshot(), s0);
		`
		if b, err := exec.Command(node, "--input-type=module", "-e", script).CombinedOutput(); err != nil {
			t.Fatalf("node ESM rollback test failed: %v\n%s", err, b)
		}
	}
}
