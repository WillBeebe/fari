package emitotp

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// jsonTypeSpec emits a canonical Erlang JSON schema term matching eval/json_ops.go
// and fails closed at compile time for unsupported or recursive types.
func (e *emitter) jsonTypeSpec(t *ir.Type, sp ir.Span, forDecode bool, seen map[string]bool) string {
	if t == nil {
		return e.fail(sp, "unresolved type in JSON operation on erlang_otp")
	}
	switch t.Kind {
	case ir.TypeUnit:
		return "unit"
	case ir.TypeBool:
		return "bool"
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64, ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		minV, maxV, _ := intRangeForType(t)
		return fmt.Sprintf("{int, %s, %s}", minV, maxV)
	case ir.TypeTimestamp:
		return fmt.Sprintf("{timestamp, %s}", otpBinary(string(t.Unit)))
	case ir.TypeDuration:
		return fmt.Sprintf("{duration, %s}", otpBinary(string(t.Unit)))
	case ir.TypeFixed:
		rm := string(t.Rounding)
		if rm == "" {
			rm = string(ir.RoundHalfEven)
		}
		return fmt.Sprintf("{fixed, %d, %d, %s}", t.Scale, t.Precision, otpAtom(rm))
	case ir.TypeUtf8:
		return fmt.Sprintf("{utf8, %d, %d}", t.Min, t.Max)
	case ir.TypeBytes:
		return fmt.Sprintf("{bytes, %d, %d}", t.Min, t.Max)
	case ir.TypeJsonValue:
		return fmt.Sprintf("{json_value, %d, %d}", t.MaxDepth, t.Max)
	case ir.TypeJsonPresence:
		return fmt.Sprintf("{presence, %s}", e.jsonTypeSpec(t.Elem, sp, forDecode, seen))
	case ir.TypeOption:
		return fmt.Sprintf("{option, %s}", e.jsonTypeSpec(t.Elem, sp, forDecode, seen))
	case ir.TypeResult:
		return fmt.Sprintf("{result, %s, %s}", e.jsonTypeSpec(t.Elem, sp, forDecode, seen), e.jsonTypeSpec(t.Err, sp, forDecode, seen))
	case ir.TypeSeq:
		return fmt.Sprintf("{seq, %s, %d, %d}", e.jsonTypeSpec(t.Elem, sp, forDecode, seen), t.Min, t.Max)
	case ir.TypeSet, ir.TypeQueue:
		if forDecode {
			return e.fail(sp, "unsupported target type %s in json_decode on erlang_otp", t.Kind)
		}
		return fmt.Sprintf("{seq, %s, 0, %d}", e.jsonTypeSpec(t.Elem, sp, false, seen), t.Max)
	case ir.TypeRef:
		if forDecode {
			return e.fail(sp, "unsupported target type %s in json_decode on erlang_otp", t.Kind)
		}
		return "ref"
	case ir.TypeMap:
		return fmt.Sprintf("{map, %s, %s, %d}", e.jsonTypeSpec(t.Key, sp, forDecode, seen), e.jsonTypeSpec(t.Elem, sp, forDecode, seen), t.Max)
	case ir.TypeTuple:
		parts := make([]string, len(t.Elems))
		for i, el := range t.Elems {
			parts[i] = e.jsonTypeSpec(el, sp, forDecode, seen)
		}
		return "{tuple, [" + strings.Join(parts, ", ") + "]}"
	case ir.TypeRecord:
		parts := make([]string, len(t.Fields))
		for i, f := range t.Fields {
			jKey := f.JsonName
			if jKey == "" {
				jKey = f.Name
			}
			parts[i] = fmt.Sprintf("{%s, %s, %s, %t}", otpAtom(f.Name), otpBinary(jKey), e.jsonTypeSpec(f.Type, sp, forDecode, seen), f.OmitIfMissing)
		}
		if t.JSONClosed && forDecode {
			return "{closed_record, [" + strings.Join(parts, ", ") + "]}"
		}
		return "{record, [" + strings.Join(parts, ", ") + "]}"
	case ir.TypeChoice:
		vParts := make([]string, len(t.Variants))
		for i, vr := range t.Variants {
			fParts := make([]string, len(vr.Fields))
			for j, f := range vr.Fields {
				jKey := f.JsonName
				if jKey == "" {
					jKey = f.Name
				}
				if jKey == "variant" {
					return e.fail(sp, "choice variant %s field %q collides with JSON discriminator \"variant\"", vr.Name, f.Name)
				}
				fParts[j] = fmt.Sprintf("{%s, %s, %s, %t}", otpAtom(f.Name), otpBinary(jKey), e.jsonTypeSpec(f.Type, sp, forDecode, seen), f.OmitIfMissing)
			}
			vParts[i] = fmt.Sprintf("{%s, %s, [%s]}", otpAtom(vr.Name), otpBinary(vr.Name), strings.Join(fParts, ", "))
		}
		if t.JSONString {
			for i, vr := range t.Variants {
				vParts[i] = fmt.Sprintf("{%s, %s}", otpAtom(vr.Name), otpBinary(vr.Name))
			}
			return "{names, [" + strings.Join(vParts, ", ") + "]}"
		}
		return "{choice, [" + strings.Join(vParts, ", ") + "]}"
	case ir.TypeNamed:
		if seen[t.Name] {
			return e.fail(sp, "recursive named type %q unsupported in JSON operation on erlang_otp", t.Name)
		}
		body, ok := e.types[t.Name]
		if !ok || body == nil {
			return e.fail(sp, "unresolved named type %q in JSON operation on erlang_otp", t.Name)
		}
		seen[t.Name] = true
		defer delete(seen, t.Name)
		return e.jsonTypeSpec(body, sp, forDecode, seen)
	default:
		op := "json_encode"
		if forDecode {
			op = "json_decode"
		}
		return e.fail(sp, "unsupported type %s in %s on erlang_otp", t.Kind, op)
	}
}

