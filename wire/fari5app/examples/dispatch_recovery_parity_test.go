package examples

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

//go:embed dispatch_recovery.fari
var dispatchRecoverySource []byte

type canonicalAdvanceSnapshot struct {
	Work    oracleWork     `json:"work"`
	Effects []oracleEffect `json:"effects,omitempty"`
	Failure *oracleFailure `json:"failure,omitempty"`
}

func makeAdvanceHashes(w oracleWork, r *oracleReceipt) map[string]string {
	rHash := ""
	if r != nil {
		if raw, err := json.Marshal(r); err == nil {
			rHash = oracleID(string(raw))
		}
	}
	return map[string]string{
		"receipt_hash":        rHash,
		"failure_id":          oracleID(w.ID, fmt.Sprint(w.Attempt)),
		"retry_effect_id":     oracleID(w.ID, fmt.Sprint(w.Attempt+1), "retry"),
		"escalated_effect_id": oracleID(w.ID, "escalated"),
		"deadline_rfc3339":    w.Deadline.Format(time.RFC3339),
	}
}

func toEvalWorkRequest(req oracleRequest) eval.Value {
	return eval.RecordVal("WorkRequest",
		eval.NamedValue{Name: "seat", Value: eval.StringVal(req.Seat)},
		eval.NamedValue{Name: "wake_key", Value: eval.StringVal(req.WakeKey)},
		eval.NamedValue{Name: "body", Value: eval.StringVal(req.Body)},
		eval.NamedValue{Name: "family", Value: eval.StringVal(req.Family)},
		eval.NamedValue{Name: "priority", Value: eval.StringVal(req.Priority)},
		eval.NamedValue{Name: "required_receipt_id", Value: eval.StringVal(req.RequiredReceiptID)},
		eval.NamedValue{Name: "fault_kind", Value: eval.StringVal(req.FaultKind)},
		eval.NamedValue{Name: "fault_subject", Value: eval.StringVal(req.FaultSubject)},
		eval.NamedValue{Name: "timeout_ns", Value: eval.Int64Val(int64(req.Timeout))},
	)
}

