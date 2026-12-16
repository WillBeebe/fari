"""Render the offline selective-recall report from two aggregate JSON files.

Run python3 seek_dashboard.py [output.html]. Only timing summaries and numeric
counters enter the page. No raw events, file paths or digests are embedded.
"""

import argparse
import json
from pathlib import Path
from statistics import quantiles

RESULTS = Path(__file__).resolve().parent / "results"
OPS = ("pack", "open", "lookup", "full", "hot")
PAGES = (16, 32, 64, 128, 256, 1024, 4096)
WORKLOADS = {
    "mac": {
        "listeners": (
            "Listener archive",
            (
                "Twenty-three listeners responded to generated sights and sounds. "
                "The benchmark combines their numeric timelines into one test file."
            ),
        ),
    },
    "elora": {
        "stress": (
            "Mixed signals",
            (
                "Regular intervals, jitter, repeating confidence and random signals "
                "alternate every 8,192 events."
            ),
        ),
        "jitter25k": (
            "Timing jitter",
            "An archive-sized sequence with irregular sampling, pauses and recurring decisions.",
        ),
        "repeat": (
            "Repeating confidence",
            "Confidence holds steady for 256 events at a time while timing varies.",
        ),
        "entropy": (
            "High entropy",
            "Random observation and decision bits leave little opportunity for compression.",
        ),
    },
}


def summarize(case, language, passes):
    """Recompute quartiles from native samples. Pair each full and hot pass."""
    runs = [r for r in case["runs"] if r["lang"] == language]
    times = {op: [ns for r in runs for ns in r[op + "_ns"]] for op in OPS}
    for samples in times.values():
        if len(samples) != passes or min(samples) <= 0:
            raise ValueError("Missing or invalid timing observations")
    times["full_hot"] = [a + b for a, b in zip(times["full"], times["hot"])]
    result = {}
    for op, samples in times.items():
        q1, mid, q3 = quantiles(samples, method="inclusive")
        if mid != case["summary"][language][op]["median_ns"]:
            raise ValueError(f"Inconsistent median for {op} in {language}")
        result[op] = [q1, mid, q3]
    result["rss"] = max(r["peak_kib"] for r in runs) / 1024
    return result


def read_data():
    data = {}
    for host, workloads in WORKLOADS.items():
        report = json.loads((RESULTS / f"seek-{host}.json").read_bytes())
        if (
            report["format"] != "FGI1"
            or not report.get("sampling", "").startswith("SplitMix64(k)")
            or report["cpu"] != (6 if host == "elora" else None)
            or report["gomaxprocs"] != 1
            or report["warmups_per_launch"] != 1
        ):
            raise ValueError(f"Unexpected benchmark setup on {host}")
        passes = report["pairs"] * report["repeats"]
        fixtures = {}
        for name, (title, note) in workloads.items():
            rows = sorted(
                (r for r in report["cases"] if r["fixture"] == name),
                key=lambda r: r["page"],
            )
            if tuple(r["page"] for r in rows) != PAGES:
                raise ValueError(f"Unexpected page sweep for {name}")
            cases = []
            for r in rows:
                n, size = r["events"], r["page"]
                if (
                    n != rows[0]["events"]
                    or r["queries"] != 256
                    or r["hits"] != rows[0]["hits"]
                    or r["raw_bytes"] != n * 32
                    or r["pages"] != (n + size - 1) // size
                    or r["index_bytes"] != n * 8
                    or r["metadata_bytes"] != 20 + 4 * r["pages"]
                    or r["payload_bytes"] + r["index_bytes"] + r["metadata_bytes"]
                    != r["bytes"]
                ):
                    raise ValueError(f"Invalid layout for {name}, page size {size}")
                cases.append(
                    {
                        "page": size,
                        "bytes": r["bytes"],
                        "payload": r["payload_bytes"],
                        "pairs": r["index_bytes"],
                        "meta": r["metadata_bytes"],
                        "decoded": r["decoded"],
                        "hits": r["hits"],
                        "go": summarize(r, "go", passes),
                        "rust": summarize(r, "rust", passes),
                    }
                )
            fixtures[name] = {
                "title": title,
                "note": note,
                "n": rows[0]["events"],
                "raw": rows[0]["raw_bytes"],
                "cases": cases,
            }
        data[host] = {"passes": passes, "fixtures": fixtures}
    return data


