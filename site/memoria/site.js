/* 06 · Memoria Interactions:
 * 1. Interactive Sleeping Lake panorama (procedural ridges, stars, moonlit wake ripples)
 * 2. Live Adaptive-Precision & SHA-256 Fail-Safe Abstention Workbench (shared.fari math)
 * 3. Filterable Replay Studios & Core Modules
 */
(function () {
  "use strict";

  /* ── 1. Interactive Sleeping Lake Panorama ── */
  function initSleepingLake() {
    var card = document.getElementById("mm-lake-card");
    var stage = document.getElementById("mm-lake-stage");
    var svg = document.getElementById("mm-lake-svg");
    var wakeBtn = document.getElementById("mm-wake-btn");
    var replyEl = document.getElementById("mm-lake-reply");
    if (!card || !stage || !svg) return;

    function noise(n) {
      var v = Math.sin(n * 73.21 + 3.8) * 41731;
      return v - Math.floor(v);
    }

    function addEl(parent, tag, attrs) {
      var el = document.createElementNS(svg.namespaceURI, tag);
      for (var k in attrs) el.setAttribute(k, typeof attrs[k] === "number" ? attrs[k].toFixed(2) : attrs[k]);
      parent.appendChild(el);
    }

    // Procedural mountain ridges
    svg.querySelectorAll(".ridges path").forEach(function (ridge, j) {
      var d = "M-1200 293";
      for (var i = -177; i <= 295; i++) {
        var x = i * 6.8;
        var rise = Math.min(Math.abs(x - 400) / 6, 115);
        var y = 213 + j * 16 + Math.sin(x / 80 + j) * 18 + Math.sin(x / 29 + j) * 5 + Math.sin(x / 12) * 2 - rise + noise(i + j) * 4;
        d += "L" + x.toFixed(1) + " " + y.toFixed(1);
      }
      ridge.setAttribute("d", d + "V293Z");
    });

    var stars = svg.querySelector(".stars");
    var water = svg.querySelector(".water");
    for (var j = 0; j < 240; j++) {
      addEl(stars, "circle", { cx: noise(j) * 3200 - 1200, cy: noise(j + 63) * 210, r: 0.7 + noise(j + 18), opacity: 0.25 + noise(j + 70) * 0.65 });
      var wx = noise(j + 2) * 3200 - 1200;
      var wy = 294 + noise(j) * 176;
      addEl(water, "line", { x1: wx, x2: wx + noise(j + 42) * 86, y1: wy, y2: wy, opacity: noise(j + 82) * 0.38 });
    }

    var refl = svg.querySelector(".reflection");
    refl.replaceChildren();
    for (var r = 0; r < 38; r++) {
      var ry = 296 + r * 4.5;
      var rx = 402 + Math.sin(r * 2.1) * 14;
      var len = 55 * (0.24 + noise(r) * 0.82);
      addEl(refl, "line", { x1: rx - len, x2: rx + len, y1: ry, y2: ry, opacity: Math.max(0.1, 0.9 - r * 0.02) });
    }

    var wake = svg.querySelector(".wake");
    for (var w = 0; w < 7; w++) {
      addEl(wake, "ellipse", { cx: 400, cy: 350, rx: 48 + w * 44, ry: 8 + w * 7, opacity: 1 - w * 0.1 });
    }

    var awake = false;
    function setAwake(next) {
      awake = Boolean(next);
      card.setAttribute("data-awake", String(awake));
      if (wakeBtn) wakeBtn.textContent = awake ? "Let the water settle" : "Wake the water";
      if (replyEl) {
        replyEl.textContent = awake
          ? "A familiar slowdown (999/1,000 detected). You may want to take a look."
          : "The water is still — 99.99442% of observer steps stay asleep.";
      }
    }

    stage.addEventListener("click", function () { setAwake(!awake); });
    if (wakeBtn) wakeBtn.addEventListener("click", function () { setAwake(!awake); });
    setAwake(false);
  }

  /* ── 2. Live Adaptive-Precision & Fail-Safe Abstention Lab ── */
  function initForecastLab() {
    var decBtns = document.querySelectorAll("[data-mm-dec]");
    var faultBtns = document.querySelectorAll("[data-mm-fault]");
    var statusEl = document.getElementById("mm-lab-status");
    var snapEl = document.getElementById("mm-snap-json");
    var verdictEl = document.getElementById("mm-lab-verdict");
    if (!decBtns.length) return;

    var decimals = "auto"; // "auto" | 0 | 1 | 2 | 3 | 4 | 5
    var fault = "ok";      // "ok" | "tie" | "unseen" | "tamper"

    // Exact CABB AC counts summing to 5,470 observations (from Memoria precision study)
    var SETS = {
      ok:     { counts: [2192, 1916, 1362], seq: "CABB AC", room: "pilot-r12", pin: "7e4c19a8d2f04b31c85a9e6d0f124c7a89b3e1d6c4f0a2b7e8193d6c5a4f02e1" },
      tie:    { counts: [1824, 1824, 1822], seq: "CABB BB", room: "pilot-r12", pin: "7e4c19a8d2f04b31c85a9e6d0f124c7a89b3e1d6c4f0a2b7e8193d6c5a4f02e1" },
      unseen: { counts: [0, 0, 0],          seq: "CABB AA", room: "pilot-r12", pin: "7e4c19a8d2f04b31c85a9e6d0f124c7a89b3e1d6c4f0a2b7e8193d6c5a4f02e1" },
      tamper: { counts: [2192, 1916, 1362], seq: "CABB AC", room: "pilot-r12", pin: "deadbeef00000000000000000000000000000000000000000000000000000000" }
    };

    function roundHalfUp(c, n, places) {
      // Exact shared.fari unit-prior: (c + 1) / (n + 3)
      var p = ((c + 1) / (n + 3)) * 100;
      return p.toFixed(places);
    }

    function pickAutoDecimals(counts) {
      var n = counts[0] + counts[1] + counts[2];
      if (n === 0) return -1;
      for (var d = 0; d <= 5; d++) {
        var vals = counts.map(function (c) { return Number(roundHalfUp(c, n, d)); });
        var sorted = vals.slice().sort(function (a, b) { return b - a; });
        if (sorted[0] > sorted[1]) return d;
      }
      return -1;
    }

    function render() {
      var cur = SETS[fault];
      var counts = cur.counts;
      var n = counts[0] + counts[1] + counts[2];
      var chosenPlaces = decimals === "auto" ? pickAutoDecimals(counts) : Number(decimals);
      var displayPlaces = chosenPlaces < 0 ? 2 : chosenPlaces;

      var probs = counts.map(function (c) { return roundHalfUp(c, n, displayPlaces); });
      var nums = probs.map(Number);
      var maxVal = Math.max(nums[0], nums[1], nums[2]);
      var leaders = [];
      for (var i = 0; i < 3; i++) {
        if (nums[i] === maxVal) leaders.push(i);
      }
      var uniqueWin = fault === "ok" && n > 0 && leaders.length === 1;

      ["A", "B", "C"].forEach(function (sym, idx) {
        var card = document.getElementById("mm-sym-" + sym);
        var pct = document.getElementById("mm-pct-" + sym);
        var cnt = document.getElementById("mm-cnt-" + sym);
        if (card) card.classList.toggle("is-win", uniqueWin && leaders[0] === idx);
        if (pct) pct.textContent = fault === "tamper" ? "ERR" : (probs[idx] + "%");
        if (cnt) cnt.textContent = counts[idx].toLocaleString() + " obs";
      });

      if (verdictEl) {
        if (fault === "tamper") verdictEl.textContent = "ERR: DIGEST MISMATCH -> ABSTAIN";
        else if (n === 0) verdictEl.textContent = "UNSEEN (0 OBS) -> ABSTAIN (nil)";
        else if (leaders.length > 1) verdictEl.textContent = "TIED LEADER -> ABSTAIN (nil)";
        else verdictEl.textContent = "ADVISORY FORECAST: " + ["A", "B", "C"][leaders[0]] + " (" + displayPlaces + " dp)";
      }

      if (statusEl) {
        var isOk = uniqueWin;
        statusEl.className = "mm-status-bar" + (isOk ? "" : " is-warn");
        if (fault === "tamper") {
          statusEl.innerHTML =
            "<strong>Fail-Closed Tamper Rejection (<code>bank.Open</code>):</strong> " +
            "<code>sha256(raw) != trustedPin</code> -> returns <code>\"memoria: snapshot digest mismatch or excessive size\"</code>. " +
            "Caller abstains, preserves baseline route, and <strong>never</strong> falls back to mutable <code>&lt;room&gt;/current</code>.";
        } else if (n === 0) {
          statusEl.innerHTML =
            "<strong>Unseen Context Abstention:</strong> Context <code>AA</code> has <code>0</code> observations. " +
            "<code>Prompt(..., bank.Auto)</code> returns <code>nil, nil, nil</code> — zero fabricated priors.";
        } else if (leaders.length > 1) {
          statusEl.innerHTML =
            "<strong>Tie Abstention (<code>Forecast.Prediction == nil</code>):</strong> " +
            "<code>A</code> and <code>B</code> tie at <code>" + probs[0] + "%</code>. Memoria never silently defaults to <code>\"A\"</code>; caller keeps authoritative incumbent.";
        } else {
          statusEl.innerHTML =
            "<strong>Verified Advisory Forecast (<code>" + n.toLocaleString() + "</code> observations):</strong> " +
            "Unit-prior <code>(count + 1) / (n + 3)</code> gives <strong>" + ["A", "B", "C"][leaders[0]] + "</strong>" +
            (decimals === "auto" ? (" using <code>Auto = " + chosenPlaces + "</code> decimals (shortest unique leader).") : (" formatted to <code>" + displayPlaces + "</code> decimals.")) +
            " Stored counts never change when display precision changes.";
        }
      }

      if (snapEl) {
        var jsonView = {
          schema: "tell-abc-v1-eaf8b3fb40684c9f6c4bd9aa15f3c431c1500c30dce6e5c6a5483dd3afb5388f",
          group: cur.room,
          previous: "3a9f0c...91d4",
          writers: fault === "unseen" ? 1 : 4096,
          context: cur.seq,
          cell_counts: counts,
          pinned_sha256: fault === "tamper" ? "MISMATCH (rejected before unmarshal)" : cur.pin.slice(0, 24) + "..."
        };
        snapEl.textContent = JSON.stringify(jsonView, null, 2);
      }

      for (var d = 0; d < decBtns.length; d++) {
        var dOn = decBtns[d].getAttribute("data-mm-dec") === String(decimals);
        decBtns[d].setAttribute("aria-pressed", String(dOn));
        decBtns[d].classList.toggle("is-active", dOn);
      }
      for (var f = 0; f < faultBtns.length; f++) {
        var fOn = faultBtns[f].getAttribute("data-mm-fault") === fault;
        faultBtns[f].setAttribute("aria-pressed", String(fOn));
        faultBtns[f].classList.toggle("is-active", fOn);
      }
    }

    for (var i = 0; i < decBtns.length; i++) {
      decBtns[i].addEventListener("click", function (ev) {
        decimals = ev.currentTarget.getAttribute("data-mm-dec");
        render();
      });
    }
    for (var j = 0; j < faultBtns.length; j++) {
      faultBtns[j].addEventListener("click", function (ev) {
        fault = ev.currentTarget.getAttribute("data-mm-fault");
        render();
      });
    }
    render();
  }

  /* ── 3. Filterable Replay Studios ── */
  function initStudioFilter() {
    var btns = document.querySelectorAll("[data-studio-filter]");
    var cards = document.querySelectorAll(".mm-studio-card");
    for (var i = 0; i < btns.length; i++) {
      btns[i].addEventListener("click", function (ev) {
        var cat = ev.currentTarget.getAttribute("data-studio-filter");
        for (var j = 0; j < btns.length; j++) {
          var on = btns[j].getAttribute("data-studio-filter") === cat;
          btns[j].setAttribute("aria-pressed", String(on));
          btns[j].classList.toggle("is-active", on);
        }
        for (var k = 0; k < cards.length; k++) {
          var cats = (cards[k].getAttribute("data-studio-cat") || "").split(/\s+/);
          cards[k].hidden = !(cat === "all" || cats.indexOf(cat) !== -1);
        }
      });
    }
  }

  document.addEventListener("DOMContentLoaded", function () {
    initSleepingLake();
    initForecastLab();
    initStudioFilter();
  });
})();
