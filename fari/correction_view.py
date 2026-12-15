"""Render private local traces only after replaying their archived evidence."""

from pathlib import Path

import numpy as np

from . import calibration_score, correction_score
from .calibration import inputs
from .correction import arguments, write
from .correction_data import ARMS, prepare, proctor
from .heritage_fit import predict
from .heritage_score import exact
from .heritage_view import STYLE, word
from .heritage_world import N, alphabets
from .speech import require


def samples(s, held, path, arm, extra=None):
    is_cal = extra is not None
    gold, _ = proctor(held)
    with np.load(path / "evidence.npz", allow_pickle=False) as raw:
        a = dict(raw)
    prior = s.origins[ARMS[arm]][1][0]
    current = np.fromfile(
        (path.parent if is_cal else path) / "E", dtype=np.uint8
    ).reshape(N, 3, 15)
    old = calibration_score.batch(prior, s.quiz)
    now = calibration_score.batch(current, s.quiz)
    final = extra[0]["final"] if is_cal else a["answers"]
    lesson = extra[0]["y"] if is_cal else a["ty"]
    before = exact(old, gold)
    after = exact(now, gold)
    sent = exact(final, gold)
    clear = np.array([np.all(w.anchors[:, 0] != w.anchors[:, 1]) for w, _ in held])
    base = clear[:, None] & a["mask"].any((1, 2))[:, None] & s.valid
    if is_cal:
        unfiltered = extra[2]
        cases = [
            ("Repair retained", ~before & after & sent),
            ("Flags mattered", ~exact(unfiltered, gold) & sent),
            ("F drifted", after & ~sent),
        ]
    else:
        cases = {
            "natural": [
                ("Repair", ~before & after & sent),
                ("Regression", before & ~after & ~sent),
            ],
            "inverted": [("Inversion", ~before & after & sent)],
            "echo": [("Repeated source", ~before & ~after & ~sent)],
            "misleading": [("False alarm", before & after & sent)],
        }[arm]
    for title, select in cases:
        choices = np.argwhere(base & select)
        if not len(choices):
            continue
        i, j = map(int, choices[0])
        contested = np.flatnonzero(a["mask"][i].any(0))
        relevant = [k for k in contested if old[i, j, k] != now[i, j, k]]
        lamp = int((relevant or list(contested))[0])
        row = int(np.flatnonzero(a["mask"][i, :, lamp])[0])
        e, f = map(int, s.roles[i, 4:6])

        def seat(v):
            return f"{int(v) + 1:02d}"

        def card(label, body):
            return f'<div class="tile"><b>{label}</b><p>{body}</p></div>'

        ids = s.roles[i, [3, 6, 7, 8]]
        origins = a["roots"][i]
        evidence = a["reports"][i, :, row]
        if is_cal:
            ids = np.r_[ids[0], extra[1][i]]
            origins = ids
            evidence = np.vstack([evidence[0], extra[0]["readings"][i, :, row]])
        rows = []
        for k, (speaker, source, reading) in enumerate(
            zip(ids, origins, evidence, strict=True)
        ):
            reason = (
                "Original teacher"
                if k == 0
                else "Repeated origin"
                if arm == "echo"
                else "Separate report"
            )
            flags = "—"
            if is_cal and k:
                status = extra[0]["flags"][i, k - 1]
                flags = word(status)
                mask = extra[0]["flags"][i, :, lamp].astype(bool)
                n = 5 if mask.sum() >= 5 else 3
                reason = (
                    "Voted"
                    if mask.sum() >= 3 and k - 1 in np.flatnonzero(mask)[:n]
                    else "Not counted"
                )
            rows.append(
                f"<tr><td>{'DGHIJKL'[k]}{seat(speaker)}</td><td>{seat(source)}</td><td>{word(reading)}</td><td>{flags}</td><td>{reason}</td></tr>"
            )
        tx = a["tx"][i]
        changed = np.flatnonzero((predict(prior[i], tx) != lesson[i]).any(1))
        b = int(changed[0]) if changed.size else 0
        delta = (
            ", ".join(
                str(k + 1) for k in np.flatnonzero((prior[i] != current[i]).any(1))
            )
            or "none"
        )
        exam = [
            card(
                label,
                word(value)
                + (
                    "<br>Correct"
                    if np.array_equal(value, gold[i, j])
                    else "<br>Incorrect"
                ),
            )
            for label, value in (
                ("E before", old[i, j]),
                ("E after", now[i, j]),
                ("F after restart", final[i, j]),
            )
        ]
        note = (
            (
                "A flag of 01 means the witness could distinguish that lamp’s two calibration states. Votes shown are for lamp "
                + str(lamp + 1)
                + "."
            )
            if is_cal
            else "The original policy checks declared origins. Witnesses do not send calibration flags in this run."
        )
        yield (
            title,
            f"""
        <small>World {i + 1} · E{seat(e)} teaching F{seat(f)} · {len(choices):,} qualifying exam answers</small>
        <h2>1. E questions G’s report</h2>
        <p class="fine">Exercise {row + 1} of 48 · Input {word(a["x"][i, row])}</p>
        <div class="grid">
        {card("Inherited prediction", word(predict(prior[i], a["x"][i])[row]))}
        {card("G → E · say", word(a["scout"][i, row]))}
        {card("E → G · which", word(a["mask"][i, row]) + "<br>01 marks a disagreement.")}
        </div>
        <h2>2. Witnesses reply with clarify</h2>
        <p class="fine">{note}</p>
        <div class="box"><table><thead><tr><th>Seat</th><th>Origin</th><th>Lamp readings</th><th>Flags</th><th>Role</th></tr></thead>
        <tbody>{"".join(rows)}</tbody></table></div>
        <p>Tables changed across all 48 exercises · <b>{delta}</b></p>
        <h2>3. E teaches F</h2>
        <p>Lesson {b + 1} · {word(tx[b])} → {word(lesson[i, b])}</p>
        <div class="exam">Unseen exam input {word(s.quiz[i, j])}<br>Correct word {word(gold[i, j])}</div>
        <div class="grid">{"".join(exam)}</div>""",
        )


