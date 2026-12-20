package codegen

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/surface"
)

// EmitJSSurface checks src via surface.Compile and emits deterministic,
// zero-dependency ES2022 AOT render() + MachineStore code whose
// FARI_CONTRACT_SHA256 matches EmitGoHTML and EmitSwiftSurface byte-for-byte.
func EmitJSSurface(src []byte, opt JSOptions) (*JSOutput, error) {
	p, err := surface.Compile(src)
	if err != nil {
		return nil, err
	}
	if _, d := CheckTargetAdmission(p.Module, spec.TargetJS); d != nil {
		return nil, d
	}
	if p.Profile != surface.Profile && p.Profile != surface.ProfileV3 {
		return nil, &UnsupportedProfileError{Target: string(spec.TargetJS), Profile: p.Profile, ABI: p.ABI}
	}
	opt, d := normalizeJSOptions(opt, jsPascalIdent(p.Entry))
	if d != nil {
		return nil, d
	}

	var plan struct {
		Body   []any
		Tables map[string]map[string]string
		Types  map[string]any
	}
	if err := json.Unmarshal(p.PlanJSON, &plan); err != nil {
		return nil, err
	}

	e := &jsSurfEmitter{
		prog:          p,
		opt:           opt,
		sourceDigest:  fmt.Sprintf("%x", sha256.Sum256(src)),
		planDigest:    fmt.Sprintf("%x", sha256.Sum256(p.PlanJSON)),
		planTypes:     plan.Types,
		planTables:    plan.Tables,
		types:         make(map[string]spec.TypeDefIR, len(p.Module.Types)),
		choices:       make(map[string]spec.ChoiceDefIR, len(p.Module.Choices)),
		records:       make(map[string]spec.RecordDefIR, len(p.Module.Records)),
		tables:        make(map[string]string, len(plan.Tables)),
		expSet:        make(map[string]bool),
		matchBindings: make(map[string]string),
	}
	for _, td := range p.Module.Types {
		e.types[td.ID.Name] = td
	}
	for _, cd := range p.Module.Choices {
		e.choices[cd.ID.Name] = cd
	}
	for _, rd := range p.Module.Records {
		e.records[rd.ID.Name] = rd
	}

	e.emitMetadata()
	e.emitRuntime()
	e.emitTables()
	e.emitTypes()
	e.emitBoundaryCodecs()
	if p.Machine != nil {
		if err := e.emitMachineAndStore(); err != nil {
			return nil, err
		}
	}
	e.emitRender(plan.Body)
	if opt.EmitDTS {
		e.emitSurfaceDTS()
	}
	return e.finish(), nil
}

type jsSurfEmitter struct {
	prog         *surface.Program
	opt          JSOptions
	sourceDigest string
	planDigest   string
	planTypes    map[string]any
	planTables   map[string]map[string]string

	types   map[string]spec.TypeDefIR
	choices map[string]spec.ChoiceDefIR
	records map[string]spec.RecordDefIR
	tables  map[string]string

	loop           string
	loopOrdinal    int
	matchBindings  map[string]string
	ordinal        int
	slotsSeq       int

	body    bytes.Buffer
	dts     bytes.Buffer
	exports []string
	expSet  map[string]bool
}

func (e *jsSurfEmitter) exp() string {
	if e.opt.Format == JSFormatESM {
		return "export "
	}
	return ""
}

func (e *jsSurfEmitter) addExport(name string) {
	if name == "" || e.expSet[name] {
		return
	}
	e.expSet[name] = true
	e.exports = append(e.exports, name)
}

func (e *jsSurfEmitter) line(format string, args ...any) {
	if len(args) == 0 {
		e.body.WriteString(format)
		e.body.WriteByte('\n')
		return
	}
	fmt.Fprintf(&e.body, format+"\n", args...)
}

func (e *jsSurfEmitter) unwrap(t spec.Type) spec.Type {
	return unwrapAliasDepth(t, e.types, 0)
}

func (e *jsSurfEmitter) isTaggedChoice(cd spec.ChoiceDefIR) bool {
	if arr, ok := e.planTypes[cd.ID.Name].([]any); ok && len(arr) > 0 {
		if kind, ok := arr[0].(string); ok {
			return kind == "choice"
		}
	}
	return !isNullaryChoice(cd)
}

func (e *jsSurfEmitter) isV3() bool { return e.prog.Profile == surface.ProfileV3 }

func (e *jsSurfEmitter) emitMetadata() {
	exp := e.exp()
	e.line("%sconst FARI_TARGET = %s;", exp, jsQuote(string(spec.TargetJS)))
	e.line("%sconst FARI_ABI = %s;", exp, jsQuote(e.prog.ABI))
	e.line("%sconst FARI_PROFILE = %s;", exp, jsQuote(e.prog.Profile))
	e.line("%sconst FARI_ENTRY = %s;", exp, jsQuote(e.prog.Entry))
	e.line("%sconst SOURCE_SHA256 = %s;", exp, jsQuote(e.sourceDigest))
	e.line("%sconst FARI_CONTRACT_SHA256 = %s;", exp, jsQuote(e.planDigest))
	e.line("%sconst PLAN_JSON = %s;", exp, jsQuote(string(e.prog.PlanJSON)))
	e.line("")
	for _, k := range []string{"FARI_TARGET", "FARI_ABI", "FARI_PROFILE", "FARI_ENTRY", "SOURCE_SHA256", "FARI_CONTRACT_SHA256", "PLAN_JSON"} {
		e.addExport(k)
	}
}

func (e *jsSurfEmitter) emitRuntime() {
	e.body.WriteString(jsValidateRuntimeBody)
	if e.opt.Format == JSFormatESM {
		e.line("export { FariError };")
	}
	e.addExport("FariError")
	e.line("")
	e.line("function _surfFlag(cond, cls) { return cond ? cls : ''; }")
	e.line("function _surfClasses(parts) {")
	e.line("  const out = [];")
	e.line("  for (let i = 0; i < parts.length; i++) {")
	e.line("    const p = parts[i];")
	e.line("    if (typeof p === 'string' && p.length > 0) out.push(p);")
	e.line("  }")
	e.line("  return Object.freeze(out);")
	e.line("}")
	e.line("function _surfBump(state, depth) {")
	e.line("  state.elements += 1;")
	e.line("  if (state.elements > %d) throw FariError.budget('surface element count exceeds %d');", e.prog.Limits.MaxElements, e.prog.Limits.MaxElements)
	e.line("  if (depth > %d) throw FariError.budget('surface depth exceeds %d');", e.prog.Limits.MaxDepth, e.prog.Limits.MaxDepth)
	e.line("}")
	e.line("function _surfJSON(v) {")
	e.line("  return JSON.stringify(v, (_, x) => (typeof x === 'bigint' ? x.toString() : x));")
	e.line("}")
	if !e.isV3() {
		e.line("function _surfAddBinding(bindings, key, intent) {")
		e.line("  const validIntent = validate%s(intent, 'binding.intent');", jsPascalIdent(e.prog.Intent))
		e.line("  if (bindings.length >= %d) throw FariError.budget('surface action count exceeds %d');", e.prog.Limits.MaxActions, e.prog.Limits.MaxActions)
		e.line("  const slot = bindings.length;")
		e.line("  bindings.push(Object.freeze({ slot, key, intent: validIntent }));")
		e.line("  return slot;")
		e.line("}")
	} else {
		e.line("function _surfAddBinding(bindings, key, event, valueField, intent) {")
		e.line("  const validIntent = validate%s(intent, 'binding.intent');", jsPascalIdent(e.prog.Intent))
		e.line("  if (bindings.length >= %d) throw FariError.budget('surface action count exceeds %d');", e.prog.Limits.MaxActions, e.prog.Limits.MaxActions)
		e.line("  const slot = bindings.length;")
		e.line("  bindings.push(Object.freeze({ slot, key, event, valueField, intent: validIntent }));")
		e.line("  return slot;")
		e.line("}")
		e.line("%sfunction resolveBinding(binding, rawValue) {", e.exp())
		e.line("  if (!binding || typeof binding !== 'object') throw FariError.boundary('expected binding object', 'binding');")
		e.line("  const baseIntent = validate%s(binding.intent, 'binding.intent');", jsPascalIdent(e.prog.Intent))
		e.line("  const vf = binding.valueField;")
		e.line("  if (vf === undefined) return baseIntent;")
		e.line("  if (typeof vf !== 'string' || vf.length === 0 || _isUnsafeKey(vf)) throw FariError.boundary('invalid binding valueField', 'binding.valueField');")
		e.line("  if (rawValue === undefined) return baseIntent;")
		e.line("  if (typeof baseIntent !== 'object' || baseIntent === null || !_HAS_OWN.call(baseIntent, vf)) throw FariError.boundary('binding intent missing valueField', 'binding.valueField');")
		e.line("  const next = Object.assign({}, baseIntent);")
		e.line("  next[vf] = rawValue;")
		e.line("  return validate%s(next, 'binding.intent');", jsPascalIdent(e.prog.Intent))
		e.line("}")
		e.addExport("resolveBinding")
	}
	e.line("")
}

