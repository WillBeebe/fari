generator actor_bounds
    kind int_range
    output Int64
    min_int 0
    max_int 16
end

property actor_invariants
    forall v: Int64 from actor_bounds
    invariant spec_actor_ok(v)
    max_cases 8
    shrink_max_steps 2
end

scenario actor_policy_boundaries
    entry spec_actor_ok
    seed 42
    event at 0ms call 1
    assert ok spec_actor_ok(1) == true "actor scanners, thread checks, and v1/v2 emission work identically"
end
