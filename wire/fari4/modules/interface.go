// Package modules resolves pinned Fari 4 library interfaces. A caller sees
// exported contracts only. A build also verifies each provider in isolation.
package modules

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

const ABI = "fari.go_library/1"

// Interface keeps source provenance outside the digest of the public ABI.
// Contract contains neither filesystem paths nor implementation bodies.
type Interface struct {
	SourceDigest    string   `json:"source_digest"`
	InterfaceDigest string   `json:"interface_digest"`
	Contract        Contract `json:"contract"`
}

type Contract struct {
	ABI           string          `json:"abi"`
	Module        string          `json:"module"`
	Target        spec.TargetKind `json:"target"`
	Profile       string          `json:"profile"`
	ProfileDigest string          `json:"profile_digest"`
	Ownership     string          `json:"ownership"`
	Imports       []Pin           `json:"imports,omitempty"`
	Types         []Alias         `json:"types,omitempty"`
	Protocols     []Protocol      `json:"protocols,omitempty"`
	Functions     []Function      `json:"functions,omitempty"`
}

type Pin struct {
	Module string `json:"module"`
	Digest string `json:"interface_digest"`
}

type Alias struct {
	Name string `json:"name"`
	Type Value  `json:"type"`
}

// Value is a closed, reusable ABI type. Args contains inclusive bounds or
// (rate, channels, frames) for signed interleaved 16-bit PCM.
type Value struct {
	Kind string   `json:"kind"`
	Args []uint64 `json:"args,omitempty"`
}

type Function struct {
	Name     string           `json:"name"`
	Decision bool             `json:"decision"`
	Args     []Value          `json:"args"`
	Return   Value            `json:"return"`
	Effects  spec.EffectRow   `json:"effects"`
	Cost     spec.CostSummary `json:"cost"`
}

type Protocol struct {
	Name        string       `json:"name"`
	Roles       []string     `json:"roles"`
	Transitions []Transition `json:"transitions"`
	Terminals   []string     `json:"terminals"`
}

type Transition struct {
	From     string `json:"from"`
	Deadline bool   `json:"deadline"`
	Sender   string `json:"sender"`
	Receiver string `json:"receiver"`
	Act      string `json:"act"`
	Payload  *Value `json:"payload,omitempty"`
	CodecID  string `json:"codec_id,omitempty"`
	RefLabel string `json:"ref_label,omitempty"`
	To       string `json:"to"`
}