func (e *emitter) emitJsonHelperLib(out *strings.Builder) {
	out.WriteString(`%% --- Canonical Application-Language JSON Codec (eval/json_ops.go parity) ---
-compile({nowarn_unused_function, [
    fari_format_fixed/2, fari_parse_fixed_bin/4, fari_split_exp/1, fari_split_exp/2,
    fari_is_digits/1, fari_is_digits_loop/1, fari_hex_digit_lower/1, fari_json_escape_string/1, fari_json_escape_chars/1,
    fari_trim_json_ws/1, fari_json_validate_dec_bin/1, fari_json_map_key_bin/2, fari_json_nullify_missing/1,
    fari_json_encode_canonical/1, fari_json_encode_list/1, fari_json_encode_kv_list/1,
    fari_json_parse_strict/1, fari_validate_json_value/5,
    fari_to_json_term/1, fari_to_json_term/2, fari_to_json_choice/2,
    fari_json_encode/3, fari_json_encode/4,
    fari_json_decode/2, fari_json_decode/3, fari_json_decode_value/3,
    fari_json_decode_typed/2, fari_json_decode_choice/2,
    fari_unwrap_json/1, fari_json_presence/3, fari_json_get/4
]}).

fari_format_fixed(V, 0) when is_integer(V) ->
    integer_to_binary(V);
fari_format_fixed(V, Scale) when is_integer(V), is_integer(Scale), Scale > 0 ->
    Sign = case V < 0 of true -> <<"-">>; false -> <<>> end,
    AbsV = abs(V),
    Pow = fari_pow10(Scale),
    Whole = AbsV div Pow,
    Frac = AbsV rem Pow,
    FracBin = integer_to_binary(Frac),
    PadLen = Scale - byte_size(FracBin),
    Pad = case PadLen > 0 of true -> binary:copy(<<"0">>, PadLen); false -> <<>> end,
    <<Sign/binary, (integer_to_binary(Whole))/binary, ".", Pad/binary, FracBin/binary>>.

fari_is_digits(<<>>) -> false;
fari_is_digits(Bin) ->
    fari_is_digits_loop(Bin).

fari_is_digits_loop(<<>>) -> true;
fari_is_digits_loop(<<C, Rest/binary>>) when C >= $0, C =< $9 ->
    fari_is_digits_loop(Rest);
fari_is_digits_loop(_) -> false.

fari_split_exp(Bin) ->
    fari_split_exp(Bin, 0).

fari_split_exp(Bin, Pos) when Pos >= byte_size(Bin) ->
    {Bin, 0};
fari_split_exp(Bin, Pos) ->
    case binary:at(Bin, Pos) of
        C when C =:= $e; C =:= $E ->
            Mant = binary:part(Bin, 0, Pos),
            ExpBin = binary:part(Bin, Pos + 1, byte_size(Bin) - Pos - 1),
            {ExpSign, ExpDigits} = case ExpBin of
                <<$+, R/binary>> -> {1, R};
                <<$-, R/binary>> -> {-1, R};
                R -> {1, R}
            end,
            case fari_is_digits(ExpDigits) of
                true ->
                    ExpVal = ExpSign * binary_to_integer(ExpDigits),
                    case ExpVal >= -1000 andalso ExpVal =< 1000 of
                        true -> {Mant, ExpVal};
                        false -> erlang:error(fixed_exp_out_of_range)
                    end;
                false -> erlang:error(invalid_decimal)
            end;
        _ ->
            fari_split_exp(Bin, Pos + 1)
    end.

fari_parse_fixed_bin(Bin, Scale, Prec, Rnd) when is_binary(Bin), byte_size(Bin) =< 4096 ->
    {Neg, Body} = case Bin of
        <<$-, R/binary>> -> {true, R};
        R -> {false, R}
    end,
    {Mant, ExpVal} = fari_split_exp(Body),
    {IntPart, FracPart} = case binary:split(Mant, <<".">>, [global]) of
        [I] ->
            case fari_is_digits(I) of
                true -> {I, <<>>};
                false -> erlang:error(invalid_decimal)
            end;
        [I, F] ->
            case fari_is_digits(I) andalso fari_is_digits(F) of
                true -> {I, F};
                false -> erlang:error(invalid_decimal)
            end;
        _ ->
            erlang:error(invalid_decimal)
    end,
    Digits = binary_to_integer(<<IntPart/binary, FracPart/binary>>),
    Num0 = case Neg of true -> -Digits; false -> Digits end,
    Exp10 = ExpVal - byte_size(FracPart) + Scale,
    Q = if
        Num0 =:= 0 -> 0;
        Exp10 >= 0 ->
            case Exp10 =< 1000 of
                true -> Num0 * fari_pow10(Exp10);
                false -> erlang:error(fixed_overflow)
            end;
        %% For Exp10 < 0, |Num0| * 10^Exp10 < 10^(byte_size(IntPart) + ExpVal + Scale).
        %% When that upper-bound exponent is >= 0, -Exp10 <= byte_size(IntPart) + byte_size(FracPart) <= 4096.
        %% When it is < 0, 0 < |val| < 0.1 < 0.5, so the sub-0.5 rounding shortcut is exact.
        byte_size(IntPart) + ExpVal + Scale >= 0 ->
            fari_div_round(Num0, fari_pow10(-Exp10), Rnd);
        true ->
            case {Rnd, Num0 < 0} of
                {floor, true} -> -1;
                {ceil, false} -> 1;
                _ -> 0
            end
    end,
    fari_fit_fixed(Q, Scale, Prec, checked);
fari_parse_fixed_bin(_, _, _, _) ->
    erlang:error(invalid_decimal).

fari_hex_digit_lower(N) when N < 10 -> $0 + N;
fari_hex_digit_lower(N) -> $a + (N - 10).

fari_json_escape_string(Bin) when is_binary(Bin) ->
    case unicode:characters_to_binary(Bin, utf8, utf8) of
        Bin -> [<<$">>, fari_json_escape_chars(Bin), <<$">>];
        _ -> erlang:error(invalid_utf8)
    end.

fari_json_escape_chars(<<>>) -> [];
fari_json_escape_chars(<<$", Rest/binary>>) -> [<<"\\\"">> | fari_json_escape_chars(Rest)];
fari_json_escape_chars(<<$\\, Rest/binary>>) -> [<<"\\\\">> | fari_json_escape_chars(Rest)];
fari_json_escape_chars(<<$\n, Rest/binary>>) -> [<<"\\n">> | fari_json_escape_chars(Rest)];
fari_json_escape_chars(<<$\r, Rest/binary>>) -> [<<"\\r">> | fari_json_escape_chars(Rest)];
fari_json_escape_chars(<<$\t, Rest/binary>>) -> [<<"\\t">> | fari_json_escape_chars(Rest)];
fari_json_escape_chars(<<C, Rest/binary>>) when C < 32 ->
    Hi = fari_hex_digit_lower(C bsr 4),
    Lo = fari_hex_digit_lower(C band 15),
    [<<"\\u00", Hi, Lo>> | fari_json_escape_chars(Rest)];
fari_json_escape_chars(<<16#2028/utf8, Rest/binary>>) ->
    [<<"\\u2028">> | fari_json_escape_chars(Rest)];
fari_json_escape_chars(<<16#2029/utf8, Rest/binary>>) ->
    [<<"\\u2029">> | fari_json_escape_chars(Rest)];
fari_json_escape_chars(<<C/utf8, Rest/binary>>) ->
    [<<C/utf8>> | fari_json_escape_chars(Rest)].

fari_trim_json_ws(<<C, Rest/binary>>) when C =:= 32; C =:= 9; C =:= 10; C =:= 13 ->
    fari_trim_json_ws(Rest);
fari_trim_json_ws(Rest) -> Rest.

fari_json_validate_dec_bin(B) when is_binary(B) ->
    try
        case json:decode(B) of
            N when is_number(N) ->
                _ = float(N),
                ok;
            _ -> erlang:error(invalid_json_number)
        end
    catch _:_ ->
        erlang:error(invalid_json_number)
    end.

fari_json_map_key_bin(ok, unit) -> <<"()">>;
fari_json_map_key_bin(K, {bytes, _, _}) when is_binary(K) ->
    <<"0x", (binary:encode_hex(K, lowercase))/binary>>;
fari_json_map_key_bin({fixed, V, _}, {fixed, Scale, _, _}) when is_integer(V) ->
    fari_format_fixed(V, Scale);
fari_json_map_key_bin(K, {timestamp, UnitBin}) when is_integer(K) ->
    <<"Timestamp(", (integer_to_binary(K))/binary, UnitBin/binary, ")">>;
fari_json_map_key_bin(K, {duration, UnitBin}) when is_integer(K) ->
    <<"Duration(", (integer_to_binary(K))/binary, UnitBin/binary, ")">>;
fari_json_map_key_bin(K, _) when is_binary(K) -> K;
fari_json_map_key_bin(K, _) when is_atom(K) -> atom_to_binary(K, utf8);
fari_json_map_key_bin(K, _) when is_integer(K) -> integer_to_binary(K);
fari_json_map_key_bin({fixed, V, S}, _) when is_integer(V), is_integer(S) -> fari_format_fixed(V, S);
fari_json_map_key_bin(K, _) -> iolist_to_binary(io_lib:format("~p", [K])).

fari_json_nullify_missing(missing) -> null;
fari_json_nullify_missing(V) -> V.

fari_json_encode_canonical(null) -> <<"null">>;
fari_json_encode_canonical(missing) -> <<"null">>;
fari_json_encode_canonical(true) -> <<"true">>;
fari_json_encode_canonical(false) -> <<"false">>;
fari_json_encode_canonical(V) when is_integer(V) -> integer_to_binary(V);
fari_json_encode_canonical({fari_json_dec, RawBin}) when is_binary(RawBin) ->
    ok = fari_json_validate_dec_bin(RawBin),
    RawBin;
fari_json_encode_canonical(B) when is_binary(B) ->
    iolist_to_binary(fari_json_escape_string(B));
fari_json_encode_canonical(L) when is_list(L) ->
    iolist_to_binary([<<"[">>, fari_json_encode_list(L), <<"]">>]);
fari_json_encode_canonical(M) when is_map(M) ->
    Sorted = lists:sort(fun({K1, _}, {K2, _}) -> K1 =< K2 end, maps:to_list(M)),
    iolist_to_binary([<<"{">>, fari_json_encode_kv_list(Sorted), <<"}">>]);
fari_json_encode_canonical(_) ->
    erlang:error({fari_json_error, unsupported_value}).

fari_json_encode_list([]) -> [];
fari_json_encode_list([H]) -> [fari_json_encode_canonical(H)];
fari_json_encode_list([H | T]) -> [fari_json_encode_canonical(H), <<",">> | fari_json_encode_list(T)].

fari_json_encode_kv_list([]) -> [];
fari_json_encode_kv_list([{K, V}]) ->
    [fari_json_escape_string(K), <<":">>, fari_json_encode_canonical(V)];
fari_json_encode_kv_list([{K, V} | T]) ->
    [fari_json_escape_string(K), <<":">>, fari_json_encode_canonical(V), <<",">> | fari_json_encode_kv_list(T)].

fari_json_parse_strict(Bin) when is_binary(Bin) ->
    case unicode:characters_to_binary(Bin, utf8, utf8) of
        Bin -> ok;
        _ -> erlang:error(invalid_utf8)
    end,
    Dec = #{
        integer => fun(B) -> binary_to_integer(B) end,
        float => fun(B) -> {fari_json_dec, B} end,
        object_start => fun(_) -> {#{}, []} end,
        object_push => fun(K, V, {Seen, Pairs}) ->
            case maps:is_key(K, Seen) of
                true -> erlang:error({duplicate_key, K});
                false -> {Seen#{K => true}, [{K, V} | Pairs]}
            end
        end,
        object_finish => fun({_, Pairs}, Acc) -> {maps:from_list(Pairs), Acc} end
    },
    case json:decode(Bin, ok, Dec) of
        {Decoded, _, Rest} ->
            case fari_trim_json_ws(Rest) of
                <<>> -> Decoded;
                _ -> erlang:error(trailing_json)
            end;
        _ -> erlang:error(trailing_json)
    end;
fari_json_parse_strict(_) ->
    erlang:error(invalid_json_input).

fari_validate_json_value(Val, Depth, MaxDepth, Nodes, MaxNodes) ->
    case MaxDepth > 0 andalso Depth > MaxDepth of
        true -> erlang:error(json_max_depth);
        false -> ok
    end,
    Nodes1 = Nodes + 1,
    case MaxNodes > 0 andalso Nodes1 > MaxNodes of
        true -> erlang:error(json_max_nodes);
        false -> ok
    end,
    case Val of
        null -> Nodes1;
        V when is_boolean(V) -> Nodes1;
        V when is_integer(V) ->
            try _ = float(V), Nodes1 catch error:badarg -> erlang:error(invalid_json_number) end;
        {fari_json_dec, B} when is_binary(B) ->
            ok = fari_json_validate_dec_bin(B),
            Nodes1;
        B when is_binary(B) ->
            case unicode:characters_to_binary(B, utf8, utf8) of
                B -> Nodes1;
                _ -> erlang:error(invalid_utf8)
            end;
        L when is_list(L) ->
            lists:foldl(fun(El, NAcc) ->
                fari_validate_json_value(El, Depth + 1, MaxDepth, NAcc, MaxNodes)
            end, Nodes1, L);
        M when is_map(M) ->
            maps:fold(fun(K, V, NAcc) ->
                case is_binary(K) andalso unicode:characters_to_binary(K, utf8, utf8) =:= K of
                    true -> fari_validate_json_value(V, Depth + 1, MaxDepth, NAcc, MaxNodes);
                    false -> erlang:error(invalid_json_key)
                end
            end, Nodes1, M);
        _ ->
            erlang:error(invalid_json_value)
    end.

fari_to_json_term(missing) -> null;
fari_to_json_term(null) -> null;
fari_to_json_term(ok) -> null;
fari_to_json_term(none) -> null;
fari_to_json_term({some, V}) -> fari_to_json_term(V);
fari_to_json_term({value, V}) -> fari_to_json_term(V);
fari_to_json_term({ok, V}) -> #{<<"ok">> => fari_to_json_term(V)};
fari_to_json_term({err, E}) -> #{<<"err">> => fari_to_json_term(E)};
fari_to_json_term({fari_json_dec, B}) when is_binary(B) -> {fari_json_dec, B};
fari_to_json_term({fixed, V, S}) when is_integer(V), is_integer(S) ->
    {fari_json_dec, fari_format_fixed(V, S)};
fari_to_json_term({ref, Id}) when is_integer(Id) -> Id;
fari_to_json_term(V) when is_boolean(V); is_integer(V); is_binary(V) -> V;
fari_to_json_term(V) when is_float(V) -> erlang:error({fari_json_error, float_unsupported});
fari_to_json_term(V) when is_atom(V) -> atom_to_binary(V, utf8);
fari_to_json_term(L) when is_list(L) ->
    [fari_to_json_term(El) || El <- L];
fari_to_json_term(T) when is_tuple(T) ->
    [fari_to_json_term(El) || El <- tuple_to_list(T)];
fari_to_json_term(M) when is_map(M) ->
    maps:fold(fun(K, V, Acc) ->
        KB = fari_json_map_key_bin(K, any),
        Acc#{KB => fari_json_nullify_missing(fari_to_json_term(V))}
    end, #{}, M).

fari_to_json_term(ok, unit) -> null;
fari_to_json_term(V, bool) when is_boolean(V) -> V;
fari_to_json_term(V, {int, _, _}) when is_integer(V) -> V;
fari_to_json_term(V, {timestamp, _}) when is_integer(V) -> V;
fari_to_json_term(V, {duration, _}) when is_integer(V) -> V;
fari_to_json_term({fixed, V, _}, {fixed, Scale, _, _}) when is_integer(V) ->
    {fari_json_dec, fari_format_fixed(V, Scale)};
fari_to_json_term(V, {utf8, _, _}) when is_binary(V) ->
    case unicode:characters_to_binary(V, utf8, utf8) of
        V -> V;
        _ -> erlang:error(invalid_utf8)
    end;
fari_to_json_term(Val, {bytes, _, _}) when is_binary(Val) ->
    binary:encode_hex(Val, lowercase);
fari_to_json_term({ref, Id}, ref) when is_integer(Id) -> Id;
fari_to_json_term(Val, {json_value, _, _}) ->
    fari_to_json_term(Val);
fari_to_json_term(none, {option, _}) -> null;
fari_to_json_term({some, V}, {option, Inner}) -> fari_to_json_term(V, Inner);
fari_to_json_term({ok, V}, {result, OkSpec, _}) ->
    #{<<"ok">> => fari_to_json_term(V, OkSpec)};
fari_to_json_term({err, E}, {result, _, ErrSpec}) ->
    #{<<"err">> => fari_to_json_term(E, ErrSpec)};
fari_to_json_term(missing, {presence, _}) -> null;
fari_to_json_term(null, {presence, _}) -> null;
fari_to_json_term({value, V}, {presence, Inner}) -> fari_to_json_term(V, Inner);
fari_to_json_term(L, {seq, ElemSpec, _, _}) when is_list(L) ->
    [fari_to_json_term(El, ElemSpec) || El <- L];
fari_to_json_term(T, {tuple, Specs}) when is_tuple(T), tuple_size(T) =:= length(Specs) ->
    [fari_to_json_term(El, S) || {El, S} <- lists:zip(tuple_to_list(T), Specs)];
fari_to_json_term(M, {map, KSpec, ValSpec, _}) when is_map(M) ->
    maps:fold(fun(K, V, Acc) ->
        KB = fari_json_map_key_bin(K, KSpec),
        Acc#{KB => fari_json_nullify_missing(fari_to_json_term(V, ValSpec))}
    end, #{}, M);
fari_to_json_term(Val, {record, FieldSpecs}) when is_map(Val) ->
    lists:foldl(fun({AtomName, JsonKey, FSpec, OmitMissing}, Acc) ->
        case maps:find(AtomName, Val) of
            error -> erlang:error({missing_record_field, AtomName});
            {ok, missing} -> Acc;
            {ok, none} when OmitMissing ->
                case FSpec of
                    {option, _} -> Acc;
                    _ -> Acc#{JsonKey => fari_to_json_term(none, FSpec)}
                end;
            {ok, FV} ->
                case fari_to_json_term(FV, FSpec) of
                    missing -> Acc;
                    Encoded -> Acc#{JsonKey => Encoded}
                end
        end
    end, #{}, FieldSpecs);
fari_to_json_term(Val, {names, Names}) ->
    {Val, Name} = lists:keyfind(Val, 1, Names),
    Name;
fari_to_json_term(Val, {choice, VariantSpecs}) ->
    fari_to_json_choice(Val, VariantSpecs);
fari_to_json_term(Val, any) ->
    fari_to_json_term(Val);
fari_to_json_term(_, _) ->
    erlang:error({fari_json_error, encode_type_mismatch}).

fari_to_json_choice(Val, [{VAtom, VNameBin, []} | _]) when Val =:= VAtom ->
    #{<<"variant">> => VNameBin};
fari_to_json_choice(Val, [{VAtom, VNameBin, FSpecs} | _])
  when is_tuple(Val), tuple_size(Val) =:= length(FSpecs) + 1, element(1, Val) =:= VAtom ->
    Vals = tl(tuple_to_list(Val)),
    lists:foldl(fun({{_FAtom, JsonKey, FSpec, OmitMissing}, FV}, Acc) ->
        case FV of
            missing -> Acc;
            none when OmitMissing ->
                case FSpec of
                    {option, _} -> Acc;
                    _ -> Acc#{JsonKey => fari_to_json_term(FV, FSpec)}
                end;
            _ ->
                case fari_to_json_term(FV, FSpec) of
                    missing -> Acc;
                    Encoded -> Acc#{JsonKey => Encoded}
                end
        end
    end, #{<<"variant">> => VNameBin}, lists:zip(FSpecs, Vals));
fari_to_json_choice(Val, [_ | Rest]) ->
    fari_to_json_choice(Val, Rest);
fari_to_json_choice(_, []) ->
    erlang:error({fari_json_error, invalid_choice_variant}).

fari_json_encode(Val, MaxBytes, ErrVal) ->
    fari_json_encode(Val, MaxBytes, ErrVal, any).

fari_json_encode(Val, MaxBytes, ErrVal, Spec) ->
    try
        Term0 = fari_to_json_term(Val, Spec),
        Term = case Term0 of missing -> null; _ -> Term0 end,
        Bin = fari_json_encode_canonical(Term),
        case MaxBytes > 0 andalso byte_size(Bin) > MaxBytes of
            true -> {err, ErrVal};
            false -> {ok, Bin}
        end
    catch _:_ ->
        {err, ErrVal}
    end.

fari_json_decode(In, TargetSpec) ->
    fari_json_decode(In, TargetSpec, <<"invalid_json">>).

fari_json_decode(Bin, TargetSpec, ErrVal) when is_binary(Bin) ->
    try
        Decoded = fari_json_parse_strict(Bin),
        {ok, fari_json_decode_typed(Decoded, TargetSpec)}
    catch _:_ ->
        {err, ErrVal}
    end;
fari_json_decode(_NonBin, _TargetSpec, ErrVal) ->
    {err, ErrVal}.

fari_json_decode_value(JsonVal, TargetSpec, ErrVal) ->
    try
        {ok, fari_json_decode_typed(JsonVal, TargetSpec)}
    catch _:_ ->
        {err, ErrVal}
    end.

fari_json_decode_typed(Val, {json_value, MaxDepth, MaxNodes}) ->
    _ = fari_validate_json_value(Val, 1, MaxDepth, 0, MaxNodes),
    Val;
fari_json_decode_typed(Val, any) ->
    _ = fari_validate_json_value(Val, 1, 0, 0, 0),
    Val;
fari_json_decode_typed(null, unit) -> ok;
fari_json_decode_typed(Val, bool) when is_boolean(Val) -> Val;
fari_json_decode_typed(Val, {int, MinV, MaxV}) when is_integer(Val), Val >= MinV, Val =< MaxV -> Val;
fari_json_decode_typed(Val, {timestamp, _}) when is_integer(Val), Val >= -9223372036854775808, Val =< 9223372036854775807 -> Val;
fari_json_decode_typed(Val, {duration, _}) when is_integer(Val), Val >= -9223372036854775808, Val =< 9223372036854775807 -> Val;
fari_json_decode_typed(Val, {fixed, Scale, Prec, _Rnd}) when is_integer(Val) ->
    fari_fit_fixed(Val * fari_pow10(Scale), Scale, Prec, checked);
fari_json_decode_typed({fari_json_dec, Bin}, {fixed, Scale, Prec, Rnd}) when is_binary(Bin) ->
    fari_parse_fixed_bin(Bin, Scale, Prec, Rnd);
fari_json_decode_typed(Val, {utf8, MinL, MaxL}) when is_binary(Val), byte_size(Val) >= MinL, byte_size(Val) =< MaxL ->
    case unicode:characters_to_binary(Val, utf8, utf8) of
        Val -> Val;
        _ -> erlang:error(invalid_utf8)
    end;
fari_json_decode_typed(Val, {bytes, MinL, MaxL}) when is_binary(Val) ->
    Decoded = binary:decode_hex(Val),
    case byte_size(Decoded) >= MinL andalso byte_size(Decoded) =< MaxL of
        true -> Decoded;
        false -> erlang:error(bounds)
    end;
fari_json_decode_typed(null, {option, _}) -> none;
fari_json_decode_typed(Val, {option, Inner}) -> {some, fari_json_decode_typed(Val, Inner)};
fari_json_decode_typed(Val, {result, OkSpec, ErrSpec}) when is_map(Val), map_size(Val) =:= 1 ->
    case maps:to_list(Val) of
        [{<<"ok">>, Inner}] -> {ok, fari_json_decode_typed(Inner, OkSpec)};
        [{<<"err">>, Inner}] -> {err, fari_json_decode_typed(Inner, ErrSpec)};
        _ -> erlang:error(invalid_result_json)
    end;
fari_json_decode_typed(Val, {seq, ElemSpec, MinL, MaxL}) when is_list(Val) ->
    Len = length(Val),
    case Len >= MinL andalso Len =< MaxL of
        true -> [fari_json_decode_typed(El, ElemSpec) || El <- Val];
        false -> erlang:error(bounds)
    end;
fari_json_decode_typed(Val, {tuple, Specs}) when is_list(Val), length(Val) =:= length(Specs) ->
    list_to_tuple([fari_json_decode_typed(V, S) || {V, S} <- lists:zip(Val, Specs)]);
fari_json_decode_typed(Val, {closed_record, FieldSpecs}) when is_map(Val) ->
    case maps:without([K || {_, K, _, _} <- FieldSpecs], Val) of
        Rest when map_size(Rest) =:= 0 -> fari_json_decode_typed(Val, {record, FieldSpecs});
        _ -> erlang:error(undeclared_record_key)
    end;
fari_json_decode_typed(Val, {record, FieldSpecs}) when is_map(Val) ->
    lists:foldl(fun({AtomName, JsonKey, FSpec, OmitMissing}, Acc) ->
        case maps:find(JsonKey, Val) of
            {ok, FV} -> Acc#{AtomName => fari_json_decode_typed(FV, FSpec)};
            error ->
                case FSpec of
                    {presence, _} -> Acc#{AtomName => missing};
                    {option, _} when OmitMissing -> Acc#{AtomName => none};
                    _ -> erlang:error({missing_field, JsonKey})
                end
        end
    end, #{}, FieldSpecs);
fari_json_decode_typed(Val, {names, Names}) when is_binary(Val) ->
    case lists:keyfind(Val, 2, Names) of
        {Atom, Val} -> Atom;
        false -> erlang:error(unknown_choice_variant)
    end;
fari_json_decode_typed(Val, {choice, VariantSpecs}) when is_map(Val) ->
    case maps:find(<<"variant">>, Val) of
        {ok, VName} when is_binary(VName) ->
            fari_json_decode_choice({VName, Val}, VariantSpecs);
        _ ->
            erlang:error(missing_choice_variant)
    end;
fari_json_decode_typed(Val, {presence, Inner}) ->
    case Val of
        missing -> missing;
        null -> null;
        _ -> {value, fari_json_decode_typed(Val, Inner)}
    end;
fari_json_decode_typed(Val, {map, KeySpec, ValSpec, MaxL}) when is_map(Val) ->
    case map_size(Val) =< MaxL of
        true ->
            case {map_size(Val), KeySpec} of
                {0, _} -> #{};
                {_, {utf8, _, _}} ->
                    maps:fold(fun(K, V, Acc) ->
                        Acc#{fari_json_decode_typed(K, KeySpec) => fari_json_decode_typed(V, ValSpec)}
                    end, #{}, Val);
                _ -> erlang:error(map_key_must_be_utf8)
            end;
        false -> erlang:error(bounds)
    end;
fari_json_decode_typed(_Val, _Spec) ->
    erlang:error(json_type_mismatch).

fari_json_decode_choice({VName, Val}, [{VAtom, VName, FSpecs} | _]) ->
    HasTagField = lists:any(fun({_, JK, _, _}) -> JK =:= <<"tag">> end, FSpecs),
    case maps:is_key(<<"tag">>, Val) andalso (not HasTagField) of
        true -> erlang:error(undeclared_choice_tag_alias);
        false -> ok
    end,
    case FSpecs of
        [] -> VAtom;
        _ ->
            FieldVals = [begin
                case maps:find(JsonKey, Val) of
                    {ok, FV} -> fari_json_decode_typed(FV, FSpec);
                    error ->
                        case FSpec of
                            {presence, _} -> missing;
                            {option, _} when OmitMissing -> none;
                            _ -> erlang:error({missing_variant_field, JsonKey})
                        end
                end
            end || {_FAtom, JsonKey, FSpec, OmitMissing} <- FSpecs],
            list_to_tuple([VAtom | FieldVals])
    end;
fari_json_decode_choice(Target, [_ | Rest]) ->
    fari_json_decode_choice(Target, Rest);
fari_json_decode_choice({VName, _}, []) ->
    erlang:error({unknown_choice_variant, VName}).

fari_unwrap_json({value, V}) -> V;
fari_unwrap_json(V) -> V.

fari_json_presence(Target, Key, OutKind) ->
    Raw = fari_unwrap_json(Target),
    Status = case is_map(Raw) of
        false -> missing;
        true ->
            case maps:find(Key, Raw) of
                error -> missing;
                {ok, null} -> null;
                {ok, missing} -> missing;
                {ok, Val} -> {value, Val}
            end
    end,
    case OutKind of
        option ->
            case Status of {value, V} -> {some, V}; _ -> none end;
        json_value ->
            case Status of {value, V} -> V; _ -> null end;
        _ ->
            Status
    end.

fari_json_get(Target, Key, OutKind, FieldSpec) ->
    Res = fari_json_presence(Target, Key, OutKind),
    case {OutKind, Res} of
        {option, {some, V}} when FieldSpec =/= any ->
            try {some, fari_json_decode_typed(V, FieldSpec)} catch _:_ -> none end;
        {presence, {value, V}} when FieldSpec =/= any ->
            {value, fari_json_decode_typed(V, FieldSpec)};
        _ ->
            Res
    end.

`)
}
