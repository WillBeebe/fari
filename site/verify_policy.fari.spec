generator proto_kind
    kind int_range
    output Int64
    min_int 0
    max_int 1
end

property limits_well_ordered
    forall k: Int64 from proto_kind
    invariant verify_limits_positive(k)
    max_cases 4
    shrink_max_steps 2
end

scenario verify_boundaries
    entry verify_limits_positive
    seed 42
    event at 0ms call 1
    assert ok verify_boundaries_ok() == true "protocol limits and grammar error messages match Go"
end
