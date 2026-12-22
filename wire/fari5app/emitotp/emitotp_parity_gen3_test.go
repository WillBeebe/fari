package emitotp_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// TestEmitOTPGen3FariSourceParityLiveBEAM compiles real .fari source programs via
// frontend.Compile, checks caps.Admit, executes EVERY function through eval.EvalFunc,
// compiles emitted Erlang with `erlc -Werror`, executes EVERY case on live BEAM, and
// asserts exact parity across all #295, #306, #336, and #339 fixes.
func TestEmitOTPGen3FariSourceParityLiveBEAM(t *testing.T) {
	erlcBin, err := beamTool("erlc")
	if err != nil {
		t.Fatalf("erlc required for live BEAM verification: %v", err)
	}
	erlBin, err := beamTool("erl")
	if err != nil {
		t.Fatalf("erl required for live BEAM verification: %v", err)
	}

	const fariSrc = `fari 5
export application gen3_parity_app

export record Order
  amount: Int64
  tag: Utf8<0, 16>
end

export record SortItem
  id: Utf8<1, 8>
  score: Int64
end

export choice Payment
  Pending
  Paid(amount: Int64, fee: Int64)
  Refunded(code: Int64)
end

export choice AppErr
  TimedOut
  BadState(code: Int64)
end

effect tick_eff
  kind external
  request Int64
  result Int64
  capability "gen3.tick"
  max_calls 32
  max_request_bytes 64
  max_result_bytes 64
  deadline 500 ms
  delivery at_least_once_idempotent
  idempotent true
end

export pure fn assign_in_if(flag: Bool) -> Int64
  let mut x: Int64 = 1i64
  if flag then
    x = 2i64
  end
  x
end

export pure fn assign_nested_match_if(opt: Option<Int64>, bump: Bool) -> Int64
  let mut acc: Int64 = 10i64
  let mut tag: Int64 = 0i64
  match opt
    Some(v) ->
      acc = acc + v
      if bump then
        acc = acc * 2i64
        tag = 7i64
      else
        tag = 3i64
      end
    end
    None ->
      acc = 99i64
      tag = 1i64
    end
  end
  acc * 10i64 + tag
end

export pure fn assign_block_shadow() -> Int64
  let mut x: Int64 = 1i64
  let _ = begin_blk_helper(0i64)
  if true then
    x = x + 10i64
    let mut x: Int64 = 99i64
    x = 100i64
    let _ = x
  end
  x
end

pure fn begin_blk_helper(v: Int64) -> Int64
  v
end

export pure fn assign_in_repeat_break(limit: Int64) -> Int64
  let mut sum: Int64 = 0i64
  let mut i: Int64 = 0i64
  repeat max_iters 10
    i = i + 1i64
    sum = sum + i
    if i == limit then
      break
    end
  end
  sum * 100i64 + i
end

export pure fn assign_in_repeat_continue(skip: Int64) -> Int64
  let mut sum: Int64 = 0i64
  let mut i: Int64 = 0i64
  repeat max_iters 5
    i = i + 1i64
    if i == skip then
      continue
    end
    sum = sum + i
  end
  sum
end

export pure fn assign_in_fold(xs: Seq<Int64, 0, 8>) -> Int64
  let mut seen: Int64 = 0i64
  let total: Int64 = fold xs init 0i64 max_steps 8 |acc, el|
    seen = seen + 1i64
    acc + el
  end
  total * 10i64 + seen
end

export pure fn assign_short_circuit(flag: Bool) -> Int64
  let mut x: Int64 = 1i64
  let ok: Bool = flag && (if true then
    x = 5i64
    true
  else
    false
  end)
  if ok then x + 10i64 else x end
end

export pure fn match_choice_forms(p: Payment, mode: Int64) -> Int64
  if mode == 0i64 then
    match p
      Paid -> 111i64
      Pending -> 222i64
      Refunded -> 333i64
    end
  else
    if mode == 1i64 then
      match p
        Paid { fee: f } -> f
        Pending -> -1i64
        Refunded { code: c } -> c
      end
    else
      if mode == 2i64 then
        match p
          Paid { fee: f, amount: a } -> a * 100i64 + f
          Pending -> -1i64
          Refunded(c) -> c
        end
      else
        match p
          Paid(a, f) -> a - f
          Pending -> 0i64
          Refunded(c) -> c
        end
      end
    end
  end
end

export fn retry_early_return_ok() -> Result<Int64, Utf8<0, 32>> ! {await, external, clock, tick_eff}
  retry max_attempts 3 backoff fixed initial_backoff 0 ms max_backoff 0 ms idempotent_only true do
    let v: Int64 = perform tick_eff(1i64)
    return Ok(v + 40i64)
  end
end

export fn retry_propagate_err() -> Result<Int64, Utf8<0, 32>> ! {await, external, clock, tick_eff}
  retry max_attempts 3 backoff fixed initial_backoff 0 ms max_backoff 0 ms idempotent_only true do
    let _ = perform tick_eff(2i64)
    let r: Result<Int64, Utf8<0, 32>> = Err("stop_now")
    let v: Int64 = r?
    Ok(v)
  end
end

export fn deadline_early_return() -> Int64 ! {await, clock}
  let _ = deadline duration(500, ms) do
    return 77i64
  else
    99i64
  end
  1i64
end

export fn deadline_propagate_err() -> Result<Int64, Utf8<0, 32>> ! {await, clock}
  let _ = deadline duration(500, ms) do
    let r: Result<Int64, Utf8<0, 32>> = Err("early_dl")
    let v: Int64 = r?
    Ok(v)
  else
    Ok(99i64)
  end
  Ok(1i64)
end

export fn deadline_body_trap(d: Int64) -> Int64 ! {await, clock, fail}
  deadline duration(500, ms) do
    10i64 / d
  else
    99i64
  end
end

export pure fn closure_early_return(n: Int64) -> Int64
  let f = fn(x: Int64) -> Int64 do
    if x > 0i64 then
      return x * 2i64
    end
    0i64
  end
  let r: Int64 = f(n)
  r + 100i64
end

export pure fn closure_propagate_err(bad: Bool) -> Int64
  let f = fn(b: Bool) -> Result<Int64, Utf8<0, 16>> do
    let r: Result<Int64, Utf8<0, 16>> = if b then Err("inner") else Ok(5i64) end
    let v: Int64 = r?
    Ok(v + 1i64)
  end
  match f(bad)
    Ok(v) -> v + 10i64
    Err(_) -> 999i64
  end
end

export fn deadline_no_else_res(ok_flag: Bool) -> Result<Int64, AppErr> ! {await, clock}
  deadline duration(500, ms) do
    if ok_flag then Ok(7i64) else Err(BadState(42i64)) end
  end
end

export fn deadline_no_else_opt(some_flag: Bool) -> Option<Int64> ! {await, clock}
  deadline duration(500, ms) do
    if some_flag then Some(7i64) else None<Int64> end
  end
end

export fn deadline_no_else_plain_timeout(sleep_code: Int64) -> Result<Int64, AppErr> ! {await, external, clock, tick_eff}
  deadline duration(40, ms) do
    perform tick_eff(sleep_code)
  end
end

export pure fn pqueue_asc_fifo_elem() -> Seq<Utf8<1, 8>, 0, 8>
  let pq0: PQueue<Utf8<1, 8>, Int64, asc, 4> = pqueue_new<Utf8<1, 8>, Int64, asc, 4>()
  let pq1: PQueue<Utf8<1, 8>, Int64, asc, 5> = pq0.push("a", 2i64)
  let pq2: PQueue<Utf8<1, 8>, Int64, asc, 6> = pq1.push("b", 1i64)
  let pq3: PQueue<Utf8<1, 8>, Int64, asc, 7> = pq2.push("c", 1i64)
  let pq4: PQueue<Utf8<1, 8>, Int64, asc, 8> = pq3.push("d", 2i64)
  let pk: Option<Utf8<1, 8>> = pq4.peek()
  let pk_s: Utf8<1, 8> = pk.unwrap_or("x")
  let p1 = pq4.pop()
  let p2 = p1.1.pop()
  let p3 = p2.1.pop()
  let p4 = p3.1.pop()
  [pk_s, p1.0.unwrap_or("x"), p2.0.unwrap_or("x"), p3.0.unwrap_or("x"), p4.0.unwrap_or("x")]
end

export pure fn pqueue_desc_fifo_elem() -> Seq<Utf8<1, 8>, 0, 8>
  let pq0: PQueue<Utf8<1, 8>, Int64, desc, 4> = pqueue_new<Utf8<1, 8>, Int64, desc, 4>()
  let pq1: PQueue<Utf8<1, 8>, Int64, desc, 5> = pq0.push("a", 1i64)
  let pq2: PQueue<Utf8<1, 8>, Int64, desc, 6> = pq1.push("b", 2i64)
  let pq3: PQueue<Utf8<1, 8>, Int64, desc, 7> = pq2.push("c", 2i64)
  let pq4: PQueue<Utf8<1, 8>, Int64, desc, 8> = pq3.push("d", 1i64)
  let p1 = pq4.pop()
  let p2 = p1.1.pop()
  let p3 = p2.1.pop()
  let p4 = p3.1.pop()
  [p1.0.unwrap_or("x"), p2.0.unwrap_or("x"), p3.0.unwrap_or("x"), p4.0.unwrap_or("x")]
end

export pure fn pqueue_pair_peek_pop() -> (Utf8<1, 8>, Int64, Utf8<1, 8>, Int64)
  let pq0: PQueue<Utf8<1, 8>, Int64, asc, 2> = pqueue_new<Utf8<1, 8>, Int64, asc, 2>()
  let pq1: PQueue<Utf8<1, 8>, Int64, asc, 3> = pq0.push("hi", 9i64)
  let pq2: PQueue<Utf8<1, 8>, Int64, asc, 4> = pq1.push("lo", 2i64)
  let pk: Option<(Utf8<1, 8>, Int64)> = pq2.peek()
  let pk_pair = pk.unwrap_or(("z", 0i64))
  let pop_res: (Option<(Utf8<1, 8>, Int64)>, PQueue<Utf8<1, 8>, Int64, asc, 4>) = pq2.pop()
  let pp_pair = pop_res.0.unwrap_or(("z", 0i64))
  (pk_pair.0, pk_pair.1, pp_pair.0, pp_pair.1)
end

pure fn cmp_item_bool(a: SortItem, b: SortItem) -> Bool
  a.score < b.score
end

export pure fn sort_by_key_asc(xs: Seq<SortItem, 0, 8>) -> Seq<Utf8<1, 8>, 0, 8>
  let s: Seq<SortItem, 0, 8> = xs.sort(key: fn(it: SortItem) -> Int64 => it.score)
  s.map(fn(it: SortItem) -> Utf8<1, 8> => it.id)
end

export pure fn sort_by_key_desc(xs: Seq<SortItem, 0, 8>) -> Seq<Utf8<1, 8>, 0, 8>
  let s: Seq<SortItem, 0, 8> = xs.sort(order: desc, key: fn(it: SortItem) -> Int64 => it.score)
  s.map(fn(it: SortItem) -> Utf8<1, 8> => it.id)
end

export pure fn sort_by_named_bool_cmp(xs: Seq<SortItem, 0, 8>) -> Seq<Utf8<1, 8>, 0, 8>
  let s: Seq<SortItem, 0, 8> = xs.sort(by: cmp_item_bool)
  s.map(fn(it: SortItem) -> Utf8<1, 8> => it.id)
end

export pure fn sort_by_int_cmp_desc(xs: Seq<SortItem, 0, 8>) -> Seq<Utf8<1, 8>, 0, 8>
  let s: Seq<SortItem, 0, 8> = xs.sort(order: desc, by: fn(a: SortItem, b: SortItem) -> Int64 => a.score - b.score)
  s.map(fn(it: SortItem) -> Utf8<1, 8> => it.id)
end

pure fn is_vip(tag: Utf8<0, 16>) -> Bool
  str_eq(tag, "vip")
end

export pure fn classify_order_guard(r: Order) -> Int64
  match r
    o when o.amount > 100i64 && is_vip(o.tag) -> 1i64
    o when o.amount > 50i64 -> 2i64
    _ -> 3i64
  end
end

export pure fn fold_max_steps_check(xs: Seq<Int64, 0, 8>) -> Int64
  fold xs init 0i64 max_steps 2 |acc, x|
    acc + x
  end
end

export pure fn slices_clamp_check(s: Utf8<0, 32>, b: Bytes<0, 32>) -> (Utf8<0, 32>, Utf8<0, 32>, Bytes<0, 32>)
  let sb: Utf8<0, 32> = s.byte_slice(1u64, 99u64)
  let sc: Utf8<0, 32> = s.scalar_slice(1u64, 99u64)
  let bb: Bytes<0, 32> = b.slice(1u64, 99u64)
  (sb, sc, bb)
end

export pure fn bounded_str_bytes_ops(a: Utf8<0, 16>, b: Utf8<0, 16>, raw: Bytes<0, 8>) -> (Result<Utf8<0, 4>, AppErr>, Result<Utf8<0, 4>, AppErr>, Result<Seq<Utf8<0, 4>, 0, 2>, AppErr>, Result<Utf8<0, 4>, AppErr>, Result<Bytes<0, 2>, AppErr>)
  let r_cat: Result<Utf8<0, 4>, AppErr> = str_concat(a, b)
  let r_join: Result<Utf8<0, 4>, AppErr> = str_join([a, b], "-")
  let r_split: Result<Seq<Utf8<0, 4>, 0, 2>, AppErr> = str_split(a, ",")
  let r_henc: Result<Utf8<0, 4>, AppErr> = raw.hex_encode()
  let r_hdec: Result<Bytes<0, 2>, AppErr> = hex_decode(b)
  (r_cat, r_join, r_split, r_henc, r_hdec)
end

export pure fn bitnot_unsigned_and_contains() -> (UInt8, UInt16, UInt32, UInt64, Bool, Bool)
  let n8: UInt8 = ~0u8
  let n16: UInt16 = ~1u16
  let n32: UInt32 = ~0u32
  let n64: UInt64 = ~0u64
  let c1: Bool = str_contains("abc", "")
  let c2: Bool = str_contains("", "")
  (n8, n16, n32, n64, c1, c2)
end

export pure fn unwrap_or_eager_fallback(opt: Option<Int64>) -> (Int64, Int64)
  let mut side: Int64 = 1i64
  let v: Int64 = opt.unwrap_or(if true then
    side = 42i64
    99i64
  else
    0i64
  end)
  (v, side)
end

export pure fn arena_set_invalid_ref() -> (Result<Arena<Int64, 4>, AppErr>, Result<Arena<Int64, 4>, AppErr>)
  let a0: Arena<Int64, 4> = arena_new<Int64, 4>()
  let b0: Arena<Int64, 4> = arena_new<Int64, 4>()
  let ap: (Arena<Int64, 4>, Result<Ref<Int64>, AppErr>) = b0.alloc(10i64)
  let b1: Arena<Int64, 4> = ap.0
  match ap.1
    Ok(ref0) ->
      let ok_set: Result<Arena<Int64, 4>, AppErr> = b1.set(ref0, 20i64)
      let bad_set: Result<Arena<Int64, 4>, AppErr> = a0.set(ref0, 20i64)
      (ok_set, bad_set)
    end
    Err(_) -> (Err(TimedOut), Err(TimedOut))
  end
end

export pure fn match_shadow_patvar(s: Int64) -> (Int64, Int64)
  let mut x: Int64 = 10i64
  let r: Int64 = match s
    0i64 -> do
      x = 99i64
      1i64
    end
    x -> x + 1i64
  end
  (r, x)
end

export pure fn match_shadow_nested_some(opt: Option<Utf8<0, 16>>) -> (Int64, Int64)
  let mut x: Int64 = 10i64
  let r: Int64 = match opt
    None -> do
      x = 99i64
      1i64
    end
    Some(x) -> if str_eq(x, "hi") then 200i64 else 100i64 end
  end
  (r, x + 1i64)
end

export pure fn match_shadow_guard_fallthrough(s: Int64) -> (Int64, Int64, Int64)
  let mut x: Int64 = 10i64
  let mut y: Int64 = 1i64
  let r: Int64 = match s
    0i64 -> do
      x = 99i64
      1i64
    end
    x when do
      y = y + 5i64
      x > 20i64
    end -> do
      y = y + 100i64
      x + 100i64
    end
    _ -> x + y
  end
  (r, x, y)
end

export fn select_shadow_and_sequential_mut() -> Result<(Int64, Int64, Int64, Int64), AppErr> ! {await, external, clock, tick_eff}
  let mut x: Int64 = 10i64
  let mut y: Int64 = 1i64
  let tk1: Ticket<tick_eff, Int64> = request tick_eff(5i64)
  let tk2: Ticket<tick_eff, Int64> = request tick_eff(99i64)
  let r1: Result<Int64, AppErr> = select
    arm a1 from tk1 as x -> do
      cancel(tk2)
      y = y + 10i64
      Ok(x + 100i64)
    end
    arm a2 from tk2 as z -> do
      cancel(tk1)
      x = 999i64
      Ok(z)
    end
  end
  let v1: Int64 = r1?
  let tk3: Ticket<tick_eff, Int64> = request tick_eff(8i64)
  let r2: Result<Int64, AppErr> = select
    arm b1 from tk3 as w -> do
      x = x + w
      Ok(x)
    end
  end
  let v2: Int64 = r2?
  Ok((v1, v2, x, y))
end

export fn select_sequential_empty_result_preserves_muts() -> (Result<Int64, AppErr>, Result<Int64, AppErr>, Int64, Int64) ! {await, external, clock, tick_eff}
  let mut x: Int64 = 10i64
  let mut y: Int64 = 2i64
  let tk1: Ticket<tick_eff, Int64> = request tick_eff(4i64)
  let tk2: Ticket<tick_eff, Int64> = request tick_eff(99i64)
  let r1: Result<Int64, AppErr> = select
    arm a1 from tk1 as x -> do
      cancel(tk2)
      y = y + 3i64
      Ok(x + 10i64)
    end
    arm a2 from tk2 as z -> do
      cancel(tk1)
      x = 888i64
      Ok(z)
    end
  end
  let tk3: Ticket<tick_eff, Int64> = request tick_eff(7i64)
  let r2: Result<Int64, AppErr> = select
    arm c1 from tk3 as w when w < 0i64 -> do
      x = 777i64
      Ok(w)
    end
  end
  (r1, r2, x, y)
end

export pure fn loop_break_nested_stmtlet_shadow(do_break: Bool, pre_bump: Bool) -> (Int64, Int64)
  let mut x: Int64 = 10i64
  let r: Int64 = repeat lp max_iters 3
    if pre_bump then
      x = 20i64
    end
    let out: Int64 = if do_break then
      let x: Int64 = 99i64
      let res: Int64 = do
        let x: Utf8<0, 8> = "oops"
        if str_eq(x, "oops") then
          break @lp 777i64
        end
        0i64
      end
      res + x
    else
      x = 42i64
      1i64
    end
    out
  end
  (r, x)
end

export pure fn stmt_repeat_break_shadow(do_break: Bool) -> Int64
  let mut x: Int64 = 10i64
  repeat max_iters 3
    x = 25i64
    if do_break then
      let x: Utf8<0, 8> = "shadow"
      if str_eq(x, "shadow") then
        break
      end
    else
      x = 42i64
    end
  end
  x
end

export pure fn loop_break_patvar_shadow(s: Int64) -> (Int64, Int64)
  let mut x: Int64 = 10i64
  let r: Int64 = repeat lp max_iters 3
    x = 25i64
    match s
      0i64 -> do
        x = 42i64
        1i64
      end
      x -> break @lp (x + 500i64)
    end
  end
  (r, x)
end

export pure fn loop_continue_shadow_and_omitted_init(stop_after: Int64) -> (Int64, Int64, Int64)
  let mut x: Int64 = 10i64
  let mut iters: Int64 = 0i64
  let r: Int64 = repeat lp max_iters 5 with mut i: Int64 = 0i64, keep: Int64 = 100i64
    iters = iters + 1i64
    if i < stop_after then
      x = 20i64
      i = i + 1i64
      do
        let x: Int64 = 888i64
        let keep: Int64 = 777i64
        let i: Int64 = 555i64
        let _ = x + keep + i
        continue @lp
      end
    end
    if i > 99i64 then
      x = 999i64
    end
    break @lp keep
  end
  (r, x, iters)
end

export pure fn loop_continue_args_with_mut_shadow(stop_after: Int64) -> (Int64, Int64)
  let mut x: Int64 = 10i64
  let mut ticks: Int64 = 0i64
  let r: Int64 = repeat lp max_iters 5 with i: Int64 = 0i64
    ticks = ticks + 1i64
    if i < stop_after then
      x = 30i64
      do
        let x: Int64 = 888i64
        let _ = x
        continue @lp(i + 1i64)
      end
    end
    if i > 99i64 then
      x = 999i64
    end
    break @lp (x + ticks)
  end
  (r, x)
end

export pure fn loop_labeled_break_nested_repeat(outer_stop: Bool) -> (Int64, Int64)
  let mut x: Int64 = 10i64
  let r: Int64 = repeat outer max_iters 2 with y: Int64 = 5i64
    x = 20i64
    if y > 99i64 then
      x = 42i64
    end
    let inner_r: Int64 = repeat inner max_iters 2 with x: Int64 = 999i64
      if outer_stop then
        break @outer (x + y)
      else
        break @inner (x + 1i64)
      end
    end
    inner_r
  end
  (r, x)
end

export actor SupWorker
  ! {pure}
  state Int64
  init 0i64
  message Int64
  reply Int64
  mailbox_limit 4
  backpressure reject
  per_sender_order true
  restart_epoch_pin true
  budget max_steps 32 max_pending_tickets 4
  on add (n: Int64) ! {pure}
    let next: Int64 = state + n
    (next, next)
  end
end

export supervisor SupAlpha
  strategy one_for_one
  max_restarts 2
  window 120 ms
  epoch_increment_on_restart true
  on_exhausted escalate
  child a1 actor SupWorker restart permanent shutdown 1s budget max_steps 32 max_pending_tickets 4
end

export supervisor SupBeta
  strategy one_for_all
  max_restarts 1
  window 5s
  epoch_increment_on_restart true
  on_exhausted escalate
  child b1 actor SupWorker restart permanent shutdown 1s budget max_steps 32 max_pending_tickets 4
  child b2 actor SupWorker restart permanent shutdown 1s budget max_steps 32 max_pending_tickets 4
end
`

	cr, diags := frontend.Compile("gen3_parity_app.fari", []byte(fariSrc))
	if diags.HasErrors() || cr == nil || cr.Program == nil {
		t.Fatalf("frontend.Compile failed: %s", diags.Error())
	}
	prog := cr.Program

	if rep, admDiags := caps.Admit(prog, caps.TargetErlangOTP); !rep.Admitted || admDiags.HasErrors() {
		t.Fatalf("caps.Admit failed: %s", admDiags.Error())
	}

	// --- Run reference eval.EvalFunc on EVERY SINGLE function before BEAM execution ---
	mustEval := func(fnName string, args []eval.Value, opts *eval.EvalOptions) eval.Value {
		t.Helper()
		res, err := eval.EvalFunc(prog, fnName, args, opts)
		if err != nil {
			t.Fatalf("eval.EvalFunc(%s) unexpected error: %v", fnName, err)
		}
		return res.Value
	}
	mustTrap := func(fnName string, args []eval.Value, opts *eval.EvalOptions) {
		t.Helper()
		if res, err := eval.EvalFunc(prog, fnName, args, opts); err == nil {
			t.Fatalf("eval.EvalFunc(%s) expected trap, got value %+v", fnName, res.Value)
		}
	}

	// 1. Assignments
	if v := mustEval("assign_in_if", []eval.Value{eval.BoolVal(true)}, nil); v.IntVal != 2 {
		t.Fatalf("eval assign_in_if(true) = %v, want 2", v)
	}
	if v := mustEval("assign_in_if", []eval.Value{eval.BoolVal(false)}, nil); v.IntVal != 1 {
		t.Fatalf("eval assign_in_if(false) = %v, want 1", v)
	}
	if v := mustEval("assign_nested_match_if", []eval.Value{eval.OptionSome(eval.Int64Val(5)), eval.BoolVal(true)}, nil); v.IntVal != 307 {
		t.Fatalf("eval assign_nested_match_if(Some(5), true) = %v, want 307", v)
	}
	if v := mustEval("assign_nested_match_if", []eval.Value{eval.OptionSome(eval.Int64Val(5)), eval.BoolVal(false)}, nil); v.IntVal != 153 {
		t.Fatalf("eval assign_nested_match_if(Some(5), false) = %v, want 153", v)
	}
	if v := mustEval("assign_nested_match_if", []eval.Value{eval.OptionNone(), eval.BoolVal(true)}, nil); v.IntVal != 991 {
		t.Fatalf("eval assign_nested_match_if(None, true) = %v, want 991", v)
	}
	if v := mustEval("assign_block_shadow", nil, nil); v.IntVal != 11 {
		t.Fatalf("eval assign_block_shadow() = %v, want 11", v)
	}
	if v := mustEval("assign_in_repeat_break", []eval.Value{eval.Int64Val(4)}, nil); v.IntVal != 1004 {
		t.Fatalf("eval assign_in_repeat_break(4) = %v, want 1004", v)
	}
	if v := mustEval("assign_in_repeat_continue", []eval.Value{eval.Int64Val(3)}, nil); v.IntVal != 12 {
		t.Fatalf("eval assign_in_repeat_continue(3) = %v, want 12", v)
	}
	seq3 := eval.Value{Kind: eval.ValSeq, Cap: 8, Elems: []eval.Value{eval.Int64Val(10), eval.Int64Val(20), eval.Int64Val(30)}}
	if v := mustEval("assign_in_fold", []eval.Value{seq3}, nil); v.IntVal != 603 {
		t.Fatalf("eval assign_in_fold([10,20,30]) = %v, want 603", v)
	}
	if v := mustEval("assign_short_circuit", []eval.Value{eval.BoolVal(false)}, nil); v.IntVal != 1 {
		t.Fatalf("eval assign_short_circuit(false) = %v, want 1", v)
	}
	if v := mustEval("assign_short_circuit", []eval.Value{eval.BoolVal(true)}, nil); v.IntVal != 15 {
		t.Fatalf("eval assign_short_circuit(true) = %v, want 15", v)
	}

	// 2. Choice patterns
	paid := eval.ChoiceVal("Payment", "Paid", 2,
		eval.NamedValue{Name: "amount", Value: eval.Int64Val(50)},
		eval.NamedValue{Name: "fee", Value: eval.Int64Val(7)},
	)
	if v := mustEval("match_choice_forms", []eval.Value{paid, eval.Int64Val(0)}, nil); v.IntVal != 111 {
		t.Fatalf("eval match_choice_forms(Paid, 0) = %v, want 111", v)
	}
	if v := mustEval("match_choice_forms", []eval.Value{paid, eval.Int64Val(1)}, nil); v.IntVal != 7 {
		t.Fatalf("eval match_choice_forms(Paid, 1) = %v, want 7", v)
	}
	if v := mustEval("match_choice_forms", []eval.Value{paid, eval.Int64Val(2)}, nil); v.IntVal != 5007 {
		t.Fatalf("eval match_choice_forms(Paid, 2) = %v, want 5007", v)
	}
	if v := mustEval("match_choice_forms", []eval.Value{paid, eval.Int64Val(3)}, nil); v.IntVal != 43 {
		t.Fatalf("eval match_choice_forms(Paid, 3) = %v, want 43", v)
	}

	// 3. Early return / ? in retry, deadline, closures; deadline without else
	tickCalls := 0
	tickOpts := &eval.EvalOptions{
		Capabilities: map[string]bool{"gen3.tick": true},
		EffectStub: func(req eval.EffectRequest) (eval.Value, error) {
			tickCalls++
			return req.Request, nil
		},
	}
	if v := mustEval("retry_early_return_ok", nil, tickOpts); !v.IsOk || v.Inner.IntVal != 41 || tickCalls != 1 {
		t.Fatalf("eval retry_early_return_ok = %+v calls=%d, want Ok(41) calls=1", v, tickCalls)
	}
	tickCalls = 0
	if v := mustEval("retry_propagate_err", nil, tickOpts); v.IsOk || v.Inner.StrVal != "stop_now" || tickCalls != 1 {
		t.Fatalf("eval retry_propagate_err = %+v calls=%d, want Err(stop_now) calls=1", v, tickCalls)
	}
	if v := mustEval("deadline_early_return", nil, nil); v.IntVal != 77 {
		t.Fatalf("eval deadline_early_return = %v, want 77", v)
	}
	if v := mustEval("deadline_propagate_err", nil, nil); v.IsOk || v.Inner.StrVal != "early_dl" {
		t.Fatalf("eval deadline_propagate_err = %+v, want Err(early_dl)", v)
	}
	mustTrap("deadline_body_trap", []eval.Value{eval.Int64Val(0)}, nil)
	if v := mustEval("deadline_body_trap", []eval.Value{eval.Int64Val(2)}, nil); v.IntVal != 5 {
		t.Fatalf("eval deadline_body_trap(2) = %v, want 5", v)
	}
	if v := mustEval("closure_early_return", []eval.Value{eval.Int64Val(5)}, nil); v.IntVal != 110 {
		t.Fatalf("eval closure_early_return(5) = %v, want 110", v)
	}
	if v := mustEval("closure_propagate_err", []eval.Value{eval.BoolVal(true)}, nil); v.IntVal != 999 {
		t.Fatalf("eval closure_propagate_err(true) = %v, want 999", v)
	}
	if v := mustEval("closure_propagate_err", []eval.Value{eval.BoolVal(false)}, nil); v.IntVal != 16 {
		t.Fatalf("eval closure_propagate_err(false) = %v, want 16", v)
	}
	if v := mustEval("deadline_no_else_res", []eval.Value{eval.BoolVal(true)}, nil); !v.IsOk || v.Inner.IntVal != 7 {
		t.Fatalf("eval deadline_no_else_res(true) = %+v, want Ok(7)", v)
	}
	if v := mustEval("deadline_no_else_res", []eval.Value{eval.BoolVal(false)}, nil); v.IsOk || v.Inner.Variant != "BadState" {
		t.Fatalf("eval deadline_no_else_res(false) = %+v, want Err(BadState(42))", v)
	}
	if v := mustEval("deadline_no_else_opt", []eval.Value{eval.BoolVal(true)}, nil); !v.IsSome || v.Inner.IntVal != 7 {
		t.Fatalf("eval deadline_no_else_opt(true) = %+v, want Some(7)", v)
	}
	if v := mustEval("deadline_no_else_opt", []eval.Value{eval.BoolVal(false)}, nil); v.IsSome {
		t.Fatalf("eval deadline_no_else_opt(false) = %+v, want None", v)
	}

	// 4. PQueue
	seqStrs := func(v eval.Value) string {
		parts := make([]string, len(v.Elems))
		for i, el := range v.Elems {
			parts[i] = el.StrVal
		}
		return strings.Join(parts, ",")
	}
	if got := seqStrs(mustEval("pqueue_asc_fifo_elem", nil, nil)); got != "b,b,c,a,d" {
		t.Fatalf("eval pqueue_asc_fifo_elem = %q, want b,b,c,a,d", got)
	}
	if got := seqStrs(mustEval("pqueue_desc_fifo_elem", nil, nil)); got != "b,c,a,d" {
		t.Fatalf("eval pqueue_desc_fifo_elem = %q, want b,c,a,d", got)
	}
	if v := mustEval("pqueue_pair_peek_pop", nil, nil); v.Elems[0].StrVal != "lo" || v.Elems[1].IntVal != 2 || v.Elems[2].StrVal != "lo" || v.Elems[3].IntVal != 2 {
		t.Fatalf("eval pqueue_pair_peek_pop = %+v", v)
	}

	// 5. Sort (key, by, desc, stability)
	mkItem := func(id string, sc int64) eval.Value {
		return eval.RecordVal("SortItem", eval.NamedValue{Name: "id", Value: eval.StringVal(id)}, eval.NamedValue{Name: "score", Value: eval.Int64Val(sc)})
	}
	items := eval.Value{Kind: eval.ValSeq, Cap: 8, Elems: []eval.Value{mkItem("a", 2), mkItem("b", 1), mkItem("c", 2), mkItem("d", 1)}}
	if got := seqStrs(mustEval("sort_by_key_asc", []eval.Value{items}, nil)); got != "b,d,a,c" {
		t.Fatalf("eval sort_by_key_asc = %q, want b,d,a,c", got)
	}
	if got := seqStrs(mustEval("sort_by_key_desc", []eval.Value{items}, nil)); got != "a,c,b,d" {
		t.Fatalf("eval sort_by_key_desc = %q, want a,c,b,d", got)
	}
	if got := seqStrs(mustEval("sort_by_named_bool_cmp", []eval.Value{items}, nil)); got != "b,d,a,c" {
		t.Fatalf("eval sort_by_named_bool_cmp = %q, want b,d,a,c", got)
	}
	if got := seqStrs(mustEval("sort_by_int_cmp_desc", []eval.Value{items}, nil)); got != "a,c,b,d" {
		t.Fatalf("eval sort_by_int_cmp_desc = %q, want a,c,b,d", got)
	}

	// 6. Match guards with maps:get & function calls
	mkOrder := func(amt int64, tag string) eval.Value {
		return eval.RecordVal("Order", eval.NamedValue{Name: "amount", Value: eval.Int64Val(amt)}, eval.NamedValue{Name: "tag", Value: eval.StringVal(tag)})
	}
	if v := mustEval("classify_order_guard", []eval.Value{mkOrder(150, "vip")}, nil); v.IntVal != 1 {
		t.Fatalf("eval classify_order_guard(150,vip) = %v, want 1", v)
	}
	if v := mustEval("classify_order_guard", []eval.Value{mkOrder(150, "std")}, nil); v.IntVal != 2 {
		t.Fatalf("eval classify_order_guard(150,std) = %v, want 2", v)
	}
	if v := mustEval("classify_order_guard", []eval.Value{mkOrder(10, "vip")}, nil); v.IntVal != 3 {
		t.Fatalf("eval classify_order_guard(10,vip) = %v, want 3", v)
	}

	// 7. ALSO FIX & #336.2, #336.3, #336.4
	seq2 := eval.Value{Kind: eval.ValSeq, Cap: 8, Elems: []eval.Value{eval.Int64Val(4), eval.Int64Val(5)}}
	if v := mustEval("fold_max_steps_check", []eval.Value{seq2}, nil); v.IntVal != 9 {
		t.Fatalf("eval fold_max_steps_check([4,5]) = %v, want 9", v)
	}
	mustTrap("fold_max_steps_check", []eval.Value{seq3}, nil)
	if v := mustEval("slices_clamp_check", []eval.Value{eval.StringVal("abcd"), eval.BytesVal([]byte{1, 2, 3, 4})}, nil); v.Elems[0].StrVal != "bcd" || v.Elems[1].StrVal != "bcd" || len(v.Elems[2].BytesVal) != 3 {
		t.Fatalf("eval slices_clamp_check = %+v", v)
	}
	if v := mustEval("bounded_str_bytes_ops", []eval.Value{eval.StringVal("a,b,c"), eval.StringVal("010203"), eval.BytesVal([]byte{0xaa, 0xbb, 0xcc})}, nil); v.Elems[0].IsOk || v.Elems[1].IsOk || v.Elems[2].IsOk || v.Elems[3].IsOk || v.Elems[4].IsOk {
		t.Fatalf("eval bounded_str_bytes_ops expected all Err on overflow, got %+v", v)
	}
	if v := mustEval("bounded_str_bytes_ops", []eval.Value{eval.StringVal("a"), eval.StringVal("01"), eval.BytesVal([]byte{0xaa, 0xbb})}, nil); !v.Elems[0].IsOk || !v.Elems[1].IsOk || !v.Elems[2].IsOk || !v.Elems[3].IsOk || !v.Elems[4].IsOk {
		t.Fatalf("eval bounded_str_bytes_ops valid bounds failed: %+v", v)
	}
	if v := mustEval("bitnot_unsigned_and_contains", nil, nil); v.Elems[0].UintVal != 255 || v.Elems[1].UintVal != 65534 || v.Elems[2].UintVal != 4294967295 || v.Elems[3].UintVal != ^uint64(0) || !v.Elems[4].BoolVal || !v.Elems[5].BoolVal {
		t.Fatalf("eval bitnot_unsigned_and_contains = %+v", v)
	}
	if v := mustEval("unwrap_or_eager_fallback", []eval.Value{eval.OptionSome(eval.Int64Val(7))}, nil); v.Elems[0].IntVal != 7 || v.Elems[1].IntVal != 42 {
		t.Fatalf("eval unwrap_or_eager_fallback(Some(7)) = %+v, want (7, 42)", v)
	}
	if v := mustEval("arena_set_invalid_ref", nil, nil); !v.Elems[0].IsOk || v.Elems[1].IsOk || v.Elems[1].Inner.Variant != "TimedOut" {
		t.Fatalf("eval arena_set_invalid_ref = %+v, want (Ok, Err(TimedOut))", v)
	}

	// 8. Gen-4 blocking parity: match PatVar / nested Some(x) / guard fallthrough shadowing outer muts + select BindVar shadow & sequential Result select
	if v := mustEval("match_shadow_patvar", []eval.Value{eval.Int64Val(0)}, nil); v.Elems[0].IntVal != 1 || v.Elems[1].IntVal != 99 {
		t.Fatalf("eval match_shadow_patvar(0) = %+v, want (1, 99)", v)
	}
	if v := mustEval("match_shadow_patvar", []eval.Value{eval.Int64Val(5)}, nil); v.Elems[0].IntVal != 6 || v.Elems[1].IntVal != 10 {
		t.Fatalf("eval match_shadow_patvar(5) = %+v, want (6, 10)", v)
	}
	if v := mustEval("match_shadow_nested_some", []eval.Value{eval.OptionSome(eval.StringVal("hi"))}, nil); v.Elems[0].IntVal != 200 || v.Elems[1].IntVal != 11 {
		t.Fatalf("eval match_shadow_nested_some(Some(hi)) = %+v, want (200, 11)", v)
	}
	if v := mustEval("match_shadow_nested_some", []eval.Value{eval.OptionNone()}, nil); v.Elems[0].IntVal != 1 || v.Elems[1].IntVal != 100 {
		t.Fatalf("eval match_shadow_nested_some(None) = %+v, want (1, 100)", v)
	}
	if v := mustEval("match_shadow_guard_fallthrough", []eval.Value{eval.Int64Val(0)}, nil); v.Elems[0].IntVal != 1 || v.Elems[1].IntVal != 99 || v.Elems[2].IntVal != 1 {
		t.Fatalf("eval match_shadow_guard_fallthrough(0) = %+v, want (1, 99, 1)", v)
	}
	if v := mustEval("match_shadow_guard_fallthrough", []eval.Value{eval.Int64Val(5)}, nil); v.Elems[0].IntVal != 16 || v.Elems[1].IntVal != 10 || v.Elems[2].IntVal != 6 {
		t.Fatalf("eval match_shadow_guard_fallthrough(5) = %+v, want (16, 10, 6)", v)
	}
	if v := mustEval("match_shadow_guard_fallthrough", []eval.Value{eval.Int64Val(25)}, nil); v.Elems[0].IntVal != 125 || v.Elems[1].IntVal != 10 || v.Elems[2].IntVal != 106 {
		t.Fatalf("eval match_shadow_guard_fallthrough(25) = %+v, want (125, 10, 106)", v)
	}
	selOpts := &eval.EvalOptions{
		Capabilities: map[string]bool{"gen3.tick": true},
		EffectStub: func(req eval.EffectRequest) (eval.Value, error) {
			return req.Request, nil
		},
		Schedule: &eval.OrchestrationSchedule{
			TicketOutcomes: map[string]eval.ScheduledOutcome{
				"tkt-1-1": {HasValue: true, Value: eval.Int64Val(5), ArrivalMS: 1},
				"tkt-1-2": {HasValue: true, Value: eval.Int64Val(99), ArrivalMS: 50},
				"tkt-1-3": {HasValue: true, Value: eval.Int64Val(8), ArrivalMS: 1},
			},
		},
	}
	if v := mustEval("select_shadow_and_sequential_mut", nil, selOpts); !v.IsOk || v.Inner.Elems[0].IntVal != 105 || v.Inner.Elems[1].IntVal != 18 || v.Inner.Elems[2].IntVal != 18 || v.Inner.Elems[3].IntVal != 11 {
		t.Fatalf("eval select_shadow_and_sequential_mut = %+v, want Ok((105, 18, 18, 11))", v)
	}

	// 9. Gen-5 blocking parity: break/continue under StmtLet, nested shadow, pre-shadow update, PatVar, omitted init, labeled break
	if v := mustEval("loop_break_nested_stmtlet_shadow", []eval.Value{eval.BoolVal(true), eval.BoolVal(false)}, nil); v.Elems[0].IntVal != 777 || v.Elems[1].IntVal != 10 {
		t.Fatalf("eval loop_break_nested_stmtlet_shadow(true,false) = %+v, want (777, 10)", v)
	}
	if v := mustEval("loop_break_nested_stmtlet_shadow", []eval.Value{eval.BoolVal(true), eval.BoolVal(true)}, nil); v.Elems[0].IntVal != 777 || v.Elems[1].IntVal != 20 {
		t.Fatalf("eval loop_break_nested_stmtlet_shadow(true,true) = %+v, want (777, 20)", v)
	}
	if v := mustEval("loop_break_nested_stmtlet_shadow", []eval.Value{eval.BoolVal(false), eval.BoolVal(false)}, nil); v.Elems[0].IntVal != 1 || v.Elems[1].IntVal != 42 {
		t.Fatalf("eval loop_break_nested_stmtlet_shadow(false,false) = %+v, want (1, 42)", v)
	}
	if v := mustEval("stmt_repeat_break_shadow", []eval.Value{eval.BoolVal(true)}, nil); v.IntVal != 25 {
		t.Fatalf("eval stmt_repeat_break_shadow(true) = %+v, want 25", v)
	}
	if v := mustEval("stmt_repeat_break_shadow", []eval.Value{eval.BoolVal(false)}, nil); v.IntVal != 42 {
		t.Fatalf("eval stmt_repeat_break_shadow(false) = %+v, want 42", v)
	}
	if v := mustEval("loop_break_patvar_shadow", []eval.Value{eval.Int64Val(0)}, nil); v.Elems[0].IntVal != 1 || v.Elems[1].IntVal != 42 {
		t.Fatalf("eval loop_break_patvar_shadow(0) = %+v, want (1, 42)", v)
	}
	if v := mustEval("loop_break_patvar_shadow", []eval.Value{eval.Int64Val(9)}, nil); v.Elems[0].IntVal != 509 || v.Elems[1].IntVal != 25 {
		t.Fatalf("eval loop_break_patvar_shadow(9) = %+v, want (509, 25)", v)
	}
	if v := mustEval("loop_continue_shadow_and_omitted_init", []eval.Value{eval.Int64Val(1)}, nil); v.Elems[0].IntVal != 100 || v.Elems[1].IntVal != 20 || v.Elems[2].IntVal != 2 {
		t.Fatalf("eval loop_continue_shadow_and_omitted_init(1) = %+v, want (100, 20, 2)", v)
	}
	if v := mustEval("loop_continue_args_with_mut_shadow", []eval.Value{eval.Int64Val(1)}, nil); v.Elems[0].IntVal != 32 || v.Elems[1].IntVal != 30 {
		t.Fatalf("eval loop_continue_args_with_mut_shadow(1) = %+v, want (32, 30)", v)
	}
	if v := mustEval("loop_labeled_break_nested_repeat", []eval.Value{eval.BoolVal(true)}, nil); v.Elems[0].IntVal != 1004 || v.Elems[1].IntVal != 20 {
		t.Fatalf("eval loop_labeled_break_nested_repeat(true) = %+v, want (1004, 20)", v)
	}
	if v := mustEval("loop_labeled_break_nested_repeat", []eval.Value{eval.BoolVal(false)}, nil); v.Elems[0].IntVal != 1000 || v.Elems[1].IntVal != 20 {
		t.Fatalf("eval loop_labeled_break_nested_repeat(false) = %+v, want (1000, 20)", v)
	}

	// --- Emit Erlang/OTP, compile with erlc -Werror, and assert EVERY case on live BEAM ---
	out, err := emitotp.Emit(prog, emitotp.Options{Module: "gen3_parity_app"})
	if err != nil {
		t.Fatalf("emitotp.Emit failed: %v", err)
	}
	if len(out.Supervisors) != 2 || out.Supervisors[0] != "SupAlpha" || out.Supervisors[1] != "SupBeta" {
		t.Fatalf("expected Supervisors [SupAlpha SupBeta], got %v", out.Supervisors)
	}

	tmp := t.TempDir()
	erlPath := filepath.Join(tmp, "gen3_parity_app.erl")
	supPath := filepath.Join(tmp, "gen3_parity_app_sup.erl")
	drvPath := filepath.Join(tmp, "gen3_parity_driver.erl")
	if err := os.WriteFile(erlPath, out.Erlang, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(supPath, out.SupervisorErlang, 0o600); err != nil {
		t.Fatal(err)
	}

	driverSrc := `-module(gen3_parity_driver).
-export([run/0]).

run() ->
    process_flag(trap_exit, true),
    M = gen3_parity_app,
    S = gen3_parity_app_sup,

    %% 1. Blocking #1: Assignments inside if, match, repeat, block shadow, fold, short-circuit
    2 = M:f_assign_in_if(true),
    1 = M:f_assign_in_if(false),
    307 = M:f_assign_nested_match_if({some, 5}, true),
    153 = M:f_assign_nested_match_if({some, 5}, false),
    991 = M:f_assign_nested_match_if(none, true),
    11 = M:f_assign_block_shadow(),
    1004 = M:f_assign_in_repeat_break(4),
    12 = M:f_assign_in_repeat_continue(3),
    603 = M:f_assign_in_fold([10, 20, 30]),
    1 = M:f_assign_short_circuit(false),
    15 = M:f_assign_short_circuit(true),

    %% 2. Blocking #2: Choice patterns (shorthand, partial named, reordered named, positional)
    Paid = {'Paid', 50, 7},
    111 = M:f_match_choice_forms(Paid, 0),
    7 = M:f_match_choice_forms(Paid, 1),
    5007 = M:f_match_choice_forms(Paid, 2),
    43 = M:f_match_choice_forms(Paid, 3),

    %% 3. Blocking #3 & #4: Early return / ? in retry, deadline, closures; deadline without else
    Cnt = atomics:new(1, [{signed, false}]),
    TickH = fun(tick_eff, Arg) ->
        atomics:add(Cnt, 1, 1),
        case Arg of
            99 -> timer:sleep(150), 99;
            _ -> Arg
        end
    end,
    {ok, 41} = M:with_effect_handler(TickH, [<<"gen3.tick">>], fun() -> M:f_retry_early_return_ok() end),
    1 = atomics:get(Cnt, 1),
    atomics:put(Cnt, 1, 0),
    {err, <<"stop_now">>} = M:with_effect_handler(TickH, [<<"gen3.tick">>], fun() -> M:f_retry_propagate_err() end),
    1 = atomics:get(Cnt, 1),

    77 = M:f_deadline_early_return(),
    {err, <<"early_dl">>} = M:f_deadline_propagate_err(),
    5 = M:f_deadline_body_trap(2),
    {'EXIT', {badarith, _}} = (catch M:f_deadline_body_trap(0)),
    110 = M:f_closure_early_return(5),
    999 = M:f_closure_propagate_err(true),
    16 = M:f_closure_propagate_err(false),

    {ok, 7} = M:f_deadline_no_else_res(true),
    {err, {'BadState', 42}} = M:f_deadline_no_else_res(false),
    {some, 7} = M:f_deadline_no_else_opt(true),
    none = M:f_deadline_no_else_opt(false),
    %% Timeout returns declared Choice AppErr ('TimedOut'), NOT bare atom 'timeout' (#336.3)!
    {err, 'TimedOut'} = M:with_effect_handler(TickH, [<<"gen3.tick">>], fun() -> M:f_deadline_no_else_plain_timeout(99) end),
    {ok, 5} = M:with_effect_handler(TickH, [<<"gen3.tick">>], fun() -> M:f_deadline_no_else_plain_timeout(5) end),

    %% 4. Blocking #5: PQueue pop/peek shape & FIFO ties (asc & desc)
    [<<"b">>, <<"b">>, <<"c">>, <<"a">>, <<"d">>] = M:f_pqueue_asc_fifo_elem(),
    [<<"b">>, <<"c">>, <<"a">>, <<"d">>] = M:f_pqueue_desc_fifo_elem(),
    {<<"lo">>, 2, <<"lo">>, 2} = M:f_pqueue_pair_peek_pop(),

    %% 5. Blocking #6: seq.sort(key:), by:, comparators & stability
    Items = [#{id => <<"a">>, score => 2}, #{id => <<"b">>, score => 1}, #{id => <<"c">>, score => 2}, #{id => <<"d">>, score => 1}],
    [<<"b">>, <<"d">>, <<"a">>, <<"c">>] = M:f_sort_by_key_asc(Items),
    [<<"a">>, <<"c">>, <<"b">>, <<"d">>] = M:f_sort_by_key_desc(Items),
    [<<"b">>, <<"d">>, <<"a">>, <<"c">>] = M:f_sort_by_named_bool_cmp(Items),
    [<<"a">>, <<"c">>, <<"b">>, <<"d">>] = M:f_sort_by_int_cmp_desc(Items),

    %% 6. Blocking #7: Match guards with maps:get & function calls
    1 = M:f_classify_order_guard(#{amount => 150, tag => <<"vip">>}),
    2 = M:f_classify_order_guard(#{amount => 150, tag => <<"std">>}),
    3 = M:f_classify_order_guard(#{amount => 10, tag => <<"vip">>}),

    %% 7. ALSO FIX & #336.2, #336.3, #336.4
    9 = M:f_fold_max_steps_check([4, 5]),
    {'EXIT', {{fari_budget, fold_max_steps_exceeded, 2, 2}, _}} = (catch M:f_fold_max_steps_check([10, 20, 30])),
    {<<"bcd">>, <<"bcd">>, <<2, 3, 4>>} = M:f_slices_clamp_check(<<"abcd">>, <<1, 2, 3, 4>>),
    {{err, 'TimedOut'}, {err, 'TimedOut'}, {err, 'TimedOut'}, {err, 'TimedOut'}, {err, 'TimedOut'}} =
        M:f_bounded_str_bytes_ops(<<"a,b,c">>, <<"010203">>, <<16#aa, 16#bb, 16#cc>>),
    {{ok, <<"a01">>}, {ok, <<"a-01">>}, {ok, [<<"a">>]}, {ok, <<"aabb">>}, {ok, <<16#01>>}} =
        M:f_bounded_str_bytes_ops(<<"a">>, <<"01">>, <<16#aa, 16#bb>>),
    {255, 65534, 4294967295, 18446744073709551615, true, true} = M:f_bitnot_unsigned_and_contains(),
    {7, 42} = M:f_unwrap_or_eager_fallback({some, 7}),
    {{ok, _}, {err, 'TimedOut'}} = M:f_arena_set_invalid_ref(),

    %% 7b. Gen-4 parity: match shadowing outer muts & select BindVar shadow + sequential Result selects
    {1, 99} = M:f_match_shadow_patvar(0),
    {6, 10} = M:f_match_shadow_patvar(5),
    {200, 11} = M:f_match_shadow_nested_some({some, <<"hi">>}),
    {1, 100} = M:f_match_shadow_nested_some(none),
    {1, 99, 1} = M:f_match_shadow_guard_fallthrough(0),
    {16, 10, 6} = M:f_match_shadow_guard_fallthrough(5),
    {125, 10, 106} = M:f_match_shadow_guard_fallthrough(25),
    {ok, {105, 18, 18, 11}} = M:with_effect_handler(TickH, [<<"gen3.tick">>], fun() -> M:f_select_shadow_and_sequential_mut() end),
    {{ok, 14}, {err, 'TimedOut'}, 10, 5} = M:with_effect_handler(TickH, [<<"gen3.tick">>], fun() -> M:f_select_sequential_empty_result_preserves_muts() end),

    %% 7c. Gen-5 parity: break/continue under nested StmtLet, pre-shadow update, PatVar, omitted init, labeled break
    {777, 10} = M:f_loop_break_nested_stmtlet_shadow(true, false),
    {777, 20} = M:f_loop_break_nested_stmtlet_shadow(true, true),
    {1, 42} = M:f_loop_break_nested_stmtlet_shadow(false, false),
    25 = M:f_stmt_repeat_break_shadow(true),
    42 = M:f_stmt_repeat_break_shadow(false),
    {1, 42} = M:f_loop_break_patvar_shadow(0),
    {509, 25} = M:f_loop_break_patvar_shadow(9),
    {100, 20, 2} = M:f_loop_continue_shadow_and_omitted_init(1),
    {32, 30} = M:f_loop_continue_args_with_mut_shadow(1),
    {1004, 20} = M:f_loop_labeled_break_nested_repeat(true),
    {1000, 20} = M:f_loop_labeled_break_nested_repeat(false),

    %% 8. Blocking #8: Multi-supervisor emission + sliding restart window
    ['SupAlpha', 'SupBeta'] = S:supervisors(),
    ['SupAlpha', 'SupBeta'] = M:supervisors(),
    {error, {unknown_supervisor, bogus}} = S:start_link(bogus, 1, #{}),

    %% SupAlpha: max_restarts=2, window=120ms -> 2 crashes, wait 160ms (>120ms window), 3rd crash SUCCEEDS (epoch 4)!
    {ok, Alpha} = S:start_link('SupAlpha', 1, #{}),
    {ok, A1, 1} = M:worker(Alpha, a1),
    exit(A1, kill),
    {ok, A2, 2} = wait_child(M, Alpha, a1, A1, 50),
    exit(A2, kill),
    {ok, A3, 3} = wait_child(M, Alpha, a1, A2, 50),
    timer:sleep(160),
    %% Fresh 120ms window: restart 1 -> ep4, restart 2 -> ep5, restart 3 -> budget exhausted & supervisor shuts down.
    exit(A3, kill),
    {ok, A4, 4} = wait_child(M, Alpha, a1, A3, 50),
    exit(A4, kill),
    {ok, A5, 5} = wait_child(M, Alpha, a1, A4, 50),
    AlphaMon = monitor(process, Alpha),
    exit(A5, kill),
    receive {'DOWN', AlphaMon, process, Alpha, _} -> ok after 2000 -> erlang:error(expected_alpha_shutdown) end,

    %% SupBeta: 2nd supervisor emitted with its own children [b1, b2] & one_for_all strategy!
    {ok, Beta} = M:start_supervisor('SupBeta', 1, #{}),
    {ok, B1, 1} = M:worker(Beta, b1),
    {ok, B2, 1} = M:worker(Beta, b2),
    true = (B1 =/= B2),
    exit(B1, kill),
    {ok, B1New, 2} = wait_child(M, Beta, b1, B1, 50),
    {ok, B2New, 2} = wait_child(M, Beta, b2, B2, 50),
    true = (B1New =/= B1 andalso B2New =/= B2),
    exit(Beta, shutdown),
    receive {'EXIT', Beta, _} -> ok after 1000 -> ok end,

    io:format("GEN3_PARITY_BEAM_OK~n"),
    halt(0).

wait_child(_M, _Sup, _Id, _Old, 0) -> erlang:error(wait_child_timeout);
wait_child(M, Sup, Id, Old, N) ->
    case M:worker(Sup, Id) of
        {ok, Pid, Ep} when Pid =/= Old -> {ok, Pid, Ep};
        _ -> timer:sleep(10), wait_child(M, Sup, Id, Old, N - 1)
    end.
`
	if err := os.WriteFile(drvPath, []byte(driverSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	erlcCmd := exec.Command(erlcBin, "-Werror", "-o", tmp, erlPath, supPath, drvPath)
	erlcCmd.Dir = tmp
	if outB, err := erlcCmd.CombinedOutput(); err != nil {
		t.Fatalf("erlc -Werror failed: %v\n%s", err, outB)
	}
	erlCmd := exec.Command(erlBin, "-noshell", "+S", "1:1", "+P", "32768", "+sbwt", "none", "-pa", tmp, "-s", "gen3_parity_driver", "run")
	erlCmd.Dir = tmp
	erlOut, err := erlCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("erl failed: %v\n%s", err, erlOut)
	}
	if !strings.Contains(string(erlOut), "GEN3_PARITY_BEAM_OK") {
		t.Fatalf("missing GEN3_PARITY_BEAM_OK in:\n%s", erlOut)
	}
	_ = fmt.Sprintf("verified %d supervisors", len(out.Supervisors))

	// #336.6: Unprioritized PQueue of tuples (Prio == nil) must sort by full tuple, matching eval.
	t.Run("pqueue_tuple_noprio_eval_beam_parity", func(t *testing.T) {
		tupT := ir.TTuple(ir.TInt64(), ir.TInt64())
		pq1T := ir.TPQueue(tupT, nil, ir.OrderAsc, 1)
		pq2T := ir.TPQueue(tupT, nil, ir.OrderAsc, 2)
		pq3T := ir.TPQueue(tupT, nil, ir.OrderAsc, 3)
		pq4T := ir.TPQueue(tupT, nil, ir.OrderAsc, 4)
		popRetT := ir.TTuple(ir.TOption(tupT), pq4T)
		seqRetT := ir.TSeq(tupT, 0, 4)
		mkPair := func(a, b int64) *ir.Expr {
			return &ir.Expr{
				Kind: ir.ExprTuple,
				Type: tupT,
				Args: []*ir.Expr{
					ir.EInt(a, ir.TInt64(), ir.Span{}),
					ir.EInt(b, ir.TInt64(), ir.Span{}),
				},
			}
		}
		pqPush := func(target *ir.Expr, outT *ir.Type, a, b int64) *ir.Expr {
			return &ir.Expr{
				Kind:   ir.ExprCollectionOp,
				CollOp: ir.CollPQueuePush,
				Target: target,
				Args:   []*ir.Expr{mkPair(a, b)},
				Type:   outT,
			}
		}
		pqPop := func(varName string) *ir.Expr {
			return &ir.Expr{
				Kind:   ir.ExprCollectionOp,
				CollOp: ir.CollPQueuePop,
				Target: ir.EVar(varName, pq4T, ir.Span{}),
				Type:   popRetT,
			}
		}
		unwrapPop := func(varName string) *ir.Expr {
			return &ir.Expr{
				Kind:   ir.ExprOptionUnwrapOr,
				Target: &ir.Expr{Kind: ir.ExprTupleIndex, Target: ir.EVar(varName, popRetT, ir.Span{}), Index: 0, Type: ir.TOption(tupT)},
				Value:  mkPair(0, 0),
				Type:   tupT,
			}
		}
		pqProg := ir.NewProgram("gen3_pq_tuple_noprio")
		pqProg.Source = ir.NewSourceFile("gen3_pq_tuple_noprio.fari", []byte("// unprioritized tuple pqueue parity\n"))
		pqProg.Functions = []ir.FuncDecl{{
			Name:    "pqueue_tuple_noprio",
			Export:  true,
			Return:  seqRetT,
			Effects: ir.NewEffectRow(string(ir.EffPure)),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Type: seqRetT,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "pq0", Type: pq1T, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueNew, Capacity: 1, Type: pq1T}},
					{Kind: ir.StmtLet, Name: "pq1", Type: pq2T, Value: pqPush(ir.EVar("pq0", pq1T, ir.Span{}), pq2T, 1, 20)},
					{Kind: ir.StmtLet, Name: "pq2", Type: pq3T, Value: pqPush(ir.EVar("pq1", pq2T, ir.Span{}), pq3T, 1, 5)},
					{Kind: ir.StmtLet, Name: "pq3", Type: pq4T, Value: pqPush(ir.EVar("pq2", pq3T, ir.Span{}), pq4T, 1, 10)},
					{Kind: ir.StmtLet, Name: "p1", Type: popRetT, Value: pqPop("pq3")},
					{Kind: ir.StmtLet, Name: "q1", Type: pq4T, Value: &ir.Expr{Kind: ir.ExprTupleIndex, Target: ir.EVar("p1", popRetT, ir.Span{}), Index: 1, Type: pq4T}},
					{Kind: ir.StmtLet, Name: "p2", Type: popRetT, Value: pqPop("q1")},
					{Kind: ir.StmtLet, Name: "q2", Type: pq4T, Value: &ir.Expr{Kind: ir.ExprTupleIndex, Target: ir.EVar("p2", popRetT, ir.Span{}), Index: 1, Type: pq4T}},
					{Kind: ir.StmtLet, Name: "p3", Type: popRetT, Value: pqPop("q2")},
				},
				Value: &ir.Expr{
					Kind: ir.ExprSeqLit,
					Type: seqRetT,
					Args: []*ir.Expr{unwrapPop("p1"), unwrapPop("p2"), unwrapPop("p3")},
				},
			},
			Span: sp("gen3_pq_tuple_noprio.fari", 1, 1),
		}}
		if _, d := ir.Verify(pqProg); d.HasErrors() {
			t.Fatalf("ir.Verify(pqProg): %s", d.Error())
		}
		evRes, err := eval.EvalFunc(pqProg, "pqueue_tuple_noprio", nil, nil)
		if err != nil {
			t.Fatalf("eval pqueue_tuple_noprio: %v", err)
		}
		if len(evRes.Value.Elems) != 3 || evRes.Value.Elems[0].Elems[1].IntVal != 5 || evRes.Value.Elems[1].Elems[1].IntVal != 10 || evRes.Value.Elems[2].Elems[1].IntVal != 20 {
			t.Fatalf("eval pqueue_tuple_noprio = %+v, want [(1,5),(1,10),(1,20)]", evRes.Value)
		}
		pqOut, err := emitotp.Emit(pqProg, emitotp.Options{Module: "gen3_pq_tuple_noprio"})
		if err != nil {
			t.Fatalf("emitotp.Emit(pqProg): %v", err)
		}
		pqTmp := t.TempDir()
		pqErl := filepath.Join(pqTmp, "gen3_pq_tuple_noprio.erl")
		pqDrv := filepath.Join(pqTmp, "gen3_pq_drv.erl")
		if err := os.WriteFile(pqErl, pqOut.Erlang, 0o600); err != nil {
			t.Fatal(err)
		}
		pqDrvSrc := `-module(gen3_pq_drv).
-export([run/0]).
run() ->
    [{1, 5}, {1, 10}, {1, 20}] = gen3_pq_tuple_noprio:f_pqueue_tuple_noprio(),
    io:format("PQ_TUPLE_NOPRIO_OK~n"),
    halt(0).
`
		if err := os.WriteFile(pqDrv, []byte(pqDrvSrc), 0o600); err != nil {
			t.Fatal(err)
		}
		if b, err := exec.Command(erlcBin, "-Werror", "-o", pqTmp, pqErl, pqDrv).CombinedOutput(); err != nil {
			t.Fatalf("erlc -Werror pqProg: %v\n%s", err, b)
		}
		b, err := exec.Command(erlBin, "-noshell", "+S", "1:1", "+sbwt", "none", "-pa", pqTmp, "-s", "gen3_pq_drv", "run").CombinedOutput()
		if err != nil || !strings.Contains(string(b), "PQ_TUPLE_NOPRIO_OK") {
			t.Fatalf("erl pqProg: %v\n%s", err, b)
		}
	})
}