def render(sensors, archive, case, trial, calibrated):
    s, held = prepare(sensors, archive, case)
    if calibrated:
        report = calibration_score.run(sensors, archive, case, trial)
        with np.load(trial / "received.npz", allow_pickle=False) as raw:
            data = dict(raw)
        with np.load(trial / "baseline/evidence.npz", allow_pickle=False) as raw:
            baseline = dict(raw)
        from .calibration import update

        ids, _, _ = inputs(s, alphabets(sensors), held)
        prior = s.origins["original"][1][0]
        ignore, _ = update(
            s, prior, baseline, ids, np.ones_like(data["flags"]), data["readings"]
        )
        unfiltered = calibration_score.batch(
            calibration_score.pupil(s, calibration_score.batch(ignore, s.teach)), s.quiz
        )
        entries = list(
            samples(s, held, trial / "baseline", "natural", (data, ids, unfiltered))
        )
        title = "Which reports count?"
        sub = "Fresh worlds · Six witnesses report their calibration"
        link = '<a href="Fari-VII.html">See the original three-witness trial</a>'
    else:
        report = correction_score.run(sensors, archive, case, trial)["network"]
        entries = [z for k in ARMS for z in samples(s, held, trial / k, k)]
        title = "Can a correction survive?"
        sub = "Original worlds · Three observers and an inherited belief"
        link = '<a href="Fari-VIIb.html">See the calibration follow-up</a>'
    style = (
        STYLE
        + """
    table{width:100%;border-collapse:collapse;text-align:left;background:#fff}
    td,th{padding:.42rem .8rem;border-bottom:1px solid #e4e9e7;white-space:nowrap}
    .box{overflow-x:auto}article{min-width:0}a{color:#196558}.choices{padding:1rem 0}
    h2{margin-top:1.6rem}th{background:#dce9e4}"""
    )
    body = []
    for i, (name, html) in enumerate(entries):
        style += f"#pick{i}:checked ~ #case{i}" + "{display:block}"
        body.append(
            f'<input type="radio" name="sample" id="pick{i}" aria-controls="case{i}" {"checked" if not i else ""}><label for="pick{i}">{name}</label><article id="case{i}">{html}</article>'
        )
    return f"""<!doctype html><html lang="en"><meta charset="utf-8">
    <meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
    <meta name="viewport" content="width=device-width, initial-scale=1">
    <title>Fari VII · {title}</title><style>{style}</style><main>
    <div class="k">Fari / Phase VII · Private research</div><h1>{title}</h1><p>{sub}</p>
    <p>{link}</p><div class="metrics"><div><small>Worlds</small><strong>506</strong></div>
    <div><small>Questions</small><strong>{report["questions"]:,}</strong></div>
    <div><small>Verified frames</small><strong>{report["frames"]:,}</strong></div></div>
    <div class="choices">{"".join(body)}</div><footer>First matching examples with distinct lamp anchors. These are decoded excerpts from larger blocks. The experiment supplied the question and update policy. Seat numbers are pseudonymous. No live decisions.</footer></main></html>"""


if __name__ == "__main__":
    p = arguments(__doc__)
    p.add_argument("--trial", type=Path, required=True)
    p.add_argument("--out", type=Path, required=True)
    p.add_argument("--calibrated", action="store_true")
    a = p.parse_args()
    require(
        not any((p / ".git").exists() for p in a.out.resolve().parents),
        "private output only",
    )
    write(a.out, render(a.sensors, a.archive, a.case, a.trial, a.calibrated).encode())
