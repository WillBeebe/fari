generator py_bounds
    kind int_range
    output Int64
    min_int 0
    max_int 16
end

property py_invariants
    forall v: Int64 from py_bounds
    invariant spec_py_ok(v)
    max_cases 8
    shrink_max_steps 2
end

scenario py_policy_boundaries
    entry spec_py_ok
    seed 42
    event at 0ms call 1
    assert ok spec_py_ok(1) == true "py helpers, identifiers, and declarations emit cleanly"
end
