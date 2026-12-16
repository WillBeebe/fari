"""Build a standalone, script-free view of a pair of Fari ring traces."""

import json
import math
import os
import re
import sys
from pathlib import Path

RUNS = ("matched", "crossed")
NAME = re.compile(r"[a-z][a-z0-9_]{0,63}")
HEX = re.compile(r"[0-9a-f]{64}")


def load(path):
    rows = {}
    seen = set()
    with path.open(encoding="utf-8") as f:
        for n, line in enumerate(f, 1):
            row = json.loads(line)
            ticket = row["Ticket"]
            q, a = row["Request"], row["Response"]
            if (
                ticket in rows
                or not NAME.fullmatch(row["From"])
                or not NAME.fullmatch(row["To"])
                or type(row["ReplyLine"]) is not int
                or row["ReplyLine"] < 1
                or (q["From"], q["Seq"], q["ReplyTo"]) != ("a", 1, "")
                or (a["From"], a["Seq"], a["ReplyTo"]) != ("b", 2, q["ID"])
            ):
                raise ValueError(
                    f"{path.name} line {n} has an invalid ticket or receipt link"
                )
            for frame in (q, a):
                word = frame["Tokens"]
                if (
                    not HEX.fullmatch(frame["Root"])
                    or not HEX.fullmatch(frame["ID"])
                    or frame["ID"] in seen
                    or not isinstance(word, list)
                    or len(word) > 256
                    or any(type(x) is not int or not 0 <= x <= 15 for x in word)
                ):
                    raise ValueError(f"{path.name} line {n} has an invalid frame")
                seen.add(frame["ID"])
            row["line"] = n
            rows[ticket] = row
    if len(rows) % 4 or not 3 <= len(rows) // 4 <= 24:
        raise ValueError(f"{path.name} needs two rounds with 3 to 24 actors")
    if set(rows) != {
        f"{step}_{i}" for i in range(len(rows) // 2) for step in ("ask", "back")
    }:
        raise ValueError(f"{path.name} has missing or unexpected tickets")
    return rows


def signature(frame):
    return frame["Kind"], frame["Tokens"]


def inspect(runs):
    m, c = runs.values()
    if set(m) != set(c):
        raise ValueError("Expected matching ticket sets")
    count = len(m) // 4
    routes = range(2 * count)
    names = [m[f"ask_{2 * i}"]["From"] for i in range(count)]
    if len(set(names)) != count:
        raise ValueError("Expected distinct senders")
    for i in routes:
        pair = (names[i // 2], names[(i // 2 + (1 if i % 2 == 0 else -1)) % count])
        for run, rows in runs.items():
            first, last = rows[f"ask_{i}"], rows[f"back_{i}"]
            source = rows[f"ask_{i if run == 'matched' else i ^ 1}"]["Response"]
            if (
                any((r["From"], r["To"]) != pair for r in (first, last))
                or first["Request"]["Kind"] != "say"
                or not first["Request"]["Tokens"]
                or first["Response"]["Kind"] not in ("refer", "which")
                or not source["Tokens"]
                or signature(last["Request"]) != ("teach", source["Tokens"])
                or last["Response"]["Kind"] not in ("echo", "which")
            ):
                raise ValueError(f"Unexpected {run} route or frame at {i}")
        if any(
            signature(m[f"ask_{i}"][k]) != signature(c[f"ask_{i}"][k])
            for k in ("Request", "Response")
        ):
            raise ValueError(f"The first exchange differs between runs at {i}")
    return names


def echo(rows, i):
    return signature(rows[f"back_{i}"]["Response"]) == (
        "echo",
        rows[f"ask_{i}"]["Request"]["Tokens"],
    )


def unchanged(rows, i):
    return (
        rows[f"back_{i}"]["Request"]["Tokens"] == rows[f"ask_{i}"]["Response"]["Tokens"]
    )


def ring(runs, count):
    routes = range(2 * count)
    shape = [
        '<svg viewBox="-119 -119 238 238" role="img" aria-label="Each pair of marks represents one sender. Solid marks indicate exact echoes. The inner circle is matched and the outer circle crossed.">'
    ]
    for j, (run, rows) in enumerate(runs.items()):
        for i in routes:
            deg = (i // 2 + (-0.17 if i % 2 == 0 else 0.17)) * 360 / count
            x, y = math.sin(math.radians(deg)), -math.cos(math.radians(deg))
            r = 84 + 22 * j
            hit = echo(rows, i)
            q = rows[f"ask_{i}"]
            text = f"{q['From']} → {q['To']} · {run} · {'echo' if hit else 'no exact echo'}"
            shape.append(
                f'<circle class="{run}" cx="{r * x:.2f}" cy="{r * y:.2f}" r="4.3" fill="{"currentColor" if hit else "none"}" stroke="currentColor" stroke-width="1.5"><title>{text}</title></circle>'
            )
    return (
        "".join(shape)
        + f'<text y="4" font-size="42">{count}</text><text y="24" font-size="12" letter-spacing="2">ACTORS</text></svg>'
    )


def phrase(frame):
    symbols = "".join(f"&lt;{x:02}&gt;<wbr>" for x in frame["Tokens"]) or "<i>empty</i>"
    return f"<code>&lt;{frame['Kind']}&gt;</code> <samp>{symbols}</samp>"


def proof(run, row):
    q, a = row["Request"], row["Response"]
    key = f"{run}-{row['Ticket']}"
    return f'''<section class="proof" id="{key}" tabindex="-1">
    <h4>{run.title()} · {row["Ticket"]}</h4>
    <p>{row["From"]} → {row["To"]} · trace line {row["line"]} · reply on source line {row["ReplyLine"]}</p>
    <p>{phrase(q)} → {phrase(a)}</p>
    <dl><dt>Request ID</dt><dd>{q["ID"]}</dd><dt>Request root</dt><dd>{q["Root"]}</dd>
    <dt>Reply ID</dt><dd>{a["ID"]}</dd><dt>Reply root</dt><dd>{a["Root"]}</dd>
    <dt>Reply to</dt><dd>{a["ReplyTo"]}</dd></dl>
    <a href="#seat-{row["From"]}">Close receipt</a></section>'''


def route(runs, i):
    m, c = runs.values()
    q = m[f"ask_{i}"]
    other = m[f"ask_{i ^ 1}"]["To"]
    note = (
        "The two replies carry identical symbols."
        if unchanged(c, i)
        else "The two replies carry different symbols."
    )
    direction = "Clockwise" if i % 2 == 0 else "Counterclockwise"
    parts = [
        f'''<article><h3><span>{direction}</span>{q["From"]} → <a href="#seat-{q["To"]}">{q["To"]}</a></h3>
    <table aria-label="{q["From"]} to {q["To"]}"><thead><tr><th scope="col">Step</th><th scope="col" class="matched">Matched</th><th scope="col" class="crossed">Crossed</th></tr></thead><tbody>'''
    ]
    for step, side, label in (
        ("ask", "Request", "Sent"),
        ("ask", "Response", "Heard"),
        ("back", "Request", "Returned"),
        ("back", "Response", "Answer"),
    ):
        parts.append(f'<tr><th scope="row">{label}</th>')
        for rows in (m, c):
            parts.append(f"<td>{phrase(rows[f'{step}_{i}'][side])}</td>")
        parts.append("</tr>")
    parts.append('<tr><th scope="row">Tickets</th>')
    for run in runs:
        links = [
            f'<a href="#{run}-{step}_{i}" aria-label="{run.title()} {step}_{i} receipt">{step}_{i}</a>'
            for step in ("ask", "back")
        ]
        parts.append("<td>" + " · ".join(links) + "</td>")
    parts.append(
        f"</tr></tbody></table><p>The crossed return came from <b>{other}</b>. {note}</p></article>"
    )
    return "".join(parts)


CSS = """
:root{color-scheme:light;--ink:#152e34;--muted:#455f62;--line:#ccd4ce;--sea:#006859;--rust:#99451d;--paper:#faf9f4}
*{box-sizing:border-box}
body{margin:0;background:var(--paper);color:var(--ink);font:1rem/1.5 system-ui,sans-serif;overflow-wrap:anywhere}
main{max-width:72rem;padding:0 clamp(1rem,4vw,3rem) 2rem;margin:auto}
a{color:inherit;text-decoration-thickness:1px;text-underline-offset:.18em}
a:hover{color:var(--sea);text-decoration-thickness:2px}
:focus-visible{outline:3px solid #2559d3;outline-offset:3px}
header,footer{display:flex;align-items:center;flex-wrap:wrap;gap:.7rem 1.4rem;font-size:.875rem;padding:1.2rem 0;border-bottom:1px solid var(--line)}
header b{margin-right:auto;text-transform:uppercase;letter-spacing:.2em;color:var(--sea)}
footer{border-top:1px solid var(--line);border-bottom:none;margin-top:2rem}
.hero{display:grid;grid-template-columns:1fr min(24vw,15rem);gap:2rem;align-items:center;margin:2rem 0}
h1,h2,h3,h4,p{margin:0}
h1,h2,h3{font:normal 2.25rem/1.07 Georgia,serif;letter-spacing:-.035em}
h1{font-size:clamp(2.8rem,6.25vw,4.9rem)}
p{max-width:67ch;color:var(--muted);margin-top:.8rem}
svg{width:100%;display:block}
text{text-anchor:middle;font-family:Georgia,serif;fill:var(--ink)}
text:last-child{font-family:system-ui,sans-serif}
.matched{color:var(--sea)}.crossed{color:var(--rust)}
.numbers{display:flex;flex-wrap:wrap;gap:.5rem 2rem;margin:1.3rem 0 .9rem;font-weight:600}
.numbers strong{font:normal 2rem/1 Georgia,serif;margin-left:.4rem;font-variant-numeric:tabular-nums}
nav{display:grid;gap:.35rem;grid-template-columns:repeat(auto-fit,minmax(7rem,1fr));margin:.8rem 0 1.5rem}
nav a{display:flex;align-items:center;gap:.45rem;padding:.5rem .55rem;border:1px solid var(--line);border-radius:.4rem;font-size:.82rem;text-decoration:none}
nav a small{color:var(--muted);font-variant-numeric:tabular-nums}
nav a:hover{border-color:var(--sea);background:#ecf5f0}
.kicker,h3 span{display:block;color:var(--muted);text-transform:uppercase;font:600 .72rem/1.5 system-ui,sans-serif;letter-spacing:.14em}
h3 span{margin-bottom:.5rem}
.seat{scroll-margin-top:13rem}
.grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:1rem;margin-top:.85rem}
article,.proof{border:1px solid var(--line);padding:1.2rem;border-radius:.9rem;background:#fffefa}
h3{font-size:1.8rem}
table{border-collapse:collapse;width:100%;table-layout:fixed;margin-top:1.25rem;font-size:.86rem;text-align:left}
th,td{padding:.55rem .2rem .55rem 0;vertical-align:top;border-bottom:1px solid var(--line)}
thead th:first-child{width:23%}
th{font-weight:600}
tbody th,article p,.proof p,footer,.info{font-size:.84rem;color:var(--muted)}
.trio{display:flex;align-items:center;gap:.4rem .85rem;flex-wrap:wrap;margin-top:1rem;color:var(--sea);font-size:.84rem;font-weight:600}.trio audio{display:block;width:min(16rem,100%);height:2.3rem}
tr:nth-child(3){background:#f5f4ed}
tr:nth-child(4) td{color:var(--sea)}tr:nth-child(4) td:last-child{color:var(--rust)}
code,samp,dd{font: .84rem/1.5 ui-monospace,monospace}
code{color:var(--muted)}td code{display:block}
samp{font-weight:600}i{font-weight:400}
.proof{display:none;scroll-margin-top:1rem;margin-top:.9rem}
.proof:target{display:block}
dl{display:grid;grid-template-columns:7rem minmax(0,1fr);gap:.4rem;font-size:.86rem}
dd{margin:0}
.info{margin:1.2rem 0;max-width:80ch}
@media(max-width:55rem){.grid{grid-template-columns:1fr}.hero{gap:1rem}.seat{scroll-margin-top:17rem}}
@media(max-width:42rem){
  .hero{display:block;margin:1.5rem 0}svg{width:10rem;margin:.8rem auto 0}
  nav{grid-template-columns:repeat(3,minmax(0,1fr))}
  nav a{padding:.5rem .3rem;font-size:.8rem;justify-content:center}nav small{display:none}
  .seat{scroll-margin-top:.7rem}article{padding:.9rem}
  .numbers{gap:.65rem 1rem;font-size:.9rem}.numbers strong{display:block;margin:.2rem 0}
  dl{display:block}dd{margin:0 0 .55rem}h3{font-size:1.6rem}
  th,td,tbody th,code,samp{font-size:.77rem}
}
@supports selector(:has(*)){
  .seat{display:none}
  .seat:target,.seat:has(:target),.explore:not(:has(.seat:target,.proof:target)) .seat:first-of-type{display:block}
  ACTIVE{color:white;background:var(--ink);border-color:var(--ink)}
  :is(ACTIVE) small{color:#c8eae1}
}
@media print{header,nav,.kicker,.proof,.info,footer{display:none!important}.seat{display:block!important;break-before:page}.grid{grid-template-columns:1fr 1fr}article{break-inside:avoid}}
"""


def build(folder):
    runs = {run: load(folder / f"{run}.jsonl") for run in RUNS}
    names = inspect(runs)
    routes = range(2 * len(names))
    m, c = runs.values()
    same = sum(unchanged(c, i) for i in routes)
    changed = len(routes) - same
    kept = sum(echo(c, i) and not unchanged(c, i) for i in routes)
    referred = sum(m[f"ask_{i}"]["Response"]["Kind"] == "refer" for i in routes)
    first = next((i // 2 for i in routes if not unchanged(c, i)), 0)
    select = [
        f'.explore:not(:has(.seat:target,.proof:target)) a[href="#seat-{names[first]}"].pick'
    ]
    links = []
    panels = []
    for n, name in enumerate(names):
        select.append(
            f'.explore:has(#seat-{name}:target,#seat-{name} :target) a[href="#seat-{name}"].pick'
        )
        links.append(
            f'<a class="pick" href="#seat-{name}"><small>{n + 1:02}</small>{name}</a>'
        )
        pair = (2 * n, 2 * n + 1)
        cards = "".join(route(runs, i) for i in pair)
        receipts = "".join(
            proof(run, rows[f"{step}_{i}"])
            for i in pair
            for run, rows in runs.items()
            for step in ("ask", "back")
        )
        panels.append(f'''<section class="seat" tabindex="-1" id="seat-{name}" aria-label="{name}">
          <h2>{name}</h2><div class="grid">{cards}</div>{receipts}</section>''')
    stats = "".join(
        f'<span class="{run}">{run.title()} <strong>{sum(echo(rows, i) for i in routes)} / {len(routes)}</strong></span>'
        for run, rows in runs.items()
    )
    sound = (
        '<a href="matched.wav">Listen to the matched run ↗</a>'
        if (folder / "matched.wav").is_file()
        else ""
    )
    trio = (
        '<div class="trio"><span>Ada, Luna &amp; Somerville · Fari score</span><audio preload="metadata" controls src="ada.wav" aria-label="Listen to Ada’s exchange with Luna and Somerville"></audio></div>'
        if (folder / "ada.wav").is_file()
        else ""
    )
    if same == 0 and kept == 0:
        effect = "Every swap changed the word. Every listener asked for clarification on both routes."
    elif changed:
        effect = (
            f"The swap changed {changed} words. Of those, {kept} drew an exact echo."
        )
    else:
        effect = "The swap changed no words, so the two conditions cannot distinguish the rule."
    return f"""<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Fari • The answering circle</title><style>{CSS.replace("ACTIVE", ",".join(select))}</style></head>
<body><main><header><b>Fari &nbsp; / &nbsp; {len(names)} actors</b>{sound}<a href="#method">How to read</a></header>
<div class="hero"><div><h1>The answering circle</h1>
<p>Each actor sends a decision to both neighbors, then returns each neighbor’s answer. What happens if we swap those answers?</p>
<div class="numbers" aria-label="Exact echoes">{stats}</div>
<p>We counted exact echoes of the sender’s original decision. {effect}</p>{trio}
</div>{ring(runs, len(names))}</div>
<div class="explore"><div class="kicker" id="senders">Choose a sender</div><nav aria-labelledby="senders">{"".join(links)}</nav>
{"".join(panels[first : first + 1] + panels[:first] + panels[first + 1 :])}</div>
<p class="info">Select a ticket to see its receipt IDs and roots. Select a neighbor’s name to see their side of the circle. <a href="#senders">All senders ↑</a></p>
<h2 id="method">How to read</h2>
<p>At confidence 0.75 or higher, the neighbor replies with its own decision using <code>&lt;refer&gt;</code> ({referred} routes). Below that threshold it sends its observation using <code>&lt;which&gt;</code> ({len(routes) - referred} routes).</p>
<p>In the matched run the sender returns each word to its source. In the crossed run the sender swaps the words. The neighbor checks for the exact word it sent. A match calls for an echo of the sender’s earlier decision. A mismatch calls for an empty question.</p>
<p>The two directions share a sender. The {len(routes)} routes test the programmed rule and per-sender recall with fixed inputs. Personal recognition remains an open question.</p>
<p class="info">The inner circle shows matched returns, the outer circle crossed returns. Each pair of marks represents one sender. Solid marks indicate exact echoes. The report checks ticket structure and reply links. Signature verification happens in the runtime.</p>
<footer><b>Run files</b><a href="matched.fari">Matched source</a><a href="crossed.fari">Crossed source</a><a href="matched.jsonl">Matched trace · JSONL</a><a href="crossed.jsonl">Crossed trace · JSONL</a><a href="#senders">All senders ↑</a></footer>
</main></body></html>"""


if __name__ == "__main__":
    os.umask(0o077)
    location = Path(sys.argv[1])
    html = build(location)
    with (location / "index.html").open("x", encoding="utf-8") as page:
        page.write(html)
