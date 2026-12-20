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
		"function $snapshot()",
		"new Float64Array($snapshotSize)",
		"function $restore($snap)",
		"if (!($snap instanceof Float64Array)) throw new TypeError",
		"const $rollback = $snapshot();",
		"$restore($rollback);",
		"snapshot: $snapshot,",
		"restore: $restore,",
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

func TestGameESMIdentifierCollisions(t *testing.T) {
	// User state names matching internal helper concepts must not collide with $-prefixed ESM helpers.
	stateSrc := []byte(`fari 4
export game names
state snapshot = 1
state restore = 2
state snapshotSize = 3
state snap = 4
state i = 5
state args = 6
state rollback = 7
state err = 8
state vec[2]
fn sum()
  return snapshot + restore + snapshotSize + snap + i + args + rollback + err + vec(0)
end
end
`)
	out, err := CompileGameESM(stateSrc)
	if err != nil {
		t.Fatalf("expected state names to compile cleanly in ESM mode, got: %v", err)
	}
	if out.StateSize != 10 {
		t.Fatalf("StateSize = %d, want 10", out.StateSize)
	}
	code := string(out.Code)
	for _, forbidden := range []string{
		"function _snapshot(",
		"function _restore(",
		"const _snapshotSize",
		"const _snap =",
		"for (let _i =",
		"const _rollback =",
		"const _args =",
		"catch (_err)",
	} {
		if strings.Contains(code, forbidden) {
			t.Errorf("ESM output contains colliding helper identifier %q", forbidden)
		}
	}
	for _, want := range []string{
		"const $snapshotSize = 10;",
		"function $snapshot()",
		"function $restore($snap)",
		"$snap[0] = _snapshot;",
		"$snap[1] = _restore;",
		"$snap[2] = _snapshotSize;",
		"$snap[3] = _snap;",
		"$snap[4] = _i;",
		"for (let $i = 0; $i < 2; $i++) $snap[8 + $i] = _vec($i);",
		"snapshot: $snapshot,",
		"restore: $restore,",
	} {
		if !strings.Contains(code, want) {
			t.Errorf("ESM output missing %q", want)
		}
	}

	// fn snapshot() and fn restore() (e.g. games/checkers/features.fari) must compile cleanly in ESM mode
	// without duplicate object literal keys; top-level snapshot(game)/restore(game, snap) remain available.
	collideSrc := []byte("fari 4\nexport game collide\nstate x = 1\nfn snapshot(a)\n  return a + x\nend\nfn restore(a, b)\n  set x = a + b\n  return x\nend\nend\n")
	colOut, err := CompileGameESM(collideSrc)
	if err != nil {
		t.Fatalf("ESM mode rejected game with user fn snapshot/restore: %v", err)
	}
	colCode := string(colOut.Code)
	if strings.Contains(colCode, "    snapshot: $snapshot,\n") || strings.Contains(colCode, "    restore: $restore,\n") {
		t.Errorf("ESM output emitted colliding instance snapshot/restore keys alongside user functions")
	}
	for _, want := range []string{
		"export function snapshot(game)",
		"export function restore(game, snap)",
		"    snapshot: (...a) => {",
		"    restore: (...a) => {",
	} {
		if !strings.Contains(colCode, want) {
			t.Errorf("colliding ESM output missing %q", want)
		}
	}
	colDTS := string(colOut.DTS)
	for _, want := range []string{
		"  readonly snapshot: (a: number) => number;",
		"  readonly restore: (a: number, b: number) => number;",
		"export declare function snapshot(game: CollideGame): Float64Array;",
		"export declare function restore(game: CollideGame, snap: Float64Array): void;",
	} {
		if !strings.Contains(colDTS, want) {
			t.Errorf("colliding ESM .d.ts missing %q", want)
		}
	}
	if strings.Contains(colDTS, "  readonly snapshot: () => Float64Array;") || strings.Contains(colDTS, "  readonly restore: (snap: Float64Array) => void;") {
		t.Errorf("colliding ESM .d.ts emitted duplicate instance snapshot/restore signatures")
	}
}
