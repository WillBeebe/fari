package examples

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Exact offline reference oracle copied verbatim in logic from Nectere v2.0.0
// runtime/dispatchtrack/advance.go + types.go (zero edits to nectere/).
const (
	oracleCompletionDeadline = 16 * time.Hour
	oracleRecoveryGrace      = 20 * time.Minute
	oracleRecoverySpacing    = 10 * time.Minute
	oracleMaxRetries         = 2
)

type oracleRequest struct {
	Seat              string
	WakeKey           string
	Body              string
	Family            string
	Priority          string
	RequiredReceiptID string
	FaultKind         string
	FaultSubject      string
	Timeout           time.Duration
}

type oracleReceipt struct {
	ID       string    `json:"id"`
	Attempt  int       `json:"attempt"`
	Status   string    `json:"status"`
	Evidence string    `json:"evidence"`
	At       time.Time `json:"at"`
	Session  string    `json:"session"`
}

type oracleObservation struct {
	Kind     string
	Subject  string
	Severity string
}

type oracleWork struct {
	WakeKey      string        `json:"wake_key"`
	ID           string        `json:"id"`
	Body         string        `json:"body"`
	Family       string        `json:"family"`
	FaultKind    string        `json:"fault_kind,omitempty"`
	FaultSubject string        `json:"fault_subject,omitempty"`
	Priority     string        `json:"priority,omitempty"`
	Status       string        `json:"status"`
	Attempt      int           `json:"attempt"`
	Created      time.Time     `json:"created"`
	Timeout      time.Duration `json:"timeout"`
	Deadline     time.Time     `json:"deadline"`
	ReceiptHash  string        `json:"receipt_hash,omitempty"`
	Evidence     string        `json:"evidence,omitempty"`
	HealthySince time.Time     `json:"healthy_since,omitempty"`
	VerifyAfter  time.Time     `json:"verify_after,omitempty"`
}

type oracleEffect struct {
	Attempt  int    `json:"attempt"`
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Body     string `json:"body"`
	WorkID   string `json:"work_id"`
	Priority string `json:"priority"`
}

type oracleFailure struct {
	ID       string    `json:"id"`
	WorkID   string    `json:"work_id"`
	Family   string    `json:"family"`
	Reason   string    `json:"reason"`
	Evidence string    `json:"evidence"`
	At       time.Time `json:"at"`
}

