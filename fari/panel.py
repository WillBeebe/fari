"""Print a synthetic Nectere review plan. Only --live dispatches metered workers.

    python -m fari.panel --panel evidence
    python -m fari.panel --panel evidence --verify REVIEW.json --room PATH_TO_ROOM
    python -m fari.panel --panel evidence --live --out NEW.json --ctl PATH_TO_DAG_CTL

Keep run files private. With --room, the local Mothers verifier checks the signed
Nexum handoffs. Without it only metadata and output bindings are checked. The
model route is reported by Nectere. A signature does not establish which model
generated an answer or whether the advice is correct.
"""

import argparse
import base64
import json
import os
import subprocess
import tempfile
from hashlib import sha256
from pathlib import Path

MODELS = ("gpt-6.3-astra", "gpt-6.2-astra")
PREFIX = "No tools or external actions. Reply in 130 words or less. "
QUESTIONS = {
    "harmonics": (
        "Build standalone fari/beat_harmonics.py using only numpy. augment(x,y) takes measured real numeric finite normalized amplitudes shape (n,6) in [0,1] with fundamental C E G then overtone C E G, and integer note/rest labels (n,) from 0..3, n positive. Return (new_x,new_y) where the rows are 3 stacked copies: unchanged, fundamentals masked to zero, overtones masked to zero. Include rests in all three. Map all rows to nine features: six unchanged or masked amplitudes then three per-pitch maxima across the two octaves. Expose the same transform as expand(x) for arbitrary unmasked input shape (6,) or (n,6) preserving rank. Strict ValueError for invalid data. Compact deterministic no mutation or IO.",
        "Build standalone fari/beat_pairs.py using numpy only. Function contrast(new,old) accepts two nonempty equal shape bool or 0/1 integer success matrices (23,n) of paired trials, with listeners as rows. Return dict of Python numbers with keys gains (old misses new gets right), losses (old gets right new misses), delta (mean new minus old), lower and upper (2.5 and 97.5 percentiles of mean delta from resampling listeners as clusters, numpy default_rng(110003).integers(23,size=(10000,23))). Strict ValueError for invalid data, no IO, no mutation, compact deterministic code.",
    ),
    "perception": (
        "Build standalone fari/beat_senses.py with numpy only. One causal observation. measure(rgb,pcm) accepts uint8 (24,36,3) and mono int16 (2000,) sampled at 16kHz. Return tuple of 13 Python int nibbles clipped 0..15 rounded nearest: mean intensity of top four rows across all axes /17 (ambient lamp), mean intensity of remaining rows in each of 3 equal vertical strips / 3 (three values averaging all channels), then mean of each RGB channel across remaining rows /3 (three), then Hann rfft amplitudes scaled 2/sum(window)/900, taking peak within 14Hz of each of 262,330,392,524,660,784 Hz (six). Strict ValueError on wrong shapes or dtype. Compact deterministic code, no mutation, no IO.",
        "Build standalone fari/beat_choice.py using numpy only. fit(x,y,k) fits ridge least squares with lambda .15 to x nonempty n by d numeric real finite features in [0,1], y n integer labels 0..k-1, Python int k>=2. Append intercept column, regularize it too, return weights (d+1,k) against one-hot targets. choose(pulls,rewards,order) returns Python int arm, vector inputs shape (3,): nonnegative integer counts, finite real total rewards 0..pulls, integer priority permutation 0..2. Return first untried in order else maximize mean reward plus 0.32*sqrt(log(1+sum(pulls))/pulls), ties within 1e-10 resolve in order. Strict invalid input ValueError. Compact deterministic code, no IO or mutation.",
    ),
    "perception_review": (
        "Review a streaming trial. Vision carries a musical brief and sound an eight-note delivery. A learner picks one of three fitted decoders using prior verified feedback in visible lighting. What controls isolate the value of both modalities and a personal history? Include limitations.",
        "Critique a signed Fari stream with eight provisional sensory messages, completed thought, verdict action then feedback, allowing no effect on dropped or replayed inputs. Wrong confirmations lose the next personal opportunity and invalid deliveries require oldest-first repair. How should a local experiment validate settlement?",
    ),
    "recognition": (
        "Build standalone fari/film_senses.py, numpy only, no IO. Function describe(rgb,pcm) with uint8 RGB shape (4,36,64,3) four frames at 4Hz, and signed int16 mono 16kHz shape (16000,), returns ndarray uint8 of length 80 with values 0..15. Vision first 48: temporal and spatial average 4x4x3 RGB tiles scaled from 0..255, flattened row major. Hearing last 32: average Hann-windowed FFT magnitudes from nonoverlapping 50ms chunks grouped in 32 logarithmic bands from 60Hz to 7600Hz; compress dynamic range with log1p, scale per window to max 15, silence must give zeros. Use nearest integer rounding. Function match(ref,query) for (n,80),(m,80) integer nibbles, n,m positive, returns float (m,n,3) cosine similarity scores in order vision, audio, equal average. If either vector for a modality is all-zero mark score -1 and use only remaining valid modality for average or -1 if neither. Strict ValueError for invalid shapes ranges types, no mutation. Short deterministic vectorized source.",
        "Build standalone fari/ear_choice.py, numpy only. Function suppress(pcm) takes 1D length 16000 signed int16 mono waveform. Reshape to 8 nonoverlapping epochs of 2000 samples. Use rfft per epoch, subtract the across-epoch 35th percentile magnitude per bin flooring at zero, preserve phase, irfft and round, clip to int16. Aim to reject persistent background tones while keeping sparse musical notes. Function choose(clean,raw,filtered) takes three equal shape arrays (n,72) unsigned or signed integer nibbles 0..15, n>=2. For each route (raw,filtered), rowwise L2-normalize and match against normalized clean calibration examples by cosine. Choose higher average cosine similarity to same example minus maximum similarity to a different example. Use zero vectors as zero; ties within 1e-9 choose raw. Return tuple (winning int index 0 or 1, tuple of two Python float scores). Strict validation, no mutation or IO. Compact deterministic code.",
    ),
    "recognition_review": (
        "Challenge a plan for scene recognition using five first takes to name audiovisual scenes, with newly filmed continuations as queries. Measured pixels and audio only. Include appropriate limits and exact null controls. Do not overclaim self recognition.",
        "Critique a bounded event-driven shadow experiment. 23 Fari learners choose between raw and denoised sound using prior sensory performance, send short learned signs and react with a local card over signed Comlink. What tests distinguish portable identity, routing, delivery and action? Include simple failure injection.",
    ),
    "afterthought": (
        "Build standalone fari/emphasis.py, numpy only. Inputs x float or int (n,16) nonnegative word counts with nonempty rows, y (n,d) nonnegative listener observations with nonempty rows, more length n integer additional glyphs 0..15, n>=3. Function weight(x,y,more) returns Python float. Fit a ridge listener on L2-normalized count rows X and normalized observations Y, lambda=0.15, no intercept. Use exact leave-one-out coefficient matrices (batched solve or Sherman Morrison) to score predicting each omitted Y from x[i] + alpha * onehot(more[i]) via that omitted-fit listener, normalizing each prediction and measuring mean cosine to Y. Choose alpha from [0.,0.0625,0.125,0.25,0.5,0.75,1.] with highest mean, ties within 1e-10 go smaller. Validate inputs, compact deterministic efficient code, no IO or dependencies beyond numpy.",
        "Build standalone fari/paired.py numpy only. Function changes(base, adjusted, mask) takes same-shape bool numpy arrays (directed_pairs,items) for correctness and subset mask. Return dict Python ints with keys n,before,after,fixed,lost,unchanged and improved_pairs,regressed_pairs,tied_pairs, ignore pairs with zero eligible entries in pair counts. Pairs are compared by net eligible correct. Validate inputs, no IO, short deterministic code.",
    ),
    "improv": (
        "Build fari/motif.py Python numpy only. No semantic slots. Function learn(x,initial,steps=120) for finite nonnegative arrays x (n,d), initial (16,d), return learned row-unit-norm nonnegative dictionary (16,d) via multiplicative-update NMF using only x. Deterministic, initialize coefficients by overlap. Function sing(x,atoms,limit=5,cost=0.11) returns a list of tuples (one per input row) each 1..limit integer glyphs in 0..15. Greedy nonnegative matching pursuit choose the unit atom maximizing residual correlation, subtract optimal nonnegative projection, allow repeats, stop after first if next reduction of squared error divided by ORIGINAL squared norm is below cost. Use signed residual. No feature metadata, no input modification, no file access. Validate values. Compact code.",
        "Build fari/inquiry.py Python numpy only. Function ask(bag,asked) takes finite nonnegative array (n,16) of glyph counts and a list of distinct prior row indices. Return int unasked index maximizing predictive variance z.T @ inv(0.15*I + Z.T @ Z) @ z where rows z=L2-normalized count vectors, Z=normalized asked rows, ties choose first. Function listen(train,observed,test) learns ridge regression from L2-normalized 16-d glyph counts in train to listener perceptions observed (n,d) nonnegative floats with each observation unit normalized, predicts array (m,d) for normalized test counts (m,16), ridge=0.15. No intercept. Validate dimensions, finiteness and nonnegative entries. Compact deterministic numpy only. No file access.",
    ),
    "improv_review": (
        "Stress test a synthetic assay of grammar-free signaling. Each of 23 separate learners sees raw local measured light, audio summaries for 48 scenes, learns its own 16 atoms without labels. Variable-length sparse words on shared alphabet. Listener requests examples maximizing glyph coverage, binds to own perception by shared attention. Predict an unseen composition among eight local choices, 16 unseen global compositions. Give leakage controls and limits.",
        "Design an independent diagnostic for partner-specific vs general communication and for curiosity vs random in a 23-agent nonnegative sensory dictionary, variable-length production and ridge-listener game. No preset slots. Which interpretation would be overreach? No user data.",
    ),
    "rejoin": (
        "Build fari/partial.py, numpy and itertools only. Function fit_partial(x,y) takes integer ndarrays (n,3), n>=0, paired words in two alphabets, source glyphs 0..15 and target -1..15 where -1 is missing. Return (order,table) numpy integer arrays (3,) and (3,16). Target slot j is a one-to-one substitution of source slot order[j]. Select permutation minimizing sum over target slots of bidirectional errors from contingency counts excluding missing targets for each slot, ties lexicographic. table[j,g] gives most frequent observed target for source glyph g in that paired column or -1 for unseen. No guessing missing values, validate inputs, compact deterministic code. No I/O.",
        "Build fari/adapt.py using numpy and itertools only. Function next_word(words,asked,aligned) -> int selects unasked index. words integer ndarray (n,3) unique source words glyphs 0..15. asked list of distinct indices. aligned integer ndarray (len(asked),3) translated glyphs 0..15 OR -1 erasures. Target column j is injective substitution of unknown source column p[j]. Enumerate plausible permutations via equality consistency of known pairs separately for each target slot. Prioritize candidate words maximizing expected number of still missing associations (source glyph not seen WITH a known target in this slot, sum counts across plausible permutations and target slots), then try to disambiguate orders by comparing equality with previous words, then first index. No knowledge of future erasures. Validate inputs, fail closed on inconsistent or exhausted data. Efficient for 24 words and 8 turns. No I/O.",
    ),
    "translation": (
        "Build fari/lexicon.py using only numpy and itertools. Learn a translator from aligned examples of two opaque three-glyph dialects with unknown column permutation and private distinct glyph substitutions in each slot. Function fit(x,y) takes integer numpy arrays (n,3) of glyphs 0..15 (allow n=0), returns (order,table) numpy int arrays shapes (3,) and (3,16). For target column j, source column order[j], table[j,source_glyph] predicts its target glyph by most frequent aligned target or -1 if unobserved. Choose permutation minimizing summed bidirectional prediction errors on counts, ties lexicographically first. translate(words,order,table) returns mapped int array shape like words (m,3) with -1 per missing glyph. Validate inputs. No I/O, compact and deterministic.",
        "Build fari/curiosity.py, only numpy and itertools. A listener has a catalogue of unique foreign three-glyph words and wants to learn a column permutation and 3 substitution tables from a few demonstrations. Function choose(words, asked, aligned) -> int index of next unasked word. words integer ndarray (n,3) 0..15. asked list of distinct row indices, aligned int array (len(asked),3) of local translations learned so far in same order. Prioritize covering unseen (source column,glyph) pairs, break ties by disambiguating remaining plausible permutations via equality patterns, then deterministic lowest index. Validate inputs, ValueError when exhausted. No I/O. Compact, fast for n=24 and thousands of calls.",
    ),
    "islands_review": (
        "Four isolated naming games (23 frozen text encoders plus learned lexicons) invent triples for visual position, melody and rhythm. Foreigners see a shuffled catalogue then request measured four-bit pixel and spectral thumbnails in Fari for a few words. Test translation of new combinations from bare words. What critical leakage controls and limits should we include?",
        "Audit this synthetic design. 23 private learners invent triples in four independent groups, then 396 directed pairs use Fari questions with iconic audiovisual demonstrations to induce translation. One fixed world plus independent replications, withheld compositions, shuffle and muted controls. Suggest strongest test that this was bilateral communication and not just an imposed cipher.",
    ),
    "calibration": (
        "Write standalone Python module fari/calibration_vote.py, numpy only. Function consensus(roots,prior,flags,readings) returns (targets,available). roots integer array (6,) ids in 0..22, prior int source id 0..22, flags uint8 (6,3) binary indicates observer can distinguish a particular lamp's two states on calibration. readings uint8 (6,48,3) labels in 0..15. Reject malformed shapes, dtypes or ranges. Remove prior and duplicated roots entirely. Per output choose first five eligible flagged in original order if >=5 else first three if >=3 else abstain. Require strict majority on all 48 rows in that column. Return targets uint8 (48,3) with winning glyphs (zeros on abstained columns) and available bool (3,). Do not mutate inputs. No tools or IO, under 60 lines.",
        "Write Python module fari/calibration_stats.py numpy only with function interval(before,after,valid). Inputs bool ndarray (506,16) matrices marking per-cell hits and valid. Validate strictly, ignore empty worlds, reject zero total. For each nonempty world compute before and after accuracies restricted to valid cells. Return JSON-safe dict: worlds (count), before and after (unweighted mean world accuracies), gain (after minus before paired mean), bounds (two floats as list, paired two-sided percentile interval with Bonferroni for four contrasts, family 95%, seed 712900 and 10000 resamples over retained worlds). Batch for memory. Under 45 lines. No IO.",
    ),
    "interpretation7": (
        "Sealed synthetic inherited-policy study using prior sensor calibration. E 82.89% to 94.13%, F 93.94%, but in worlds with unique original lamp anchors E fixed 279 and broke 317 answers. On inverted E 4.46% to 93.90%, repeated single-source evidence never authorized edits. Review the strongest justified interpretation, risk of pooling and the right validation target. No tools.",
        "Audit planned new-seed replication, same 23 fixed sensor caches, no production data. Add three witnesses and calibrated per-column abstention, compare with same six witnesses ignoring self-reports and original three. Two-sided paired intervals across worlds with unambiguous original anchors. How distinguish calibration benefit from simply asking more speakers and justify any downstream release? No tools.",
    ),
    "correction": (
        "Build fari/revision.py. Use numpy and from .heritage_fit import fit, predict. No IO. Implement challenge(state,x,scout), return uint8 (48,3) equal 1 where predict(state,x) differs from scout else 0. Implement revise(state,x,mask,prior,roots,readings,order) returning (new,changed) where changed is bool array (3,), new is copy of state. state uint8 (3,15) one opaque row per output, fit(x,y,order) produces that shape. x uint8 (48,8), scout and each reading uint8 (48,3) glyphs in 0..15, mask binary uint8 (48,3), prior integer root in 0..22, roots integer array (4,) in 0..22 and readings uint8 (4,48,3), order uint8 permutation of 0..15. Validate shapes, dtypes and bounds. Ignore prior and exclude any duplicated roots entirely. Require at least 3 remaining distinct roots. If fewer or no challenge, return unchanged. For each cell take strict majority across independent readings. Fill unresolved cells using inherited prediction. Fit one candidate on all 48 examples. Replace a single output row only where challenged at least once AND all 48 cells have strict majority in that output AND candidate makes at least 3 fewer errors than inherited on these targets. Apply independently by column. No truth access. Avoid mutation. Under 105 lines.",
        "Build fari/revision_stats.py. Python 3.12 with numpy, no IO. Implement compare(scores, seats, valid), where valid bool ndarray (506,16) indicates valid test cells (4 to 16 per world) and scores dict with keys exactly before, corrected, successor, frozen, shuffled, scout each bool ndarray of shape (506,16), and seats integer array (506,9) in range 0..22. Validate strictly, 9 distinct per row, all 22 per role. Compute each world accuracy only over valid entries, equally weight all 506 worlds. Return JSON-safe dict with rates mapping each key to mean world accuracy, intervals mapping each string corrected-before, successor-frozen, successor-shuffled, successor-scout to list [lo,hi] of Bonferroni simultaneous two-sided 95% paired difference percentile intervals over 10000 bootstrap draws (seed 712447) resampling entire worlds and same draws for all four contrasts, and by_final list of 23 accuracies of successor grouped on seat column 5. No IO. Under 70 lines.",
    ),
    "dissent": (
        "Critique a Fari correction study. Reopen 506 inherited E learners in paired natural and single feedback-inverted conditions. E detects conflict with a scout on 48 exercises, asks for provenance and corroboration from three independent sensors plus D her teacher. Only majority supported changes may update. E teaches F on 48 other inputs and shuts down. 4-16 never seen tests per world. Identify strongest controls for confounding correction with refitting and leakage, and honest scoring.",
        "A learner sees a contradiction, asks who originally saw it through signed Fari messages, discounts her own lineage, seeks two further witnesses, and passes the amended rule to F. Which echo, provenance, and inaccurate-scout tests would refute overclaiming epistemic agency? Synthetic tasks, no authority.",
    ),
    "retention": (
        "Critique the interpretation of these synthetic Phase VI aggregate results, no tools. A and B teach C from noisy observations. C teaches D, D teaches E using new unlabeled exercises after restarting from 45-byte sparse tables. E matches C 99.17%, gets 82.99% correct vs label shuffles around 12%, copies 98.51% of C mistakes. A single column flip in A/B feedback reaches E 99.56%. Fixed label tie break yields identical results. What is demonstrated, what remains unsupported?",
        "Consider interpretation and release criteria, no tools. 506 synthetic teaching chains cover ordered pairs across a fixed cohort of 23 model sensor caches. Tables are relearned from new examples in Fari after process exit. Separate pilot will re-open only the final 45-byte table on fresh examples. Given 82.99% answers vs 70.15% unambiguous physical recovery, recommend which use cases should remain research-only and a decisive falsification experiment.",
    ),
    "inheritance": (
        "Write the module fari/heritage_fit.py for Phase VI, a NumPy only sparse multi-output Fari learner. Implement fit(x,y,order) where x,y are integer glyph matrices (48,8),(48,3) in [0,15] with at most two distinct glyphs per column. order is an integer permutation of 0..15 from a local frozen model. Rank glyphs by position in order. Pick independent input subsets size 1..3 per output, minimize (training mistakes + subset size, subset size, lexicographic subset), predict via the local majority per bin, ties to earlier output glyph in order, empty bins use global majority. No parity or target hints. IMPORTANT compact state exactly uint8 ndarray (3,15) per output 3 input positions padded on RIGHT with 255, then 3 first-ranked input glyphs (one for each selected column, padded on RIGHT with 255), then 8 table entries (index bit j is 1 iff that observed input differs from its stored first-ranked glyph, j=0 least significant), then global majority. Provide predict(state,q) returning uint8 (len(q),3). Use vectorized numpy bincount across subsets for speed. No I/O. Keep under 100 lines.",
        "Write fari/heritage_stats.py for Phase VI, NumPy only. Implement summarize(scores,roles), scores dict str to matching boolean matrices (506,64), with keys C,D,E,shuffled,unrelated,empty, roles integer array (506,5) 0..22 no repeat within row, balanced 22 per seat per column. Validate strictly raising ValueError. Return JSON-safe dict with rates (key to float), simultaneous (key to pair of floats [lo,hi] for paired difference E minus each of shuffled,unrelated,empty,C using Bonferroni-adjusted two-sided 95% percentile intervals over 10000 whole-world bootstrap draws, seed 61371), leave_one_out (min,max of E after deleting one seat across all roles), by_E (list of 23 final-seat rates). No I/O. Keep under 75 lines.",
    ),
    "lineage": (
        "Two observers teach C from 48 noisy 8-bit events with 3 binary outputs. C relearns a small table after receiving Fari. C teaches D on 48 fresh queries, D teaches E on a further 48. All tested on 64 other examples. Propose concrete controls for answer leakage from sampling and error copying. No tools.",
        "Design fail-closed persistence and restart tests for a chain of compact learned 45-byte states. No original lesson can reach later learners, only Fari demonstrations. All same host simulation. How to distinguish durable inheritance from replay or a shared secret? No tools.",
    ),
    "teaching": (
        "Phase V synthetic test. Two personal models observe independent private factors of an eight by eight event. In lessons the third sees only their encrypted opaque glyphs and the teacher's delayed outcome glyph. At test she must predict outcomes of unseen pairs by learning transformations between rows. Propose the hardest practical controls for target and ordering leaks, including negative controls that can exploit the split. No tools.",
        "23 frozen agents rotate all ordered teacher-learner pairs via A=i-d B=i+d C=i for i=0..22 and d=1..22 mod 23. They see generated episodes from a single causal family. Recommend inferential units, honest uncertainty and a gate for evidence beyond one-view recall. Give a concrete blind test. No tools.",
    ),
    "design": (
        (
            "Critique a design that fits a new learned two-factor discrete language on "
            "communication activation vectors from 23 frozen agents. Withhold certain "
            "action-topic combinations from language training but not pretraining, and "
            "test on later choices. Give one falsifier for productive reuse and a matched "
            "control. Distinguish giving a sender a label from predicting a decision."
        ),
        (
            "Propose a blind, executable transfer test using synthetic evidence vectors, "
            "communicative agents and a third-party learner. Distinguish useful information "
            "about the world from just transmitting end labels. Include leakage controls "
            "and one failure criterion."
        ),
    ),
    "evidence": (
        (
            "Audit a synthetic four-way matching test. A sender encodes private evidence "
            "in a short learned message. A receiver picks the matching representation "
            "among four later examples with identical action and topic. Neither agent "
            "receives action or topic labels during training. Show how the game could "
            "succeed through a shortcut without conveying evidence. Specify a matched "
            "negative control and an independent target that could falsify this claim."
        ),
        (
            "Challenge a synthetic evidence test with 23 simulated speakers sharing "
            "training and repeated examples across listeners. Each receiver chooses "
            "one of four items. Success requires ten points over chance and shuffled "
            "messages and a positive lower 95% bound over shuffle. Name a dependency "
            "that can invalidate the bound. Specify the resampling unit, permutation "
            "constraints and a failure rule for sparse or reused choice sets."
        ),
    ),
}