func (e *jsSurfEmitter) emitTables() {
	for i, name := range slices.Sorted(maps.Keys(e.planTables)) {
		fn := fmt.Sprintf("_f4Table%d", i)
		e.tables[name] = fn
		tbl := e.planTables[name]
		e.line("const %s = Object.freeze(Object.assign(Object.create(null), {", fn)
		for _, k := range slices.Sorted(maps.Keys(tbl)) {
			e.line("  %s: %s,", jsQuote(k), jsQuote(tbl[k]))
		}
		e.line("}));")
	}
	if len(e.planTables) > 0 {
		e.line("")
	}
}

func (e *jsSurfEmitter) surfValidateExpr(valExpr string, t spec.Type, pathExpr string) string {
	u := e.unwrap(t)
	switch x := u.(type) {
	case *spec.TPrim:
		if x.Kind == spec.PrimBool {
			return fmt.Sprintf("_checkBool(%s, %s)", valExpr, pathExpr)
		}
	case *spec.TQuantity:
		num := ClassifyNumericRange(x.Low, x.High, x.Dim)
		if num.Class == NumericSafe53 {
			return fmt.Sprintf("_checkSafeInt(%s, %d, %d, %s)", valExpr, num.Min, num.Max, pathExpr)
		}
		return fmt.Sprintf("_checkU64(%s, %dn, %dn, %s)", valExpr, num.Min, num.Max, pathExpr)
	case *spec.TBytes:
		lo, hi := uint64(0), uint64(e.prog.Limits.MaxText)
		if c, ok := x.Low.IsConst(); ok && c.IsUint64() {
			lo = c.Uint64()
		}
		if c, ok := x.High.IsConst(); ok && c.IsUint64() {
			hi = c.Uint64()
		}
		if x.Kind == spec.BytesAscii {
			return fmt.Sprintf("_checkAscii(%s, %d, %d, %s)", valExpr, lo, hi, pathExpr)
		}
		return fmt.Sprintf("_checkUtf8(%s, %d, %d, %s)", valExpr, lo, hi, pathExpr)
	case *spec.TSeq:
		lo, hi := uint64(0), uint64(e.prog.Limits.MaxWindow)
		if c, ok := x.Low.IsConst(); ok && c.IsUint64() {
			lo = c.Uint64()
		}
		if c, ok := x.High.IsConst(); ok && c.IsUint64() {
			hi = c.Uint64()
		}
		elChk := e.surfValidateExpr("_el", x.Elem, fmt.Sprintf("`${%s}[${_i}]`", pathExpr))
		return fmt.Sprintf("((_a) => { if (!Array.isArray(_a)) throw FariError.boundary('expected array', %s); if (_a.length < %d || _a.length > %d) throw FariError.range('window length out of bounds', %s); return Object.freeze(_a.map((_el, _i) => %s)); })(%s)",
			pathExpr, lo, hi, pathExpr, elChk, valExpr)
	case *spec.TNominal:
		if _, ok := e.choices[x.ID.Name]; ok {
			return fmt.Sprintf("validate%s(%s, %s)", jsPascalIdent(x.ID.Name), valExpr, pathExpr)
		}
		if _, ok := e.records[x.ID.Name]; ok {
			return fmt.Sprintf("validate%s(%s, %s)", jsPascalIdent(x.ID.Name), valExpr, pathExpr)
		}
	}
	return valExpr
}

func (e *jsSurfEmitter) emitTypes() {
	exp := e.exp()
	for _, cd := range e.prog.Module.Choices {
		if _, ok := e.planTypes[cd.ID.Name]; !ok {
			continue
		}
		name := jsPascalIdent(cd.ID.Name)
		tagged := e.isTaggedChoice(cd)
		e.line("%sconst %sTags = Object.freeze({", exp, name)
		for i, v := range cd.Variants {
			e.line("  %s: %d,", jsQuote(v.Name), i+1)
		}
		e.line("});")
		e.addExport(name + "Tags")

		if tagged {
			for _, v := range cd.Variants {
				vIdent := jsSafeIdent(v.Name)
				if len(v.Fields) == 0 {
					e.line("%sconst %s = Object.freeze({ tag: %s });", exp, vIdent, jsQuote(v.Name))
					e.addExport(vIdent)
				} else {
					ps := make([]string, len(v.Fields))
					assigns := make([]string, len(v.Fields))
					for i, f := range v.Fields {
						pn := jsSafeIdent(f.Name)
						ps[i] = pn
						assigns[i] = fmt.Sprintf("%s: %s", jsQuote(f.Name), e.surfValidateExpr(pn, f.Type, jsQuote(cd.ID.Name+"."+v.Name+"."+f.Name)))
					}
					e.line("%sfunction %s(%s) { return Object.freeze({ tag: %s, %s }); }", exp, vIdent, strings.Join(ps, ", "), jsQuote(v.Name), strings.Join(assigns, ", "))
					e.addExport(vIdent)
				}
			}
		}

		e.line("%sfunction validate%s(v, path = %s) {", exp, name, jsQuote(cd.ID.Name))
		if !tagged {
			e.line("  if (typeof v !== 'string') throw FariError.boundary('expected %s tag string', path);", cd.ID.Name)
			e.line("  switch (v) {")
			for _, v := range cd.Variants {
				e.line("    case %s: return v;", jsQuote(v.Name))
			}
			e.line("    default: throw FariError.boundary('invalid %s tag', path);", cd.ID.Name)
			e.line("  }")
		} else {
			e.line("  const _ks = _expectPlainObject(v, path);")
			e.line("  switch (v.tag) {")
			for _, v := range cd.Variants {
				e.line("    case %s: {", jsQuote(v.Name))
				e.line("      if (_ks.length !== %d) throw FariError.boundary('wrong field count for %s.%s', path);", len(v.Fields)+1, cd.ID.Name, v.Name)
				if len(v.Fields) == 0 {
					e.line("      return Object.freeze({ tag: %s });", jsQuote(v.Name))
				} else {
					assigns := make([]string, len(v.Fields))
					for i, f := range v.Fields {
						e.line("      if (!_HAS_OWN.call(v, %s)) throw FariError.boundary('missing field %s', path);", jsQuote(f.Name), f.Name)
						assigns[i] = fmt.Sprintf("%s: %s", jsQuote(f.Name), e.surfValidateExpr(fmt.Sprintf("v[%s]", jsQuote(f.Name)), f.Type, jsQuote(cd.ID.Name+"."+v.Name+"."+f.Name)))
					}
					e.line("      return Object.freeze({ tag: %s, %s });", jsQuote(v.Name), strings.Join(assigns, ", "))
				}
				e.line("    }")
			}
			e.line("    default: throw FariError.boundary('invalid %s tag', path);", cd.ID.Name)
			e.line("  }")
		}
		e.line("}")
		e.addExport("validate" + name)
		e.line("")
	}

	for _, rd := range e.prog.Module.Records {
		if _, ok := e.planTypes[rd.ID.Name]; !ok {
			continue
		}
		name := jsPascalIdent(rd.ID.Name)
		e.line("%sfunction validate%s(v, path = %s) {", exp, name, jsQuote(rd.ID.Name))
		e.line("  const _ks = _expectPlainObject(v, path);")
		e.line("  if (_ks.length !== %d) throw FariError.boundary('wrong field count for %s', path);", len(rd.Fields), rd.ID.Name)
		assigns := make([]string, len(rd.Fields))
		for i, f := range rd.Fields {
			e.line("  if (!_HAS_OWN.call(v, %s)) throw FariError.boundary('missing field %s', path);", jsQuote(f.Name), f.Name)
			assigns[i] = fmt.Sprintf("%s: %s", jsQuote(f.Name), e.surfValidateExpr(fmt.Sprintf("v[%s]", jsQuote(f.Name)), f.Type, jsQuote(rd.ID.Name+"."+f.Name)))
		}
		e.line("  return Object.freeze({ %s });", strings.Join(assigns, ", "))
		e.line("}")
		e.addExport("validate" + name)
		e.line("")
	}
}

