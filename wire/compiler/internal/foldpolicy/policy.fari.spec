generator fold_bounds
    kind int_range
    output Int64
    min_int 0
    max_int 100
end

property fold_invariants
    forall v: Int64 from fold_bounds
    invariant spec_fold_prop(v)
    max_cases 32
    shrink_max_steps 4
end

scenario fold_policy_boundaries
    entry spec_fold_prop
    seed 42
    event at 0ms call 10
    assert arith_ok spec_arith_ok(10, 20) == true "arith ops fold safely"
    assert text_ok spec_text_ops_ok(0) == true "string builtins match"
    assert nib_ok spec_nibble_ok(258) == true "nibble ordering preserved"
    assert set_ok spec_set_eval_ok(0) == true "set predicates match"
end
