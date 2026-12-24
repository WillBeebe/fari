generator ircheck_bounds
    kind int_range
    output Int64
    min_int 0
    max_int 16
end

property ircheck_invariants
    forall v: Int64 from ircheck_bounds
    invariant spec_ircheck_ok(v)
    max_cases 8
    shrink_max_steps 2
end

scenario ircheck_policy_boundaries
    entry spec_ircheck_ok
    seed 42
    event at 0ms call 1
    assert ok spec_ircheck_ok(1) == true "provenance, stage linkage, bind/alloc/fold policies match"
    assert fold_no is_foldable_binary_candidate("binary", "Utf8", "const", "const", "int", "int", "Int64", "") == false "non-Int64 not folded"
end