func (e *jsSurfEmitter) emitBoundaryCodecs() {
	exp := e.exp()
	inName := jsPascalIdent(e.prog.Input)
	intentName := jsPascalIdent(e.prog.Intent)

	e.line("%sfunction decodeModel(input) {", exp)
	e.line("  const raw = (typeof input === 'string' || input instanceof Uint8Array) ? _parseStrictJSON(input, %d) : input;", e.prog.Limits.MaxModel)
	e.line("  return validate%s(raw, %s);", inName, jsQuote(e.prog.Input))
	e.line("}")
	e.line("%sfunction encodeModel(model) {", exp)
	e.line("  const valid = validate%s(model, %s);", inName, jsQuote(e.prog.Input))
	e.line("  const raw = _surfJSON(valid);")
	e.line("  if (_utf8ByteLen(raw, 'model') > %d) throw FariError.budget('encoded model exceeds %d bytes');", e.prog.Limits.MaxModel, e.prog.Limits.MaxModel)
	e.line("  return raw;")
	e.line("}")
	e.line("%sfunction decodeIntent(input) {", exp)
	e.line("  const raw = (typeof input === 'string' || input instanceof Uint8Array) ? _parseStrictJSON(input, %d) : input;", e.prog.Limits.MaxMachineBytes)
	e.line("  return validate%s(raw, %s);", intentName, jsQuote(e.prog.Intent))
	e.line("}")
	e.line("%sfunction encodeIntent(intent) {", exp)
	e.line("  const valid = validate%s(intent, %s);", intentName, jsQuote(e.prog.Intent))
	e.line("  const raw = _surfJSON(valid);")
	e.line("  if (_utf8ByteLen(raw, 'intent') > %d) throw FariError.budget('encoded intent exceeds %d bytes');", e.prog.Limits.MaxMachineBytes, e.prog.Limits.MaxMachineBytes)
	e.line("  return raw;")
	e.line("}")
	for _, k := range []string{"decodeModel", "encodeModel", "decodeIntent", "encodeIntent"} {
		e.addExport(k)
	}

	if e.prog.Machine != nil {
		stName := jsPascalIdent(e.prog.Machine.State)
		e.line("%sfunction decodeState(input) {", exp)
		e.line("  const raw = (typeof input === 'string' || input instanceof Uint8Array) ? _parseStrictJSON(input, %d) : input;", e.prog.Limits.MaxMachineBytes)
		e.line("  return validate%s(raw, %s);", stName, jsQuote(e.prog.Machine.State))
		e.line("}")
		e.line("%sfunction encodeState(state) {", exp)
		e.line("  const valid = validate%s(state, %s);", stName, jsQuote(e.prog.Machine.State))
		e.line("  const raw = _surfJSON(valid);")
		e.line("  if (_utf8ByteLen(raw, 'state') > %d) throw FariError.budget('encoded state exceeds %d bytes');", e.prog.Limits.MaxMachineBytes, e.prog.Limits.MaxMachineBytes)
		e.line("  return raw;")
		e.line("}")
		e.addExport("decodeState")
		e.addExport("encodeState")
	}
	e.line("")
}

func (e *jsSurfEmitter) emitMachineAndStore() error {
	m := e.prog.Machine
	stateCD, ok := e.choices[m.State]
	if !ok {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "missing checked machine state %s", m.State)
	}
	initTag, ok := m.Initial["tag"].(string)
	if !ok || initTag == "" {
		return spec.NewDiag(spec.ErrTarget, stateCD.Span, "missing initial state tag")
	}
	stateVariants := make(map[string]spec.VariantIR, len(stateCD.Variants))
	for _, v := range stateCD.Variants {
		stateVariants[v.Name] = v
	}
	exp := e.exp()
	stName := jsPascalIdent(m.State)
	inName := jsPascalIdent(e.prog.Intent)

	e.line("%sfunction initialState() {", exp)
	e.line("  return Object.freeze({ tag: %s });", jsQuote(initTag))
	e.line("}")
	e.addExport("initialState")
	e.line("")

	e.line("%sfunction update(state, event) {", exp)
	e.line("  const _s = validate%s(state, 'state');", stName)
	e.line("  const _e = validate%s(event, 'event');", inName)
	e.line("  let _next;")
	e.line("  switch (_s.tag) {")
	for _, sTag := range slices.Sorted(maps.Keys(m.Cases)) {
		e.line("    case %s:", jsQuote(sTag))
		e.line("      switch (_e.tag) {")
		for _, eTag := range slices.Sorted(maps.Keys(m.Cases[sTag])) {
			e.line("        case %s:", jsQuote(eTag))
			e.emitMachineExprJS(m.Cases[sTag][eTag], stateVariants, "          ")
			e.line("          break;")
		}
		e.line("        default: throw FariError.runtime('unhandled machine event');")
		e.line("      }")
		e.line("      break;")
	}
	e.line("    default: throw FariError.runtime('unhandled machine state');")
	e.line("  }")
	e.line("  return validate%s(_next, 'nextState');", stName)
	e.line("}")
	e.addExport("update")
	e.line("")

	e.line("%sclass MachineStore {", exp)
	e.line("  constructor(initial = initialState()) {")
	e.line("    this._state = validate%s(initial, 'initial');", stName)
	e.line("    this._lastError = null;")
	e.line("    this._listeners = new Set();")
	e.line("    this.getSnapshot = this.getSnapshot.bind(this);")
	e.line("    this.subscribe = this.subscribe.bind(this);")
	e.line("  }")
	e.line("  getSnapshot() { return this._state; }")
	e.line("  get lastError() { return this._lastError; }")
	e.line("  subscribe(listener) {")
	e.line("    if (typeof listener !== 'function') throw FariError.boundary('listener must be a function');")
	e.line("    this._listeners.add(listener);")
	e.line("    return () => { this._listeners.delete(listener); };")
	e.line("  }")
	e.line("  _notify() {")
	e.line("    for (const fn of Array.from(this._listeners)) { fn(this._state); }")
	e.line("  }")
	e.line("  send(event) {")
	e.line("    let next;")
	e.line("    try {")
	e.line("      next = update(this._state, event);")
	e.line("    } catch (err) {")
	e.line("      this._lastError = err instanceof Error ? err.message : String(err);")
	e.line("      return false;")
	e.line("    }")
	e.line("    this._state = next;")
	e.line("    this._lastError = null;")
	e.line("    this._notify();")
	e.line("    return true;")
	e.line("  }")
	e.line("  dispatch(event) {")
	e.line("    let next;")
	e.line("    try {")
	e.line("      next = update(this._state, event);")
	e.line("    } catch (err) {")
	e.line("      this._lastError = err instanceof Error ? err.message : String(err);")
	e.line("      throw err;")
	e.line("    }")
	e.line("    this._state = next;")
	e.line("    this._lastError = null;")
	e.line("    this._notify();")
	e.line("    return next;")
	e.line("  }")
	e.line("  dispatchWithSignal(event, signal) {")
	e.line("    if (signal && signal.aborted) return this._state;")
	e.line("    return this.dispatch(event);")
	e.line("  }")
	e.line("  reset() {")
	e.line("    this._state = initialState();")
	e.line("    this._lastError = null;")
	e.line("    this._notify();")
	e.line("  }")
	e.line("}")
	e.addExport("MachineStore")
	e.line("")
	return nil
}