func oracleID(parts ...string) string {
	h := sha256.New()
	for _, s := range parts {
		fmt.Fprintf(h, "%d:%s", len(s), s)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func oracleValidID(s string) bool {
	if len(s) != 64 || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func oracleRef(id string, attempt int) string {
	return fmt.Sprintf("DISPATCH_REF: %s:%d", id, attempt)
}

func (w oracleWork) dispatch() string {
	return w.Body + "\n" + oracleRef(w.ID, w.Attempt)
}

func (r oracleReceipt) valid() bool {
	return oracleValidID(r.ID) && r.Attempt >= 0 && r.Attempt <= oracleMaxRetries &&
		(r.Status == "running" || r.Status == "done" || r.Status == "blocked") &&
		strings.TrimSpace(r.Evidence) != "" && len(r.Evidence) <= 2000 &&
		!r.At.IsZero() && r.Session != ""
}

func (r oracleReceipt) matches(w oracleWork, now time.Time) bool {
	return r.valid() && r.ID == w.ID && r.Attempt == w.Attempt &&
		!r.At.Before(w.Created) && !r.At.After(now.Add(time.Minute))
}

func oracleNewWork(req oracleRequest, now time.Time) oracleWork {
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = oracleCompletionDeadline
	}
	if req.Priority == "now" && timeout > 4*time.Hour {
		timeout = 4 * time.Hour
	}
	id := req.RequiredReceiptID
	if !oracleValidID(id) {
		id = oracleID(req.Seat, req.WakeKey)
	}
	return oracleWork{
		ID: id, WakeKey: req.WakeKey, Body: req.Body, Family: req.Family,
		FaultKind: req.FaultKind, FaultSubject: req.FaultSubject,
		Priority: req.Priority, Status: "pending", Created: now,
		Timeout: timeout, Deadline: now.Add(timeout),
	}
}

func oracleAdvance(w oracleWork, r *oracleReceipt, obs []oracleObservation, now time.Time) (oracleWork, []oracleEffect, *oracleFailure) {
	if w.Status == "done" || w.Status == "recovered" {
		return w, nil, nil
	}
	reason := ""
	if r != nil && r.matches(w, now) {
		raw, err := json.Marshal(r)
		if hash := oracleID(string(raw)); err == nil && hash != w.ReceiptHash {
			w.ReceiptHash = hash
			w.Evidence = r.Evidence
			switch r.Status {
			case "running":
				if w.Status == "pending" {
					w.Status = "running"
				}
			case "done":
				if w.FaultKind == "" {
					w.Status = "done"
					return w, nil, nil
				}
				w.Status = "verifying"
				w.VerifyAfter = now.Add(oracleRecoveryGrace)
			case "blocked":
				reason = "blocked"
			}
		}
	}
	if w.FaultKind != "" {
		observed, healthy := false, false
		for _, o := range obs {
			if o.Kind == w.FaultKind && o.Subject == w.FaultSubject {
				observed = true
				healthy = o.Severity == "info"
				break
			}
		}
		if healthy {
			if w.HealthySince.IsZero() {
				w.HealthySince = now
			}
			if !now.Before(w.HealthySince.Add(oracleRecoverySpacing)) {
				w.Status = "recovered"
				w.Evidence = "Two fresh healthy observations: " + w.FaultKind + " " + w.FaultSubject
				return w, nil, nil
			}
			if reason == "" {
				return w, nil, nil
			}
		} else {
			w.HealthySince = time.Time{}
		}
		if w.Status == "verifying" && !now.Before(w.VerifyAfter) {
			if observed {
				reason = "recovery_failed"
			} else {
				reason = "recovery_unobserved"
			}
		}
	}
	if w.Status == "escalated" {
		return w, nil, nil
	}
	if reason == "" && w.Status != "verifying" && !now.Before(w.Deadline) {
		reason = "completion_timeout"
	}
	if reason == "" {
		return w, nil, nil
	}
	return oracleFail(w, reason, now)
}

func oracleFail(w oracleWork, reason string, now time.Time) (oracleWork, []oracleEffect, *oracleFailure) {
	failure := &oracleFailure{
		ID: oracleID(w.ID, fmt.Sprint(w.Attempt)), WorkID: w.ID,
		Family: w.Family + ":" + reason, Reason: reason, Evidence: w.Evidence, At: now,
	}
	if failure.Evidence == "" {
		failure.Evidence = "No completion receipt before deadline " + w.Deadline.Format(time.RFC3339)
	}
	e := oracleEffect{Kind: "dispatch", WorkID: w.ID}
	if w.Attempt >= oracleMaxRetries {
		w.Status = "escalated"
		e.ID = oracleID(w.ID, "escalated")
		e.Body = fmt.Sprintf("REVIEW REQUIRED: dispatch %s exhausted two retries (%s). Evidence: %s. Stop automatic retries; review the blocker and decide the next bounded action. Original work: %s", w.ID, reason, failure.Evidence, w.Body)
	} else {
		w.Attempt++
		w.Status = "pending"
		after := w.Timeout
		if after <= 0 {
			after = oracleCompletionDeadline
		}
		w.Deadline = now.Add(after)
		w.ReceiptHash = ""
		w.VerifyAfter = time.Time{}
		w.HealthySince = time.Time{}
		e.ID = oracleID(w.ID, fmt.Sprint(w.Attempt), "retry")
		e.Priority = w.Priority
		e.Body = fmt.Sprintf("Follow-up %d/2: %s. Previous evidence: %s. Verify current state before repeating any action.\n%s", w.Attempt, reason, failure.Evidence, w.dispatch())
	}
	e.Attempt = w.Attempt
	return w, []oracleEffect{e}, failure
}

func TestOracleIDMatchesNectereVector(t *testing.T) {
	got := oracleID("abc", "ø")
	want := "2e0a3cecb553b9bb61cef4cbbb3fc0b7a7fd25f8d3547cbd82c0d6f86fc65433"
	if got != want {
		t.Fatalf("oracleID = %s, want %s", got, want)
	}
}
