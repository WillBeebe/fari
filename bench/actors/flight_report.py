"""Render one live Luna migration and both controller logs. Standard library only."""

import datetime as dt
import json
import os
import re
import sys
import wave
from array import array
from html import escape
from pathlib import Path

THREADS = {
    "ada": ("first", "east", "morning"),
    "somerville": ("second", "west", "evening"),
}
REMOTE = ("east", "west", "morning", "evening")
HEX = re.compile("[0-9a-f]{64}")


def check(ok, message):
    if not ok:
        raise ValueError(message)


def read(path):
    return [json.loads(s) for s in path.read_text(encoding="utf-8").splitlines()]


def word(frame):
    t = frame["Tokens"]
    check(
        t and len(t) % 2 == 0 and all(type(x) is int and 0 <= x < 16 for x in t),
        "Invalid Fari symbols",
    )
    value = bytes(16 * a + b for a, b in zip(t[::2], t[1::2])).decode("ascii")
    check(value.isprintable(), "Expected printable test words")
    return escape(value)


def receipts(path):
    records = {}
    ids = set()
    for n, row in enumerate(read(path), 1):
        k = row["Ticket"]
        q, a = row["Request"], row["Response"]
        check(
            k not in records and type(row["ReplyLine"]) is int and row["ReplyLine"] > 0,
            "Invalid ticket",
        )
        check(
            (q["From"], q["Seq"], q["ReplyTo"]) == ("a", 1, "")
            and (a["From"], a["Seq"], a["ReplyTo"]) == ("b", 2, q["ID"]),
            "Reply link mismatch",
        )
        for frame in (q, a):
            check(
                frame["ID"] not in ids
                and HEX.fullmatch(frame["ID"])
                and HEX.fullmatch(frame["Root"]),
                "Invalid receipt",
            )
            ids.add(frame["ID"])
        records[k] = dict(row, sent=word(q), answer=word(a), order=n)
    expected = {"aside", *REMOTE, "first", "second"}
    check(set(records) in (expected, expected | {"home"}), "Unexpected ticket list")
    if "home" in records:
        h = records["home"]
        check(
            (h["From"], h["To"], h["sent"], h["Request"]["Kind"], h["Response"]["Kind"])
            == ("ada", "luna", "home", "say", "refer"),
            "Unexpected home ticket",
        )
    for sender, keys in THREADS.items():
        for i, key in enumerate(keys):
            r = records[key]
            types = ("say", "echo") if i else ("teach", "refer")
            check(
                (r["From"], r["To"]) == (sender, "luna")
                and (r["Request"]["Kind"], r["Response"]["Kind"]) == types,
                "Unexpected route",
            )
            expected = (
                records[keys[i - 1]]["sent"]
                if i
                else (records["home"]["answer"] if "home" in records else "kept")
            )
            check(r["answer"] == expected, f"Incorrect prior word on {key}")
    r = records["aside"]
    check(
        (r["From"], r["To"], r["Request"]["Kind"], r["Response"]["Kind"])
        == ("ada", "somerville", "say", "echo")
        and r["sent"] == r["answer"],
        "Unexpected local exchange",
    )
    check(
        records["morning"]["sent"] == records["evening"]["sent"] == "again",
        "Expected the same final cue",
    )
    return records


def moment(event):
    return dt.datetime.fromisoformat(event["Time"])