func jsMachineGet(expr any) string {
	arr := expr.([]any)
	path := arr[1].(string)
	if strings.HasPrefix(path, "state.") {
		return fmt.Sprintf("_s[%s]", jsQuote(strings.TrimPrefix(path, "state.")))
	}
	return fmt.Sprintf("_e[%s]", jsQuote(strings.TrimPrefix(path, "event.")))
}

func (e *jsSurfEmitter) emitMachineExprJS(expr any, stateVariants map[string]spec.VariantIR, indent string) {
	arr := expr.([]any)
	switch arr[0] {
	case "state":
		e.line("%s_next = _s;", indent)
	case "make":
		tag := arr[1].(string)
		fields := arr[2].(map[string]any)
		sv := stateVariants[tag]
		if len(sv.Fields) == 0 {
			e.line("%s_next = Object.freeze({ tag: %s });", indent, jsQuote(tag))
			return
		}
		assigns := make([]string, len(sv.Fields))
		for i, f := range sv.Fields {
			assigns[i] = fmt.Sprintf("%s: %s", jsQuote(f.Name), jsMachineGet(fields[f.Name]))
		}
		e.line("%s_next = Object.freeze({ tag: %s, %s });", indent, jsQuote(tag), strings.Join(assigns, ", "))
	case "ifEq":
		lhs := jsMachineGet(arr[1])
		rhs := jsMachineGet(arr[2])
		e.line("%sif (%s === %s) {", indent, lhs, rhs)
		e.emitMachineExprJS(arr[3], stateVariants, indent+"  ")
		e.line("%s} else {", indent)
		e.emitMachineExprJS(arr[4], stateVariants, indent+"  ")
		e.line("%s}", indent)
	}
}

func (e *jsSurfEmitter) emitRender(body []any) {
	exp := e.exp()
	inName := jsPascalIdent(e.prog.Input)

	e.line("%sfunction render(model) {", exp)
	e.line("  const _m = validate%s(model, %s);", inName, jsQuote(e.prog.Input))
	e.line("  encodeModel(_m);")
	e.line("  const _nodes = [];")
	e.line("  const _bindings = [];")
	e.line("  const _st = { elements: 0 };")
	e.emitBodyNodesJS(body, "_nodes", 1, "  ")
	e.line("  if (_utf8ByteLen(_surfJSON(_bindings), 'bindings') > %d) throw FariError.budget('surface bindings exceed %d bytes');", e.prog.Limits.MaxBindings, e.prog.Limits.MaxBindings)
	e.line("  const _frozenBindings = Object.freeze(_bindings);")
	e.line("  return Object.freeze({")
	e.line("    nodes: Object.freeze(_nodes),")
	e.line("    bindings: _frozenBindings,")
	e.line("    bindingFor(slot) { return (typeof slot === 'number' && slot >= 0 && slot < _frozenBindings.length) ? _frozenBindings[slot] : undefined; },")
	e.line("  });")
	e.line("}")
	e.addExport("render")
	e.line("")
}

func (e *jsSurfEmitter) jsPath(path string) string {
	parts := strings.Split(path, ".")
	for n := len(parts); n >= 1; n-- {
		prefix := strings.Join(parts[:n], ".")
		if bound, ok := e.matchBindings[prefix]; ok {
			out := bound
			for _, f := range parts[n:] {
				out += fmt.Sprintf("[%s]", jsQuote(f))
			}
			return out
		}
	}
	out := "_m"
	if parts[0] == e.loop {
		out = "_item"
	}
	for _, f := range parts[1:] {
		out += fmt.Sprintf("[%s]", jsQuote(f))
	}
	return out
}

func (e *jsSurfEmitter) jsValue(val any) string {
	switch x := val.(type) {
	case string:
		return jsQuote(x)
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case int:
		return strconv.Itoa(x)
	case []any:
		switch x[0] {
		case "get":
			return e.jsPath(x[1].(string))
		case "value":
			return e.jsValue(x[1])
		case "lookup":
			return fmt.Sprintf("(%s[%s] || '')", e.tables[x[1].(string)], e.jsPath(x[2].(string)))
		case "flag":
			return fmt.Sprintf("_surfFlag(%s, %s)", e.jsPath(x[1].(string)), jsQuote(x[2].(string)))
		case "classes":
			parts := make([]string, 0, len(x)-1)
			for _, part := range x[1:] {
				parts = append(parts, e.jsValue(part))
			}
			return "_surfClasses([" + strings.Join(parts, ", ") + "])"
		}
	}
	panic("unrecognized checked surface value")
}

func (e *jsSurfEmitter) jsClassesExpr(val any) string {
	if arr, ok := val.([]any); ok && len(arr) > 0 && arr[0] == "classes" {
		return e.jsValue(val)
	}
	return "_surfClasses([" + e.jsValue(val) + "])"
}

func (e *jsSurfEmitter) emitBodyNodesJS(body []any, targetArr string, depth int, indent string) {
	for _, child := range body {
		n := child.([]any)
		switch n[0] {
		case "nonempty", "when":
			cond := e.jsPath(n[1].(string))
			if n[0] == "nonempty" {
				cond = cond + ".length > 0"
			}
			e.line("%sif (%s) {", indent, cond)
			e.emitBodyNodesJS(n[2].([]any), targetArr, depth, indent+"  ")
			e.line("%s}", indent)
		case "each":
			e.line("%s{", indent)
			e.line("%s  const _seenKeys = new Set();", indent)
			e.line("%s  for (const _item of %s) {", indent, e.jsPath(n[1].(string)))
			prevLoop := e.loop
			e.loop = n[2].(string)
			e.line("%s    const _itemKey = %s;", indent, e.jsPath(n[3].(string)))
			e.line("%s    if (!_itemKey || _utf8ByteLen(_itemKey, 'key') > 96 || _itemKey.charCodeAt(0) === 0x40 || _seenKeys.has(_itemKey)) {", indent)
			e.line("%s      throw FariError.render('invalid or duplicate item key');", indent)
			e.line("%s    }", indent)
			e.line("%s    _seenKeys.add(_itemKey);", indent)
			if e.isV3() {
				ord := e.loopOrdinal
				e.loopOrdinal++
				e.line("%s    const _bKey = %s + _itemKey;", indent, jsQuote(fmt.Sprintf("%d:", ord)))
			}
			e.emitBodyNodesJS(n[4].([]any), targetArr, depth, indent+"    ")
			e.loop = prevLoop
			e.line("%s  }", indent)
			e.line("%s}", indent)
		case "match":
			path := n[1].(string)
			arms := n[2].(map[string]any)
			e.line("%s{", indent)
			e.line("%s  const _mv = %s;", indent, e.jsPath(path))
			e.line("%s  switch (typeof _mv === 'string' ? _mv : (_mv && _mv.tag)) {", indent)
			for _, vName := range slices.Sorted(maps.Keys(arms)) {
				e.line("%s    case %s: {", indent, jsQuote(vName))
				e.emitBodyNodesJS(arms[vName].([]any), targetArr, depth, indent+"      ")
				e.line("%s      break;", indent)
				e.line("%s    }", indent)
			}
			e.line("%s    default: throw FariError.render('unmatched choice');", indent)
			e.line("%s  }", indent)
			e.line("%s}", indent)
		case "slot":
			e.emitSlotJS(n, targetArr, depth, indent)
		case "el":
			e.emitElementJS(n, targetArr, depth, indent)
		case "text":
			// Handled inside button/text elements.
		default:
			panic("unrecognized checked surface node")
		}
	}
}

