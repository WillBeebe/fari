// Package examples hosts the canonical P1-P5 Fari 5 (.fari) application
// programs compiled with frontend.Compile and cross-target verified offline:
//
//   - health_fold.fari:       P1.1 64-sample fold parity across eval, Go, Python3, and GJS
//   - dispatch_recovery.fari: P2 dispatch recovery & checkpoints matching Nectere dispatchtrack
//   - quorum_orch.fari:       P3 2-of-3 quorum & supervision parity across eval, Go, and OTP (erl)
//   - job_service.fari:       P4+P5 Durable Job Service, CLI, client, and Graph/Replay Inspector UI
package examples
