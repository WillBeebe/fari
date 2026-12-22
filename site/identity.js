/* Fari's opening: five notes under the title, and a voice you can slide in time.
   The picture at the bottom of the hero is the exact sound of those five notes.
   No storage, no network, no microphone. */
(function () {
  "use strict";
  var doc = document, calm = window.matchMedia("(prefers-reduced-motion: reduce)");

  /* ---- five notes ---- */
  // Pitches for <00> <16> <31> <47> <63> from wire/notation/sound.go, in Hz.
  var FIVE = [130.813, 604.54, 932.328, 1479.978, 2349.318];
  var play = doc.getElementById("play-five"), hero = doc.querySelector(".hero");
  var sound = null, timers = [], label = play && play.textContent;
  function quiet() {
    timers.forEach(clearTimeout);
    timers = [];
    if (sound) { sound.close(); sound = null; }
    if (hero) hero.removeAttribute("data-note");
    if (play) play.textContent = label;
  }
  function sing() {
    var Ctx = window.AudioContext || window.webkitAudioContext;
    if (!Ctx) return;
    sound = new Ctx();
    var from = sound.currentTime + 0.05, beat = 0.42;
    FIVE.forEach(function (hz, i) {
      [1, 2].forEach(function (part) {
        var osc = sound.createOscillator(), gain = sound.createGain(), at = from + i * beat;
        osc.type = part === 1 ? "triangle" : "sine";
        osc.frequency.value = hz * part;
        gain.gain.setValueAtTime(0.0001, at);
        gain.gain.linearRampToValueAtTime(part === 1 ? 0.17 : 0.04, at + 0.015);
        gain.gain.exponentialRampToValueAtTime(0.0001, at + 0.6);
        osc.connect(gain);
        gain.connect(sound.destination);
        osc.start(at);
        osc.stop(at + 0.62);
      });
      timers.push(setTimeout(function () { hero.setAttribute("data-note", String(i)); }, 50 + i * beat * 1000));
    });
    timers.push(setTimeout(quiet, 5 * beat * 1000 + 500));
  }
  if (play) play.addEventListener("click", function () {
    if (sound) { quiet(); return; }
    sing();
    if (sound) play.textContent = "Stop";
  });
  window.addEventListener("pagehide", quiet);

  /* ---- slide the voice ---- */
  var stage = doc.getElementById("voice");
  if (!stage) return;
  var A = [200, 900], B = [1100, 1800], LONG = 500, END = 2000;
  var start = doc.getElementById("voice-at"), loose = doc.getElementById("voice-slack");
  var block = stage.querySelector(".v-say"), halo = stage.querySelector(".v-halo");
  var rail = stage.querySelector(".v-lane"), head = stage.querySelector(".v-head"), hand = stage.querySelector(".v-hand");
  var answer = doc.getElementById("voice-answer"), why = doc.getElementById("voice-why"), go = doc.getElementById("voice-play");
  var pct = function (ms) { return ms / END * 100 + "%"; };

  // The same test as a "unique" join in Fari 5: one overlap must be certain, and
  // no other overlap may even be possible once the clocks' slack is counted.
  function judge(at, slack) {
    var over = [A, B].map(function (g) { return Math.min(at + LONG - g[0], g[1] - at); });
    var could = over.map(function (o) { return o > -slack; }), must = over.map(function (o) { return o > slack; });
    if (could[0] && could[1]) return ["", "The words could go with either one. Fari won’t guess."];
    if (must[0]) return ["a", "The words land while the hand is on the lighthouse, and they can’t have reached the mountain."];
    if (must[1]) return ["b", "The words land while the hand is on the mountain, and they can’t have started any sooner."];
    if (could[0] || could[1]) return ["", "They only brush against one picture. With clocks this loose, they may have missed it."];
    return ["", "Nobody was pointing at anything just then."];
  }
  function draw() {
    var at = +start.value, slack = +loose.value, call = judge(at, slack);
    block.style.left = pct(at);
    halo.style.left = pct(Math.max(0, at - slack));
    halo.style.width = pct(Math.min(END, at + LONG + slack) - Math.max(0, at - slack));
    stage.setAttribute("data-pick", call[0]);
    answer.textContent = call[0] === "a" ? "She meant the lighthouse." : call[0] === "b" ? "She meant the mountain." : "I can’t tell.";
    why.textContent = call[1];
    start.setAttribute("aria-valuetext", at + " milliseconds");
    loose.setAttribute("aria-valuetext", "up to " + slack + " milliseconds out");
    doc.getElementById("voice-at-out").textContent = (at / 1000).toFixed(2) + " s";
    doc.getElementById("voice-slack-out").textContent = slack + " ms";
  }
  start.addEventListener("input", draw);
  loose.addEventListener("input", draw);

  var grab = null;
  block.addEventListener("pointerdown", function (ev) {
    grab = { x: ev.clientX, at: +start.value };
    block.setPointerCapture(ev.pointerId);
    ev.preventDefault();
  });
  block.addEventListener("pointermove", function (ev) {
    if (!grab) return;
    start.value = Math.round((grab.at + (ev.clientX - grab.x) / rail.clientWidth * END) / 10) * 10;
    draw();
  });
  ["pointerup", "pointercancel"].forEach(function (name) { block.addEventListener(name, function () { grab = null; }); });

  // Play the two seconds at half speed: the hand crosses, the voice speaks.
  var running = 0;
  function place(ms) {
    var way = Math.min(1, Math.max(0, (ms - A[1]) / (B[0] - A[1])));
    hand.style.left = 25 + 50 * way + "%";
    head.style.left = pct(ms);
    stage.classList.toggle("speaking", ms >= +start.value && ms <= +start.value + LONG);
    stage.setAttribute("data-hand", ms >= A[0] && ms <= A[1] ? "a" : ms >= B[0] && ms <= B[1] ? "b" : "");
  }
  function rest() {
    cancelAnimationFrame(running);
    running = 0;
    stage.classList.remove("speaking", "running");
    stage.removeAttribute("data-hand");
    hand.style.left = "";
    go.textContent = "Watch it happen";
  }
  go.addEventListener("click", function () {
    if (running) { rest(); return; }
    var from = performance.now(), length = calm.matches ? 1 : 4000;
    stage.classList.add("running");
    go.textContent = "Stop";
    running = requestAnimationFrame(function step(now) {
      var ms = (now - from) / length * END;
      if (ms >= END) { place(END); rest(); return; }
      place(Math.max(0, ms));
      running = requestAnimationFrame(step);
    });
  });
  draw();
})();