func (e *jsSurfEmitter) emitSlotJS(n []any, targetArr string, depth int, indent string) {
	attrs := n[2].(map[string]any)
	keyExpr := jsQuote(fmt.Sprintf("@%d", e.ordinal))
	e.ordinal++
	if e.loop != "" {
		keyExpr = "_bKey"
	}
	e.line("%s{", indent)
	in := indent + "  "
	e.line("%s_surfBump(_st, %d);", in, depth)
	e.line("%sconst _nodeKey = %s;", in, keyExpr)
	e.line("%sconst _slotName = %s;", in, e.jsValue(n[1]))
	e.line("%sif (typeof _slotName !== 'string' || !/^[a-zA-Z_][a-zA-Z0-9_-]{0,63}$/.test(_slotName)) throw FariError.render('invalid slot name');", in)
	classesExpr := "Object.freeze([])"
	if cls, ok := attrs["class"]; ok {
		classesExpr = e.jsClassesExpr(cls)
	}
	paramExpr := "undefined"
	if prm, ok := attrs["param"]; ok {
		paramExpr = e.jsValue(prm)
	}
	e.line("%s%s.push(Object.freeze({ kind: 'slot', key: _nodeKey, classes: %s, slotName: _slotName, slotParam: %s, children: Object.freeze([]) }));",
		in, targetArr, classesExpr, paramExpr)
	e.line("%s}", indent)
}

func (e *jsSurfEmitter) jsIntentExpr(a []any) string {
	vName := a[0].(string)
	cd := e.choices[e.prog.Intent]
	if !e.isTaggedChoice(cd) {
		return jsQuote(vName)
	}
	var vFields []spec.FieldIR
	for _, v := range cd.Variants {
		if v.Name == vName {
			vFields = v.Fields
			break
		}
	}
	if len(vFields) == 0 {
		return fmt.Sprintf("Object.freeze({ tag: %s })", jsQuote(vName))
	}
	argMap := a[1].(map[string]any)
	assigns := make([]string, len(vFields))
	for i, f := range vFields {
		assigns[i] = fmt.Sprintf("%s: %s", jsQuote(f.Name), e.jsValue(argMap[f.Name]))
	}
	return fmt.Sprintf("Object.freeze({ tag: %s, %s })", jsQuote(vName), strings.Join(assigns, ", "))
}

func jsNodeKindFromIR(tag string, attrs map[string]any) (string, string) {
	switch tag {
	case "div":
		if role, ok := attrs["role"].(string); ok && role == "status" {
			return "status", ""
		}
		return "group", ""
	case "progress", "button", "pre", "code", "form", "label", "input", "select", "checkbox",
		"table", "thead", "tbody", "tr", "th", "td", "dialog", "svg",
		"svg_rect", "svg_circle", "svg_line", "svg_path", "svg_text", "svg_g":
		return tag, ""
	case "span":
		if role, ok := attrs["role"].(string); ok && role == "img" {
			return "image", ""
		}
		return "text", ""
	case "main", "nav", "header", "footer", "section", "article", "aside", "search":
		if r, ok := attrs["role"].(string); ok && r == "region" {
			return "landmark", "region"
		}
		return "landmark", tag
	case "h1", "h2", "h3", "h4", "h5", "h6":
		return "heading", tag[1:]
	case "details":
		return "disclosure", ""
	case "a":
		return "link", ""
	}
	return "text", ""
}

