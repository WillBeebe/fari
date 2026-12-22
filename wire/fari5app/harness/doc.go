// Package harness implements the P7 Executable Specification, Bounded Deterministic
// Generator, Delta-Debugging Shrinker, Virtual Clock, Fault Injection, Golden Trace,
// Cross-Target Differential Runner, and Offline Mutation Verification Harness for
// `fari.application/1`.
//
// All execution runs strictly offline with zero live host side effects and zero
// Nexum dependencies. Programs are verified via ir.Verify and admitted through
// caps.TargetTestRunner before executing or emitting standalone Go, Python (python3),
// JavaScript (gjs), and Erlang/OTP replay runners.
package harness