def digest(text):
    return sha256(text.encode()).hexdigest()


def compact(value):
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def plan(panel="design", models=MODELS):
    # Match the first panel's signed purpose, nonce and acceptance criteria.
    original = panel == "design"
    name = "voyage" if original else "fari_" + panel
    domain = "voyage/v1" if original else f"fari/{panel}/v1"
    criteria = (
        "Return only the requested ballot."
        if original
        else "Give a concrete methodological critique in at most 130 words."
    )
    build = panel in (
        "inheritance",
        "correction",
        "calibration",
        "translation",
        "rejoin",
        "improv",
        "afterthought",
        "recognition",
        "perception",
        "harmonics",
    )
    if build:
        criteria = "Return a standalone Python module as plain source only."
    nodes = []
    for i, (question, model) in enumerate(zip(QUESTIONS[panel], models, strict=True)):
        ident = ("fari" if original else panel) + str(i)
        prompt = (
            (
                "No tools, file access or external actions. Return Python 3.12 source only. "
                "No Markdown or explanation. "
            )
            if build
            else PREFIX
        ) + question
        nodes.append(
            {
                "id": ident,
                "name": ident,
                "model": model,
                "session_mode": "new_session",
                "permission_policy": "strict",
                "goal": domain + " " + digest(prompt),
                "acceptance_criteria": criteria,
                "prompt": prompt,
            }
        )
    return {
        "version": 1,
        "name": name,
        "nodes": nodes,
        "description": (
            "Independent private simulated ballots"
            if original
            else "Synthetic component builds"
            if build
            else "Synthetic evidence test critiques"
        ),
        "defaults": {"timeout_seconds": 240, "max_concurrency": 2},
        "coordinator": {"enabled": False, "model": models[0]},
    }