PAGE = """<!doctype html>
<html lang="en"><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Fari · Selective recall</title>
<style>
:root{--paper:#f6f3eb;--sea:#08685d;--rust:#ae421e;--ink:#142f2b;--line:#cacec3;--dim:#4c605a;--card:#fffdf7}
*{box-sizing:border-box}body{margin:0;color:var(--ink);background:var(--paper);font:16px/1.5 system-ui,sans-serif;font-variant-numeric:tabular-nums}
main{width:min(1060px,92%);margin:auto;padding:27px 0 52px}
.flex{display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:10px}
header{border-bottom:1px solid var(--line);padding-bottom:12px}
small,.tag{font:bold 12px/1.6 ui-monospace,monospace;text-transform:uppercase;letter-spacing:.09em}
.tag,.rust{color:var(--rust)}.go{color:var(--sea)}
h1,h2,h3,p{margin:0}
h1,h2,.big{font:normal clamp(42px,6.3vw,79px)/1.07 Georgia,serif;letter-spacing:-.05em}
h1{margin:21px 0 12px}h2,.big{font-size:clamp(29px,3.6vw,43px);margin:6px 0 10px}
p{color:var(--dim)}.lead{font-size:clamp(17px,2vw,20px);max-width:68ch}
section{margin-top:22px;padding-top:16px;border-top:1px solid var(--line)}
.grid{display:grid;grid-template-columns:1fr 1fr;gap:16px;margin-top:16px}
article{padding:21px;background:var(--card);border-radius:13px;border:1px solid #dddcd2;min-width:0}
.dark{color:white;background:#153932;border-color:#153932}.dark p{color:#d3e5db}
.dark small{color:#99e1c1}.dark strong{font-size:24px;font-weight:500;display:block}
.stats{display:grid;grid-template-columns:1fr 1fr;gap:12px;margin:17px 0 12px;border-top:1px solid #46736a;padding-top:13px}
.bar{display:flex;background:#e3e8dc;height:14px;border-radius:3px;overflow:hidden;margin:4px 0 8px}
.bar i{display:block;background:var(--sea)}.bar .index{background:var(--rust)}.bar .raw{background:#73847d}
select,button{font:inherit;font-size:14px;color:inherit;padding:9px 12px;border:1px solid #b7bfb6;border-radius:7px;background:var(--card);cursor:pointer}
select{max-width:100%}button[aria-pressed=true]{background:var(--ink);color:white;border-color:var(--ink)}
button:hover,select:hover{border-color:var(--sea)}button:focus-visible,select:focus-visible,summary:focus-visible{outline:3px solid #188f79;outline-offset:3px}
.buttons{display:flex;gap:5px;flex-wrap:wrap}.buttons button{min-width:85px}
label{display:flex;align-items:center;flex-wrap:wrap;gap:9px}select:disabled{cursor:default;opacity:1}
.note{margin-top:12px;font-size:14px;line-height:1.55}
table{width:100%;text-align:right;border-collapse:collapse;font-size:15px}
td,th{padding:8px 7px;border-bottom:1px solid var(--line)}
th:first-child,td:first-child{text-align:left}td{white-space:nowrap}
thead th{color:var(--dim);font-weight:600}
tbody th{font-weight:500}tbody td:nth-child(2){color:var(--sea)}tbody td:nth-child(3){color:var(--rust)}
table button{min-width:67px;padding:5px 9px}tr.active{background:#e1e8db}
#sweep td:nth-child(2),#sweep td:nth-child(3){width:29%;position:relative;vertical-align:top}
#sweep td:nth-child(2)::before,#sweep td:nth-child(3)::before{content:"";position:absolute;bottom:6px;height:5px;left:5%;width:90%;background:#d7dbd2;border-radius:1px}
#sweep i{position:absolute;bottom:6px;left:5%;height:5px;background:currentColor;border-radius:1px}
#times td{font-weight:600}#times td span{color:var(--dim);font-size:12px;display:block;font-weight:400}
summary{font-weight:600;cursor:pointer}.context{margin:13px 0 0}.context p{display:inline}
@media(max-width:780px){.grid{grid-template-columns:1fr;gap:12px}article{padding:17px}main{padding-top:16px}td,th{font-size:13px;padding:8px 3px}small,.tag{font-size:11px}.buttons button{min-width:66px}#times td span{font-size:11px}.dark strong{font-size:22px}}
@media(max-width:450px){.fields{display:grid;grid-template-columns:1fr 1fr}.fields label{display:grid;gap:2px}.fields .buttons{grid-column:1/-1}.fields .buttons button{flex:1}.fields label select{width:100%;padding:9px 5px;min-width:0}table button{min-width:53px;padding:5px}.fields label{min-width:0}.big{font-size:29px}#times td span{font-size:10px}h1{font-size:40px}#sweep td{width:auto}}
</style>
</head><body><main>
<header class="flex"><small>Fari &nbsp; / &nbsp; Sensory memory</small><small>FGI1</small></header>
<h1>Recall without a full replay</h1>
<p class="lead">A listener wants the last decision it made for one observation. How much of its compressed history does it have to read?</p>
<noscript>Enable JavaScript to explore these offline results.</noscript>
<section aria-label="Benchmark selection">
<div class="flex fields">
<div class="buttons" role="group" aria-label="Benchmark machine">
<button data-host="mac" aria-pressed="true">Mac</button><button data-host="elora" aria-pressed="false">Elora</button>
</div>
<label><small>Workload</small><select id="fixture"></select></label>
<label><small>Rows per page</small><select id="size"></select></label>
</div>
<div class="context"><strong id="source"></strong> &nbsp; <p id="description"></p></div>
<div class="grid" aria-live="polite">
<article class="dark">
<small id="probes"></small>
<div class="big" id="mean"></div>
<p id="work"></p>
<div class="stats" id="advantage"></div>
<p class="note">Ratios compare median times for 256 queries, starting with an open index. Selective recall decodes candidate pages. Full replay decodes all pages once before the same searches.</p>
</article>
<article>
<small class="tag">Storage &nbsp; / &nbsp; Gorilla v2 + index</small>
<div class="big" id="saving"></div>
<div id="storage"></div>
<p class="note" id="extra"></p>
</article>
</div>
</section>
<section>
<div class="flex"><div><small class="tag" id="focus"></small><h2>Where the time goes</h2></div>
<label><small>Show</small><select id="precision"><option value="median">Median</option><option value="range">Median and quartiles</option></select></label></div>
<p id="samples" class="note"></p>
<table aria-label="Median times and optional middle fifty percent of passes">
<thead><tr><th>Operation</th><th class="go">Go</th><th class="rust">Rust</th></tr></thead>
<tbody id="times"></tbody></table>
<p class="note">Hot queries search rows already decoded in memory. Full replay adds the full decode and hot query times within each pass before taking the median. Packing, opening and file access are outside both comparisons.</p>
</section>
<section>
<div class="flex"><h2>How page size changes the cost</h2>
<label><small>Measure</small><select id="metric">
<option value="lookup">Selective queries</option><option value="full_hot">Full replay</option>
<option value="hot">Hot queries</option><option value="full">Full decode</option>
<option value="pack">Build index and pages</option><option value="open">Open index</option>
<option value="rss">Peak process memory</option></select></label></div>
<p class="note" id="scale"></p>
<table aria-label="Page size comparison"><thead><tr><th>Rows</th><th class="go">Go</th><th class="rust">Rust</th><th>Bytes/row</th></tr></thead>
<tbody id="sweep"></tbody></table>
<p class="note" id="sweepnote"></p>
</section>
<section><details><summary>How the measurements work</summary><div class="grid">
<div><h3>One index, two implementations</h3>
<p class="note">Go and Rust produced identical bytes at every measured page size. Each row contributes a 32-bit fingerprint and a 32-bit position. A binary search finds matching fingerprints, then the reader checks the entire 64-bit observation, newest entry first. An independent check compared each result with the source data.</p>
<p class="note">A deterministic SplitMix64 sequence picks 256 rows with replacement. Every fourth probe flips the highest bit of the observation. This fixed mix makes comparisons repeatable. Actual workloads may have different hit rates or patterns of reuse.</p></div>
<div><h3>Limits of the comparison</h3>
<p class="note" id="method"></p>
<p class="note">Opening checks the directory and page boundaries. The decoder validates the payload when it reads a page. The measurements exclude external integrity checks, durable writes, model inference and network traffic. Storage covers the indexed file alone. The raw reference has four 64-bit fields per row.</p></div></div>
</details></section>
</main><script>
const data=__DATA__;
const id=k=>document.getElementById(k), langs=['go','rust'];
const fmt=(v,d=0)=>v.toLocaleString('en-US',{minimumFractionDigits:d,maximumFractionDigits:d});
const labels={lookup:'Selective · 256 queries',full_hot:'Full replay · 256 queries',hot:'Hot · 256 queries',full:'Decode all pages',open:'Open index',pack:'Build pages + index'};
const bytes=n=>fmt(n)+' B';
let host, fixture, selected;
function chooseHost(next){
 host=next;
 document.querySelectorAll('button[data-host]').forEach(b=>b.setAttribute('aria-pressed',String(b.dataset.host===host)));
 const options=Object.entries(data[host].fixtures);
 id('fixture').replaceChildren(...options.map(([key,f])=>new Option(f.title,key)));
 id('fixture').disabled=options.length===1;
 chooseFixture();
}
function chooseFixture(){
 fixture=data[host].fixtures[id('fixture').value];
 const size=id('size').value;
 id('size').replaceChildren(...fixture.cases.map(r=>new Option(fmt(r.page),r.page)));
 if(size)id('size').value=size;
 id('source').textContent=(host==='mac'?'Recorded history':'Synthetic data')+' · '+fmt(fixture.n)+' rows';
 id('description').textContent=fixture.note;
 id('method').textContent=(host==='mac'?'The Mac ran the historical workload on macOS without CPU pinning.':'Elora ran synthetic workloads on logical CPU 6 of a Ryzen 7 5700X running Linux.')+' Each launch warmed up once. The runner alternated language order and set GOMAXPROCS to 1. Different workloads and scheduling make this unsuitable for ranking the two machines.';
 choosePage();
}
function choosePage(){
 const r=selected=fixture.cases.find(x=>x.page===Number(id('size').value));
 id('probes').textContent=fmt(r.hits)+' hits · '+fmt(256-r.hits)+' misses';
 id('mean').textContent=fmt(r.decoded/256,r.decoded%256?2:0)+' rows per query';
 id('work').textContent='This average includes misses. Across 256 searches, Fari decoded '+fmt(r.decoded)+' rows, counting repeated reads. One full replay decodes '+fmt(fixture.n)+' rows.';
 id('advantage').innerHTML=langs.map(lang=>{
  const ratio=r[lang].full_hot[1]/r[lang].lookup[1];
  return '<div><small>'+(lang==='go'?'Go':'Rust')+'</small><strong>'+fmt(Math.max(ratio,1/ratio),2)+'× faster</strong>'+(ratio>=1?'Selective recall':'Full replay')+'</div>';
 }).join('');
 const raw=fixture.raw, overhead=r.pairs+r.meta, max=Math.max(raw,r.bytes);
 const part=(v,c)=>'<i class="'+c+'" style="width:'+(100*v/max)+'%"></i>';
 id('saving').textContent=fmt(Math.abs(1-r.bytes/raw)*100,1)+'% '+(r.bytes<raw?'smaller':'larger')+' than raw';
 id('storage').innerHTML='<div class="flex"><span>Raw</span><b>'+bytes(raw)+'</b></div><div aria-hidden="true" class="bar">'+part(raw,'raw')+'</div>'+
 '<div class="flex"><span>Indexed</span><b>'+bytes(r.bytes)+'</b></div><div aria-hidden="true" class="bar">'+part(r.payload,'')+part(overhead,'index')+'</div>'+
 '<div class="flex note"><b class="go">Pages · '+bytes(r.payload)+'</b><b class="rust">Index · '+bytes(overhead)+'</b></div>';
 id('extra').textContent='The index costs '+fmt(100*overhead/raw,1)+'% of raw size. Fingerprints and positions use '+bytes(r.pairs)+', plus '+bytes(r.meta)+' for the header and offsets.';
 id('focus').textContent=(host==='mac'?'Mac':'Elora')+' · '+fixture.title+' · '+fmt(r.page)+' rows per page';
 times();sweep();
}
function times(){
 const show=id('precision').value==='range';
 id('samples').textContent='Median elapsed time across '+data[host].passes+' passes per language. Lower is better.'+(show?' Ranges show the middle 50% of samples in the same units.':'');
 id('times').innerHTML=Object.entries(labels).map(([op,label])=>{
  const ms=Math.max(...langs.map(k=>selected[k][op][1]))>=1e6;
  const unit=ms?' ms':' µs', f=v=>fmt(v/(ms?1e6:1e3),2);
  return '<tr><th scope="row">'+label+'</th>'+langs.map(k=>{
   const [a,b,c]=selected[k][op];
   return '<td>'+f(b)+unit+(show?'<span>'+f(a)+'–'+f(c)+'</span>':'')+'</td>';
  }).join('')+'</tr>';
 }).join('');
}
function sweep(){
 const op=id('metric').value, rss=op==='rss', query=['lookup','hot','full_hot'].includes(op);
 const get=(r,k)=>rss?r[k].rss:r[k][op][1]/1000;
 const max=Math.max(...fixture.cases.flatMap(r=>langs.map(k=>get(r,k))));
 id('scale').textContent=(rss?'Peak process memory in MiB.':'Median microseconds per '+(query?'256 queries.':'pass.'))+' Both columns use a linear scale from zero to '+fmt(Math.ceil(max))+'. Select a row count to update the report.';
 id('sweep').innerHTML=fixture.cases.map(r=>{
  const on=selected===r;
  return '<tr class="'+(on?'active':'')+'"><th scope="row"><button data-page="'+r.page+'" aria-pressed="'+on+'">'+fmt(r.page)+'</button></th>'+
  langs.map(k=>{
   const v=get(r,k);
   return '<td>'+fmt(v,v<100?2:1)+'<i aria-hidden="true" style="width:'+(90*v/Math.ceil(max))+'%"></i></td>';
  }).join('')+'<td>'+fmt(r.bytes/fixture.n,2)+'</td></tr>';
 }).join('');
 id('sweepnote').textContent=rss?'Peak RSS covers the whole process, including input, verification, fully decoded rows and temporary allocations. It cannot isolate the memory used by a single query.':'Bytes per row include the index. Smaller pages can reduce unnecessary decoding. Every extra page adds an offset and restarts compression.';
}
id('sweep').onclick=e=>{
 const page=e.target.dataset.page;
 if(!page)return;
 id('size').value=page;choosePage();
 id('sweep').querySelector('[aria-pressed=true]').focus({preventScroll:true});
};
document.querySelectorAll('button[data-host]').forEach(b=>b.onclick=()=>chooseHost(b.dataset.host));
id('fixture').onchange=chooseFixture;id('size').onchange=choosePage;
id('precision').onchange=times;id('metric').onchange=sweep;
chooseHost('mac');
</script></body></html>"""


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", nargs="?", type=Path, default=Path("seek.html"))
    output = parser.parse_args().output.resolve()
    output.parent.mkdir(parents=True, exist_ok=True)
    payload = json.dumps(read_data(), separators=(",", ":"), allow_nan=False)
    output.write_text(
        PAGE.replace("__DATA__", payload.replace("<", r"\u003c")), encoding="utf-8"
    )
    print(output)


if __name__ == "__main__":
    main()
