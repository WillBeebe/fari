generator lex_bounds
    kind int_range
    output Int64
    min_int 1
    max_int 100
end

property ident_and_bound_invariants
    forall v: Int64 from lex_bounds
    invariant test_bound_prop(v)
    max_cases 32
    shrink_max_steps 4
end

scenario lex_policy_boundaries
    entry is_ident
    seed 42
    event at 0ms call "alpha_1"
    assert id_ok is_ident("alpha_1") == true "valid identifier"
    assert id_bad is_ident("Alpha_1") == false "uppercase rejected"
    assert dec_ok spec_dec_ok("18446744073709551615") == true "max uint64 ok"
    assert dec_over spec_dec_ok("18446744073709551616") == false "u64 overflow rejected"
    assert dec_zero spec_dec_ok("07") == false "leading zero rejected"
    assert lex_ok spec_lex_ok("x = <01><02>") == true "lex line succeeds"
    assert arrow_ok spec_arrow_pos_ok("abc -> def", 4) == true "finds arrow position"
    assert frame_ok spec_frame_quoted_ok("q = a <say> @prev") == false "unquoted missing glyphs rejected cleanly"
    assert mem_ok spec_mem_recalled_ok("if recalled $a $b 0.5") == true "parses memory op"
    assert serve_ok spec_serve_ok("serve /v1/check $res") == true "parses serve"
    assert cmp_ok spec_cmp_ok("expect a != b") == true "parses compare"
    assert hex_ok spec_hex64_len_ok(2) == true "formats 64-byte hex id ending in 2"
    assert cmt_ok spec_comment_pos_ok("a = \"#\" # cmt", 8) == true "strips comment outside quotes"
    assert fh_ok spec_frame_hdr_ok("r = a <say> true extra") == true "detects frame header prefix even with trailing tokens"
    assert fh_no spec_frame_hdr_ok("x = 1 + 2") == false "non-frame line rejected"
end