def _require(ok, reason):
    if not ok:
        raise ValueError(reason)


def _verify_room(room, raw, task, result):
    with tempfile.TemporaryDirectory() as tmp:
        path = Path(tmp) / "handoff.json"
        path.write_bytes(raw)
        output = subprocess.check_output(
            [room, "verify", path, task, digest(compact(result))], timeout=30
        )
    _require(json.loads(output) == result, "different verified result")


def verify(run, spec, room=None):
    """Check both expected nodes. Do not copy answer text or identities into the summary."""
    expected = {n["id"]: n for n in spec["nodes"]}
    _require(
        run["status"] == "completed" and set(run["nodes"]) == set(expected),
        "incomplete or unexpected panel",
    )
    submitted = run["pipeline"]["nodes"]
    _require(
        len(submitted) == len(expected)
        and all(
            all(actual[k] == v for k, v in wanted.items())
            for actual, wanted in zip(submitted, spec["nodes"], strict=True)
        ),
        "changed plan or prompt",
    )
    seen_tasks = set()
    summaries = []
    for ident, node in expected.items():
        v = run["nodes"][ident]
        _require(
            v["id"] == ident
            and v["status"] == "completed"
            and v["model_enum"] == node["model"]
            and v["session_mode"] == "new_session",
            "wrong route, session or node",
        )
        f = v["finalized"]
        raw = base64.b64decode(f["handoff_json"], validate=True)
        proof = json.loads(raw)
        task, result = proof["Task"], proof["Result"]
        lease = result["Lease"]
        _require(
            task["Purpose"] == node["goal"]
            and task["Nonce"] == ident
            and task["SpecificationHash"] == digest(compact(node["goal"]))
            and task["AcceptanceHash"] == digest(compact(node["acceptance_criteria"]))
            and task["GoalID"] == run["nexum_goal_id"] == lease["GoalID"],
            "different prompt, acceptance criteria or goal",
        )
        _require(
            f["task_id"] not in seen_tasks
            and f["node_id"] == ident
            and f["task_id"] == v["nexum_task_id"] == lease["TaskID"]
            and f["protocol_id"] == v["nexum_protocol_id"] == lease["ProtocolID"]
            and f["head"] == v["nexum_head"] == result["Head"]
            and f["result"] == result,
            "repeated or mismatched handoff",
        )
        seen_tasks.add(f["task_id"])
        answer = v["output"]
        _require(
            answer.strip()
            and v["outcome"] == f["outcome"] == result["Outcome"] == "accepted"
            and f["slot"] == "output"
            and f["size"] == len(answer.encode())
            and f["digest"] == v["handoff_digest"] == digest(answer)
            and result["Artifacts"] == [{"Slot": "output", "Digest": f["digest"]}],
            "unaccepted or changed output",
        )
        if room:
            _verify_room(room, raw, f["task_id"], result)
        summaries.append(
            {"node": ident, "model": node["model"], "output_sha256": f["digest"]}
        )
    return {"handoffs_verified": bool(room), "reviews": summaries}


