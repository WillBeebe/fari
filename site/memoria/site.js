/* Memoria homepage: the forecast room, the note check, the decimal bars and the study filter. */
(function () {
  "use strict";
  var MO = "#fff3bd", AQ = "#74f5dc", LI = "#c3b8ff", DP = "#06124a";

  function press(buttons, attr, value) {
    for (var i = 0; i < buttons.length; i++) {
      buttons[i].setAttribute("aria-pressed", String(buttons[i].getAttribute(attr) === value));
    }
  }
  function each(buttons, attr, act) {
    for (var i = 0; i < buttons.length; i++) {
      buttons[i].addEventListener("click", function (ev) { act(ev.currentTarget.getAttribute(attr)); });
    }
  }
  function pt(cx, cy, r, deg) {
    var a = deg * Math.PI / 180;
    return (cx + r * Math.cos(a)).toFixed(2) + " " + (cy + r * Math.sin(a)).toFixed(2);
  }

  /* 1. Ask the room. Real counts from `share.cjs predict <root> second00 CABB?? --decimals 0`. */
  function initForecastLab() {
    var seenBtns = document.querySelectorAll("[data-mm-seen]");
    var faultBtns = document.querySelectorAll("[data-mm-fault]");
    var moon = document.getElementById("mm-moon");
    var verdict = document.getElementById("mm-lab-verdict");
    var status = document.getElementById("mm-lab-status");
    if (!seenBtns.length || !moon) return;
    var ROOM = {
      AA: [681, 4375, 757], AB: [634, 635, 3736], AC: [4155, 667, 648],
      BA: [632, 3965, 619], BB: [726, 4213, 693], BC: [744, 4640, 816],
      CA: [658, 613, 3922], CB: [697, 637, 3937], CC: [645, 675, 4032]
    };
    var TIE = [2000, 2000, 1000], NAMES = ["A", "B", "C"], FILL = ["#06124a", "#0b7f8c", "#8468dd"];
    var seen = "AC", fault = "ok";

    // Round half up in whole numbers, as precision/policy.fari does.
    function share(count, total) { return Math.floor((200 * count + total) / (2 * total)); }
    function commas(n) { return n.toLocaleString("en-US"); }

    function draw(counts) {
      var c = 230, r = 196, out = "", from = -90, total = counts[0] + counts[1] + counts[2];
      if (fault === "unseen") {
        out = '<circle cx="230" cy="230" r="196" fill="none" stroke="#06124a" stroke-width="2.5" stroke-dasharray="3 11" stroke-linecap="round"/>';
      } else {
        for (var i = 0; i < 3; i++) {
          var to = from + counts[i] / total * 360, mid = (from + to) / 2;
          out += '<path d="M' + c + " " + c + "L" + pt(c, c, r, from) + "A" + r + " " + r + " 0 " + (to - from > 180 ? 1 : 0) + " 1 " + pt(c, c, r, to) + 'Z" fill="' + FILL[i] + '"/>';
          var at = pt(c, c, r * 0.62, mid).split(" ");
          if (fault !== "tamper") out += '<text x="' + at[0] + '" y="' + (Number(at[1]) + 17) + '" class="d" font-size="52" text-anchor="middle" fill="#fff3bd">' + NAMES[i] + "</text>";
          from = to;
        }
        if (fault === "tamper") out = '<g transform="translate(9 -7)">' + out + '</g><path d="M96 16L176 132L134 196L262 262L214 330L330 450" fill="none" stroke="#fff3bd" stroke-width="20"/><path d="M96 16L176 132L134 196L262 262L214 330L330 450" fill="none" stroke="#b3300c" stroke-width="3"/>';
      }
      return '<svg viewBox="0 0 460 460" class="art">' + out + "</svg>";
    }

    function render() {
      var counts = fault === "tie" ? TIE : ROOM[seen];
      var total = counts[0] + counts[1] + counts[2];
      var lead = counts.indexOf(Math.max(counts[0], counts[1], counts[2]));
      var ok = fault === "ok";
      for (var i = 0; i < 3; i++) {
        document.getElementById("mm-pct-" + NAMES[i]).textContent = ok || fault === "tie" ? share(counts[i], total) + "%" : "no guess";
        document.getElementById("mm-sym-" + NAMES[i]).classList.toggle("is-win", ok && i === lead);
      }
      verdict.textContent = ok ? "Probably " + NAMES[lead] + "." : "I’d rather not say.";
      status.textContent =
        ok ? "After " + seen[0] + " then " + seen[1] + ", the room counted " + commas(total) + " letters. " + NAMES[lead] + " came next " + commas(counts[lead]) + " times."
        : fault === "tie" ? "In this made-up tally, A and B are level. Picking one would be a coin toss, so Memoria doesn’t."
        : fault === "unseen" ? "In this made-up tally, nobody has seen these two letters together yet. Memoria won’t invent a number."
        : "One number was changed, so the file no longer matches its fingerprint. Memoria refuses to open it.";
      moon.innerHTML = draw(counts);
      press(seenBtns, "data-mm-seen", seen);
      press(faultBtns, "data-mm-fault", fault);
    }
    each(seenBtns, "data-mm-seen", function (v) { seen = v; fault = "ok"; render(); });
    each(faultBtns, "data-mm-fault", function (v) { fault = v; render(); });
    render();
  }

  /* 2. The note check: MemoriaPin.ShouldAbstain (Nectere v2.0.0, internal/turnloop/contract/snapshot.go), same checks, same order. */
  function initPinLab() {
    var lab = document.getElementById("pin-lab");
    if (!lab) return;
    var get = function (id) { return document.getElementById(id); };
    var present = get("pin-present"), room = get("pin-room"), hex = get("pin-hex"), trusted = get("pin-trusted"), clock = get("pin-clock"), tied = get("pin-tied");
    var age = get("age-sec"), ageOut = get("age-sec-out");
    var presets = lab.querySelectorAll("[data-pin-preset]");
    var MAX = 300, preset = "good";

    function check(p) {
      if (!p.present) return ["missing_evidence", "new", "There’s no note. The loop carries on with its own rules."];
      if (!p.room) return ["missing_evidence", "thin", "The note doesn’t say which room it’s about. The loop won’t guess."];
      if (!p.hex) return ["missing_evidence", "thin", "That isn’t a proper fingerprint, so there’s no telling which tally it means. The loop won’t fall back to “the latest one.”"];
      if (!p.trusted) return ["missing_evidence", "wax", "The sender isn’t trusted here. The loop leaves the note unopened."];
      if (!p.clock) return ["missing_evidence", "half", "There’s no date on it. No date never counts as fresh."];
      if (p.age < 0) return ["stale_authority", "gibbous", "The note says it was written " + -p.age + " seconds from now. A clock is wrong somewhere, so the loop ignores it."];
      if (p.age > MAX) return ["stale_authority", "gibbous", "The note is " + p.age + " seconds old and the limit here is " + MAX + ". Things may have changed since."];
      if (p.tied) return ["no_change", "split", "The tally is tied for first place. The loop keeps its own choice."];
      return ["ok", "full", "The note is " + p.age + " seconds old and the limit here is " + MAX + ". The loop may read it as advice. It still checks its own permissions before it acts."];
    }

    function scene(phase) {
      var full = phase === "full", x = 280, y = 146, r = 104, top = x + " " + (y - r), end = x + " " + (y + r);
      var half = "M" + top + "A" + r + " " + r + " 0 0 1 " + end, out = "", i;
      var sky = [[42, 60, 2], [96, 178, 1.6], [70, 262, 1.4], [132, 34, 1.5], [444, 44, 2], [506, 128, 1.6], [470, 236, 1.8], [530, 214, 1.3], [20, 140, 1.3], [398, 16, 1.4]];
      for (i = 0; i < sky.length; i++) out += '<circle cx="' + sky[i][0] + '" cy="' + sky[i][1] + '" r="' + sky[i][2] + '" fill="#b9cbf7"/>';
      out += '<circle cx="280" cy="146" r="104" fill="' + (full ? MO : "#0d2266") + '" stroke="' + (full ? MO : AQ) + '" stroke-width="2"/>';
      if (phase === "new") out += '<circle cx="280" cy="146" r="92" fill="none" stroke="#4d6fd0" stroke-width="1.6" stroke-dasharray="4 7"/>';
      if (phase === "thin") out += '<path d="' + half + "A72 104 0 0 0 " + top + 'Z" fill="' + MO + '"/>';
      if (phase === "wax") out += '<path d="' + half + "A38 104 0 0 0 " + top + 'Z" fill="' + MO + '"/>';
      if (phase === "half") out += '<path d="' + half + 'Z" fill="' + MO + '"/>';
      if (phase === "gibbous") out += '<path d="M' + top + "A104 104 0 0 0 " + end + "A46 104 0 0 0 " + top + 'Z" fill="' + LI + '"/>';
      if (phase === "split") out += '<path d="' + half + 'Z" fill="' + MO + '"/><path d="M' + top + "A104 104 0 0 0 " + end + 'Z" fill="' + AQ + '"/><path d="M' + top + "L" + end + '" stroke="' + DP + '" stroke-width="7"/>';
      out += '<path d="M0 312H560" stroke="' + AQ + '" stroke-width="3"/>';
      if (full) {
        for (i = 1; i < 7; i++) out += '<ellipse cx="280" cy="392" rx="' + (8 + i * 42) + '" ry="' + (2 + i * 10.5) + '" fill="none" stroke="' + MO + '" stroke-width="2" opacity="' + (1.08 - i * 0.14).toFixed(2) + '"/>';
      } else {
        var still = [[250, 336, 60], [232, 362, 96], [262, 388, 36], [240, 414, 80], [256, 440, 48]];
        for (i = 0; i < still.length; i++) out += '<path d="M' + still[i][0] + " " + still[i][1] + "h" + still[i][2] + '" stroke="#3569ad" stroke-width="2.5" stroke-linecap="round"/>';
      }
      return '<svg viewBox="0 0 560 466" class="art">' + out + "</svg>";
    }

    function render() {
      var a = Number(age.value);
      var res = check({ present: present.checked, room: room.checked, hex: hex.checked, trusted: trusted.checked, clock: clock.checked, tied: tied.checked, age: a });
      var ok = res[0] === "ok";
      ageOut.textContent = a < 0 ? -a + " seconds in the future" : a + " seconds";
      get("pin-verdict").textContent = ok ? "It may speak." : "It stays quiet.";
      get("pin-verdict").className = "big " + (ok ? "good" : "warn");
      get("pin-why").textContent = res[2];
      get("pin-reason").textContent = res[0];
      get("pin-moon").innerHTML = scene(res[1]);
      press(presets, "data-pin-preset", preset);
    }

    each(presets, "data-pin-preset", function (name) {
      preset = name;
      present.checked = name !== "missing";
      room.checked = true;
      hex.checked = name !== "altered";
      trusted.checked = name !== "untrusted";
      clock.checked = name !== "undated";
      tied.checked = name === "tied";
      age.value = name === "stale" ? 420 : name === "future" ? -60 : 120;
      render();
    });
    [present, room, hex, trusted, clock, tied].forEach(function (box) {
      box.addEventListener("change", function () { preset = ""; render(); });
    });
    age.addEventListener("input", function () { preset = ""; render(); });
    render();
  }

  /* 3. Widths for the bars that site/build.go writes. */
  function initPrecisionBars() {
    var bars = document.querySelectorAll("#precision .rates i[data-pct]");
    for (var i = 0; i < bars.length; i++) bars[i].style.setProperty("--n", bars[i].getAttribute("data-pct") + "%");
  }

  /* 4. Filter the eight studies. */
  function initStudyFilter() {
    var btns = document.querySelectorAll("[data-studio-filter]"), rows = document.querySelectorAll("[data-studio-cat]");
    each(btns, "data-studio-filter", function (cat) {
      press(btns, "data-studio-filter", cat);
      for (var k = 0; k < rows.length; k++) rows[k].hidden = !(cat === "all" || rows[k].getAttribute("data-studio-cat") === cat);
    });
  }

  document.addEventListener("DOMContentLoaded", function () {
    initForecastLab();
    initPinLab();
    initPrecisionBars();
    initStudyFilter();
  });
})();
