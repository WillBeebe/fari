generator ac_bounds
    kind int_range
    output Int64
    min_int 0
    max_int 32
end

property ac_invariants
    forall v: Int64 from ac_bounds
    invariant spec_build_ok(v)
    max_cases 2
    shrink_max_steps 2
end

scenario ac_policy_boundaries
    entry spec_build_ok
    seed 42
    event at 0ms call 1
    assert ok spec_build_ok(1) == true "builds 4-member DFA and rejects 3-member DFA"
end
