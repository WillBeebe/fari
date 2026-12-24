generator hedge_bounds
    kind int_range
    output Int64
    min_int 0
    max_int 16
end

property hedge_invariants
    forall v: Int64 from hedge_bounds
    invariant spec_hedge_ok(v)
    max_cases 8
    shrink_max_steps 2
end

scenario hedge_policy_boundaries
    entry spec_hedge_ok
    seed 42
    event at 0ms call 1
    assert ok spec_hedge_ok(1) == true "hedge bounds, ruling rhs, and emission match"
end