func (e *jsSurfEmitter) emitElementJS(n []any, targetArr string, depth int, indent string) {
	tag := n[1].(string)
	attrs := n[2].(map[string]any)
	children := n[3].([]any)

	if !e.isV3() {
		kind := "text"
		switch tag {
		case "div":
			kind = "group"
		case "progress":
			kind = "progress"
		case "button":
			kind = "button"
		case "span":
			if role, ok := attrs["role"].(string); ok && role == "img" {
				kind = "image"
			}
		}

		keyExpr := jsQuote(fmt.Sprintf("@%d", e.ordinal))
		e.ordinal++
		if e.loop != "" {
			keyExpr = "_itemKey"
		}

		e.line("%s{", indent)
		in := indent + "  "
		e.line("%s_surfBump(_st, %d);", in, depth)
		e.line("%sconst _nodeKey = %s;", in, keyExpr)

		classesExpr := "Object.freeze([])"
		if cls, ok := attrs["class"]; ok {
			classesExpr = e.jsClassesExpr(cls)
		}

		labelExpr := "undefined"
		if lbl, ok := attrs["aria-label"]; ok {
			e.line("%sconst _label = %s;", in, e.jsValue(lbl))
			e.line("%sif (typeof _label !== 'string' || _label.trim().length === 0) throw FariError.render('blank accessible label');", in)
			labelExpr = "_label"
		}

		titleExpr := "undefined"
		if ttl, ok := attrs["title"]; ok {
			titleExpr = e.jsValue(ttl)
		}

		textExpr := "undefined"
		if kind == "text" || kind == "button" {
			for _, ch := range children {
				cn := ch.([]any)
				if cn[0] == "text" {
					textExpr = e.jsValue(cn[1])
					break
				}
			}
		}

		valExpr := "undefined"
		maxExpr := "undefined"
		if kind == "progress" {
			if v, ok := attrs["value"]; ok {
				valExpr = e.jsValue(v)
			}
			if mv, ok := attrs["max"]; ok {
				maxExpr = e.jsValue(mv)
			}
		}

		pressedExpr := "undefined"
		if pr, ok := attrs["aria-pressed"]; ok {
			pressedExpr = e.jsValue(pr)
		}

		disabledExpr := "false"
		if dis, ok := attrs["disabled"]; ok {
			e.line("%sconst _disabled = %s;", in, e.jsValue(dis))
			disabledExpr = "_disabled"
		}

		slotExpr := "undefined"
		if len(n) > 4 {
			actExpr := e.jsIntentExpr(n[4].([]any))
			if disabledExpr != "false" {
				e.line("%slet _slot = undefined;", in)
				e.line("%sif (!_disabled) { _slot = _surfAddBinding(_bindings, _nodeKey, %s); }", in, actExpr)
			} else {
				e.line("%sconst _slot = _surfAddBinding(_bindings, _nodeKey, %s);", in, actExpr)
			}
			slotExpr = "_slot"
		}

		childrenExpr := "Object.freeze([])"
		if kind == "group" {
			childVar := fmt.Sprintf("_children_%d", depth)
			e.line("%sconst %s = [];", in, childVar)
			e.emitBodyNodesJS(children, childVar, depth+1, in)
			childrenExpr = fmt.Sprintf("Object.freeze(%s)", childVar)
		}

		e.line("%s%s.push(Object.freeze({ kind: %s, key: _nodeKey, classes: %s, label: %s, title: %s, text: %s, value: %s, max: %s, pressed: %s, disabled: %s, bindingSlot: %s, children: %s }));",
			in, targetArr, jsQuote(kind), classesExpr, labelExpr, titleExpr, textExpr, valExpr, maxExpr, pressedExpr, disabledExpr, slotExpr, childrenExpr)
		e.line("%s}", indent)
		return
	}

	kind, extra := jsNodeKindFromIR(tag, attrs)
	keyExpr := jsQuote(fmt.Sprintf("@%d", e.ordinal))
	e.ordinal++
	if e.loop != "" {
		keyExpr = "_bKey"
	}

	e.line("%s{", indent)
	in := indent + "  "
	e.line("%s_surfBump(_st, %d);", in, depth)
	e.line("%sconst _nodeKey = %s;", in, keyExpr)

	classesExpr := "Object.freeze([])"
	if cls, ok := attrs["class"]; ok {
		classesExpr = e.jsClassesExpr(cls)
	}

	props := []string{
		fmt.Sprintf("kind: %s", jsQuote(kind)),
		"key: _nodeKey",
		fmt.Sprintf("classes: %s", classesExpr),
	}

	if lbl, ok := attrs["aria-label"]; ok {
		e.line("%sconst _label = %s;", in, e.jsValue(lbl))
		e.line("%sif (typeof _label !== 'string' || _label.trim().length === 0) throw FariError.render('blank accessible label');", in)
		props = append(props, "label: _label")
	}
	if ttl, ok := attrs["title"]; ok {
		props = append(props, "title: "+e.jsValue(ttl))
	}

	var inlineText string
	for _, ch := range children {
		cn := ch.([]any)
		if cn[0] == "text" {
			inlineText = e.jsValue(cn[1])
			break
		}
	}

	disabledExpr := "false"
	hasDisabled := false
	if dis, ok := attrs["disabled"]; ok {
		hasDisabled = true
		e.line("%sconst _disabled = %s;", in, e.jsValue(dis))
		disabledExpr = "_disabled"
	}

	switch kind {
	case "group":
		// label + children handled below
	case "progress":
		props = append(props, "value: "+e.jsValue(attrs["value"]), "max: "+e.jsValue(attrs["max"]))
	case "button":
		if inlineText != "" {
			props = append(props, "text: "+inlineText)
		}
		if pr, ok := attrs["aria-pressed"]; ok {
			props = append(props, "pressed: "+e.jsValue(pr))
		}
		if ex, ok := attrs["aria-expanded"]; ok {
			props = append(props, "expanded: "+e.jsValue(ex))
		}
		props = append(props, "disabled: "+disabledExpr)
	case "image":
		// label + title already added
	case "text", "pre", "code":
		props = append(props, "text: "+inlineText)
	case "landmark":
		props = append(props, "role: "+jsQuote(extra))
	case "heading":
		props = append(props, "level: "+extra, "text: "+inlineText)
	case "status":
		props = append(props, "live: "+e.jsValue(attrs["aria-live"]))
		if at, ok := attrs["aria-atomic"]; ok {
			props = append(props, "atomic: "+e.jsValue(at))
		}
		props = append(props, "text: "+inlineText)
	case "disclosure":
		e.line("%sconst _summary = %s;", in, e.jsValue(attrs["summary"]))
		e.line("%sif (typeof _summary !== 'string' || _summary.trim().length === 0) throw FariError.render('blank disclosure summary');", in)
		props = append(props, "open: "+e.jsValue(attrs["open"]), "summary: _summary")
	case "link":
		e.line("%sconst _route = String(%s);", in, e.jsValue(attrs["route"]))
		e.line("%sif (!/^[a-zA-Z0-9_-]{1,64}$/.test(_route)) throw FariError.render('invalid link route');", in)
		props = append(props, "route: _route")
		if prm, ok := attrs["params"]; ok {
			props = append(props, "params: "+e.jsValue(prm))
		}
		props = append(props, "text: "+inlineText)
		if cur, ok := attrs["aria-current"]; ok {
			props = append(props, "current: "+e.jsValue(cur))
		}
		if ext, ok := attrs["external"]; ok {
			props = append(props, "external: "+e.jsValue(ext))
		}
	case "form":
		// label + binding + children
	case "label":
		props = append(props, "forKey: "+e.jsValue(attrs["for"]), "text: "+inlineText)
	case "input":
		props = append(props, "inputKind: "+e.jsValue(attrs["type"]), "value: "+e.jsValue(attrs["value"]))
		if ph, ok := attrs["placeholder"]; ok {
			props = append(props, "placeholder: "+e.jsValue(ph))
		}
		if mn, ok := attrs["min"]; ok {
			props = append(props, "min: "+e.jsValue(mn))
		}
		if mx, ok := attrs["max"]; ok {
			props = append(props, "max: "+e.jsValue(mx))
		}
		if stp, ok := attrs["step"]; ok {
			props = append(props, "step: "+e.jsValue(stp))
		}
		props = append(props, "disabled: "+disabledExpr)
	case "select":
		opts := attrs["options"].([]any)
		var optsExpr string
		if opts[0] == "enum_options" {
			cd := e.choices[opts[1].(string)]
			items := make([]string, len(cd.Variants))
			for i, vr := range cd.Variants {
				q := jsQuote(vr.Name)
				items[i] = fmt.Sprintf("Object.freeze({ value: %s, label: %s, disabled: false })", q, q)
			}
			optsExpr = "Object.freeze([" + strings.Join(items, ", ") + "])"
		} else {
			optsExpr = fmt.Sprintf("Object.freeze(%s.map((_o) => Object.freeze({ value: _o.value, label: _o.label, disabled: Boolean(_o.disabled) })))", e.jsPath(opts[1].(string)))
		}
		props = append(props, "value: "+e.jsValue(attrs["value"]), "options: "+optsExpr, "disabled: "+disabledExpr)
	case "checkbox":
		props = append(props, "checked: "+e.jsValue(attrs["checked"]), "disabled: "+disabledExpr)
	case "table", "thead", "tbody", "tr":
		// handled below
	case "th":
		props = append(props, "scope: "+e.jsValue(attrs["scope"]), "text: "+inlineText)
		if srt, ok := attrs["sort"]; ok {
			e.line("%sconst _sort = String(%s).toLowerCase();", in, e.jsValue(srt))
			e.line("%sif (_sort !== 'none' && _sort !== 'ascending' && _sort !== 'descending') throw FariError.render('invalid sort direction');", in)
			props = append(props, "sort: _sort")
		}
	case "td":
		if cs, ok := attrs["colspan"]; ok {
			props = append(props, "colspan: "+e.jsValue(cs))
		}
		if inlineText != "" {
			props = append(props, "text: "+inlineText)
		}
	case "dialog":
		props = append(props, "open: "+e.jsValue(attrs["open"]), "modal: "+e.jsValue(attrs["modal"]))
	case "svg":
		if w, ok := attrs["width"]; ok {
			props = append(props, "width: "+e.jsValue(w))
		}
		if h, ok := attrs["height"]; ok {
			props = append(props, "height: "+e.jsValue(h))
		}
		props = append(props, "viewBox: "+e.jsValue(attrs["viewBox"]))
		if par, ok := attrs["preserveAspectRatio"]; ok {
			props = append(props, "preserveAspectRatio: "+e.jsValue(par))
		}
		if hid, ok := attrs["hidden"]; ok {
			props = append(props, "hidden: "+e.jsValue(hid))
		} else {
			props = append(props, "hidden: false")
		}
		for _, k := range []string{"fill", "stroke", "strokeWidth", "opacity", "strokeLinecap", "strokeLinejoin"} {
			if v, ok := attrs[k]; ok {
				props = append(props, k+": "+e.jsValue(v))
			}
		}
	case "svg_rect":
		for _, k := range []string{"x", "y", "width", "height", "rx", "ry", "fill", "stroke", "strokeWidth", "opacity"} {
			if v, ok := attrs[k]; ok {
				props = append(props, k+": "+e.jsValue(v))
			}
		}
	case "svg_circle":
		for _, k := range []string{"cx", "cy", "r", "fill", "stroke", "strokeWidth", "opacity"} {
			if v, ok := attrs[k]; ok {
				props = append(props, k+": "+e.jsValue(v))
			}
		}
	case "svg_line":
		for _, k := range []string{"x1", "y1", "x2", "y2", "stroke", "strokeWidth", "opacity", "strokeLinecap"} {
			if v, ok := attrs[k]; ok {
				props = append(props, k+": "+e.jsValue(v))
			}
		}
	case "svg_path":
		e.line("%sconst _svgD = String(%s);", in, e.jsValue(attrs["d"]))
		e.line("%sif (!/^[MmLlHhVvCcSsQqTtAaZz0-9., +-]{1,1024}$/.test(_svgD)) throw FariError.render('invalid svg path d');", in)
		props = append(props, "d: _svgD")
		for _, k := range []string{"fill", "stroke", "strokeWidth", "opacity", "strokeLinecap", "strokeLinejoin"} {
			if v, ok := attrs[k]; ok {
				props = append(props, k+": "+e.jsValue(v))
			}
		}
	case "svg_text":
		for _, k := range []string{"x", "y", "textAnchor", "fontSize", "fill", "opacity"} {
			if v, ok := attrs[k]; ok {
				props = append(props, k+": "+e.jsValue(v))
			}
		}
		props = append(props, "text: "+inlineText)
	case "svg_g":
		for _, k := range []string{"fill", "stroke", "strokeWidth", "opacity", "transform"} {
			if v, ok := attrs[k]; ok {
				props = append(props, k+": "+e.jsValue(v))
			}
		}
	}

	if len(n) > 4 {
		if kind == "input" {
			e.line("%slet _bindingSlot = undefined;", in)
			e.line("%slet _eventSlots = undefined;", in)
			subIn := in
			if hasDisabled {
				e.line("%sif (!_disabled) {", in)
				subIn = in + "  "
			}
			e.line("%sconst _evMap = {};", subIn)
			for _, rawAct := range n[4:] {
				a := rawAct.([]any)
				evName := "activate"
				if len(a) > 2 {
					evName = a[2].(string)
				}
				vfExpr := "undefined"
				if len(a) > 3 {
					vfExpr = jsQuote(a[3].(string))
				}
				actExpr := e.jsIntentExpr(a)
				e.slotsSeq++
				sVar := fmt.Sprintf("_s%d", e.slotsSeq)
				e.line("%sconst %s = _surfAddBinding(_bindings, _nodeKey, %s, %s, %s);", subIn, sVar, jsQuote(evName), vfExpr, actExpr)
				e.line("%s_evMap[%s] = %s;", subIn, jsQuote(evName), sVar)
				e.line("%sif (_bindingSlot === undefined) _bindingSlot = %s;", subIn, sVar)
			}
			e.line("%s_eventSlots = Object.freeze(_evMap);", subIn)
			if hasDisabled {
				e.line("%s}", in)
			}
			props = append(props, "bindingSlot: _bindingSlot", "eventSlots: _eventSlots")
		} else {
			a := n[4].([]any)
			evName := "activate"
			if len(a) > 2 {
				evName = a[2].(string)
			}
			vfExpr := "undefined"
			if len(a) > 3 {
				vfExpr = jsQuote(a[3].(string))
			}
			actExpr := e.jsIntentExpr(a)
			if hasDisabled {
				e.line("%slet _slot = undefined;", in)
				e.line("%sif (!_disabled) { _slot = _surfAddBinding(_bindings, _nodeKey, %s, %s, %s); }", in, jsQuote(evName), vfExpr, actExpr)
			} else {
				e.line("%sconst _slot = _surfAddBinding(_bindings, _nodeKey, %s, %s, %s);", in, jsQuote(evName), vfExpr, actExpr)
			}
			props = append(props, "bindingSlot: _slot")
		}
	}

	childrenExpr := "Object.freeze([])"
	switch kind {
	case "group", "landmark", "disclosure", "form", "table", "thead", "tbody", "tr", "td", "dialog", "svg", "svg_g":
		hasChildElements := false
		for _, ch := range children {
			cn := ch.([]any)
			if cn[0] != "text" {
				hasChildElements = true
				break
			}
		}
		if hasChildElements {
			if kind == "svg" {
				e.line("%sconst _svgStart_%d = _st.elements;", in, depth)
			}
			childVar := fmt.Sprintf("_children_%d", depth)
			e.line("%sconst %s = [];", in, childVar)
			e.emitBodyNodesJS(children, childVar, depth+1, in)
			if kind == "svg" {
				e.line("%sif (_st.elements - _svgStart_%d > %d) throw FariError.budget('svg children exceed %d');", in, depth, e.prog.Limits.MaxSvgChildren, e.prog.Limits.MaxSvgChildren)
			}
			childrenExpr = fmt.Sprintf("Object.freeze(%s)", childVar)
		}
	}
	props = append(props, "children: "+childrenExpr)

	e.line("%s%s.push(Object.freeze({ %s }));", in, targetArr, strings.Join(props, ", "))
	e.line("%s}", indent)
}