def provenance(prefix, run, events, replay, home):
    def select(action):
        return [e for e in events if e["Action"] == action]

    [start, resume] = select("owner")
    [stop] = select("interrupted")
    [restart] = select("restart")
    [mac] = select("pause")
    remote = select("remote")
    check(
        all(type(e["PID"]) is int and type(e.get("Applied", 0)) is int for e in events),
        "Expected numeric checkpoint counters",
    )
    tickets = [*REMOTE, "home"] if home else list(REMOTE)
    count = len(tickets)
    check(
        0 < mac["PID"]
        and mac["Host"] != start["Host"]
        and 0 < start["PID"] != resume["PID"] > 0
        and restart["Supervisor"] == "voices",
        "Missing supervised change of owner",
    )
    check(
        [e["Ticket"] for e in select("queued")] == ["east", "west"]
        and {e["Ticket"] for e in select("local")} == {"aside", "first", "second"}
        and [e["Ticket"] for e in remote] == tickets,
        "Unexpected delivery order",
    )
    check(
        all(
            e["Actor"] == "luna"
            and e["Host"] == start["Host"]
            and e["Transfer"] == start["Transfer"]
            and HEX.fullmatch(e["Head"])
            for e in (start, stop, resume, *remote)
        )
        and HEX.fullmatch(start["Transfer"]),
        "Invalid owner or checkpoint",
    )
    check(
        start["Queued"] == start["Peers"] == 2
        and resume["Queued"] == 1
        and stop["PID"] == start["PID"]
        and stop["Ticket"] == "east"
        and stop["Head"] != start["Head"]
        and resume["Head"] == stop["Head"] == remote[0]["Head"]
        and resume["Cached"]
        and stop["Applied"] == resume["Applied"] == 1
        and remote[0]["Cached"]
        and [e["Applied"] for e in remote] == list(range(1, count + 1))
        and all(e["PID"] == resume["PID"] for e in remote)
        and [moment(e) for e in (start, stop, resume, *remote)]
        == sorted(moment(e) for e in (start, stop, resume, *remote)),
        "Expected one committed east, resumed on the same checkpoint",
    )
    if home:
        [locator] = select("reconnect")
        check(
            locator["Transfer"] == start["Transfer"]
            and not locator.get("Peers")
            and not locator.get("Queued")
            and moment(stop) <= moment(locator) <= moment(resume),
            "Expected a locator-only reconnect",
        )
    ms = (moment(remote[0]) - moment(stop)).total_seconds() * 1000
    replay_note = ""
    if replay is not None:
        applied = [e for e in replay if e["Action"] == "remote"]
        cached = [
            e
            for e in replay
            if e["Action"] in ("remote", "local", "receipt") and e.get("Cached")
        ]
        same = applied and all(
            e["Head"] == remote[-1]["Head"] and e["Applied"] == count for e in applied
        )
        restarts = sum(e["Action"] == "restart" for e in replay)
        replay_note = (
            f'<p><a href="{prefix}-replay.{run}">Replay</a> · {len(cached)} cached replies, '
            f"{len(applied)} remote, {restarts} restarts."
            + (f" The final checkpoint held at {count} applications." if same else "")
            + "</p>"
        )
    lines = []
    for e in (start, stop, resume, *remote):
        label = e["Action"] + " " + e.get("Ticket", "")
        lines.append(
            f"<tr><td>{moment(e):%H:%M:%S.%f}</td><td>{label}</td><td>{e['PID']}</td>"
            f"<td>{e.get('Applied', 0)}</td></tr>"
        )
    return f"""<article class="machine"><h3>{run.title() if run == "rust" else "Go"} controller</h3>
    <p>{escape(mac["Host"])} · PID {mac["PID"]}</p>
    <div class="pid"><span>{start["PID"]}</span> → <span>{resume["PID"]}</span></div>
    <div class="caption">Go worker PIDs on {escape(start["Host"])}</div>
    <p><strong>{ms:.1f} ms</strong> from interruption notice to cached reply.</p>
    {replay_note}
    <details><summary>Checkpoint <code>{stop["Head"][:12]}…</code></summary>
      <table><caption>Controller timestamps and worker state</caption>
      <thead><tr><th>UTC</th><th>Event</th><th>PID</th><th>Applied</th></tr></thead><tbody>{"".join(lines)}</tbody></table>
      <dl><dt>Transfer</dt><dd>{start["Transfer"]}</dd>
      <dt>Same head at interruption, recovery and cached east</dt><dd>{stop["Head"]}</dd>
      <dt>Final head after {tickets[-1]}</dt><dd>{remote[-1]["Head"]}</dd></dl>
      <a href="{prefix}.{run}">Read event log</a></details></article>"""


