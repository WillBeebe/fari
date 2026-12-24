generator go_bounds
    kind int_range
    output Int64
    min_int 0
    max_int 16
end

property go_invariants
    forall v: Int64 from go_bounds
    invariant spec_go_ok(v)
    max_cases 8
    shrink_max_steps 2
end

scenario go_policy_boundaries
    entry spec_go_ok
    seed 42
    event at 0ms call 1
    assert ok spec_go_ok(1) == true "go lib/exec/cond/stream helpers emit cleanly"
end