func (e *jsSurfEmitter) tsSurfType(t spec.Type) string {
	u := e.unwrap(t)
	switch x := u.(type) {
	case *spec.TPrim:
		if x.Kind == spec.PrimBool {
			return "boolean"
		}
	case *spec.TQuantity:
		return ClassifyNumericRange(x.Low, x.High, x.Dim).JSType
	case *spec.TBytes:
		return "string"
	case *spec.TSeq:
		return fmt.Sprintf("readonly (%s)[]", e.tsSurfType(x.Elem))
	case *spec.TNominal:
		return jsPascalIdent(x.ID.Name)
	}
	return "unknown"
}

func (e *jsSurfEmitter) emitSurfaceDTS() {
	b := &e.dts
	b.WriteString("// Code generated by fari4/codegen.EmitJSSurface; DO NOT EDIT.\n")
	fmt.Fprintf(b, "// Source SHA256: %s\n", e.sourceDigest)
	fmt.Fprintf(b, "// Contract SHA256: %s\n\n", e.planDigest)
	fmt.Fprintf(b, "export declare const FARI_TARGET: %s;\n", jsQuote(string(spec.TargetJS)))
	fmt.Fprintf(b, "export declare const FARI_ABI: %s;\n", jsQuote(e.prog.ABI))
	fmt.Fprintf(b, "export declare const FARI_PROFILE: %s;\n", jsQuote(e.prog.Profile))
	fmt.Fprintf(b, "export declare const FARI_ENTRY: %s;\n", jsQuote(e.prog.Entry))
	fmt.Fprintf(b, "export declare const SOURCE_SHA256: %s;\n", jsQuote(e.sourceDigest))
	fmt.Fprintf(b, "export declare const FARI_CONTRACT_SHA256: %s;\n", jsQuote(e.planDigest))
	b.WriteString("export declare const PLAN_JSON: string;\n\n")
	b.WriteString("export declare class FariError extends Error {\n  readonly code: string;\n  readonly path: string;\n}\n\n")

	for _, cd := range e.prog.Module.Choices {
		if _, ok := e.planTypes[cd.ID.Name]; !ok {
			continue
		}
		name := jsPascalIdent(cd.ID.Name)
		if !e.isTaggedChoice(cd) {
			lits := make([]string, len(cd.Variants))
			for i, v := range cd.Variants {
				lits[i] = jsQuote(v.Name)
			}
			fmt.Fprintf(b, "export type %s = %s;\n", name, strings.Join(lits, " | "))
		} else {
			members := make([]string, len(cd.Variants))
			for i, v := range cd.Variants {
				if len(v.Fields) == 0 {
					members[i] = fmt.Sprintf("Readonly<{ readonly tag: %s }>", jsQuote(v.Name))
				} else {
					fs := make([]string, 0, len(v.Fields)+1)
					fs = append(fs, fmt.Sprintf("readonly tag: %s", jsQuote(v.Name)))
					for _, f := range v.Fields {
						fs = append(fs, fmt.Sprintf("readonly %s: %s", jsQuote(f.Name), e.tsSurfType(f.Type)))
					}
					members[i] = fmt.Sprintf("Readonly<{ %s }>", strings.Join(fs, "; "))
				}
			}
			fmt.Fprintf(b, "export type %s = %s;\n", name, strings.Join(members, " | "))
		}
		fmt.Fprintf(b, "export declare function validate%s(v: unknown, path?: string): %s;\n\n", name, name)
	}

	for _, rd := range e.prog.Module.Records {
		if _, ok := e.planTypes[rd.ID.Name]; !ok {
			continue
		}
		name := jsPascalIdent(rd.ID.Name)
		fmt.Fprintf(b, "export interface %s {\n", name)
		for _, f := range rd.Fields {
			fmt.Fprintf(b, "  readonly %s: %s;\n", jsQuote(f.Name), e.tsSurfType(f.Type))
		}
		b.WriteString("}\n")
		fmt.Fprintf(b, "export declare function validate%s(v: unknown, path?: string): Readonly<%s>;\n\n", name, name)
	}

	inName := jsPascalIdent(e.prog.Input)
	intentName := jsPascalIdent(e.prog.Intent)
	if !e.isV3() {
		fmt.Fprintf(b, "export interface Binding { readonly slot: number; readonly key: string; readonly intent: %s; }\n", intentName)
		b.WriteString("export type NodeKind = 'group' | 'progress' | 'button' | 'image' | 'text';\n")
		b.WriteString("export interface Node {\n  readonly kind: NodeKind;\n  readonly key: string;\n  readonly classes: readonly string[];\n  readonly label?: string;\n  readonly title?: string;\n  readonly text?: string;\n  readonly value?: number;\n  readonly max?: number;\n  readonly pressed?: boolean;\n  readonly disabled: boolean;\n  readonly bindingSlot?: number;\n  readonly children: readonly Node[];\n}\n")
	} else {
		b.WriteString("export type BindingEvent = 'activate' | 'input' | 'change' | 'submit' | 'dismiss';\n")
		fmt.Fprintf(b, "export interface Binding {\n  readonly slot: number;\n  readonly key: string;\n  readonly event: BindingEvent;\n  readonly valueField?: string;\n  readonly intent: %s;\n}\n", intentName)
		b.WriteString("export interface SelectOption {\n  readonly value: string;\n  readonly label: string;\n  readonly disabled?: boolean;\n}\n")
		b.WriteString("export type NodeKind =\n  | 'group' | 'progress' | 'button' | 'image' | 'text'\n  | 'landmark' | 'heading' | 'pre' | 'code' | 'status' | 'disclosure' | 'link'\n  | 'form' | 'label' | 'input' | 'select' | 'checkbox'\n  | 'table' | 'thead' | 'tbody' | 'tr' | 'th' | 'td'\n  | 'dialog'\n  | 'svg' | 'svg_rect' | 'svg_circle' | 'svg_line' | 'svg_path' | 'svg_text' | 'svg_g'\n  | 'slot';\n")
		b.WriteString("export interface Node {\n  readonly kind: NodeKind;\n  readonly key: string;\n  readonly classes: readonly string[];\n  readonly label?: string;\n  readonly title?: string;\n  readonly text?: string;\n  readonly value?: number | string;\n  readonly max?: number | string;\n  readonly min?: number | string;\n  readonly step?: number;\n  readonly pressed?: boolean;\n  readonly expanded?: boolean;\n  readonly disabled?: boolean;\n  readonly bindingSlot?: number;\n  readonly eventSlots?: Readonly<{ readonly input?: number; readonly change?: number; readonly submit?: number }>;\n  readonly role?: 'main' | 'nav' | 'header' | 'footer' | 'section' | 'article' | 'aside' | 'region' | 'search';\n  readonly level?: 1 | 2 | 3 | 4 | 5 | 6;\n  readonly live?: 'polite' | 'assertive';\n  readonly atomic?: boolean;\n  readonly open?: boolean;\n  readonly modal?: boolean;\n  readonly summary?: string;\n  readonly route?: string;\n  readonly params?: unknown;\n  readonly current?: boolean;\n  readonly external?: boolean;\n  readonly forKey?: string;\n  readonly inputKind?: 'search' | 'text' | 'date' | 'range';\n  readonly placeholder?: string;\n  readonly options?: readonly SelectOption[];\n  readonly checked?: boolean;\n  readonly scope?: 'col' | 'row';\n  readonly sort?: 'none' | 'ascending' | 'descending';\n  readonly colspan?: number;\n  readonly width?: number | string;\n  readonly height?: number | string;\n  readonly viewBox?: string;\n  readonly preserveAspectRatio?: string;\n  readonly hidden?: boolean;\n  readonly fill?: string;\n  readonly stroke?: string;\n  readonly strokeWidth?: number | string;\n  readonly opacity?: number | string;\n  readonly strokeLinecap?: string;\n  readonly strokeLinejoin?: string;\n  readonly x?: number | string;\n  readonly y?: number | string;\n  readonly x1?: number | string;\n  readonly y1?: number | string;\n  readonly x2?: number | string;\n  readonly y2?: number | string;\n  readonly cx?: number | string;\n  readonly cy?: number | string;\n  readonly r?: number | string;\n  readonly rx?: number | string;\n  readonly ry?: number | string;\n  readonly d?: string;\n  readonly textAnchor?: 'start' | 'middle' | 'end';\n  readonly fontSize?: number | string;\n  readonly transform?: string;\n  readonly slotName?: string;\n  readonly slotParam?: string;\n  readonly children: readonly Node[];\n}\n")
	}
	b.WriteString("export interface Frame {\n  readonly nodes: readonly Node[];\n  readonly bindings: readonly Binding[];\n  bindingFor(slot: number): Binding | undefined;\n}\n")
	if e.isV3() {
		fmt.Fprintf(b, "export declare function resolveBinding(binding: Binding, rawValue?: unknown): %s;\n", intentName)
	}
	fmt.Fprintf(b, "export declare function decodeModel(input: string | Uint8Array | unknown): Readonly<%s>;\n", inName)
	fmt.Fprintf(b, "export declare function encodeModel(model: %s): string;\n", inName)
	fmt.Fprintf(b, "export declare function decodeIntent(input: string | Uint8Array | unknown): %s;\n", intentName)
	fmt.Fprintf(b, "export declare function encodeIntent(intent: %s): string;\n", intentName)
	fmt.Fprintf(b, "export declare function render(model: %s): Frame;\n", inName)

	if e.prog.Machine != nil {
		stName := jsPascalIdent(e.prog.Machine.State)
		fmt.Fprintf(b, "export declare function decodeState(input: string | Uint8Array | unknown): %s;\n", stName)
		fmt.Fprintf(b, "export declare function encodeState(state: %s): string;\n", stName)
		fmt.Fprintf(b, "export declare function initialState(): %s;\n", stName)
		fmt.Fprintf(b, "export declare function update(state: %s, event: %s): %s;\n", stName, intentName, stName)
		fmt.Fprintf(b, "export declare class MachineStore {\n  constructor(initial?: %s);\n  getSnapshot(): %s;\n  readonly lastError: string | null;\n  subscribe(listener: (state: %s) => void): () => void;\n  send(event: %s): boolean;\n  dispatch(event: %s): %s;\n  dispatchWithSignal(event: %s, signal?: AbortSignal): %s;\n  reset(): void;\n}\n",
			stName, stName, stName, intentName, intentName, stName, intentName, stName)
	}
}

