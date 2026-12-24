generator code_bounds
    kind int_range
    output Int64
    min_int 0
    max_int 16
end

property code_invariants
    forall v: Int64 from code_bounds
    invariant spec_code_ok(v)
    max_cases 8
    shrink_max_steps 2
end

scenario code_policy_boundaries
    entry spec_code_ok
    seed 42
    event at 0ms call 1
    assert ok spec_code_ok(1) == true "emits helpers and scalar match switch"
end