def score(folder, prefix, records):
    # score.Tape plays a 300 ms pulse per symbol, one breath per frame
    # and two final release pulses. Derive clip bounds in actual await order.
    with wave.open(str(folder / (prefix + ".wav")), "rb") as wav:
        check(
            (wav.getnchannels(), wav.getsampwidth(), wav.getframerate())
            == (2, 2, 32000),
            "Expected Fari stereo WAV",
        )
        # Legacy recordings start on the first beat. New recordings start
        # with 4 ms cells spelling the source and the verified exchanges.
        beats = 2 + sum(
            len(r[side]["Tokens"]) + 1
            for r in records.values()
            for side in ("Request", "Response")
        )
        opening = wav.getnframes() - beats * 9600
        check(opening >= 0 and opening % 128 == 0, "Invalid score opening")
        wav.setpos(opening)
        paths = []
        for k, r in records.items():
            pulses = sum(len(r[f]["Tokens"]) + 1 for f in ("Request", "Response"))
            if r["order"] == len(records):
                pulses += 2
            t = wav.tell() / 32000
            body = array("h", wav.readframes(pulses * 9600))
            check(len(body) == pulses * 19200, "WAV ended early")
            if sys.byteorder != "little":
                body.byteswap()
            stop = wav.tell() / 32000
            r["at"] = f"{int(t // 60)}:{t % 60:04.1f}"
            r["clip"] = f"{prefix}.wav#t={t:.3f},{stop:.3f}"
            # Actual peak envelope. Show left above the line and right below.
            shape = []
            for j in range(pulses * 2):
                part = body[j * 9600 : (j + 1) * 9600]
                up, down = (max(map(abs, part[ch::2])) * 38 // 32768 for ch in (0, 1))
                shape.append(f"M{j} {-up}V{down + 1}")
            paths.append(
                f'<a class="seg {r["From"]}" style="flex:{pulses}" href="{r["clip"]}" '
                f'aria-label="Play {k} at {r["at"]}"><svg aria-hidden="true" preserveAspectRatio="none" '
                f'viewBox="-.5 -24 {pulses * 2} 48"><path d="{"".join(shape)}"/></svg>{r["order"]}</a>'
            )
        check(wav.tell() == wav.getnframes(), "WAV length differs from trace")
    return "".join(paths)


def ticket(r, prior, location):
    q, a = r["Request"], r["Response"]
    source = (
        f"from {prior}"
        if prior
        else ("same message" if r["Ticket"] == "aside" else "refer")
    )

    def glyphs(frame):
        return (
            "&lt;"
            + frame["Kind"]
            + "&gt;"
            + "".join(f"&lt;{x:02}&gt;<wbr>" for x in frame["Tokens"])
        )

    return f"""<details class="ticket">
    <summary><span>{r["Ticket"]}<small>{location}</small></span>
    <span>{r["sent"]}<small>{q["Kind"]}</small></span>
    <span>{r["answer"]}<small>{source}</small></span></summary>
    <div class="proof"><p>Receipt {r["order"]} · reply on line {r["ReplyLine"]} · <a href="{r["clip"]}">Listen from {r["at"]}</a></p>
    <dl><dt>Request</dt><dd>{glyphs(q)}</dd><dt>Request ID</dt><dd>{q["ID"]}</dd>
    <dt>Request root</dt><dd>{q["Root"]}</dd><dt>Response</dt><dd>{glyphs(a)}</dd>
    <dt>Reply to</dt><dd>{a["ReplyTo"]}</dd><dt>Reply ID</dt><dd>{a["ID"]}</dd>
    <dt>Reply root</dt><dd>{a["Root"]}</dd></dl></div></details>"""


def lane(actor, keys, rows):
    cells = "".join(
        ticket(rows[k], keys[i - 1] if i else None, ("Mac", "Queued", "Elora")[i])
        for i, k in enumerate(keys)
    )
    return f"""<article class="lane {actor}"><h3>{actor.title()} <span>→ Luna</span></h3>
    <div class="labels" aria-hidden="true"><span>Ticket</span><span>Sent</span><span>Luna replied</span></div>{cells}</article>"""


CSS = """
:root{color-scheme:dark;--ink:#f6f4ed;--soft:#b7c0d3;--line:#35415a;--gold:#ffd28c;--sky:#9cdbe0;--moon:#dec6ff}
*{box-sizing:border-box}
body{margin:0;background:radial-gradient(ellipse 44rem 32rem at 78% 0%,#263455,transparent),#0d1526;color:var(--ink);font:1rem/1.5 system-ui,sans-serif;overflow-wrap:anywhere}
main{max-width:69rem;margin:auto;padding:0 clamp(1rem,4vw,3rem) 3rem}
header,nav,footer,.actions{display:flex;align-items:center;flex-wrap:wrap;gap:.7rem 1.4rem;font-size:.9rem}
header,footer{justify-content:space-between;border-bottom:1px solid var(--line);padding:1.2rem 0}
footer{border-top:1px solid var(--line);border-bottom:0;margin-top:2rem;color:var(--soft)}
header b,.eyebrow,.labels{font-size:.73rem;font-weight:650;letter-spacing:.13em;text-transform:uppercase}
a{color:inherit;text-underline-offset:.21em;text-decoration-color:#8b99b2}
summary{cursor:pointer}
a:hover,summary:hover{text-decoration:underline;text-underline-offset:.2em}
:focus-visible{outline:3px solid var(--gold);outline-offset:3px}
h1,h2,h3,p,dl,dd{margin:0}
h1,h2,h3,.pid{font:normal clamp(2rem,4.1vw,2.7rem)/1.12 Georgia,serif;letter-spacing:-.025em}
h1{font-size:clamp(3.2rem,7vw,5rem);margin:.75rem 0}
h3,.pid{font-size:1.8rem}
h3 span,.caption,small,.labels,p{color:var(--soft)}
p{max-width:69ch;margin-top:.65rem}
strong{color:var(--ink);font-weight:600}
small,.caption{display:block;font-size:.8rem}
.hero{display:grid;grid-template-columns:1fr 10rem;align-items:center;gap:1rem;padding:2.65rem 0 2rem}
.hero p{max-width:60ch;font-size:1.12rem;color:var(--ink)}
.hero svg{width:100%}
.eyebrow{color:var(--moon)}
.ada{--color:var(--gold)}.somerville{--color:var(--sky)}
em{color:var(--color);font-style:normal}
.grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:1rem}
article,.audio{background:#152137;border:1px solid var(--line);border-radius:1.1rem;padding:1.3rem}
.lane h3,.ticket summary span:last-child,.seg{color:var(--color,var(--moon))}
.labels,.ticket summary{display:grid;grid-template-columns:1fr 1.1fr 1.25fr 1rem;gap:.25rem;align-items:center}
.labels{font-size:.65rem;margin:1.5rem 0 .45rem;color:var(--soft)}
.ticket{border-top:1px solid var(--line)}
.ticket summary{padding:.8rem 0;list-style:none}
.ticket summary::-webkit-details-marker{display:none}
.ticket summary::after{content:"+";font-size:1.35rem;color:var(--soft)}
.ticket[open] summary::after{content:"−"}
.ticket summary span{font-size:1.05rem}
.ticket summary span:first-child{font-size:.9rem}
.ticket summary span:last-child{font-weight:650}
.ticket small{font-weight:400}
.proof,.machine p,.machine summary,.note{font-size:.91rem}
.proof{padding-bottom:1rem}
.proof p{margin:0}
dt{margin-top:.7rem;color:var(--soft)}
dd,code{font:.81rem/1.55 ui-monospace,monospace}
.note{margin-top:.8rem}
section{margin:2.5rem 0}
section>.grid{margin-top:1.35rem}
.pair{display:grid;grid-template-columns:1fr 1.05fr;gap:1rem;align-items:start;padding:1.2rem 0;border-top:1px solid var(--line)}
.pair .ticket{padding:0 1rem;border:1px solid var(--line);border-radius:.75rem}
.pair h3{font-size:1.42rem}
.pair p{font-size:.95rem}
.machine .pid{margin:1.35rem 0 .25rem;color:var(--moon)}
.machine summary{margin-top:1rem;padding-top:1rem;border-top:1px solid var(--line)}
table{width:100%;border-collapse:collapse;text-align:left;font: .78rem/1.5 system-ui,sans-serif;font-variant-numeric:tabular-nums}
caption{text-align:left;color:var(--soft);padding:1rem 0 .5rem}
th,td{padding:.35rem .2rem .35rem 0;border-bottom:1px solid var(--line)}
.machine dl{font-size:.85rem;margin-bottom:1rem}
audio{width:100%;max-width:28rem}
.wave{display:flex;gap:3px;margin:1rem 0}
.seg{font-size:.8rem;text-align:center;text-decoration:none}
.seg svg{display:block;width:100%;height:5rem;stroke:currentColor;stroke-width:.69}
.seg:hover{background:#283856}
@media(max-width:49rem){.grid,.pair,.hero{grid-template-columns:1fr}.hero{padding:2rem 0 1.5rem}.hero svg{display:none}.hero p{font-size:1.03rem}article,.audio{padding:1rem}.labels{letter-spacing:.06em}.ticket summary span{font-size:1rem}.ticket small{font-size:.75rem}.pair{gap:.75rem}header{padding:1rem 0}}
@media(max-width:25rem){.labels,.ticket summary{grid-template-columns:1fr 1fr 1.25fr .65rem}.ticket summary span:first-child,.ticket summary span{font-size:.86rem}.ticket small,.labels{font-size:.65rem}}
@media print{:root{color-scheme:light;--soft:#222;--ink:#000;--moon:#212121;--sky:#05155f;--gold:#451700}body,article,.audio{background:white}article{break-inside:avoid}header,audio,.hero svg{display:none}}
"""

MOON = """<svg viewBox="0 0 170 170" aria-hidden="true" fill="none">
<circle cx="85" cy="85" r="78" stroke="#617198" stroke-dasharray="1 5"/>
<ellipse cx="85" cy="85" rx="79" ry="37" transform="rotate(-32 85 85)" stroke="#9cdbe0"/>
<ellipse cx="85" cy="85" rx="79" ry="37" transform="rotate(32 85 85)" stroke="#ffd28c"/>
<circle cx="85" cy="85" r="39" fill="#e8e4fc"/><circle cx="98" cy="75" r="35" fill="#202e4b"/>
<circle cx="18" cy="43" r="5" fill="#ffd28c"/><circle cx="152" cy="43" r="5" fill="#9cdbe0"/>
</svg>"""


def build(folder, prefix):
    check(re.fullmatch("[a-zA-Z0-9_-]+", prefix), "Expected a simple prefix")
    rows = receipts(folder / (prefix + ".jsonl"))
    waveform = score(folder, prefix, rows)
    home = "home" in rows
    machines = []
    for ext in ("go", "rust"):
        e = read(folder / (prefix + "." + ext))
        extra = folder / (prefix + "-replay." + ext)
        machines.append(
            provenance(prefix, ext, e, read(extra) if extra.is_file() else None, home)
        )
    lanes = "".join(lane(name, tickets, rows) for name, tickets in THREADS.items())
    title = (
        "One cue, two answers"
        if rows["morning"]["answer"] != rows["evening"]["answer"]
        else "One cue, two senders"
    )
    home_note = ""
    initial = "On the Mac, Luna returns “kept” for each teaching message."
    reconnect = "The new worker found the saved reply on Elora."
    if home:
        initial = (
            "The test words were chosen after compilation. Ada and Somerville first sent their own decisions. "
            "Luna replied with hers. Each sender then sent an observation while her mailbox was paused."
        )
        reconnect = "The Mac sent only a locator on reconnect. The new worker loaded the saved state on Elora."
        home_note = f"""<div class="pair"><div><h3>Luna’s own word</h3>
        <p>Ada’s “home” matched Luna’s stored observation. Her rule returned “<strong>{rows["home"]["answer"]}</strong>”,
        the same decision she gave both senders on the Mac. This checks that her own Gorilla memory survived
        alongside each sender’s history.</p></div>{ticket(rows["home"], None, "Elora")}</div>"""
    return f"""<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>What Luna remembered · Fari</title><style>{CSS}</style></head>
<body><main><header><b>Fari &nbsp; / &nbsp; Actor migration</b><nav aria-label="Report"><a href="#restart">Restart</a>
<a href="#listen">Listen</a><a href="{prefix}.jsonl">Receipts</a></nav></header>
<div class="hero"><div><div class="eyebrow">Mac → Elora &nbsp; / &nbsp; {moment(e[0]):%d %b %Y} &nbsp; / &nbsp; {prefix}</div>
<h1>{title}</h1><p>After Luna moved to Elora and her worker restarted, both senders said “again”.
She answered Ada with <em class="ada">“{rows["morning"]["answer"]}”</em> and Somerville with
<em class="somerville">“{rows["evening"]["answer"]}”</em>. Each heard their own previous word.</p></div>{MOON}</div>
<div class="grid">{lanes}</div>
<p class="note">Open any ticket for both frames, their IDs and the matching reply link.</p>
<p>{initial} The queued messages reached Luna on Elora. For ordinary cues, her Fari rule echoes the last word
received from that sender, then stores the new cue.</p>
<section aria-label="Other exchanges"><div class="pair"><div><h3>While Luna was paused</h3>
<p>Ada sent a separate message to Somerville. Somerville echoed it locally while east and west waited for Luna.</p></div>
{ticket(rows["aside"], None, "Mac")}</div>{home_note}</section>
<section id="restart"><h2>One commit, two processes</h2>
<p>The first Linux worker committed <strong>east</strong> and deliberately exited before sending its reply.
The voices supervisor restarted it. {reconnect} The retry returned the cached answer with the count still at one.
Only <strong>west</strong> advanced it to two.</p>
<p>Go and Rust each ran the controller on the Mac in separate trials. Both used a Go worker on Elora.
The process ID changed in each trial. The checkpoint stayed identical across each restart.</p>
<div class="grid">{"".join(machines)}</div></section>
<section class="audio" id="listen"><h2>Hear the receipts</h2>
<p>Fari scores each symbol as a note or rest. A mallet plays requests and a reed plays replies.
These are synthetic tones. The two sides of the waveform show the stereo channels.</p>
<div class="wave">{waveform}</div><div class="actions"><audio controls preload="metadata" aria-label="Full Fari score"
src="{prefix}.wav"></audio><a href="{prefix}.wav">Open WAV</a></div>
<p class="note">Select a numbered passage to open its audio. The score follows the order the program awaited replies,
so west plays before east. Each receipt gives its start time.</p></section>
<footer><span>Two machines · {len(rows)} exchanges · {len(rows) * 2} frames in the displayed trace</span>
<a href="{prefix}.jsonl">Read JSONL</a></footer>
<p class="note">This tests programmed state recovery. The report compares receipt links, exact words and controller logs.
The runtime checks signatures. The event logs omit sensory words. The linked receipts contain the test words.</p>
</main></body></html>"""


if __name__ == "__main__":
    os.umask(0o077)
    dest = Path(sys.argv[1])
    html = build(dest, sys.argv[2])
    with (dest / "index.html").open("x", encoding="utf-8") as page:
        page.write(html)