func (e *jsSurfEmitter) finish() *JSOutput {
	var out bytes.Buffer
	if e.opt.JSDoc {
		out.WriteString("// @ts-check\n")
	}
	out.WriteString("// Code generated by fari4/codegen.EmitJSSurface; DO NOT EDIT.\n")
	fmt.Fprintf(&out, "// Source SHA256: %s\n", e.sourceDigest)
	fmt.Fprintf(&out, "// Contract SHA256: %s\n", e.planDigest)
	if e.opt.Format == JSFormatIIFE {
		out.WriteString("(function (globalScope) {\n")
	}
	out.WriteString("'use strict';\n\n")
	headerLines := bytes.Count(out.Bytes(), []byte("\n"))
	out.Write(e.body.Bytes())

	if e.opt.Format == JSFormatCJS {
		out.WriteString("module.exports = Object.freeze({\n")
		for _, name := range e.exports {
			fmt.Fprintf(&out, "  %s,\n", name)
		}
		out.WriteString("});\n")
	} else if e.opt.Format == JSFormatIIFE {
		fmt.Fprintf(&out, "globalScope[%s] = Object.freeze({\n", jsQuote(e.opt.Global))
		for _, name := range e.exports {
			fmt.Fprintf(&out, "  %s,\n", name)
		}
		out.WriteString("});\n")
		out.WriteString("})(typeof globalThis !== 'undefined' ? globalThis : this);\n")
	}

	res := &JSOutput{
		Code:               out.Bytes(),
		SourceSHA256:       e.sourceDigest,
		FARIContractSHA256: e.planDigest,
		PlanJSON:           bytes.Clone(e.prog.PlanJSON),
	}
	if e.opt.EmitDTS {
		res.DTS = e.dts.Bytes()
	}
	if e.opt.SourceMap {
		srcName := e.opt.SourceFile
		if srcName == "" {
			srcName = e.prog.Entry + ".fari"
		}
		res.SourceMap = buildVLQSourceMap(srcName, headerLines, nil)
	}
	return res
}
