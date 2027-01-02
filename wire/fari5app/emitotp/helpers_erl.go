package emitotp

import "strings"

func (e *emitter) emitHelperLib(out *strings.Builder) {
	out.WriteString(`%% --- Bounded Collections, Numeric, String, JSON & Compensation Helpers ---
-compile({nowarn_unused_function, [
    fari_fold/4, fari_fold_loop/5, fari_repeat/4, fari_repeat/5, fari_repeat_state/6, fari_repeat_loop/8,
    fari_seq_get/2, fari_seq_zip/2, fari_seq_slice/7, fari_wrap_bounded/7, fari_distinct/1, fari_distinct/3,
    fari_seq_sort/2, fari_seq_sort_key/3, fari_seq_sort_cmp/3, fari_seq_sort_fn/3, fari_cmp_lt/3,
    fari_pqueue_push/2, fari_pqueue_push/3, fari_pqueue_pop/2, fari_pqueue_peek/2, fari_pqueue_sort/2,
    fari_arena_alloc/3, fari_arena_get/2, fari_arena_set/5,
    fari_scalar_at/2, fari_starts_with/2, fari_ends_with/2, fari_str_contains/2,
    fari_str_split/2, fari_str_split_chars/1, fari_str_split_bounded/8, fari_str_from_bytes/5,
    fari_str_byte_slice/7, fari_str_scalar_slice/7, fari_bytes_slice/7, fari_bytes_hex_decode/5,
    fari_int_binop/6, fari_int_neg/4, fari_int_abs/4, fari_int_shift/4, fari_fit_int/4,
    fari_pow10/1, fari_div_round/3, fari_fit_fixed/4, fari_fixed_binop/7, fari_fixed_neg/4, fari_fixed_abs/4, fari_fixed_cmp/2,
    fari_cast_int/5, fari_cast_fixed/7, fari_cast_fixed_to_int/6, fari_unit_ns/1, fari_time_scale/3, fari_time_cast/4, fari_compare/2,
    fari_byte_at/2, fari_str_trim/1, fari_is_space/1,
    fari_comp_scope/1, fari_push_comp/1, fari_run_comps/1
]}).

fari_fold(Coll, Acc, StepFn, MaxSteps) ->
    Items = case is_map(Coll) of
        true -> lists:sort(maps:to_list(Coll));
        false -> Coll
    end,
    fari_fold_loop(Items, Acc, 0, StepFn, MaxSteps).

fari_fold_loop([], Acc, _Idx, _StepFn, _MaxSteps) -> Acc;
fari_fold_loop([_ | _], _Acc, Idx, _StepFn, MaxSteps) when MaxSteps > 0, Idx >= MaxSteps ->
    erlang:error({fari_budget, fold_max_steps_exceeded, Idx, MaxSteps});
fari_fold_loop([H | T], Acc, Idx, StepFn, MaxSteps) ->
    case StepFn(H, Acc, Idx) of
        {break, FinalAcc} -> FinalAcc;
        {continue, NextAcc} -> fari_fold_loop(T, NextAcc, Idx + 1, StepFn, MaxSteps)
    end.

fari_repeat(Args, BodyFn, MaxIters, Label) ->
    fari_repeat(Args, BodyFn, MaxIters, Label, true).

fari_repeat(Args, BodyFn, MaxIters, Label, IsUnit) ->
    {Res, _} = fari_repeat_state(Args, [], fun(Inits, []) -> {fari_iter, BodyFn(Inits), Inits, []} end, MaxIters, Label, IsUnit),
    Res.

fari_repeat_state(Inits, Muts, BodyFn, MaxIters, Label, IsUnit) ->
    fari_repeat_loop(Inits, Muts, BodyFn, 0, MaxIters, Label, IsUnit, unset).

fari_repeat_loop(_Inits, Muts, _BodyFn, Iter, MaxIters, _Label, IsUnit, Last) when Iter >= MaxIters ->
    case Last of
        {val, V} -> {V, Muts};
        unset when IsUnit -> {ok, Muts};
        unset -> erlang:error({fari_bound, repeat_max_iters_exceeded})
    end;
fari_repeat_loop(Inits, Muts, BodyFn, Iter, MaxIters, Label, IsUnit, Last) ->
    try BodyFn(Inits, Muts) of
        {fari_iter, Val, NextInits, NextMuts} ->
            fari_repeat_loop(NextInits, NextMuts, BodyFn, Iter + 1, MaxIters, Label, IsUnit, {val, Val});
        {break, Val} -> {Val, Muts};
        Val ->
            fari_repeat_loop(Inits, Muts, BodyFn, Iter + 1, MaxIters, Label, IsUnit, {val, Val})
    catch
        throw:{fari_loop_break, L, Val, BreakMuts} when L =:= ''; L =:= Label ->
            {Val, BreakMuts};
        throw:{fari_loop_continue, L, NextInits, NextMuts} when L =:= ''; L =:= Label ->
            fari_repeat_loop(NextInits, NextMuts, BodyFn, Iter + 1, MaxIters, Label, IsUnit, Last)
    end.

fari_seq_get(L, Idx) when is_list(L), is_integer(Idx), Idx >= 0 ->
    case Idx < length(L) of
        true -> {some, lists:nth(Idx + 1, L)};
        false -> none
    end;
fari_seq_get(_, _) -> none.

fari_seq_zip([A | As], [B | Bs]) -> [{A, B} | fari_seq_zip(As, Bs)];
fari_seq_zip(_, _) -> [].

fari_wrap_bounded(Val, Len, MinL, MaxL, IsResult, OpBin, ErrVal) ->
    if
        MaxL > 0 andalso Len > MaxL ->
            case IsResult of
                true -> {err, ErrVal};
                false -> erlang:error({fari_bounds, OpBin, capacity_exceeded, Len, MaxL})
            end;
        Len < MinL ->
            case IsResult of
                true -> {err, ErrVal};
                false -> erlang:error({fari_bounds, OpBin, below_min, Len, MinL})
            end;
        true ->
            case IsResult of
                true -> {ok, Val};
                false -> Val
            end
    end.

fari_seq_slice(L, Start, End, MinL, MaxL, IsResult, ErrVal) when is_list(L), is_integer(Start), is_integer(End) ->
    case Start < 0 orelse End < 0 orelse Start > End of
        true ->
            case IsResult of
                true -> {err, ErrVal};
                false -> erlang:error({fari_bounds, <<"seq_slice">>, inverted_range, Start, End})
            end;
        false ->
            N = length(L),
            S = min(Start, N),
            E = min(End, N),
            Sub = case E - S of
                0 -> [];
                Span -> lists:sublist(L, S + 1, Span)
            end,
            fari_wrap_bounded(Sub, length(Sub), MinL, MaxL, IsResult, <<"seq_slice">>, ErrVal)
    end;
fari_seq_slice(_, Start, End, _MinL, _MaxL, IsResult, ErrVal) ->
    case IsResult of
        true -> {err, ErrVal};
        false -> erlang:error({fari_bounds, <<"seq_slice">>, invalid_args, Start, End})
    end.

fari_seq_sort(List, false) ->
    lists:sort(fun(A, B) -> A =< B end, List);
fari_seq_sort(List, true) ->
    lists:sort(fun(A, B) -> A >= B end, List).

fari_seq_sort_key(List, KeyFn, Desc) ->
    Indexed = [{KeyFn(El), Idx, El} || {El, Idx} <- lists:zip(List, lists:seq(1, length(List)))],
    Sorted = case Desc of
        true ->
            lists:sort(fun({KA, IA, _}, {KB, IB, _}) -> (KA > KB) orelse (KA =:= KB andalso IA =< IB) end, Indexed);
        false ->
            lists:sort(fun({KA, IA, _}, {KB, IB, _}) -> (KA < KB) orelse (KA =:= KB andalso IA =< IB) end, Indexed)
    end,
    [El || {_, _, El} <- Sorted].

fari_cmp_lt(CmpFn, A, B) ->
    case CmpFn(A, B) of
        V when is_boolean(V) -> V;
        V when is_integer(V) -> V < 0;
        Other -> erlang:error({fari_type_mismatch, seq_sort_comparator, Other})
    end.

fari_seq_sort_cmp(List, CmpFn, false) ->
    lists:sort(fun(A, B) -> not fari_cmp_lt(CmpFn, B, A) end, List);
fari_seq_sort_cmp(List, CmpFn, true) ->
    lists:sort(fun(A, B) -> not fari_cmp_lt(CmpFn, A, B) end, List).

fari_seq_sort_fn(List, Fn, Desc) when is_function(Fn, 2) ->
    fari_seq_sort_cmp(List, Fn, Desc);
fari_seq_sort_fn(List, Fn, Desc) when is_function(Fn, 1) ->
    fari_seq_sort_key(List, Fn, Desc);
fari_seq_sort_fn(_List, Fn, _Desc) ->
    erlang:error({fari_type_mismatch, seq_sort_callable, Fn}).

fari_distinct(List) ->
    fari_distinct(List, #{}, []).

fari_distinct([], _Seen, Acc) -> lists:reverse(Acc);
fari_distinct([H | T], Seen, Acc) ->
    case maps:is_key(H, Seen) of
        true -> fari_distinct(T, Seen, Acc);
        false -> fari_distinct(T, Seen#{H => true}, [H | Acc])
    end.

fari_pqueue_sort(Items, desc) ->
    lists:sort(fun({KA, SA, _, _}, {KB, SB, _, _}) ->
        (KA > KB) orelse (KA =:= KB andalso SA =< SB)
    end, Items);
fari_pqueue_sort(Items, _Order) ->
    lists:sort(fun({KA, SA, _, _}, {KB, SB, _, _}) ->
        (KA < KB) orelse (KA =:= KB andalso SA =< SB)
    end, Items).

fari_pqueue_push(#{items := Items} = PQ, Elem) ->
    Order = maps:get(order, PQ, asc),
    Seq = maps:get(next_seq, PQ, 0),
    Entry = {Elem, Seq, Elem, undefined},
    PQ#{items := fari_pqueue_sort(Items ++ [Entry], Order), next_seq => Seq + 1}.

fari_pqueue_push(#{items := Items} = PQ, Elem, Prio) ->
    Order = maps:get(order, PQ, asc),
    Seq = maps:get(next_seq, PQ, 0),
    Entry = {Prio, Seq, Elem, Prio},
    PQ#{items := fari_pqueue_sort(Items ++ [Entry], Order), has_prio => true, next_seq => Seq + 1}.

fari_pqueue_pop(#{items := []}, _WantPair) -> none;
fari_pqueue_pop(#{items := [{_K, _Seq, Elem, Prio} | T]} = PQ, WantPair) ->
    Val = case WantPair andalso maps:get(has_prio, PQ, false) of
        true -> {Elem, Prio};
        false -> Elem
    end,
    {some, {Val, PQ#{items := T}}}.

fari_pqueue_peek(#{items := []}, _WantPair) -> none;
fari_pqueue_peek(#{items := [{_K, _Seq, Elem, Prio} | _]} = PQ, WantPair) ->
    Val = case WantPair andalso maps:get(has_prio, PQ, false) of
        true -> {Elem, Prio};
        false -> Elem
    end,
    {some, Val}.

fari_arena_alloc(#{next := Next, cap := Cap, entries := Entries} = Arena, Node, ErrVal) ->
    case Cap > 0 andalso map_size(Entries) >= Cap of
        true -> {err, ErrVal};
        false ->
            Ref = {ref, Next},
            {ok, {Arena#{next := Next + 1, entries := Entries#{Next => Node}}, Ref}}
    end.

fari_arena_get(#{entries := Entries}, {ref, Id}) ->
    case maps:find(Id, Entries) of
        {ok, Node} -> {some, Node};
        error -> none
    end.

fari_arena_set(#{entries := Entries} = Arena, {ref, Id}, Node, ErrVal, IsRes) ->
    case maps:is_key(Id, Entries) of
        true ->
            Next = Arena#{entries := Entries#{Id := Node}},
            case IsRes of true -> {ok, Next}; false -> Next end;
        false ->
            case IsRes of
                true -> {err, ErrVal};
                false -> erlang:error({fari_bounds, <<"arena_set">>, invalid_ref, Id})
            end
    end.

fari_scalar_at(Bin, Idx) ->
    Scalars = unicode:characters_to_list(Bin, utf8),
    case Idx >= 0 andalso Idx < length(Scalars) of
        true -> {some, lists:nth(Idx + 1, Scalars)};
        false -> none
    end.

fari_byte_at(Bin, Idx) when Idx < byte_size(Bin) -> {some, binary:at(Bin, Idx)};
fari_byte_at(_Bin, _Idx) -> none.

%% string:trim knows only some white space, and keeps a space that has a
%% combining mark on it.
fari_str_trim(Bin) ->
    Left = lists:dropwhile(fun fari_is_space/1, unicode:characters_to_list(Bin, utf8)),
    Kept = lists:dropwhile(fun fari_is_space/1, lists:reverse(Left)),
    unicode:characters_to_binary(lists:reverse(Kept), utf8).

fari_is_space(C) ->
    (C >= 9 andalso C =< 13) orelse C =:= 16#20 orelse C =:= 16#85 orelse C =:= 16#A0 orelse
    C =:= 16#1680 orelse (C >= 16#2000 andalso C =< 16#200A) orelse C =:= 16#2028 orelse C =:= 16#2029 orelse
    C =:= 16#202F orelse C =:= 16#205F orelse C =:= 16#3000.

fari_str_contains(_Hay, <<>>) -> true;
fari_str_contains(Hay, Needle) -> binary:match(Hay, Needle) =/= nomatch.

fari_starts_with(Bin, Prefix) ->
    PLen = byte_size(Prefix),
    case Bin of
        <<Prefix:PLen/binary, _/binary>> -> true;
        _ -> false
    end.

fari_ends_with(Bin, Suffix) ->
    BLen = byte_size(Bin),
    SLen = byte_size(Suffix),
    case BLen >= SLen of
        true ->
            Skip = BLen - SLen,
            case Bin of
                <<_:Skip/binary, Suffix:SLen/binary>> -> true;
                _ -> false
            end;
        false -> false
    end.

fari_str_split(Bin, <<>>) ->
    fari_str_split_chars(unicode:characters_to_list(Bin, utf8));
fari_str_split(Bin, Sep) ->
    binary:split(Bin, Sep, [global]).

fari_str_split_chars([]) -> [];
fari_str_split_chars([C | Rest]) ->
    [unicode:characters_to_binary([C], utf8) | fari_str_split_chars(Rest)].

fari_str_split_bounded(Bin, Sep, MinParts, MaxParts, ElemMin, ElemMax, IsResult, ErrVal) ->
    Parts = fari_str_split(Bin, Sep),
    N = length(Parts),
    ElemsOK = lists:all(fun(P) ->
        PL = byte_size(P),
        PL >= ElemMin andalso (ElemMax =:= 0 orelse PL =< ElemMax)
    end, Parts),
    BoundsOK = N >= MinParts andalso (MaxParts =:= 0 orelse N =< MaxParts) andalso ElemsOK,
    case BoundsOK of
        true ->
            case IsResult of true -> {ok, Parts}; false -> Parts end;
        false ->
            case IsResult of
                true -> {err, ErrVal};
                false -> erlang:error({fari_bounds, <<"split">>, bounds_violation, N, MaxParts})
            end
    end.

fari_str_from_bytes(Bin, MinL, MaxL, IsResult, ErrVal) ->
    case unicode:characters_to_binary(Bin, utf8, utf8) of
        Res when is_binary(Res) ->
            fari_wrap_bounded(Res, byte_size(Res), MinL, MaxL, IsResult, <<"from_bytes">>, ErrVal);
        _ ->
            case IsResult of
                true -> {err, ErrVal};
                false -> erlang:error({fari_invalid_utf8, <<"from_bytes">>})
            end
    end.

fari_str_byte_slice(Bin, Start, End, MinL, MaxL, IsResult, ErrVal) ->
    case Start < 0 orelse End < 0 orelse Start > End of
        true ->
            case IsResult of
                true -> {err, ErrVal};
                false -> erlang:error({fari_bounds, <<"byte_slice">>, inverted_range, Start, End})
            end;
        false ->
            Len = byte_size(Bin),
            S = min(Start, Len),
            E = min(End, Len),
            Sub = binary:part(Bin, S, E - S),
            case unicode:characters_to_binary(Sub, utf8, utf8) of
                Res when is_binary(Res) ->
                    fari_wrap_bounded(Res, byte_size(Res), MinL, MaxL, IsResult, <<"byte_slice">>, ErrVal);
                _ ->
                    case IsResult of
                        true -> {err, ErrVal};
                        false -> erlang:error({fari_invalid_utf8, <<"byte_slice">>})
                    end
            end
    end.

fari_str_scalar_slice(Bin, Start, End, MinL, MaxL, IsResult, ErrVal) ->
    case Start < 0 orelse End < 0 orelse Start > End of
        true ->
            case IsResult of
                true -> {err, ErrVal};
                false -> erlang:error({fari_bounds, <<"scalar_slice">>, inverted_range, Start, End})
            end;
        false ->
            Scalars = unicode:characters_to_list(Bin, utf8),
            Len = length(Scalars),
            S = min(Start, Len),
            E = min(End, Len),
            Sub = case E - S of
                0 -> <<>>;
                Span -> unicode:characters_to_binary(lists:sublist(Scalars, S + 1, Span), utf8)
            end,
            fari_wrap_bounded(Sub, byte_size(Sub), MinL, MaxL, IsResult, <<"scalar_slice">>, ErrVal)
    end.

fari_bytes_slice(Bin, Start, End, MinL, MaxL, IsResult, ErrVal) ->
    case Start < 0 orelse End < 0 orelse Start > End of
        true ->
            case IsResult of
                true -> {err, ErrVal};
                false -> erlang:error({fari_bounds, <<"bytes_slice">>, inverted_range, Start, End})
            end;
        false ->
            Len = byte_size(Bin),
            S = min(Start, Len),
            E = min(End, Len),
            Sub = binary:part(Bin, S, E - S),
            fari_wrap_bounded(Sub, byte_size(Sub), MinL, MaxL, IsResult, <<"bytes_slice">>, ErrVal)
    end.

fari_bytes_hex_decode(Str, MinL, MaxL, IsResult, ErrVal) ->
    try binary:decode_hex(Str) of
        Dec ->
            fari_wrap_bounded(Dec, byte_size(Dec), MinL, MaxL, IsResult, <<"hex_decode">>, ErrVal)
    catch _:_ ->
        case IsResult of
            true -> {err, ErrVal};
            false -> erlang:error({fari_invalid_input, <<"hex_decode">>})
        end
    end.

fari_fit_int(Val, MinV, _MaxV, saturating) when Val < MinV -> MinV;
fari_fit_int(Val, _MinV, MaxV, saturating) when Val > MaxV -> MaxV;
fari_fit_int(Val, MinV, MaxV, _Pol) when Val < MinV; Val > MaxV ->
    erlang:error({fari_overflow, Val, MinV, MaxV});
fari_fit_int(Val, _MinV, _MaxV, _Pol) -> Val.

fari_int_neg(MinV, MaxV, Pol, V) ->
    fari_fit_int(-V, MinV, MaxV, Pol).

fari_int_abs(MinV, MaxV, Pol, V) ->
    fari_fit_int(abs(V), MinV, MaxV, Pol).

fari_int_binop('div', _MinV, _MaxV, _Pol, _L, 0) -> erlang:error(badarith);
fari_int_binop('rem', _MinV, _MaxV, _Pol, _L, 0) -> erlang:error(badarith);
fari_int_binop(add, MinV, MaxV, Pol, L, R) -> fari_fit_int(L + R, MinV, MaxV, Pol);
fari_int_binop(sub, MinV, MaxV, Pol, L, R) -> fari_fit_int(L - R, MinV, MaxV, Pol);
fari_int_binop(mul, MinV, MaxV, Pol, L, R) -> fari_fit_int(L * R, MinV, MaxV, Pol);
fari_int_binop('div', MinV, MaxV, Pol, L, R) -> fari_fit_int(L div R, MinV, MaxV, Pol);
fari_int_binop('rem', MinV, MaxV, Pol, L, R) -> fari_fit_int(L rem R, MinV, MaxV, Pol).

fari_int_shift(Op, Bits, Signed, {V, Sh}) ->
    case Sh >= 0 andalso Sh < Bits of
        false -> erlang:error({fari_shift_bounds, Sh, Bits});
        true ->
            Mask = (1 bsl Bits) - 1,
            case Op of
                'bsl' ->
                    Raw = (V bsl Sh) band Mask,
                    case Signed andalso (Raw bsl 1) > Mask of
                        true -> Raw - (Mask + 1);
                        false -> Raw
                    end;
                'bsr' ->
                    case Signed of
                        true -> V bsr Sh;
                        false -> (V band Mask) bsr Sh
                    end
            end
    end.

fari_pow10(0) -> 1;
fari_pow10(N) when N > 0, (N band 1) =:= 0 ->
    H = fari_pow10(N bsr 1),
    H * H;
fari_pow10(N) when N > 0 ->
    10 * fari_pow10(N - 1).

fari_div_round(_Num, 0, _Mode) -> erlang:error(badarith);
fari_div_round(Num, Den, Mode) ->
    {N, D} = case Den < 0 of true -> {-Num, -Den}; false -> {Num, Den} end,
    Q = N div D,
    R = N rem D,
    case R of
        0 -> Q;
        _ ->
            Abs2R = abs(R) * 2,
            Neg = N < 0,
            Inc = case Mode of
                trunc -> false;
                floor -> if Neg -> true; true -> false end;
                ceil -> if not Neg -> true; true -> false end;
                half_up -> Abs2R >= D;
                _ -> Abs2R > D orelse (Abs2R =:= D andalso (abs(Q) rem 2) =:= 1)
            end,
            case {Inc, Neg} of
                {true, true} -> Q - 1;
                {true, false} -> Q + 1;
                {false, _} -> Q
            end
    end.

fari_fit_fixed(Val, Scale, 0, Pol) ->
    {fixed, fari_fit_int(Val, -9223372036854775808, 9223372036854775807, Pol), Scale};
fari_fit_fixed(Val, Scale, Prec, Pol) ->
    Lim = fari_pow10(Prec) - 1,
    MinV = max(-9223372036854775808, -Lim),
    MaxV = min(9223372036854775807, Lim),
    {fixed, fari_fit_int(Val, MinV, MaxV, Pol), Scale}.

fari_fixed_neg(Prec, Pol, {fixed, V, S}, _Unused) ->
    fari_fit_fixed(-V, S, Prec, Pol).

fari_fixed_abs(Prec, Pol, {fixed, V, S}, _Unused) ->
    fari_fit_fixed(abs(V), S, Prec, Pol).

fari_fixed_binop(Op, Scale, Prec, Rnd, Pol, {fixed, L, SL}, {fixed, R, SR}) ->
    S = max(Scale, max(SL, SR)),
    L1 = L * fari_pow10(S - SL),
    R1 = R * fari_pow10(S - SR),
    PowS = fari_pow10(S),
    Val = case Op of
        add -> L1 + R1;
        sub -> L1 - R1;
        mul -> fari_div_round(L1 * R1, PowS, Rnd);
        'div' -> fari_div_round(L1 * PowS, R1, Rnd);
        'rem' ->
            case R1 of 0 -> erlang:error(badarith); _ -> L1 rem R1 end
    end,
    fari_fit_fixed(Val, S, Prec, Pol).

fari_fixed_cmp({fixed, L, SL}, {fixed, R, SR}) ->
    S = max(SL, SR),
    L1 = L * fari_pow10(S - SL),
    R1 = R * fari_pow10(S - SR),
    if L1 < R1 -> -1; L1 > R1 -> 1; true -> 0 end.

fari_cast_int(V, MinV, MaxV, WrapResult, ErrTag) ->
    case V >= MinV andalso V =< MaxV of
        true ->
            case WrapResult of true -> {ok, V}; false -> V end;
        false ->
            case WrapResult of true -> {err, ErrTag}; false -> erlang:error({fari_cast_overflow, V, MinV, MaxV}) end
    end.

fari_cast_fixed({fixed, Raw, S0}, Scale, Prec, Rnd, Pol, WrapResult, ErrVal) ->
    Scaled = if
        Scale >= S0 -> Raw * fari_pow10(Scale - S0);
        true -> fari_div_round(Raw, fari_pow10(S0 - Scale), Rnd)
    end,
    try fari_fit_fixed(Scaled, Scale, Prec, Pol) of
        Fit -> case WrapResult of true -> {ok, Fit}; false -> Fit end
    catch error:{fari_overflow, _, _, _} when WrapResult ->
        {err, ErrVal}
    end;
fari_cast_fixed(V, Scale, Prec, _Rnd, Pol, WrapResult, ErrVal) when is_integer(V) ->
    Scaled = V * fari_pow10(Scale),
    try fari_fit_fixed(Scaled, Scale, Prec, Pol) of
        Fit -> case WrapResult of true -> {ok, Fit}; false -> Fit end
    catch error:{fari_overflow, _, _, _} when WrapResult ->
        {err, ErrVal}
    end.

fari_cast_fixed_to_int({fixed, Raw, S0}, MinV, MaxV, Rnd, WrapResult, ErrTag) ->
    IntV = fari_div_round(Raw, fari_pow10(S0), Rnd),
    fari_cast_int(IntV, MinV, MaxV, WrapResult, ErrTag);
fari_cast_fixed_to_int(V, MinV, MaxV, _Rnd, WrapResult, ErrTag) when is_integer(V) ->
    fari_cast_int(V, MinV, MaxV, WrapResult, ErrTag).

fari_unit_ns(ns) -> 1;
fari_unit_ns(us) -> 1000;
fari_unit_ns(ms) -> 1000000;
fari_unit_ns(s) -> 1000000000;
fari_unit_ns(U) -> erlang:error({fari_invalid_time_unit, U}).

fari_time_scale(V, Unit, Unit) -> V;
fari_time_scale(V, From, To) ->
    FNs = fari_unit_ns(From),
    TNs = fari_unit_ns(To),
    if
        FNs >= TNs -> fari_fit_int(V * (FNs div TNs), -9223372036854775808, 9223372036854775807, checked);
        true -> V div (TNs div FNs)
    end.

fari_time_cast(V, From, To, ErrVal) ->
    try fari_time_scale(V, From, To) of
        Scaled -> {ok, Scaled}
    catch error:{fari_overflow, _, _, _} -> {err, ErrVal}
    end.

fari_compare(A, B) when A < B -> -1;
fari_compare(A, B) when A > B -> 1;
fari_compare(_, _) -> 0.

fari_comp_scope(BodyFn) ->
    Prev = case get(fari_comp_stack) of
        L when is_list(L) -> L;
        _ -> []
    end,
    put(fari_comp_stack, [[] | Prev]),
    try
        Res = BodyFn(),
        [Top | _] = get(fari_comp_stack),
        put(fari_comp_stack, Prev),
        case Res of
            {err, _} ->
                fari_run_comps(Top),
                Res;
            _ ->
                Res
        end
    catch
        throw:{fari_return, RetVal} ->
            put(fari_comp_stack, Prev),
            throw({fari_return, RetVal});
        throw:{fari_propagate, PropErr} ->
            CurProp = case get(fari_comp_stack) of [TP | _] -> TP; _ -> [] end,
            put(fari_comp_stack, Prev),
            fari_run_comps(CurProp),
            throw({fari_propagate, PropErr});
        throw:{fari_loop_break, _, _, _} = Brk ->
            put(fari_comp_stack, Prev),
            throw(Brk);
        throw:{fari_loop_continue, _, _, _} = Cont ->
            put(fari_comp_stack, Prev),
            throw(Cont);
        C:R:S ->
            Cur = case get(fari_comp_stack) of [T | _] -> T; _ -> [] end,
            put(fari_comp_stack, Prev),
            fari_run_comps(Cur),
            erlang:raise(C, R, S)
    end.

fari_push_comp(CompFn) when is_function(CompFn, 0) ->
    case get(fari_comp_stack) of
        [Top | Rest] ->
            put(fari_comp_stack, [[CompFn | Top] | Rest]);
        _ ->
            put(fari_comp_stack, [[CompFn]])
    end,
    ok.

fari_run_comps([]) -> ok;
fari_run_comps([Fn | Rest]) ->
    (try Fn() catch _:_ -> ok end),
    fari_run_comps(Rest).
`)
	e.emitJsonHelperLib(out)
}
