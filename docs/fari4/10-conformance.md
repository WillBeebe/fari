# 10 · Conformance

## What was checked

The [legacy report](conformance/legacy.json) records the exact revisions and binary digest. The [reproduction script](conformance/baseline.py) takes a Fari checkout, a Nectere checkout and optionally the path of the existing faric. It performs static checks, reads the checked-in model guide bundle and round-trips one source through its acoustic spelling. It makes no inference requests.

```sh
python3 -B conformance/baseline.py /path/to/fari /path/to/nectere
```

| Baseline | Observed result |
| --- | --- |
| Existing compiler, Fari examples | 55 accepted, including 41 source 1, 10 source 2 and 4 source 3 |
| Existing compiler, tracked Nectere programs | 178 accepted, including 3 source 1 and 175 source 2 |
| Guide source bytes, bundle source and digest | All 74 agree |
| Enumerated existing bundle outputs | 3,700 cases, 3,660 grant, 40 deny |
| Existing source WAV round-trip | Fari 3 answer example returned identical bytes. Predicted and measured 110,592 PCM bytes |

These are compatibility baselines. The script does not compile the proposed syntax or evaluate a replacement guide implementation. The 3,700 outputs come from expanding the existing policy table. Compare a future typed implementation case by case, including exact reason bytes. A digest is a convenient check after equality, with the first mismatch still reported. Sort guide IDs, then use roles implement, design, plan, research, review, then access write, read, then tiers empty, trivial, standard, complex, critical. Hash the compact ASCII-escaped JSON array of `[id,key,tag,score,reason]` rows with no trailing newline. A missing exact key takes the wildcard for that role and access. Deny encodes zero only at this legacy boundary.

```text
cf0856a311076ec55869f803850f71c9dbec9fed75b9c190f6ae8b881ed3e035
```

## What an implementation must pass

The [case catalog](conformance/cases.json) contains 121 design cases. Each ID names its chapter and a stable ordinal. These are specified scenarios for future fixtures. They have no claimed pass rate for Fari 4.

| Outcome | Count | Required observation |
| --- | ---: | --- |
| admit | 28 | Check the principal result or specified upper bound under the stated assumptions |
| reject | 69 | Produce the named diagnostic family with the applicable origin or witness |
| observe | 24 | Execute a checked fixture or adapter and compare the specified observation |

For each case preserve the ID when lowering the scenario into a concrete fixture. Place an isolated negative example next to the nearest valid one. A parse failure cannot satisfy a type rejection. A dynamic error cannot satisfy a required static rejection. A conservative limit error cannot satisfy an expected contradiction. For a positive case, avoid incidental extra effects and supply enough profile capacity for every dimension outside the focus of the test.

## Properties beyond examples

| Property | Test or proof obligation |
| --- | --- |
| Type preservation | One core step preserves a typing derivation under its updated resource context or takes a declared exit. Test the interpreter after every step with debug rechecking. |
| No duplicate use | Track fresh origins through aliases, closures, branch exits, nested choices and recovery. Each linear origin has exactly one consumer or declared transfer per complete path. Each affine origin has at most one. |
| Valid prefix | Generate small two-peer traces over all nine kinds, both senders, lengths at zero and limits, missing or stale references. Every accepted abstract base step must have a corresponding allowed concrete step after verification. Restrictive source rules may reject otherwise legal wire sequences. |
| Bound sufficiency | Exhaust finite small instances of all branch, fork, retry and loop summaries. Compare actual counts, live peaks, depths and every failure prefix to the predicted upper bounds. Mutate one input witness and reject the reused certificate. |
| Complete matching | Enumerate finite products and compare the arm matrix against direct first-match evaluation. Check that every reported omission is a real witness. |
| No implicit disclosure | With the same public inputs, compare declared public observations while varying private inputs in terminating bounded examples. Include early failure, cue presence, callback choice and output count. Model authorized releases explicitly. |
| Codec laws | Exhaust all 64 glyphs and 65,536 tokens. Round-trip canonical nested values. Mutate lengths, dimensions, tags, truncation and padding. Compare original signed spelling where promised. |
| Quiescence | Advance a deterministic clock beyond the last deadline, then another maximum horizon. No new visual work or recursively admitted input. Check active handles as well as completed commits. |
| Backend agreement | Compare explicit exits, failure locations, event order, payloads, reference relationships and declared cost counters. Normalize fresh identities bijectively. A simulated result cannot pass as a live receipt. |
| Bounded checking | Feed deeply nested types, specialization explosions and adversarial row equations. Require a stable diagnostic within the configured compiler caps. |

## Release argument

A compiler implementation should establish four conditional theorems by induction on the explicit core. Type preservation covers normal and exceptional transitions. Usage conservation follows from splitting, transfer and join. Cost soundness follows from monotonic composition plus independently checked primitive bounds. Finite internal reactions follow from decreasing rank and bounded fan-out. These are obligations for the implementation. Example tests alone cannot establish them.

The trusted base includes primitive validators, actual verifiers, host issuance and revocation, adapters that report all observations and costs, deadline enforcement and the selected target runtime. A successful type check does not prove that an external actor replies, a model tells the truth, a host never freezes or all physical side channels are absent. Make any additional guarantee name its assumptions and the evidence required to check it.
