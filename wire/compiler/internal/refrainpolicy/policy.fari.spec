generator refrain_bounds
    kind int_range
    output Int64
    min_int 0
    max_int 16
end

property refrain_invariants
    forall v: Int64 from refrain_bounds
    invariant spec_refrain_ok(v)
    max_cases 8
    shrink_max_steps 2
end

scenario refrain_policy_boundaries
    entry spec_refrain_ok
    seed 42
    event at 0ms call 1
    assert ok spec_refrain_ok(1) == true "if/then/else refrain termination, work bound, base case, and go termination match"
end