def dispatch(spec, ctl, out):
    """Reserve a new file before dispatch. Keep the run even if later checks fail."""
    with os.fdopen(os.open(out, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as f:
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp).resolve() / "panel.yaml"
            path.write_text(compact(spec))
            workspace = path.parent / "workspace"
            workspace.mkdir()
            response = subprocess.check_output(
                [
                    ctl,
                    "run",
                    path,
                    "--workspace",
                    workspace.as_uri(),
                    "--json",
                    "--wait",
                ],
                timeout=600,
            )
        run = json.loads(response)["run"]
        json.dump(run, f, ensure_ascii=False)
    return run


def main(argv=None):
    parser = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter
    )
    parser.add_argument("--panel", choices=QUESTIONS, default="design")
    parser.add_argument(
        "--models", nargs=2, default=MODELS, metavar=("FIRST", "SECOND")
    )
    choice = parser.add_mutually_exclusive_group()
    choice.add_argument(
        "--live", action="store_true", help="dispatch two metered reviews"
    )
    choice.add_argument("--verify", type=Path, help="check a saved run offline")
    parser.add_argument("--ctl", default="dag-ctl", help="Nectere dag-ctl executable")
    parser.add_argument(
        "--room", help="Mothers room executable for signature verification"
    )
    parser.add_argument("--out", type=Path, help="new private run file for --live")
    args = parser.parse_args(argv)
    if args.live != bool(args.out):
        parser.error("--live and --out must be supplied together")
    spec = plan(args.panel, args.models)
    if not args.live and not args.verify:
        print(json.dumps(spec, indent=2))
        return
    try:
        if args.live:
            run = dispatch(spec, args.ctl, args.out)
        else:
            raw = json.loads(args.verify.read_bytes())
            run = raw.get("run", raw)
        print(json.dumps(verify(run, spec, args.room), indent=2))
    except (
        AttributeError,
        KeyError,
        OSError,
        ValueError,
        TypeError,
        subprocess.SubprocessError,
    ) as exc:
        parser.exit(
            1,
            f"Panel check failed ({type(exc).__name__}). Check the saved run and model routes.\n",
        )


if __name__ == "__main__":
    main()
