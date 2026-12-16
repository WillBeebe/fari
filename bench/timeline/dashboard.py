"""Render the offline sensory-memory report from the accompanying aggregates.

Run python3 dashboard.py [output.html]. If question.wav and reprise.wav from
the remember.fari example are beside the destination, both are embedded.
"""

import argparse
import base64
import json
from pathlib import Path

RESULTS = Path(__file__).resolve().parent / "results"


def read_data():
    entries = {}
    for key in (
        "phase11-v1control",
        "phase11-v2",
        "stress-v1control",
        "stress-v2",
        "stress-v2-640",
        "synthetic-v2",
        "synthetic-v2-sweep",
    ):
        report = json.loads((RESULTS / f"{key}.json").read_bytes())
        if report["cpu"] != 6 or report["gomaxprocs"] != 1:
            raise ValueError(f"Unexpected CPU assignment in {key}")
        for row in report["cases"]:
            name = (
                row["fixture"] + str(row["block"])
                if key.startswith("synthetic")
                else key
            )
            data = {
                "n": row["events"],
                "block": row["block"],
                "raw": row["raw_bytes"],
                "packed": row["bytes"],
                "checked": row["cross"]["checked"],
                "total": row["cross"]["total"],
                "passes": report["repeats"] * report["pairs"],
            }
            for lang in ("go", "rust"):
                s = row["summary"][lang]
                data[lang] = {
                    "rss": s["peak_kib"] / 1024,
                    "encode": s["encode"]["mev_s"],
                    "decode": s["decode"]["mev_s"],
                }
            entries[name] = data
    doc = json.loads((RESULTS / "listeners.json").read_bytes())
    controls = doc["control"]
    fields = (
        "calls",
        "warm_exact",
        "cold_exact",
        "rotated_exact",
        "warm_verdict",
        "cold_verdict",
        "rotated_verdict",
        "warm_only",
        "cold_only",
        "different_routes",
        "seats_ahead_of_cold",
        "seats_ahead_of_rotated_mean",
    )
    panel = {key: controls[key] for key in fields}
    for key in ("seats", "live_waves", "events", "bytes", "payload_bytes"):
        panel[key] = doc[key]
    if (
        panel["calls"] != panel["seats"] * panel["live_waves"]
        or any(
            len(panel[f"rotated_{k}"]) != panel["seats"] - 1
            for k in ("exact", "verdict")
        )
        or entries["phase11-v2"]["n"] + panel["calls"] * 8 != panel["events"]
    ):
        raise ValueError("Inconsistent totals in listener aggregates")
    entries["panel"] = panel
    return entries


def audio_cards(directory):
    examples = (
        (
            "question.wav",
            "01 &nbsp;·&nbsp; Go",
            "A question",
            "The second voice asks for clarification. Listen for the pause. The program saves the observation and response with a confidence of 0.90.",
        ),
        (
            "reprise.wav",
            "02 &nbsp;·&nbsp; Rust",
            "A return",
            "A new process finds the same observation and decision above the 0.75 threshold. The first voice repeats the proposal.",
        ),
    )
    if not all((directory / name).is_file() for name, *_ in examples):
        return ""
    cards = []
    for name, label, title, summary in examples:
        content = (directory / name).read_bytes()
        if content[:4] != b"RIFF" or content[8:12] != b"WAVE":
            raise ValueError(f"Expected a WAV in {name}")
        audio = base64.b64encode(content).decode("ascii")
        cards.append(
            f'<article><small class="tag">{label}</small><h3>{title}</h3>'
            f'<audio aria-label="{title}" controls preload="metadata" '
            f'src="data:audio/wav;base64,{audio}"></audio><p>{summary}</p></article>'
        )
    return (
        '<section id="listen"><div class="tag">Sound demonstration &nbsp; / &nbsp; remember.fari</div>'
        "<h2>One lesson, two executions</h2>"
        "<p>A separate example of what survives a restart. Two generated programs receive "
        'the same notes and share a private timeline.</p><div class="grid">'
        + "".join(cards)
        + "</div></section>"
    )


