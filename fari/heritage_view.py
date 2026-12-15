"""Build a private, self-contained trace viewer. All examples stay on the local disk."""

import argparse
import json
import os
from pathlib import Path

import numpy as np

from .heritage import compact, settings
from .heritage_memory import digest
from .heritage_score import exact
from .heritage_world import N, alphabets, encode, flip, roster, world
from .speech import require

STYLE = """
*{box-sizing:border-box}body{background:#f7f6f0;color:#142e37;font:16px/1.48 system-ui,sans-serif;margin:0}
main{max-width:1080px;padding:3rem 2rem;margin:auto}h1{font:normal clamp(2.6rem,6vw,4.7rem)/1.08 Georgia,serif;margin:.6rem 0}
h2{font-size:1.25rem;margin:.8rem 0}p{max-width:75ch}small,.k{font:600 12px/1.5 system-ui;letter-spacing:.11em;text-transform:uppercase}
.k{color:#31766a}.metrics{display:flex;flex-wrap:wrap;gap:1.4rem 4rem;border-block:1px solid #b8c7bf;padding:1rem 0;margin:1.6rem 0}
strong{font:normal 2.3rem/1.2 Georgia,serif;display:block}.choices{display:flex;flex-wrap:wrap;gap:.45rem;align-items:center}
label{padding:.54rem .82rem;background:#e5e9e2;border-radius:5px;cursor:pointer}label:hover{box-shadow:inset 0 0 0 1px #486}
input{position:absolute;opacity:0;width:1px;height:1px}input:focus-visible+label{outline:3px solid #ac6f32}
input:checked+label{background:#173e47;color:white}article{display:none;width:100%;order:2;padding:.8rem 0}
.grid{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:12px}
.tile{background:white;padding:1rem;border-radius:9px;border:1px solid #dfe4de}.tile p{margin:.6rem 0;font-size:.93rem}
code{font:normal 15px/1.65 ui-monospace,monospace;color:#135660;overflow-wrap:anywhere}code span{display:inline-block}
.tag{font-weight:600;color:#206a57}.miss{color:#a43820}.exam{background:#153c43;padding:1rem 1.25rem;color:white;margin:1rem 0;border-radius:8px}
.exam code{color:#aee7cc}.exam p{margin:.25rem 0}.fine{font-size:.9rem;color:#46626a}footer{border-top:1px solid #bbc9c4;font-size:.87rem;padding-top:1rem}
@media(max-width:760px){main{padding:1.4rem 1rem}.grid{grid-template-columns:1fr}.metrics{gap:1rem 2rem}}
"""


def word(row):
    return (
        "<code>"
        + "".join(f"<span>&lt;{int(v):02d}&gt;</span>" for v in row)
        + "</code>"
    )