func digest(v any) string {
	// Both Contract and Profile contain only JSON values. encoding/json
	// orders string map keys, including the primitive work table.
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func publish(mod *spec.ModuleIR, pins []Pin) (Interface, error) {
	p := mod.Profile
	c := Contract{ABI: ABI, Module: mod.Module, Target: p.Target, Profile: p.Name,
		ProfileDigest: digest(p), Ownership: "reusable", Imports: pins}
	for _, td := range mod.Types {
		if !td.Export {
			continue
		}
		if td.Opaque || len(td.Params) != 0 {
			return Interface{}, spec.NewDiag(spec.ErrTarget, td.Span, "module ABI requires a transparent, closed type alias")
		}
		v, err := publicType(td.Body, td.Span)
		if err != nil {
			return Interface{}, err
		}
		c.Types = append(c.Types, Alias{td.ID.Name, v})
	}
	for _, pr := range mod.Protocols {
		if !pr.Export {
			continue
		}
		if len(pr.Params) != 0 {
			return Interface{}, spec.NewDiag(spec.ErrTarget, pr.Span, "module ABI requires a closed protocol")
		}
		protocol := Protocol{Name: pr.ID.Name, Roles: pr.Roles, Terminals: pr.Terminals}
		for _, tr := range pr.Transitions {
			t := Transition{From: tr.From, Deadline: tr.Deadline, Sender: tr.Sender, Receiver: tr.Receiver, Act: tr.Act,
				CodecID: tr.CodecID, RefLabel: tr.RefLabel, To: tr.To}
			if tr.Payload != nil {
				v, err := publicType(tr.Payload, tr.Span)
				if err != nil {
					return Interface{}, err
				}
				t.Payload = &v
			}
			protocol.Transitions = append(protocol.Transitions, t)
		}
		c.Protocols = append(c.Protocols, protocol)
	}
	for _, rf := range mod.Refrains {
		if !rf.Effects.IsPure() || rf.Control.HasLatentSink || rf.Control.InActorHandler || rf.Control.ReadsPrevious || rf.Control.SendsMessage {
			return Interface{}, spec.NewDiag(spec.ErrEffect, rf.Span, "module ABI requires pure functions, %s has effects %s", rf.Name, rf.Effects)
		}
		if !rf.Export {
			continue
		}
		if rf.IsRecursive || len(rf.Params)+len(rf.Where) != 0 {
			return Interface{}, spec.NewDiag(spec.ErrTarget, rf.Span, "module ABI requires monomorphic nonrecursive exports")
		}
		ret, err := publicType(rf.Ret, rf.Span)
		if err != nil {
			return Interface{}, err
		}
		fn := Function{Name: rf.Name, Decision: rf.IsDecision, Args: make([]Value, len(rf.Args)), Return: ret, Effects: rf.Effects, Cost: rf.Cost.Materialize()}
		for i, arg := range rf.Args {
			fn.Args[i], err = publicType(arg.Type, arg.Span)
			if err != nil {
				return Interface{}, err
			}
		}
		c.Functions = append(c.Functions, fn)
	}
	sort.Slice(c.Types, func(i, j int) bool { return c.Types[i].Name < c.Types[j].Name })
	sort.Slice(c.Protocols, func(i, j int) bool { return c.Protocols[i].Name < c.Protocols[j].Name })
	sort.Slice(c.Functions, func(i, j int) bool { return c.Functions[i].Name < c.Functions[j].Name })
	return Interface{SourceDigest: mod.Interface.SourceDigest, InterfaceDigest: digest(c), Contract: c}, nil
}

func publicType(typ spec.Type, span spec.Span) (Value, error) {
	var v Value
	var args []spec.NatExpr
	switch t := spec.Deref(typ).(type) {
	case *spec.TPrim:
		if t.Kind == spec.PrimBool {
			v.Kind = "Bool"
		}
	case *spec.TQuantity:
		if t.Dim.IsOne() {
			v.Kind = "Range"
			args = []spec.NatExpr{t.Low, t.High}
		}
	case *spec.TBytes:
		switch t.Kind {
		case spec.BytesAscii:
			v.Kind = "Ascii"
		case spec.BytesUtf8:
			v.Kind = "Utf8"
		}
		args = []spec.NatExpr{t.Low, t.High}
	case *spec.TAudio:
		if t.Kind == "PCM" {
			v.Kind = "PCM"
			args = []spec.NatExpr{t.Rate, t.Channels, t.Frames}
		}
	}
	for _, arg := range args {
		n, ok := arg.IsConst()
		if !ok || !n.IsUint64() {
			v.Kind = ""
			break
		}
		v.Args = append(v.Args, n.Uint64())
	}
	if v.Kind == "" {
		return Value{}, spec.NewDiag(spec.ErrTarget, span, "unsupported module ABI type %s", typ)
	}
	_, err := v.resolve(span)
	return v, err
}

// resolve validates shape and bounds before creating any checked types from
// disk. The same PCM admission policy is used by the Go emitter.
func (v Value) resolve(span spec.Span) (spec.Type, error) {
	a := v.Args
	switch {
	case v.Kind == "Bool" && len(a) == 0:
		return &spec.TPrim{Kind: spec.PrimBool}, nil
	case v.Kind == "PCM" && len(a) == 3:
		t := &spec.TAudio{Kind: "PCM", Rate: spec.NatConst(a[0]), Channels: spec.NatConst(a[1]), Frames: spec.NatConst(a[2])}
		if d := codegen.CheckGoPCM(t, span); d != nil {
			return nil, d
		}
		return t, nil
	case len(a) == 2 && a[0] <= a[1]:
		lo, hi := spec.NatConst(a[0]), spec.NatConst(a[1])
		switch v.Kind {
		case "Range":
			return spec.NewRange(lo, hi), nil
		case "Ascii":
			return &spec.TBytes{Kind: spec.BytesAscii, Low: lo, High: hi}, nil
		case "Utf8":
			return &spec.TBytes{Kind: spec.BytesUtf8, Low: lo, High: hi}, nil
		}
	}
	return nil, spec.NewDiag(spec.ErrTarget, span, "invalid module ABI type %s%v", v.Kind, v.Args)
}

func reservedValueType(name string) bool {
	switch name {
	case "Bool", "UInt", "Range", "Ascii", "Utf8", "Text", "PCM":
		return true
	}
	return false
}

func (v Value) expr(span spec.Span) *spec.NamedTypeExpr {
	// Resolve against the built-in constructors even if the caller has a
	// local nominal declaration with a matching name.
	t := &spec.NamedTypeExpr{Module: "builtin", Name: v.Kind, Span: span}
	for _, n := range v.Args {
		raw := strconv.FormatUint(n, 10)
		t.Args = append(t.Args, spec.StaticArgAST{Nat: &spec.NatAST{Op: "const", Value: raw, Span: span}, Raw: raw, Span: span})
	}
	return t
}