func timeToNS(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func nsToTime(ns int64) time.Time {
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}

func toEvalWork(w oracleWork) eval.Value {
	return eval.RecordVal("Work",
		eval.NamedValue{Name: "wake_key", Value: eval.StringVal(w.WakeKey)},
		eval.NamedValue{Name: "id", Value: eval.StringVal(w.ID)},
		eval.NamedValue{Name: "body", Value: eval.StringVal(w.Body)},
		eval.NamedValue{Name: "family", Value: eval.StringVal(w.Family)},
		eval.NamedValue{Name: "fault_kind", Value: eval.StringVal(w.FaultKind)},
		eval.NamedValue{Name: "fault_subject", Value: eval.StringVal(w.FaultSubject)},
		eval.NamedValue{Name: "priority", Value: eval.StringVal(w.Priority)},
		eval.NamedValue{Name: "status", Value: eval.StringVal(w.Status)},
		eval.NamedValue{Name: "attempt", Value: eval.Int64Val(int64(w.Attempt))},
		eval.NamedValue{Name: "created_ns", Value: eval.Int64Val(timeToNS(w.Created))},
		eval.NamedValue{Name: "timeout_ns", Value: eval.Int64Val(int64(w.Timeout))},
		eval.NamedValue{Name: "deadline_ns", Value: eval.Int64Val(timeToNS(w.Deadline))},
		eval.NamedValue{Name: "receipt_hash", Value: eval.StringVal(w.ReceiptHash)},
		eval.NamedValue{Name: "evidence", Value: eval.StringVal(w.Evidence)},
		eval.NamedValue{Name: "healthy_since_ns", Value: eval.Int64Val(timeToNS(w.HealthySince))},
		eval.NamedValue{Name: "verify_after_ns", Value: eval.Int64Val(timeToNS(w.VerifyAfter))},
	)
}

func decodeEvalWork(v eval.Value) oracleWork {
	return oracleWork{
		WakeKey:      fieldByName(v.Fields, "wake_key").StrVal,
		ID:           fieldByName(v.Fields, "id").StrVal,
		Body:         fieldByName(v.Fields, "body").StrVal,
		Family:       fieldByName(v.Fields, "family").StrVal,
		FaultKind:    fieldByName(v.Fields, "fault_kind").StrVal,
		FaultSubject: fieldByName(v.Fields, "fault_subject").StrVal,
		Priority:     fieldByName(v.Fields, "priority").StrVal,
		Status:       fieldByName(v.Fields, "status").StrVal,
		Attempt:      int(fieldByName(v.Fields, "attempt").IntVal),
		Created:      nsToTime(fieldByName(v.Fields, "created_ns").IntVal),
		Timeout:      time.Duration(fieldByName(v.Fields, "timeout_ns").IntVal),
		Deadline:     nsToTime(fieldByName(v.Fields, "deadline_ns").IntVal),
		ReceiptHash:  fieldByName(v.Fields, "receipt_hash").StrVal,
		Evidence:     fieldByName(v.Fields, "evidence").StrVal,
		HealthySince: nsToTime(fieldByName(v.Fields, "healthy_since_ns").IntVal),
		VerifyAfter:  nsToTime(fieldByName(v.Fields, "verify_after_ns").IntVal),
	}
}

func toEvalReceiptOpt(r *oracleReceipt) eval.Value {
	if r == nil {
		return eval.OptionNone()
	}
	return eval.OptionSome(eval.RecordVal("Receipt",
		eval.NamedValue{Name: "id", Value: eval.StringVal(r.ID)},
		eval.NamedValue{Name: "attempt", Value: eval.Int64Val(int64(r.Attempt))},
		eval.NamedValue{Name: "status", Value: eval.StringVal(r.Status)},
		eval.NamedValue{Name: "evidence", Value: eval.StringVal(r.Evidence)},
		eval.NamedValue{Name: "at_ns", Value: eval.Int64Val(timeToNS(r.At))},
		eval.NamedValue{Name: "session", Value: eval.StringVal(r.Session)},
	))
}

func toEvalObs(obs []oracleObservation) eval.Value {
	elems := make([]eval.Value, len(obs))
	for i, o := range obs {
		elems[i] = eval.RecordVal("Observation",
			eval.NamedValue{Name: "kind", Value: eval.StringVal(o.Kind)},
			eval.NamedValue{Name: "subject", Value: eval.StringVal(o.Subject)},
			eval.NamedValue{Name: "severity", Value: eval.StringVal(o.Severity)},
		)
	}
	return eval.SeqVal(uint64(len(elems)), elems...)
}

func toEvalHashes(h map[string]string) eval.Value {
	return eval.RecordVal("AdvanceHashes",
		eval.NamedValue{Name: "receipt_hash", Value: eval.StringVal(h["receipt_hash"])},
		eval.NamedValue{Name: "failure_id", Value: eval.StringVal(h["failure_id"])},
		eval.NamedValue{Name: "retry_effect_id", Value: eval.StringVal(h["retry_effect_id"])},
		eval.NamedValue{Name: "escalated_effect_id", Value: eval.StringVal(h["escalated_effect_id"])},
		eval.NamedValue{Name: "deadline_rfc3339", Value: eval.StringVal(h["deadline_rfc3339"])},
	)
}

func decodeEvalAdvanceOutput(v eval.Value) canonicalAdvanceSnapshot {
	out := canonicalAdvanceSnapshot{
		Work: decodeEvalWork(fieldByName(v.Fields, "work")),
	}
	effs := fieldByName(v.Fields, "effects").Elems
	for _, ev := range effs {
		out.Effects = append(out.Effects, oracleEffect{
			Attempt:  int(fieldByName(ev.Fields, "attempt").IntVal),
			ID:       fieldByName(ev.Fields, "id").StrVal,
			Kind:     fieldByName(ev.Fields, "kind").StrVal,
			Body:     fieldByName(ev.Fields, "body").StrVal,
			WorkID:   fieldByName(ev.Fields, "work_id").StrVal,
			Priority: fieldByName(ev.Fields, "priority").StrVal,
		})
	}
	failOpt := fieldByName(v.Fields, "failure")
	if failOpt.IsSome && failOpt.Inner != nil {
		fv := *failOpt.Inner
		out.Failure = &oracleFailure{
			ID:       fieldByName(fv.Fields, "id").StrVal,
			WorkID:   fieldByName(fv.Fields, "work_id").StrVal,
			Family:   fieldByName(fv.Fields, "family").StrVal,
			Reason:   fieldByName(fv.Fields, "reason").StrVal,
			Evidence: fieldByName(fv.Fields, "evidence").StrVal,
			At:       nsToTime(fieldByName(fv.Fields, "at_ns").IntVal),
		}
	}
	return out
}

type advanceStep struct {
	name    string
	receipt *oracleReceipt
	obs     []oracleObservation
	now     time.Time
}

type dispatchTraceCase struct {
	name  string
	req   oracleRequest
	start time.Time
	steps []advanceStep
}

func TestDispatchRecoveryCompileAndParity(t *testing.T) {
	cr, diags := frontend.Compile("dispatch_recovery.fari", dispatchRecoverySource)
	if diags.HasErrors() {
		t.Fatalf("frontend.Compile failed: %s", diags.Error())
	}
	formatted, fmtDiags := frontend.Format(dispatchRecoverySource)
	if fmtDiags.HasErrors() {
		t.Fatalf("frontend.Format failed: %s", fmtDiags.Error())
	}
	formatted2, fmtDiags2 := frontend.Format(formatted)
	if fmtDiags2.HasErrors() || !bytes.Equal(formatted, formatted2) {
		t.Fatalf("frontend.Format is not idempotent: %s", fmtDiags2.Error())
	}

	prog := cr.Program
	for _, target := range []caps.TargetKind{caps.TargetGoApp, caps.TargetTestRunner} {
		rep, admDiags := caps.Admit(prog, target)
		if !rep.Admitted || admDiags.HasErrors() {
			t.Fatalf("caps.Admit(%s) rejected dispatch_recovery.fari: %s", target, admDiags.Error())
		}
	}

	goOut, err := emitgo.Emit(prog, emitgo.Options{Package: "dispatchrec", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("emitgo.Emit failed: %v", err)
	}

	// Build standalone Go runner and verify go vet cleanly passes.
	tmp := t.TempDir()
	goDir := filepath.Join(tmp, "go_dispatch")
	pkgDir := filepath.Join(goDir, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(goDir, "go.mod"), []byte("module example.com/dispatchrunner\n\ngo 1.26.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "dispatchrec.go"), goOut.Code, 0o644); err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	baseID := oracleID("seat-alpha", "wake-job-1")
	customID := oracleID("override-id")

	// Build exhaustive scenario table covering EVERY window in dispatchtrack/advance.go.
	cases := []dispatchTraceCase{
		{
			name:  "normal_pending_running_done_and_idempotent",
			start: t0,
			req: oracleRequest{
				Seat: "seat-alpha", WakeKey: "wake-job-1", Body: "run health check",
				Family: "health", Priority: "normal",
			},
			steps: []advanceStep{
				{
					name:    "running_receipt",
					now:     t0.Add(5 * time.Minute),
					receipt: &oracleReceipt{ID: baseID, Attempt: 0, Status: "running", Evidence: "worker started", At: t0.Add(4 * time.Minute), Session: "sess-1"},
				},
				{
					name:    "done_receipt",
					now:     t0.Add(10 * time.Minute),
					receipt: &oracleReceipt{ID: baseID, Attempt: 0, Status: "done", Evidence: "all green", At: t0.Add(10 * time.Minute), Session: "sess-1"},
				},
				{
					name:    "post_done_noop_even_at_timeout",
					now:     t0.Add(24 * time.Hour),
					receipt: &oracleReceipt{ID: baseID, Attempt: 0, Status: "blocked", Evidence: "late block", At: t0.Add(24 * time.Hour), Session: "sess-1"},
				},
			},
		},
		{
			name:  "overdue_priority_now_4h_clamp_and_exact_16h",
			start: t0,
			req: oracleRequest{
				Seat: "seat-alpha", WakeKey: "wake-now", Body: "urgent dispatch",
				Family: "urgent", Priority: "now", RequiredReceiptID: customID, Timeout: 10 * time.Hour,
			},
			steps: []advanceStep{
				{
					name: "one_ns_before_4h_stays_pending",
					now:  t0.Add(4*time.Hour - time.Nanosecond),
				},
				{
					name: "exact_4h_triggers_completion_timeout",
					now:  t0.Add(4 * time.Hour),
				},
			},
		},
		{
			name:  "receipt_validation_duplicate_skew_and_mismatch",
			start: t0,
			req: oracleRequest{
				Seat: "seat-alpha", WakeKey: "wake-job-1", Body: "skew checks",
				Family: "skew",
			},
			steps: []advanceStep{
				{
					name:    "before_created_rejected",
					now:     t0.Add(2 * time.Minute),
					receipt: &oracleReceipt{ID: baseID, Attempt: 0, Status: "running", Evidence: "early clock", At: t0.Add(-time.Nanosecond), Session: "s1"},
				},
				{
					name:    "excess_future_skew_rejected",
					now:     t0.Add(2 * time.Minute),
					receipt: &oracleReceipt{ID: baseID, Attempt: 0, Status: "running", Evidence: "future skew", At: t0.Add(3*time.Minute + time.Nanosecond), Session: "s1"},
				},
				{
					name:    "empty_evidence_rejected",
					now:     t0.Add(2 * time.Minute),
					receipt: &oracleReceipt{ID: baseID, Attempt: 0, Status: "running", Evidence: "   \t ", At: t0.Add(2 * time.Minute), Session: "s1"},
				},
				{
					name:    "exact_1m_skew_accepted",
					now:     t0.Add(2 * time.Minute),
					receipt: &oracleReceipt{ID: baseID, Attempt: 0, Status: "running", Evidence: "ok 1m skew", At: t0.Add(3 * time.Minute), Session: "s1"},
				},
				{
					name:    "duplicate_receipt_ignored",
					now:     t0.Add(3 * time.Minute),
					receipt: &oracleReceipt{ID: baseID, Attempt: 0, Status: "running", Evidence: "ok 1m skew", At: t0.Add(3 * time.Minute), Session: "s1"},
				},
				{
					name:    "wrong_attempt_ignored",
					now:     t0.Add(4 * time.Minute),
					receipt: &oracleReceipt{ID: baseID, Attempt: 1, Status: "done", Evidence: "wrong attempt", At: t0.Add(4 * time.Minute), Session: "s1"},
				},
			},
		},
		{
			name:  "unhealthy_recovery_grace_spacing_minus_1ns_and_missing_obs_reset",
			start: t0,
			req: oracleRequest{
				Seat: "seat-alpha", WakeKey: "wake-fault", Body: "clear disk fault",
				Family: "infra", FaultKind: "disk", FaultSubject: "vol-9",
			},
			steps: []advanceStep{
				{
					name:    "done_enters_verifying_with_20m_grace",
					now:     t0.Add(1 * time.Minute),
					receipt: &oracleReceipt{ID: oracleID("seat-alpha", "wake-fault"), Attempt: 0, Status: "done", Evidence: "repaired", At: t0.Add(1 * time.Minute), Session: "s1"},
				},
				{
					name: "first_healthy_obs_starts_spacing",
					now:  t0.Add(5 * time.Minute),
					obs:  []oracleObservation{{Kind: "disk", Subject: "vol-9", Severity: "info"}},
				},
				{
					name: "minus_1ns_before_10m_spacing_stays_verifying",
					now:  t0.Add(15*time.Minute - time.Nanosecond),
					obs:  []oracleObservation{{Kind: "disk", Subject: "vol-9", Severity: "info"}},
				},
				{
					name: "missing_obs_resets_healthy_since",
					now:  t0.Add(16 * time.Minute),
					obs:  []oracleObservation{{Kind: "net", Subject: "other", Severity: "info"}},
				},
				{
					name:    "grace_expired_while_unobserved_triggers_recovery_unobserved",
					now:     t0.Add(21 * time.Minute),
					receipt: &oracleReceipt{ID: oracleID("seat-alpha", "wake-fault"), Attempt: 0, Status: "running", Evidence: "stale status ignored on verifying", At: t0.Add(21 * time.Minute), Session: "s1"},
				},
			},
		},
		{
			name:  "recovery_failed_vs_two_fresh_healthy_observations",
			start: t0,
			req: oracleRequest{
				Seat: "seat-alpha", WakeKey: "wake-fault-2", Body: "recover db",
				Family: "db", FaultKind: "pg", FaultSubject: "primary",
			},
			steps: []advanceStep{
				{
					name:    "done_with_first_healthy_obs",
					now:     t0.Add(2 * time.Minute),
					receipt: &oracleReceipt{ID: oracleID("seat-alpha", "wake-fault-2"), Attempt: 0, Status: "done", Evidence: "restarted pg", At: t0.Add(2 * time.Minute), Session: "s2"},
					obs:     []oracleObservation{{Kind: "pg", Subject: "primary", Severity: "info"}},
				},
				{
					name: "unhealthy_resets_healthy_since",
					now:  t0.Add(11 * time.Minute),
					obs:  []oracleObservation{{Kind: "pg", Subject: "primary", Severity: "warn"}},
				},
				{
					name: "grace_expired_with_warn_obs_is_recovery_failed",
					now:  t0.Add(22 * time.Minute),
					obs:  []oracleObservation{{Kind: "pg", Subject: "primary", Severity: "warn"}},
				},
				{
					name:    "retry_1_done",
					now:     t0.Add(25 * time.Minute),
					receipt: &oracleReceipt{ID: oracleID("seat-alpha", "wake-fault-2"), Attempt: 1, Status: "done", Evidence: "rebuilt replica", At: t0.Add(25 * time.Minute), Session: "s2"},
					obs:     []oracleObservation{{Kind: "pg", Subject: "primary", Severity: "info"}},
				},
				{
					name: "second_healthy_10m_later_recovers",
					now:  t0.Add(35 * time.Minute),
					obs:  []oracleObservation{{Kind: "pg", Subject: "primary", Severity: "info"}},
				},
			},
		},
		{
			name:  "blocked_retries_1_2_escalation_and_late_completion",
			start: t0,
			req: oracleRequest{
				Seat: "seat-beta", WakeKey: "wake-esc", Body: "migrate schema",
				Family: "schema",
			},
			steps: []advanceStep{
				{
					name:    "attempt_0_blocked_to_retry_1",
					now:     t0.Add(5 * time.Minute),
					receipt: &oracleReceipt{ID: oracleID("seat-beta", "wake-esc"), Attempt: 0, Status: "blocked", Evidence: "lock held", At: t0.Add(5 * time.Minute), Session: "s1"},
				},
				{
					name: "attempt_1_timeout_to_retry_2",
					now:  t0.Add(5*time.Minute + 16*time.Hour),
				},
				{
					name:    "attempt_2_blocked_to_escalated",
					now:     t0.Add(10*time.Minute + 16*time.Hour),
					receipt: &oracleReceipt{ID: oracleID("seat-beta", "wake-esc"), Attempt: 2, Status: "blocked", Evidence: "still locked", At: t0.Add(10*time.Minute + 16*time.Hour), Session: "s3"},
				},
				{
					name: "escalated_ignores_subsequent_timeout",
					now:  t0.Add(48 * time.Hour),
				},
				{
					name:    "late_done_receipt_on_escalated_succeeds",
					now:     t0.Add(49 * time.Hour),
					receipt: &oracleReceipt{ID: oracleID("seat-beta", "wake-esc"), Attempt: 2, Status: "done", Evidence: "manual unblock done", At: t0.Add(49 * time.Hour), Session: "s4"},
				},
			},
		},
	}

	// Build Go harness serialized input & runner to execute all trace cases in compiled Go.
	type goStepIn struct {
		Name    string              `json:"name"`
		Receipt *oracleReceipt      `json:"receipt,omitempty"`
		Obs     []oracleObservation `json:"obs,omitempty"`
		NowNS   int64               `json:"now_ns"`
	}
	type goCaseIn struct {
		Name      string        `json:"name"`
		Req       oracleRequest `json:"req"`
		StartNS   int64         `json:"start_ns"`
		DefaultID string        `json:"default_id"`
		Steps     []goStepIn    `json:"steps"`
	}
	var goCasesIn []goCaseIn
	for _, tc := range cases {
		gci := goCaseIn{
			Name:      tc.name,
			Req:       tc.req,
			StartNS:   tc.start.UnixNano(),
			DefaultID: oracleID(tc.req.Seat, tc.req.WakeKey),
		}
		for _, st := range tc.steps {
			gci.Steps = append(gci.Steps, goStepIn{Name: st.name, Receipt: st.receipt, Obs: st.obs, NowNS: st.now.UnixNano()})
		}
		goCasesIn = append(goCasesIn, gci)
	}
	casesJSON, err := json.Marshal(goCasesIn)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(goDir, "cases.json"), casesJSON, 0o644); err != nil {
		t.Fatal(err)
	}

	mainSrc := `package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	dr "example.com/dispatchrunner/pkg"
)

func idHash(parts ...string) string {
	h := sha256.New()
	for _, s := range parts {
		fmt.Fprintf(h, "%d:%s", len(s), s)
	}
	return hex.EncodeToString(h.Sum(nil))
}

type stepIn struct {
	Name    string     ` + "`json:\"name\"`" + `
	Receipt *receiptIn ` + "`json:\"receipt,omitempty\"`" + `
	Obs     []obsIn    ` + "`json:\"obs,omitempty\"`" + `
	NowNS   int64      ` + "`json:\"now_ns\"`" + `
}
type reqIn struct {
	Seat, WakeKey, Body, Family, Priority, RequiredReceiptID, FaultKind, FaultSubject string
	Timeout                                                                            time.Duration
}
type receiptIn struct {
	ID       string    ` + "`json:\"id\"`" + `
	Attempt  int       ` + "`json:\"attempt\"`" + `
	Status   string    ` + "`json:\"status\"`" + `
	Evidence string    ` + "`json:\"evidence\"`" + `
	At       time.Time ` + "`json:\"at\"`" + `
	Session  string    ` + "`json:\"session\"`" + `
}
type obsIn struct {
	Kind, Subject, Severity string
}
type caseIn struct {
	Name      string   ` + "`json:\"name\"`" + `
	Req       reqIn    ` + "`json:\"req\"`" + `
	StartNS   int64    ` + "`json:\"start_ns\"`" + `
	DefaultID string   ` + "`json:\"default_id\"`" + `
	Steps     []stepIn ` + "`json:\"steps\"`" + `
}

type workOut struct {
	WakeKey      string        ` + "`json:\"wake_key\"`" + `
	ID           string        ` + "`json:\"id\"`" + `
	Body         string        ` + "`json:\"body\"`" + `
	Family       string        ` + "`json:\"family\"`" + `
	FaultKind    string        ` + "`json:\"fault_kind,omitempty\"`" + `
	FaultSubject string        ` + "`json:\"fault_subject,omitempty\"`" + `
	Priority     string        ` + "`json:\"priority,omitempty\"`" + `
	Status       string        ` + "`json:\"status\"`" + `
	Attempt      int           ` + "`json:\"attempt\"`" + `
	Created      time.Time     ` + "`json:\"created\"`" + `
	Timeout      time.Duration ` + "`json:\"timeout\"`" + `
	Deadline     time.Time     ` + "`json:\"deadline\"`" + `
	ReceiptHash  string        ` + "`json:\"receipt_hash,omitempty\"`" + `
	Evidence     string        ` + "`json:\"evidence,omitempty\"`" + `
	HealthySince time.Time     ` + "`json:\"healthy_since,omitempty\"`" + `
	VerifyAfter  time.Time     ` + "`json:\"verify_after,omitempty\"`" + `
}
type effOut struct {
	Attempt  int    ` + "`json:\"attempt\"`" + `
	ID       string ` + "`json:\"id\"`" + `
	Kind     string ` + "`json:\"kind\"`" + `
	Body     string ` + "`json:\"body\"`" + `
	WorkID   string ` + "`json:\"work_id\"`" + `
	Priority string ` + "`json:\"priority\"`" + `
}
type failOut struct {
	ID       string    ` + "`json:\"id\"`" + `
	WorkID   string    ` + "`json:\"work_id\"`" + `
	Family   string    ` + "`json:\"family\"`" + `
	Reason   string    ` + "`json:\"reason\"`" + `
	Evidence string    ` + "`json:\"evidence\"`" + `
	At       time.Time ` + "`json:\"at\"`" + `
}
type snapOut struct {
	Work    workOut  ` + "`json:\"work\"`" + `
	Effects []effOut ` + "`json:\"effects,omitempty\"`" + `
	Failure *failOut ` + "`json:\"failure,omitempty\"`" + `
}
type runResult struct {
	Traces           map[string][]snapOut ` + "`json:\"traces\"`" + `
	P2StateMachineOK bool                 ` + "`json:\"p2_sm_ok\"`" + `
	P2Details        string               ` + "`json:\"p2_details\"`" + `
}

func nsTime(ns int64) time.Time {
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}

func toWorkOut(w dr.Work) workOut {
	return workOut{
		WakeKey:      w.WakeKey,
		ID:           w.Id,
		Body:         w.Body,
		Family:       w.Family,
		FaultKind:    w.FaultKind,
		FaultSubject: w.FaultSubject,
		Priority:     w.Priority,
		Status:       w.Status,
		Attempt:      int(w.Attempt),
		Created:      nsTime(w.CreatedNs),
		Timeout:      time.Duration(w.TimeoutNs),
		Deadline:     nsTime(w.DeadlineNs),
		ReceiptHash:  w.ReceiptHash,
		Evidence:     w.Evidence,
		HealthySince: nsTime(w.HealthySinceNs),
		VerifyAfter:  nsTime(w.VerifyAfterNs),
	}
}

func runP2StateMachineChecks(t0 time.Time) (bool, string) {
	defID := idHash("seat-sm", "wake-sm")
	in := dr.DispatchSMInput{
		Req: dr.WorkRequest{
			Seat: "seat-sm", WakeKey: "wake-sm", Body: "sm job",
			Family: "sm", TimeoutNs: int64(2 * time.Hour),
		},
		NowNs:     t0.UnixNano(),
		DefaultId: defID,
	}

	deny := true
	calls := 0
	host := &dr.F5EffectHandlers{
		OnDeliverFollowup: func(ctx context.Context, eff dr.DispatchEffect) (dr.DispatchDeliveryAck, error) {
			calls++
			if deny {
				return dr.DispatchDeliveryAck{}, errors.New("pre_dispatch_refused")
			}
			return dr.DispatchDeliveryAck{DeliveryId: "dlv-1", EffectId: eff.Id}, nil
		},
		OnDeliverIdemp: func(ctx context.Context, eff dr.DispatchEffect) (dr.DispatchDeliveryAck, error) {
			calls++
			return dr.DispatchDeliveryAck{DeliveryId: "dlv-idemp", EffectId: eff.Id}, nil
		},
	}

	sm, err := dr.InitStateMachine(in, dr.F5Limits{MaxSteps: 2048, MaxCalls: 8, MaxPendingTickets: 8}, host)
	if err != nil {
		return false, fmt.Sprintf("InitStateMachine: %v", err)
	}
	defer sm.Close()

	wBefore := sm.State.Work
	rcptBlocked := dr.Receipt{
		Id: defID, Attempt: 0, Status: "blocked", Evidence: "dependency down",
		AtNs: t0.Add(time.Minute).UnixNano(), Session: "s-sm",
	}
	hashes := dr.AdvanceHashes{
		ReceiptHash:       idHash(fmt.Sprintf("%s-%d-blocked", defID, t0.UnixNano())),
		FailureId:         idHash(defID, "0"),
		RetryEffectId:     idHash(defID, "1", "retry"),
		EscalatedEffectId: idHash(defID, "escalated"),
		DeadlineRfc3339:   nsTime(wBefore.DeadlineNs).Format(time.RFC3339),
	}
	evBlock := dr.DispatchSMEvent{
		Kind: "advance", Receipt: dr.F5Option[dr.Receipt]{Some: true, Val: rcptBlocked},
		NowNs: t0.Add(2 * time.Minute).UnixNano(), Hashes: hashes, IdempotentDelivery: false,
	}
	if _, err := sm.Step(evBlock, nil); err == nil {
		return false, "expected pre-dispatch refusal error when host denies deliver_followup"
	}
	if sm.State.Work.Attempt != 0 {
		return false, fmt.Sprintf("state leaked across failed step: attempt=%d", sm.State.Work.Attempt)
	}

	deny = false
	out1, err := sm.Step(evBlock, nil)
	if err != nil {
		return false, fmt.Sprintf("allowed step failed: %v", err)
	}
	if out1.State.Work.Attempt != 1 || len(out1.State.Emitted) != 1 {
		return false, fmt.Sprintf("unexpected post-retry state: %+v", out1.State)
	}
	ckRaw, err := sm.Checkpoint()
	if err != nil {
		return false, fmt.Sprintf("Checkpoint failed: %v", err)
	}
	badPins := dr.F5CurrentPins()
	badPins.PlanDigest = "deadbeef"
	if _, err := dr.RestoreStateMachine(ckRaw, &badPins, host); err == nil || !strings.Contains(err.Error(), "pin mismatch") {
		return false, fmt.Sprintf("expected pin mismatch on RestoreStateMachine, got %v", err)
	}
	restored, err := dr.RestoreStateMachine(ckRaw, nil, nil)
	if err != nil {
		return false, fmt.Sprintf("RestoreStateMachine failed: %v", err)
	}
	defer restored.Close()

	callsBeforeReplay := calls
	rcptDone := dr.Receipt{
		Id: defID, Attempt: 1, Status: "done", Evidence: "repaired after retry",
		AtNs: t0.Add(5 * time.Minute).UnixNano(), Session: "s-sm2",
	}
	evDone := dr.DispatchSMEvent{
		Kind: "advance", Receipt: dr.F5Option[dr.Receipt]{Some: true, Val: rcptDone},
		NowNs: t0.Add(5 * time.Minute).UnixNano(),
		Hashes: dr.AdvanceHashes{
			ReceiptHash:       idHash(fmt.Sprintf("%s-1-done", defID)),
			FailureId:         idHash(defID, "1"),
			RetryEffectId:     idHash(defID, "2", "retry"),
			EscalatedEffectId: idHash(defID, "escalated"),
			DeadlineRfc3339:   nsTime(out1.State.Work.DeadlineNs).Format(time.RFC3339),
		},
	}
	evDoneBytes, _ := json.Marshal(evDone)
	repRes, err := dr.ReplayStateMachine(ckRaw, nil, []dr.F5RecordedEvent{{Kind: "event", EventJSON: evDoneBytes}})
	if err != nil {
		return false, fmt.Sprintf("ReplayStateMachine failed: %v", err)
	}
	if calls != callsBeforeReplay || repRes.ExternalHostInvocations != 0 || repRes.FinalState.Work.Status != "done" {
		return false, fmt.Sprintf("replay mismatch: calls %d->%d ext=%d status=%s",
			callsBeforeReplay, calls, repRes.ExternalHostInvocations, repRes.FinalState.Work.Status)
	}
	return true, fmt.Sprintf("go_sm_ok calls=%d restored_attempt=%d replay_status=%s", calls, restored.State.Work.Attempt, repRes.FinalState.Work.Status)
}

func main() {
	raw, err := os.ReadFile("cases.json")
	if err != nil { panic(err) }
	var cases []caseIn
	if err := json.Unmarshal(raw, &cases); err != nil { panic(err) }

	traces := map[string][]snapOut{}
	for _, tc := range cases {
		w, err := dr.TryNewWork(dr.WorkRequest{
			Seat: tc.Req.Seat, WakeKey: tc.Req.WakeKey, Body: tc.Req.Body,
			Family: tc.Req.Family, Priority: tc.Req.Priority, RequiredReceiptId: tc.Req.RequiredReceiptID,
			FaultKind: tc.Req.FaultKind, FaultSubject: tc.Req.FaultSubject, TimeoutNs: int64(tc.Req.Timeout),
		}, tc.StartNS, tc.DefaultID)
		if err != nil {
			panic(err)
		}
		var stepSnaps []snapOut
		for _, st := range tc.Steps {
			rHash := ""
			var rOpt dr.F5Option[dr.Receipt]
			if st.Receipt != nil {
				rb, _ := json.Marshal(st.Receipt)
				rHash = idHash(string(rb))
				rOpt = dr.F5Option[dr.Receipt]{
					Some: true,
					Val: dr.Receipt{
						Id: st.Receipt.ID, Attempt: int64(st.Receipt.Attempt), Status: st.Receipt.Status,
						Evidence: st.Receipt.Evidence, AtNs: st.Receipt.At.UnixNano(), Session: st.Receipt.Session,
					},
				}
			}
			obs := make([]dr.Observation, len(st.Obs))
			for i, o := range st.Obs {
				obs[i] = dr.Observation{Kind: o.Kind, Subject: o.Subject, Severity: o.Severity}
			}
			hashes := dr.AdvanceHashes{
				ReceiptHash:       rHash,
				FailureId:         idHash(w.Id, fmt.Sprint(w.Attempt)),
				RetryEffectId:     idHash(w.Id, fmt.Sprint(w.Attempt+1), "retry"),
				EscalatedEffectId: idHash(w.Id, "escalated"),
				DeadlineRfc3339:   nsTime(w.DeadlineNs).Format(time.RFC3339),
			}
			adv, err := dr.TryAdvanceWork(w, rOpt, obs, st.NowNS, hashes)
			if err != nil {
				panic(err)
			}
			snap := snapOut{Work: toWorkOut(adv.Work)}
			for _, ef := range adv.Effects {
				snap.Effects = append(snap.Effects, effOut{
					Attempt: int(ef.Attempt), ID: ef.Id, Kind: ef.Kind,
					Body: ef.Body, WorkID: ef.WorkId, Priority: ef.Priority,
				})
			}
			if adv.Failure.Some {
				f := adv.Failure.Val
				snap.Failure = &failOut{
					ID: f.Id, WorkID: f.WorkId, Family: f.Family,
					Reason: f.Reason, Evidence: f.Evidence, At: nsTime(f.AtNs),
				}
			}
			stepSnaps = append(stepSnaps, snap)
			w = adv.Work
		}
		traces[tc.Name] = stepSnaps
	}

	smOK, smDetails := runP2StateMachineChecks(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	out := runResult{Traces: traces, P2StateMachineOK: smOK, P2Details: smDetails}
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		panic(err)
	}
}
`
	if err := os.WriteFile(filepath.Join(goDir, "main.go"), []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	vetCmd := exec.Command("go", "vet", "./...")
	vetCmd.Dir = goDir
	vetCmd.Env = append(os.Environ(), "GOPROXY=off")
	if out, err := vetCmd.CombinedOutput(); err != nil {
		t.Fatalf("go vet emitted dispatch_recovery.fari failed: %v\n%s", err, out)
	}

	runCmd := exec.Command("go", "run", ".")
	runCmd.Dir = goDir
	runCmd.Env = append(os.Environ(), "GOPROXY=off")
	goRaw, err := runCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go run dispatchrunner failed: %v\n%s", err, goRaw)
	}
	var goRes struct {
		Traces           map[string][]canonicalAdvanceSnapshot `json:"traces"`
		P2StateMachineOK bool                                  `json:"p2_sm_ok"`
		P2Details        string                                `json:"p2_details"`
	}
	if err := json.Unmarshal(goRaw, &goRes); err != nil {
		t.Fatalf("unmarshal go runner output failed: %v\nraw: %s", err, goRaw)
	}
	if !goRes.P2StateMachineOK {
		t.Fatalf("compiled Go P2 state_machine check failed: %s", goRes.P2Details)
	}
	t.Logf("compiled Go P2 state_machine: %s", goRes.P2Details)

	lim := eval.DefaultLimits()
	eOpts := &eval.EvalOptions{Limits: &lim}
	for _, tc := range cases {
		wOra := oracleNewWork(tc.req, tc.start)
		defID := oracleID(tc.req.Seat, tc.req.WakeKey)
		nwRes, err := eval.EvalFunc(prog, "new_work", []eval.Value{
			toEvalWorkRequest(tc.req),
			eval.Int64Val(tc.start.UnixNano()),
			eval.StringVal(defID),
		}, eOpts)
		if err != nil {
			t.Fatalf("eval new_work %s failed: %v", tc.name, err)
		}
		wEval := decodeEvalWork(nwRes.Value)
		if !reflect.DeepEqual(wEval, wOra) {
			t.Fatalf("new_work %s mismatch:\n  eval: %+v\n  ora:  %+v", tc.name, wEval, wOra)
		}
		goSnaps := goRes.Traces[tc.name]
		if len(goSnaps) != len(tc.steps) {
			t.Fatalf("go trace %s len=%d, want %d", tc.name, len(goSnaps), len(tc.steps))
		}
		for si, st := range tc.steps {
			hashes := makeAdvanceHashes(wOra, st.receipt)
			nextOra, effsOra, failOra := oracleAdvance(wOra, st.receipt, st.obs, st.now)
			advRes, err := eval.EvalFunc(prog, "advance_work", []eval.Value{
				toEvalWork(wEval),
				toEvalReceiptOpt(st.receipt),
				toEvalObs(st.obs),
				eval.Int64Val(st.now.UnixNano()),
				toEvalHashes(hashes),
			}, eOpts)
			if err != nil {
				t.Fatalf("eval advance_work %s/%s failed: %v", tc.name, st.name, err)
			}
			gotSnap := decodeEvalAdvanceOutput(advRes.Value)
			wantSnap := canonicalAdvanceSnapshot{Work: nextOra, Effects: effsOra, Failure: failOra}
			if !reflect.DeepEqual(gotSnap, wantSnap) {
				gj, _ := json.MarshalIndent(gotSnap, "", "  ")
				wj, _ := json.MarshalIndent(wantSnap, "", "  ")
				t.Fatalf("advance_work %s/%s (eval vs oracle) mismatch:\neval:\n%s\noracle:\n%s", tc.name, st.name, gj, wj)
			}
			if !reflect.DeepEqual(goSnaps[si], wantSnap) {
				gj, _ := json.MarshalIndent(goSnaps[si], "", "  ")
				wj, _ := json.MarshalIndent(wantSnap, "", "  ")
				t.Fatalf("advance_work %s/%s (go vs oracle) mismatch:\ngo:\n%s\noracle:\n%s", tc.name, st.name, gj, wj)
			}
			wOra = nextOra
			wEval = gotSnap.Work
		}
		t.Logf("DISPATCH PARITY [nectere oracle == eval == compiled Go] case=%s steps=%d final_status=%s attempt=%d",
			tc.name, len(tc.steps), wOra.Status, wOra.Attempt)
	}

	verifyEvalP2FailureWindows(t, prog, t0)
}

func verifyEvalP2FailureWindows(t *testing.T, prog *ir.Program, t0 time.Time) {
	t.Helper()
	lim := eval.DefaultLimits()
	defID := oracleID("seat-p2", "wake-p2")
	smInit := eval.RecordVal("DispatchSMInput",
		eval.NamedValue{Name: "req", Value: toEvalWorkRequest(oracleRequest{
			Seat: "seat-p2", WakeKey: "wake-p2", Body: "p2 sm failure windows", Family: "p2", Timeout: 2 * time.Hour,
		})},
		eval.NamedValue{Name: "now_ns", Value: eval.Int64Val(t0.UnixNano())},
		eval.NamedValue{Name: "default_id", Value: eval.StringVal(defID)},
	)
	mOpts := &eval.MachineOptions{
		Limits: &lim,
		Capabilities: map[string]bool{
			"dispatch.deliver.at_most_once": true,
			"dispatch.deliver.idempotent":   true,
			"dispatch.compensate":           true,
		},
	}

	unauthOpts := &eval.MachineOptions{Limits: &lim, Capabilities: map[string]bool{}}
	mUnauth, err := eval.Init(prog, smInit, unauthOpts)
	if err != nil {
		t.Fatalf("eval.Init unauth failed: %v", err)
	}
	blockRcpt := &oracleReceipt{ID: defID, Attempt: 0, Status: "blocked", Evidence: "down", At: t0.Add(time.Minute), Session: "s1"}
	w0 := oracleWork{ID: defID, Attempt: 0, Deadline: t0.Add(2 * time.Hour)}
	blockEvPayload := eval.RecordVal("DispatchSMEvent",
		eval.NamedValue{Name: "kind", Value: eval.StringVal("advance")},
		eval.NamedValue{Name: "receipt", Value: toEvalReceiptOpt(blockRcpt)},
		eval.NamedValue{Name: "obs", Value: eval.SeqVal(0)},
		eval.NamedValue{Name: "now_ns", Value: eval.Int64Val(t0.Add(2 * time.Minute).UnixNano())},
		eval.NamedValue{Name: "hashes", Value: toEvalHashes(makeAdvanceHashes(w0, blockRcpt))},
		eval.NamedValue{Name: "idempotent_delivery", Value: eval.BoolVal(false)},
	)
	trDeny, err := mUnauth.Step(eval.AdmittedEvent{Seq: 1, Kind: eval.EventInput, Payload: blockEvPayload}, nil)
	if err != nil {
		t.Fatalf("eval unauth step failed: %v", err)
	}
	if trDeny.Accepted || trDeny.Rejection == nil || trDeny.Rejection.Code != eval.ErrEffectUnauthorized || !trDeny.Rejection.ReservationReleased {
		t.Fatalf("expected Window 1 pre-dispatch refusal with released reservation, got %+v", trDeny)
	}

	m, err := eval.Init(prog, smInit, mOpts)
	if err != nil {
		t.Fatalf("eval.Init failed: %v", err)
	}
	tr1, err := m.Step(eval.AdmittedEvent{Seq: 1, Kind: eval.EventInput, Payload: blockEvPayload}, nil)
	if err != nil || !tr1.Accepted || len(tr1.Requests) != 1 {
		t.Fatalf("expected accepted blocked step emitting 1 EffectRequest, got tr=%+v err=%v", tr1, err)
	}
	req1 := tr1.Requests[0]

	cp1, err := m.Checkpoint()
	if err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
	restored, err := eval.Restore(prog, cp1, mOpts)
	if err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	// Window 1b: Pre-dispatch refusal on restored pending_intent releases unspent reservation cleanly.
	restoredRefusal, err := eval.Restore(prog, cp1, mOpts)
	if err != nil {
		t.Fatalf("Restore for refusal failed: %v", err)
	}
	trPreRefuse, err := restoredRefusal.Step(eval.AdmittedEvent{
		Seq: 2, Kind: eval.EventPreDispatchRefusal, TicketID: req1.TicketID, Epoch: req1.Epoch, Reason: "quota_exceeded",
	}, nil)
	if err != nil || trPreRefuse.Accepted || trPreRefuse.Rejection == nil || !trPreRefuse.Rejection.ReservationReleased {
		t.Fatalf("expected Window 1 pre-dispatch refusal releasing reservation, got %+v err=%v", trPreRefuse, err)
	}

	// Window 5: version-pin mismatch on Restore against modified program must fail closed.
	progPinChanged := *prog
	progPinChanged.Metadata = map[string]string{"schema_version": "999"}
	if _, err := eval.Restore(&progPinChanged, cp1, mOpts); err == nil {
		t.Fatalf("expected Window 5 pin mismatch on Restore")
	}

	// Window 2: AuthorizeRedelivery preserves exact original OperationID across crash boundary.
	redeliv, rej, err := restored.AuthorizeRedelivery(req1.TicketID)
	if err != nil || rej != nil || redeliv.OperationID != req1.OperationID {
		t.Fatalf("AuthorizeRedelivery mismatch: redeliv=%+v rej=%+v err=%v", redeliv, rej, err)
	}
	if trUnc, err := restored.Step(eval.AdmittedEvent{Seq: 2, Kind: eval.EventDeliveryUncertain, TicketID: req1.TicketID, Epoch: req1.Epoch}, nil); err != nil || !trUnc.Accepted {
		t.Fatalf("EventDeliveryUncertain failed: tr=%+v err=%v", trUnc, err)
	}
	trBlindRetry, err := restored.Step(eval.AdmittedEvent{Seq: 3, Kind: eval.EventReconcile, TicketID: req1.TicketID, Epoch: req1.Epoch, ReconcileOutcome: "unknown"}, nil)
	if err != nil || trBlindRetry.Accepted || !trBlindRetry.Rejection.HeldForReconciliation {
		t.Fatalf("expected Window 3 uncertain delivery refuse blind retry and hold, got %+v err=%v", trBlindRetry, err)
	}
	ackVal := eval.RecordVal("DispatchDeliveryAck",
		eval.NamedValue{Name: "delivery_id", Value: eval.StringVal("ack-reconciled")},
		eval.NamedValue{Name: "effect_id", Value: eval.StringVal(req1.TicketID)},
	)
	trRec, err := restored.Step(eval.AdmittedEvent{
		Seq: 4, Kind: eval.EventReconcile, TicketID: req1.TicketID, Epoch: req1.Epoch,
		ReconcileOutcome: "delivered", Payload: ackVal,
	}, nil)
	if err != nil || !trRec.Accepted || trRec.Reply.Reason != "effect_settled" || fieldByName(trRec.Reply.Value.Fields, "delivery_id").StrVal != "ack-reconciled" {
		t.Fatalf("expected EventReconcile delivered to settle effect, got %+v err=%v", trRec, err)
	}

	trDup, err := restored.Step(eval.AdmittedEvent{
		Seq: 5, Kind: eval.EventEffectResult, TicketID: req1.TicketID, Epoch: req1.Epoch, Payload: ackVal,
	}, nil)
	if err != nil || trDup.Accepted || trDup.Rejection.Reason != eval.RejectDuplicateResult {
		t.Fatalf("expected Window 4 duplicate result rejection, got %+v err=%v", trDup, err)
	}
	if trEpoch, err := restored.Step(eval.AdmittedEvent{Seq: 6, Kind: eval.EventAdvanceEpoch}, nil); err != nil || !trEpoch.Accepted || trEpoch.Epoch != 2 {
		t.Fatalf("EventAdvanceEpoch failed: %+v err=%v", trEpoch, err)
	}
	trStale, err := restored.Step(eval.AdmittedEvent{Seq: 7, Kind: eval.EventTick, Epoch: 1}, nil)
	if err != nil || trStale.Accepted || trStale.Rejection.Reason != eval.RejectStaleEpoch {
		t.Fatalf("expected Window 4 stale epoch rejection, got %+v err=%v", trStale, err)
	}

	repOpts := &eval.ReplayOptions{Limits: &lim, Capabilities: mOpts.Capabilities}
	rep, mismatch, err := eval.Replay(prog, cp1, []eval.AdmittedEvent{
		{Seq: 2, Kind: eval.EventDeliveryUncertain, TicketID: req1.TicketID, Epoch: req1.Epoch},
		{Seq: 3, Kind: eval.EventReconcile, TicketID: req1.TicketID, Epoch: req1.Epoch, ReconcileOutcome: "unknown"},
		{Seq: 4, Kind: eval.EventReconcile, TicketID: req1.TicketID, Epoch: req1.Epoch, ReconcileOutcome: "delivered", Payload: ackVal},
		{Seq: 5, Kind: eval.EventEffectResult, TicketID: req1.TicketID, Epoch: req1.Epoch, Payload: ackVal},
		{Seq: 6, Kind: eval.EventAdvanceEpoch},
		{Seq: 7, Kind: eval.EventTick, Epoch: 1},
	}, repOpts)
	if err != nil || mismatch != nil {
		t.Fatalf("eval.Replay failed: mismatch=%+v err=%v", mismatch, err)
	}
	if rep.FinalCheckpoint.State.Digest() != restored.State().Digest() {
		t.Fatalf("Replay state digest mismatch vs live restored state")
	}
	t.Logf("EVAL P2 FAILURE WINDOWS & REPLAY VERIFIED: windows=1..5 epoch=%d status=%s attempt=%d",
		rep.FinalCheckpoint.Epoch, fieldByName(fieldByName(rep.FinalCheckpoint.State.Fields, "work").Fields, "status").StrVal,
		fieldByName(fieldByName(rep.FinalCheckpoint.State.Fields, "work").Fields, "attempt").IntVal)
}