def render(sensors, archive):
    table = alphabets(sensors)
    receipt = json.loads((archive / "receipt.json").read_bytes())
    require(
        receipt["binding"] == digest(compact(settings(sensors, N))), "wrong archive"
    )
    arms = []
    for name in ("original", "changed"):
        p = archive / name / "received.npz"
        require(
            digest(p.read_bytes()) == receipt["arms"][name]["received"],
            "different trial",
        )
        with np.load(p, allow_pickle=False) as file:
            arms.append(dict(file))
    base, other = arms
    roles = roster()
    worlds = [world(table, r, i) for i, r in enumerate(roles)]
    truth = np.stack([encode(w.lamp, w.oracle()[-64:]) for w in worlds])
    c, d, e = [exact(base[s], truth) for s in "CDE"]
    same = exact(base["C"], base["E"])
    flipped = exact(
        other["E"],
        np.stack(
            [flip(base["E"][i], w.lamp, w.position) for i, w in enumerate(worlds)]
        ),
    )
    cases = [
        ("Preserved", c & d & e),
        ("Error repeated", ~c & same),
        ("D corrected", ~c & d & e),
        ("E corrected", ~c & ~d & e),
        ("E drifted", c & d & ~e),
        ("Change resisted", ~flipped),
    ]
    choices = []
    selector = []
    for k, (name, mask) in enumerate(cases):
        if not mask.any():
            continue
        n, j = map(int, np.argwhere(mask)[0])
        lamp = worlds[n].position
        a, b, cs, ds, es = [f"{int(seat) + 1:02d}" for seat in roles[n]]

        def lesson(title, observation, feedback):
            return (
                f'<div class="tile"><b>{title}</b><p>Input<br>{word(observation)}</p>'
                f"<p>Feedback<br>{word(feedback)}</p></div>"
            )

        def exam(s, seat, n=n, j=j):
            ok = exact(base[s][n, j], truth[n, j])
            tag = (
                '<span class="tag">Correct</span>'
                if ok
                else '<span class="tag miss">Incorrect</span>'
            )
            return (
                f'<div class="tile"><b>{s} · Seat {seat}</b><p>Original lesson<br>{word(base[s][n, j])} {tag}</p>'
                f"<p>Changed lesson<br>{word(other[s][n, j])}</p></div>"
            )

        selector.append(f"#pick{k}:checked ~ #sample{k}" + "{display:block}")
        choices.append(f"""
        <input type="radio" name="trace" aria-controls="sample{k}" id="pick{k}" {"checked" if k == 0 else ""}>
        <label for="pick{k}">{name}</label>
        <article id="sample{k}">
        <small>World {n + 1} · Question {j + 1} · {int(mask.sum()):,} matching cases</small>
        <h2>Three different lessons</h2>
        <p class="fine">First row of each 48-row lesson. A and B supply four inputs each. A reports lamps 1 and 3, B reports lamp 2. The first card combines their reports in lamp order.</p>
        <div class="grid">
        {lesson(f"A{a} + B{b} → C{cs}", base["C_x"][n, 0], base["C_y"][n, 0])}
        {lesson(f"C{cs} → D{ds}", base["D_x"][n, 0], base["D_y"][n, 0])}
        {lesson(f"D{ds} → E{es}", base["E_x"][n, 0], base["E_y"][n, 0])}
        </div>
        <div class="exam"><p>One unseen exam input &nbsp; {word(base["exam"][n, j])}</p>
        <p>Correct word &nbsp; {word(truth[n, j])}</p></div>
        <h2>How the answers traveled</h2>
        <p class="fine">Each student answered separately after all three were frozen. The second run swapped the two feedback symbols for lamp {lamp + 1} in the founding lesson. The exam input stayed fixed.</p>
        <div class="grid">{exam("C", cs)}{exam("D", ds)}{exam("E", es)}</div>
        <p><b>{"E changed exactly the indicated lamp." if flipped[n, j] else "E did not reproduce the exact one-lamp change."}</b></p>
        </article>""")
    return f"""<!doctype html><html lang="en"><meta charset="utf-8">
    <meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
    <meta name="viewport" content="width=device-width, initial-scale=1">
    <title>Fari · Inherited lessons</title><style>{STYLE}{"".join(selector)}</style>
    <main><div class="k">Fari / Phase VI &nbsp; · &nbsp; Private research</div>
    <h1>What did E inherit?</h1>
    <p>Two Mothers report observations. Three successive learners rebuild a rule from demonstrations alone. Compare the answers they gave to the same question.</p>
    <div class="metrics"><div><small>C and E agree</small><strong>{same.mean():.2%}</strong></div>
    <div><small>E correct</small><strong>{e.mean():.2%}</strong></div>
    <div><small>C’s errors repeated</small><strong>{same[~c].mean():.2%}</strong></div>
    <div><small>Single change passed on</small><strong>{flipped.mean():.2%}</strong></div></div>
    <div class="choices">{"".join(choices)}</div>
    <footer>First matching example per category from {e.size:,} held-out synthetic events. Categories overlap. Seats are pseudonymous. Readings show payloads only. Scores compare exact symbols. Physical interpretation requires separate calibration. No live decisions.</footer></main></html>"""


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    for name in ("sensors", "archive", "out"):
        p.add_argument("--" + name, required=True, type=Path)
    a = p.parse_args()
    require(
        not any((p / ".git").exists() for p in a.out.resolve().parents),
        "private output only",
    )
    page = render(a.sensors, a.archive)
    with os.fdopen(
        os.open(a.out, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w"
    ) as f:
        f.write(page)