PAGE = """<!doctype html>
<html lang="en"><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Fari · Sensory memory</title>
<style>
:root{--paper:#f6f3eb;--sea:#08685d;--rust:#ae421e;--ink:#142f2b;--line:#cacec3;--dim:#4c605a}
*{box-sizing:border-box}body{margin:0;color:var(--ink);background:var(--paper);font:16px/1.5 system-ui,sans-serif;font-variant-numeric:tabular-nums}
main{width:min(1080px,92%);margin:auto;padding:30px 0 70px}
.flex{display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:10px}
header{border-bottom:1px solid var(--line);padding-bottom:12px}
small,.tag{font:bold 12px/1.6 ui-monospace,monospace;text-transform:uppercase;letter-spacing:.09em}
.tag{color:var(--rust)}
h1,h2,h3,p{margin:0}
h1,h2{font:normal clamp(42px,6.3vw,84px)/1.07 Georgia,serif;letter-spacing:-.05em}
h1{margin:22px 0 12px}h2{font-size:clamp(29px,4vw,42px);margin:6px 0 10px}
p{max-width:78ch;color:var(--dim)}.lead{font-size:clamp(17px,2vw,21px);max-width:58ch}
section{margin-top:24px;padding-top:18px;border-top:1px solid var(--line)}
.grid{display:grid;grid-template-columns:1fr 1fr;gap:16px;margin-top:20px}
article{padding:22px;background:#fffdf7;border-radius:13px;border:1px solid #dddcd2;min-width:0}
.dark{color:white;background:#153932;border:0}.dark p{color:#d3e5db}
.big{font:normal clamp(32px,4vw,50px)/1.25 Georgia,serif;letter-spacing:-.02em;margin:5px 0}
.row{display:grid;grid-template-columns:58px 1fr 106px;gap:10px;align-items:center;margin:14px 0;font:600 14px/1.4 ui-monospace,monospace}
.row span:last-child{text-align:right;white-space:nowrap}
.base{background:#e3e8dc;border-radius:2px;height:12px;overflow:hidden}.dark .base{background:#335b50}
.bar{display:block;background:var(--sea);height:100%;width:0}.dark .bar{background:#92e3c0}.rust{background:var(--rust)}.dark .faint{background:#afc6bb}.dark .mid{background:#f5b18b}
select,button{font:inherit;font-size:14px;color:inherit;padding:9px 14px;border:1px solid #b7bfb6;border-radius:7px;background:#fffdf7;cursor:pointer}
select{max-width:100%}button[aria-pressed=true]{background:var(--ink);color:white;border-color:var(--ink)}button:focus-visible,select:focus-visible{outline:3px solid #188f79;outline-offset:3px}
.buttons{display:flex;gap:5px;flex-wrap:wrap}
.compare .row{grid-template-columns:64px 1fr 78px;gap:6px;margin:8px 0}
.compare .base{height:18px}
.compare b{color:var(--sea)}
.fields{margin:17px 0 12px}
label{display:flex;align-items:center;flex-wrap:wrap;gap:10px}
.sep{padding:12px 0;border-top:1px solid var(--line)}
.pair{display:flex;align-items:center;justify-content:space-between;gap:4px}
.note{margin-top:14px;font-size:14px;line-height:1.6}
table{width:100%;text-align:right;border-collapse:collapse;font-size:15px}
td,th{padding:11px 6px;border-bottom:1px solid var(--line)}td:first-child,th:first-child{text-align:left}
th{font-weight:600;color:var(--dim)}td:nth-child(2){color:var(--sea);font-weight:600}td:nth-child(3){color:var(--rust);font-weight:600}
tfoot{font-size:13px}h3{font-size:19px}h3+p{margin-top:5px}
@media(max-width:760px){.grid{grid-template-columns:1fr;gap:12px}article{padding:17px}.row{grid-template-columns:46px 1fr 88px;font-size:13px}main{padding-top:16px}td,th{font-size:13px;padding:9px 2px}.buttons button{padding:9px}small,.tag{font-size:11px}}
#advantage{font:normal clamp(24px,2.45vw,31px)/1.12 Georgia,serif;letter-spacing:-.025em;margin:6px 0 12px}
#listeners .big{font-size:clamp(26px,4.2vw,45px)}
.result{margin:14px 0;font-size:15px}
.result .base{height:12px;margin-top:5px}
.result b{display:inline-block;width:54px;text-align:right}
#listen article{background:#e4e9df;border:none}
#listen audio{display:block;width:100%;margin:10px 0}
#listen h3{font:normal 30px/1.15 Georgia,serif;margin-top:6px}
#listen p{font-size:15px}
</style></head><body><main>
<header class="flex"><small>Fari &nbsp; / &nbsp; Sensory memory</small><small>Mac &nbsp; · &nbsp; Elora</small></header>
<h1>What a beat remembers</h1>
<p class="lead">What happens when a listener sees and hears the same signals with its own history, a fresh start or a peer’s experience?</p>

<section>
<div class="tag">01 &nbsp; / &nbsp; Listener experiment &nbsp; · &nbsp; Mac</div>
<div class="flex">
<h2>Whose history helps?</h2>
<div class="buttons" id="scoring" role="group" aria-label="Listener outcome">
<button data-score="exact" aria-pressed="true">Exact match</button>
<button data-score="verdict" aria-pressed="false">Verdict</button>
</div></div>
<p id="definition"></p>
<div class="grid">
<article class="dark" id="listeners">
<small id="opportunities"></small>
<div id="score" class="big" aria-live="polite"></div>
<div id="results"></div>
<p id="range" class="note"></p>
</article>
<article>
<small class="tag">Paired replay</small>
<h3 id="advantage"></h3>
<p id="split"></p>
<p class="note">The Mac streamed synthetic scenes and scores in pairs through Comlink. Each replay used the same received packets and the same local perception models. Only the 3 × 3 tables of past choices and rewards changed.</p>
<p class="note">Cold starts reset these tables. Each rotation gave every listener a different peer’s tables. All conditions kept learning. This measures calibration to a listener’s own models. It cannot establish personality or identity.</p>
</article>
</div>
<p id="retained" class="note"></p>
</section>
__AUDIO__
<section>
<div class="tag">02 &nbsp; / &nbsp; Compression &nbsp; · &nbsp; Elora</div>
<h2>Inside the original archive</h2>
<p>Before the additional waves, each of 23 listeners had 736 beats of history. Every row preserves a capture time, an observation, a decision and a confidence value.</p>
<div class="grid">
<article class="dark">
<small>Phase XI · 16,928 archived beats</small>
<div class="big" id="saved"></div>
<div id="storage"></div>
<p class="note" id="gain"></p>
</article>
<article>
<small>Gorilla-style compression &nbsp; / &nbsp; v2</small>
<div class="big" id="per"></div>
<p>Each raw row starts at 32 bytes. Fari stores changes in timing and the bits that differ from the previous observation, decision and confidence.</p>
<p class="note">When a change in timing exceeds the small ranges, v1 reserves 64 bits. Version 2 records a six-bit width and only the bits needed for that signed change.</p>
<p class="note"><strong>All 23 blocks matched byte for byte.</strong> Each implementation decoded the other’s output and recovered every row.</p>
</article>
</div>
</section>
<section>
<div class="tag">03 &nbsp; / &nbsp; Independent implementations &nbsp; · &nbsp; Elora</div>
<div class="flex"><h2>Go and Rust on one CPU</h2><div class="buttons" id="metric"><button data-key="encode" aria-pressed="true">Encode</button><button data-key="decode" aria-pressed="false">Decode</button><button data-key="rss" aria-pressed="false">Peak RSS</button></div></div>
<p id="unit" aria-live="polite"></p>
<div id="comparisons" class="grid compare"></div>
<p class="note" id="memory"></p>
<div class="grid">
<article class="dark"><small>Durable storage &nbsp; / &nbsp; Go</small>
<div class="big">1.014 ms per batch</div>
<p>Each open writer verifies the chain once, keeps the listener’s lock, and waits for the disk to confirm each eight-beat batch. Reopening and rechecking 65,536 prior beats cost 4.451 ms per batch.</p></article>
<article>
<h3>How history changes write time</h3>
<table aria-label="Durable eight-beat append time in milliseconds"><thead><tr><th>Prior beats</th><th>Reopen</th><th>Stream</th></tr></thead>
<tbody><tr><td>736</td><td>1.009 ms</td><td>1.002 ms</td></tr>
<tr><td>65,536</td><td>4.451 ms</td><td>1.014 ms</td></tr></tbody></table>
<p class="note">Median of nine runs with 16 batches each. Each write includes fsync on warm ext4. Stream timing excludes opening verification and the closing audit. No other writers competed for the files.</p></article>
</div>
</section>
<section>
<div class="tag">04 &nbsp; / &nbsp; Synthetic timelines</div>
<h2>What changes with block size?</h2>
<div class="flex fields">
<label><small>Workload</small><select id="work"><option value="jitter">Jitter</option><option value="regular">Regular</option><option value="repeat">Repeated confidence</option><option value="entropy">High entropy</option></select></label>
<label><small>Speed</small><select id="speed"><option value="encode">Encoding</option><option value="decode">Decoding</option></select></label>
</div>
<p id="desc"></p>
<table aria-label="Version two block sweep"><thead><tr><th>Rows / block</th><th>Go</th><th>Rust</th><th>Bytes / row</th><th>Ratio</th></tr></thead><tbody id="sweep"></tbody></table>
<p class="note">Go and Rust columns show millions of rows per second. The ratio divides raw bytes by encoded bytes. Each workload has 1,048,576 synthetic events. The 1,024-row measurement comes from a separate run with the same format.</p>
</section>
<section><div class="tag">05 &nbsp; / &nbsp; Reading the results</div>
<div class="grid"><div><h3>One pinned logical CPU</h3><p>Elora ran each codec on logical CPU 6 with Go limited to one execution context. Backend order alternated. Each launch warmed up once. Throughput uses the median timed pass across 48 samples per Phase XI backend and 8 samples per synthetic backend. File access, parsing and verification were outside the timed loop.</p></div>
<div><h3>What the numbers cover</h3><p>Storage figures count encoded blocks including their row counts. The enclosing ledger and its digests are separate. Both codecs round-tripped every block. Cross-language checks covered every Phase XI block and six sampled blocks per synthetic case. Confidence was reconstructed from prior model performance, using only evidence available before each call.</p></div></div>
</section></main>
<script>
const data=__DATA__;
const id=k=>document.getElementById(k), fmt=(v,n=0)=>v.toLocaleString('en-US',{minimumFractionDigits:n,maximumFractionDigits:n});
const p=data.panel, rate=x=>fmt(100*x/p.calls,1)+'%';
id('opportunities').textContent=fmt(p.calls)+' calls · '+p.live_waves+' waves × '+p.seats+' listeners';
id('retained').textContent='After the additional waves, '+fmt(p.events)+' archived and new events occupy '+fmt(p.bytes)+' bytes on disk, including '+fmt(p.payload_bytes)+' bytes of encoded blocks. The remaining bytes record block boundaries, seat bindings and chain digests.';
function listenerScore(key){
 const exact=key==='exact', own=p['warm_'+key], cold=p['cold_'+key], swaps=p['rotated_'+key];
 const mean=swaps.reduce((a,b)=>a+b,0)/swaps.length;
 id('definition').textContent=exact?'An exact match requires the visual brief and all eight notes.':'A correct verdict means the listener judged whether the music satisfied the visual brief.';
 id('score').textContent=fmt(own)+' of '+fmt(p.calls)+(exact?' exact':' correct');
 id('results').innerHTML=[['Own',own,''],['Cold',cold,'faint'],['Rotated',mean,'mid']].map(([key,v,cls])=>
  '<div class="result"><div class="flex"><span>'+key+'</span><span>'+fmt(v,key==='Rotated'?1:0)+' &nbsp; · &nbsp; <b>'+rate(v)+'</b></span></div>'+
  '<div class="base" aria-hidden="true"><i class="bar '+cls+'" style="width:'+(100*v/p.calls)+'%"></i></div></div>'
 ).join('');
 id('range').textContent='Rotated shows the mean across '+swaps.length+' peer assignments. Their scores ranged from '+rate(Math.min(...swaps))+' to '+rate(Math.max(...swaps))+'.';
 id('advantage').textContent=fmt(own-cold)+' more '+(exact?'exact matches':'correct verdicts')+' with personal history';
 id('split').textContent=exact?
    'On '+p.warm_only+' calls the listener matched exactly with its own history and missed after a reset. The reverse happened '+p.cold_only+' times. '+p.seats_ahead_of_cold+' of '+p.seats+' listeners beat their cold score. '+p.seats_ahead_of_rotated_mean+' beat their average across peer histories.':
    'The personal and cold replays chose different models in '+p.different_routes+' of '+fmt(p.calls)+' calls. The overall difference in correct verdicts was '+fmt(100*(own-cold)/p.calls,1)+' percentage points.';
 document.querySelectorAll('#scoring button').forEach(b=>b.setAttribute('aria-pressed',String(b.dataset.score===key)));
}
document.querySelectorAll('#scoring button').forEach(b=>b.onclick=()=>listenerScore(b.dataset.score));
document.querySelectorAll('audio').forEach(a=>a.onplay=()=>document.querySelectorAll('audio').forEach(b=>{if(a!==b)b.pause()}));
listenerScore('exact');
const phase=data['phase11-v2'], control=data['phase11-v1control'];
function row(label,value,max,text,cls=''){
 return '<div class="row"><span>'+label+'</span><div class="base" aria-hidden="true"><i class="bar '+cls+'" style="width:'+(100*value/max)+'%"></i></div><span>'+text+'</span></div>'
}
id('saved').textContent=fmt((1-phase.packed/phase.raw)*100,1)+'% fewer bytes';
id('per').textContent=fmt(phase.packed/phase.n,2)+' bytes per beat';
id('storage').innerHTML=[['Raw',phase.raw,'faint'],['v1',control.packed,'mid'],['v2',phase.packed,'']].map(([key,v,c])=>row(key,v,phase.raw,fmt(v)+' B',c)).join('');
id('gain').textContent='The shorter encoding for large timing changes saved '+fmt(control.packed-phase.packed)+' bytes over v1, a '+fmt(100*(1-phase.packed/control.packed),1)+'% reduction.';
const base=data['stress-v2'],limited=data['stress-v2-640'];
id('memory').textContent='GOMEMLIMIT=640MiB reduced peak Go RSS by '+fmt(100*(1-limited.go.rss/base.go.rss),1)+'% in the stress test. This is a soft runtime target, so RSS may exceed it. Rust ran again as a control. Peak RSS includes the whole process, raw input, decoded events, retained blocks and temporary allocations.';
const panels=[
 ['Phase XI replay','16,928 events · 736 rows per block',[['v1 baseline','phase11-v1control'],['v2 compact','phase11-v2']]],
 ['Mixed stress test','8,388,608 synthetic events · 4,096 rows per block',[['v1 baseline','stress-v1control'],['v2 compact','stress-v2'],['v2 with Go memory target','stress-v2-640']]]
];
function show(metric){
 const rss=metric==='rss';
 id('unit').textContent=rss?'Peak resident memory in MiB. Lower is better.':'Median '+(metric==='encode'?'encoding':'decoding')+' throughput in millions of events per second. Higher is better.';
 id('comparisons').innerHTML=panels.map(([title,meta,groups])=>{
 const max=Math.max(...groups.flatMap(([,key])=>[data[key].go[metric],data[key].rust[metric]]));
 const cap=Math.ceil(max/(rss?10:5))*(rss?10:5);
 let html='<article><h3>'+title+'</h3><p class="note">'+meta+'</p>';
 for(const [label,key] of groups){
 const r=data[key];html+='<div class="sep"><div class="pair"><strong>'+label+'</strong><small>'+fmt(r.raw/r.packed,2)+'×</small></div>';
 for(const lang of ['go','rust']){
 const value=r[lang][metric];
 html+=row(lang==='go'?'Go':'Rust',value,cap,fmt(value,rss?1:2),lang)
 }
 html+='</div>';
 }
 return html+'<p class="note">Bar scale 0–'+fmt(cap)+(rss?' MiB':' million events/s')+'. Ratios show compression.</p></article>'
 }).join('');
 document.querySelectorAll('#metric button').forEach(b=>b.setAttribute('aria-pressed',String(b.dataset.key===metric)));
}
const notes={jitter:'Varying sample intervals, occasional pauses and fluctuating confidence.',repeat:'The jitter workload with confidence held stable for 256 events at a time.',regular:'A steady ten-millisecond cadence with slowly changing observations and decisions.',entropy:'Random observation and decision bits, irregular timing and variable confidence.'};
function sweep(){
 const key=id('work').value, metric=id('speed').value;
 id('desc').textContent=notes[key];
 id('sweep').innerHTML=[16,64,256,1024,4096].map(b=>{
 const r=data[key+b];
 return '<tr><td>'+fmt(b)+'</td><td>'+fmt(r.go[metric],2)+'</td><td>'+fmt(r.rust[metric],2)+'</td><td>'+fmt(r.packed/r.n,2)+'</td><td>'+fmt(r.raw/r.packed,2)+'×</td></tr>'
 }).join('')
}
id('work').onchange=id('speed').onchange=sweep;
document.querySelectorAll('#metric button').forEach(b=>b.onclick=()=>show(b.dataset.key));
show('encode');sweep();
</script></body></html>"""


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", nargs="?", type=Path, default=Path("index.html"))
    args = parser.parse_args()
    output = args.output.resolve()
    output.parent.mkdir(parents=True, exist_ok=True)
    payload = json.dumps(read_data(), separators=(",", ":"), allow_nan=False)
    html = PAGE.replace("__DATA__", payload.replace("<", r"\u003c"))
    output.write_text(
        html.replace("__AUDIO__", audio_cards(output.parent)), encoding="utf-8"
    )
    print(output)


if __name__ == "__main__":
    main()
