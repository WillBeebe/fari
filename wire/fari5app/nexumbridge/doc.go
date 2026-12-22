// Package nexumbridge implements the optional Fari-side Nexum v3.7.0 Evidence &
// Verification Adapter (N1 + N2) for Fari 5 Application IR programs.
//
// Architectural boundary: core compiler, evaluator, emitter, UI, and assessment
// packages under wire/fari5app/{ir,caps,frontend,eval,emitgo,emitjs,emitpy,emitotp,profiles,ui,assess}
// MUST remain completely free of github.com/WillBeebe/nexum dependencies so
// bootstrap and standalone runtimes stay separable. Only nexumbridge bridges
// fari.replay-evidence/1 bundles with nex.VerifyRequiredMethod and
// consequence.Replay.
package nexumbridge
