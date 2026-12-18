package codegen

import (
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/surface"
)

// Generate the public plan's record, enum, and tagged-choice encodings. The
// library emitter keeps fields private, so encoding/json's default reflection
// would silently turn each record (and each bound intent) into {}.
func (e *htmlEmitter) emitHTMLCodecs() {
	for _, cd := range e.mod.Choices {
		if _, ok := e.modelTypes[cd.ID.Name]; !ok {
			continue
		}
		name := exportIdent(cd.ID.Name)
		enum := isNullaryChoice(cd)
		disc := "v.tag"
		if enum {
			disc = "v"
		}
		e.line("func (v %s) f4Case() string {switch %s {", name, disc)
		for i, variant := range cd.Variants {
			e.line("case %d:return %q", i+1, variant.Name)
		}
		e.line("};return \"\"}")
		machineValue := e.machine != nil && (cd.ID.Name == e.intentDef || cd.ID.Name == e.machine.State)
		tagged := !enum || name == e.intent || machineValue
		e.line("func (v %s) MarshalJSON()([]byte,error){", name)
		e.line("if err:=v.Validate();err!=nil{return nil,err}")
		if tagged {
			e.line("switch v.f4Case(){")
			for _, variant := range cd.Variants {
				e.line("case %q:", variant.Name)
				e.encodeFields(variant.Fields, variant.Name)
			}
			e.line("};return nil,errors.New(\"invalid choice\") }")
		} else {
			e.line("return json.Marshal(v.f4Case()) }")
		}
		e.line("func (v *%s) UnmarshalJSON(raw []byte) error {", name)
		if machineValue {
			e.line("if err:=f4Boundary(raw,%d);err!=nil{return err}", surface.MaxMachineBytes)
		}
		e.line("var tag string")
		if tagged {
			e.line("fields,err:=f4Object(raw);if err!=nil{return err}")
			e.line("if err:=json.Unmarshal(fields[\"tag\"],&tag);err!=nil{return err};delete(fields,\"tag\")")
		} else {
			e.line("if err:=json.Unmarshal(raw,&tag);err!=nil{return err}")
		}
		e.line("var next %s; switch tag {", name)
		for i, variant := range cd.Variants {
			e.line("case %q:", variant.Name)
			if enum {
				e.line("next=%d", i+1)
			} else {
				e.line("next.tag=%d", i+1)
			}
			if tagged {
				e.decodeFields(variant.Fields, variant.Name)
			}
		}
		e.line("default:return errors.New(\"invalid choice tag\") }")
		e.line("if err:=next.Validate();err!=nil{return err};*v=next;return nil }")
	}
	for _, rd := range e.mod.Records {
		if _, ok := e.modelTypes[rd.ID.Name]; !ok {
			continue
		}
		name := exportIdent(rd.ID.Name)
		e.line("func (v %s) MarshalJSON()([]byte,error){", name)
		e.line("if err:=v.Validate();err!=nil{return nil,err}")
		e.encodeFields(rd.Fields, "")
		e.line("}")
		e.line("func (v *%s) UnmarshalJSON(raw []byte)error{", name)
		e.line("fields,err:=f4Object(raw);if err!=nil{return err};var next %s", name)
		e.decodeFields(rd.Fields, "")
		e.line("if err:=next.Validate();err!=nil{return err};*v=next;return nil }")
	}
	e.body.WriteString(htmlJSONHelpers)
}

func memberName(field, variant string) string {
	if variant != "" {
		return lowerIdent(variant) + "_" + lowerIdent(field)
	}
	return lowerIdent(field)
}

func (e *htmlEmitter) encodeFields(fields []spec.FieldIR, variant string) {
	var parts []string
	if variant != "" {
		parts = append(parts, "\"tag\":"+strconv.Quote(variant))
	}
	for _, f := range fields {
		prop := "v." + memberName(f.Name, variant)
		if ty := e.goType(f.Type); strings.HasPrefix(ty, "[]") {
			e.line("if %s==nil {%s=%s{}}", prop, prop, ty)
		}
		parts = append(parts, strconv.Quote(f.Name)+":"+prop)
	}
	e.line("return json.Marshal(map[string]any{%s})", strings.Join(parts, ","))
}

func (e *htmlEmitter) decodeFields(fields []spec.FieldIR, variant string) {
	e.line("if len(fields)!=%d{return errors.New(\"wrong field count\")}", len(fields))
	for _, f := range fields {
		e.line("if err:=json.Unmarshal(fields[%q],&next.%s);err!=nil{return fmt.Errorf(%q,err)}", f.Name, memberName(f.Name, variant), f.Name+": %w")
	}
}

const htmlJSONHelpers = `
// encoding/json normally accepts duplicate keys and replaces malformed
// Unicode. Reject these at the boundary, before any text or identity is lost.
func f4Object(raw []byte)(map[string]json.RawMessage,error){
    d:=json.NewDecoder(bytes.NewReader(raw))
    if tok,err:=d.Token();err!=nil || tok!=json.Delim('{'){return nil,errors.New("expected object")}
    result:=make(map[string]json.RawMessage)
    for d.More(){
        tok,err:=d.Token()
        if err!=nil{return nil,err}
        key,ok:=tok.(string)
        if !ok || result[key]!=nil{return nil,errors.New("duplicate or invalid field")}
        var v json.RawMessage
        if err:=d.Decode(&v);err!=nil{return nil,err}
        if bytes.Equal(v,[]byte("null")) {return nil,errors.New("null is not a surface value")}
        result[key]=v
    }
    _,err:=d.Token()
    return result,err
}

func f4Budget(v any, limit int) error {
    raw,err:=json.Marshal(v)
    if err!=nil{return err}
    return f4Boundary(raw,limit)
}

func f4Boundary(raw []byte, limit int)error{
    if len(raw)>limit {return errors.New("surface value exceeds byte limit")}
    if !utf8.Valid(raw) || !json.Valid(raw) {return errors.New("invalid UTF-8 or JSON")}
    // JSON syntax has already been checked. Only real escapes can start
    // with an unpaired backslash. Skip pairs representing literal slashes.
    inString:=false
    for i:=0;i<len(raw);i++ {
        if raw[i]=='"' {inString=!inString}
        if !inString && raw[i]=='n' {return errors.New("null is not a surface value")}
        if raw[i]!='\\' {continue}
        i++
        if raw[i]=='r' {return errors.New("carriage return in surface value")}
        if raw[i]!='u' {continue}
        n,_:=strconv.ParseUint(string(raw[i+1:i+5]),16,16)
        i+=4
        if n==0 || n==13 {return errors.New("NUL or carriage return in surface value")}
        if n<0xd800 || n>0xdfff {continue}
        if n>=0xdc00 || i+6>=len(raw) || raw[i+1]!='\\' || raw[i+2]!='u' {return errors.New("unpaired surrogate")}
        lo,_:=strconv.ParseUint(string(raw[i+3:i+7]),16,16)
        if lo<0xdc00 || lo>0xdfff {return errors.New("unpaired surrogate")}
        i+=6
    }
    return nil
}
`
