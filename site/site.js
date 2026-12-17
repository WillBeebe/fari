(() => {
  "use strict";
  document.body.classList.add("ready");

  const $ = (s, r = document) => r.querySelector(s);
  const $$ = (s, r = document) => Array.from(r.querySelectorAll(s));

  const ROUTES = ["dialogue", "inspector", "faric", "guide"];
  // Concert pitches from wire/notation/sound.go. The reversible PCM uses
  // four-millisecond cells two octaves higher than this listening preview.
  const MILLI_HZ = [
    130813, 146832, 164814, 174614, 195998, 220000, 246942, 261626,
    293665, 329628, 349228, 391995, 440000, 493883, 523251, 587330,
    604540, 622254, 640487, 659255, 678573, 698456, 718923, 739989,
    761672, 783991, 806964, 830609, 854948, 880000, 905786, 932328,
    959647, 987767, 1016710, 1046502, 1077167, 1108731, 1141219, 1174659,
    1209079, 1244508, 1280975, 1318510, 1357146, 1396913, 1437846, 1479978,
    1523344, 1567982, 1613927, 1661219, 1709896, 1760000, 1811572, 1864655,
    1919294, 1975533, 2033421, 2093005, 2154334, 2217461, 2282438, 2349318
  ];
  const NOTE_NAMES = [
    "C3", "D3", "E3", "F3", "G3", "A3", "B3", "C4",
    "D4", "E4", "F4", "G4", "A4", "B4", "C5", "D5"
  ];
  const BEAT_MS = 300;

  function symToHz(sym) {
    return (MILLI_HZ[sym] || 0) / 1000;
  }

  function symToName(sym) {
    const note = NOTE_NAMES[sym];
    const hz = symToHz(sym).toFixed(3) + " Hz";
    return note ? note + " · " + hz : hz;
  }

  let audioCtx = null;
  let playTimers = [];
  const scheduled = new Set();
  function stopAudio() {
    for (const osc of scheduled) osc.stop();
    scheduled.clear();
    playTimers.forEach(clearTimeout);
    playTimers = [];
    $$(".g-tok.is-playing").forEach(el => el.classList.remove("is-playing"));
    const ps = $("#play-step-btn span");
    const pa = $("#play-all-btn span");
    if (ps) ps.textContent = "Play step";
    if (pa) pa.textContent = "Play dialogue";
  }

  function ensureAudio() {
    if (!audioCtx) {
      const AC = window.AudioContext || window.webkitAudioContext;
      if (!AC) { notify("Web Audio is unavailable in this browser."); return false; }
      audioCtx = new AC();
    }
    if (audioCtx.state === "suspended") audioCtx.resume();
    return true;
  }

  function playTone(sym, voice, when) {
    const hz = symToHz(sym);
    if (!hz || !audioCtx) return;
    const osc = audioCtx.createOscillator();
    const osc2 = audioCtx.createOscillator();
    const gain = audioCtx.createGain();
    const g2 = audioCtx.createGain();
    const pan = audioCtx.createStereoPanner ? audioCtx.createStereoPanner() : null;
    osc.type = voice === 0 ? "triangle" : "sine";
    osc2.type = "sine";
    osc.frequency.setValueAtTime(hz, when);
    osc2.frequency.setValueAtTime(hz * (voice === 0 ? 2 : 3), when);
    gain.gain.setValueAtTime(0.0001, when);
    if (sym === 0) {
      // A damped C3 fits inside one beat, leaving the breath silent.
      gain.gain.linearRampToValueAtTime(0.15, when + 0.014);
      gain.gain.exponentialRampToValueAtTime(0.0001, when + 0.23);
      g2.gain.setValueAtTime(0.04, when);
      g2.gain.exponentialRampToValueAtTime(0.0005, when + 0.12);
    } else if (voice === 0) {
      gain.gain.linearRampToValueAtTime(0.16, when + 0.012);
      gain.gain.exponentialRampToValueAtTime(0.0008, when + 0.42);
      g2.gain.setValueAtTime(0.05, when);
      g2.gain.exponentialRampToValueAtTime(0.0005, when + 0.16);
    } else {
      gain.gain.linearRampToValueAtTime(0.11, when + 0.045);
      gain.gain.setValueAtTime(0.10, when + 0.2);
      gain.gain.exponentialRampToValueAtTime(0.0008, when + 0.46);
      g2.gain.setValueAtTime(0.028, when);
      g2.gain.exponentialRampToValueAtTime(0.0005, when + 0.34);
    }
    osc.connect(gain);
    osc2.connect(g2);
    g2.connect(gain);
    if (pan) {
      pan.pan.setValueAtTime(voice === 0 ? -0.35 : 0.35, when);
      gain.connect(pan);
      pan.connect(audioCtx.destination);
    } else {
      gain.connect(audioCtx.destination);
    }
    for (const node of [osc, osc2]) {
      scheduled.add(node);
      node.onended = () => scheduled.delete(node);
      node.start(when);
      node.stop(when + (sym === 0 ? 0.24 : 0.5));
    }
  }

  // Slow preview of score.WriteTokens. Each byte splits across the ears.
  // Keep the high byte even when every token shares Nectere’s FD prefix.
  function playToken(token, st, when) {
    if (!st.request) return playTone(token, st.from === "a" ? 0 : 1, when);
    for (const [i, shift] of [12, 8, 4, 0].entries()) {
      const osc = audioCtx.createOscillator();
      const gain = audioCtx.createGain();
      const at = when + (i >= 2 ? BEAT_MS / 2000 : 0);
      osc.type = st.from === "a" ? "triangle" : "sine";
      osc.frequency.setValueAtTime(symToHz((token >> shift) & 15), at);
      gain.gain.setValueAtTime(0, at);
      gain.gain.linearRampToValueAtTime(i < 2 ? 0.055 : 0.12, at + 0.012);
      gain.gain.exponentialRampToValueAtTime(0.0001, at + 0.145);
      osc.connect(gain);
      if (audioCtx.createStereoPanner) {
        const pan = audioCtx.createStereoPanner();
        pan.pan.setValueAtTime(i % 2 ? 1 : -1, at);
        gain.connect(pan);
        pan.connect(audioCtx.destination);
      } else {
        gain.connect(audioCtx.destination);
      }
      scheduled.add(osc);
      osc.onended = () => scheduled.delete(osc);
      osc.start(at);
      osc.stop(at + 0.15);
    }
  }

  let notifyTimer = null;
  function notify(msg) {
    const el = $("#copy-status");
    if (!el) return;
    el.textContent = msg;
    clearTimeout(notifyTimer);
    notifyTimer = setTimeout(() => { el.textContent = ""; }, 2600);
  }

  async function sha256Hex(str) {
    const data = new TextEncoder().encode(str);
    if (window.crypto && window.crypto.subtle) {
      const buf = await window.crypto.subtle.digest("SHA-256", data);
      return Array.from(new Uint8Array(buf)).map(b => b.toString(16).padStart(2, "0")).join("");
    }
    return null;
  }

  // Captured after decryption on two disposable local Comlink handsets.
  // nectere_test.go replays the public example against the pinned stream.
  const NECTERE_CAPTURE = [
    {"id":"c797f905189558e479e8abf51a281b3d5d8b9b3b64ebcdb27dad01b3992465bf","root":"e0fec206449123e1ed3598ed55963dc1423fe4fa881c1879b8bcbbae798866bf","envelope":{"from":"a","tokens":[64850,64869,64884,64882,64889,64800,64873,64878,64800,64818,64821,64816,64814],"kind":"say","salt":"1ff9b1dae1e70401802762b8e1728e13","seq":1,"sig":"juHqeypiyp+rJoHA9vDyDzbNwZPcs8WcYZcV0WSmO6SROgiMMk/3OPkD7n4LG7QhKROJ8R+iW6xCY7tK1zSCAQ=="}},
    {"id":"d1cec5aa9eb5572628f73b1835cd5fd67fd3900a3275e9a80b29fe4abd5856f0","root":"b2e09e3e6172d7a31b912db4a01f57a98e9a238f8bc7063dc5d5b6e7e99d8be6","envelope":{"from":"b","tokens":[64877,64883,64800,64879,64882,64800,64883,64869,64867,64879,64878,64868,64883,64831],"kind":"which","reply_to":"c797f905189558e479e8abf51a281b3d5d8b9b3b64ebcdb27dad01b3992465bf","salt":"74a8d837e288f0fa252f20fccadde82a","seq":2,"sig":"jAlu8EvWP0qJhLrLwFmUSD/Hn6WQa33nx9XHB2ZS7xfV34roMMq2n0a2q3lQp32A8u+qCcgQaHuQluESSA1BCA=="}},
    {"id":"626bf0df1d812363ec0c017a3c80bfb0432180409ca61e495f22f62c72be1634","root":"622738c0e243fb82e1df19bee19b9124c9f48c73dcac044d77f68a2eb6d9aa81","envelope":{"from":"a","tokens":[64818,64821,64816,64800,64877,64883,64814],"kind":"clarify","reply_to":"d1cec5aa9eb5572628f73b1835cd5fd67fd3900a3275e9a80b29fe4abd5856f0","salt":"1c14b00438778a23f016b1abaa315407","seq":3,"sig":"1d0to6jwSoPdT1gGaFB2OxuuMm1hflH1gg30LfjqjHXb5BQSHXTtoaSOKBaqT6oLYn0n5rBaVNRidPTjMnDcCw=="}}
  ];

  function nectereTurn(copy, i) {
    const { id, root, envelope } = NECTERE_CAPTURE[i];
    const { from, kind, tokens, seq, reply_to: replyTo } = envelope;
    const to = from === "a" ? "b" : "a";
    const text = new TextDecoder().decode(Uint8Array.from(tokens, t => t & 255));
    const request = { swarm_id: "S", action: "send", peer: to === "a" ? "coordinator" : "worker", kind };
    if (replyTo) request.reply_to = "F" + i;
    request.text = text;
    return {
      ...copy, from, to, kind, tokens, seq, replyTo, text, request, envelope, id,
      root: root.slice(0, 6), refLabel: replyTo ? "@F" + i : ""
    };
  }

  // Default input and receipt prefixes from a run of examples/fari3/answer.fari.
  const ANSWER = [0, 16, 31, 47, 63];
  const SCENARIOS = {
    nectere: {
      title: "The missing unit",
      file: "/ nex_fari · replay",
      protocol: "fari/stream/v1",
      left: ["Coordinator", "seat a"],
      right: ["Worker", "seat b"],
      defaultStep: 0,
      steps: [
        {
          short: "Say", status: ["ok", "F1 · Statement"],
          title: "The coordinator sets a delay",
          desc: "The worker receives a number without a unit. The first frame ID gives the worker an exact message to ask about.",
          outcome: "The coordinator left out the unit. Select <b>Which?</b> to ask about frame F1.",
          rule: "say carries one complete message.", parents: "first turn"
        },
        {
          short: "Which?", status: ["ok", "F2 · Question"],
          title: "The worker asks about frame F1",
          desc: "The worker reads the thread with nex_fari and uses the statement’s ID as reply_to. The question gets its own ID, F2.",
          outcome: "The worker cites F1. Select <b>Clarify</b> to see which frame the answer cites.",
          rule: "which asks about a previous peer turn.", parents: "F1 (statement)"
        },
        {
          short: "Clarify", status: ["ok", "F3 · Answer"],
          title: "The coordinator answers frame F2",
          desc: "The answer closes the worker’s question. The interval is a quarter of a second. This conversation does not change a task or grant permission to run it.",
          outcome: "The coordinator answers F2. The stream allows one answer to that question.",
          rule: "clarify answers an open peer question once.", parents: "F1 (author’s last turn), F2 (question)"
        }
      ].map(nectereTurn)
    },
    answer: {
      title: "Five notes, one echo",
      file: "/ examples/fari3/answer.fari",
      protocol: "fari/stream/v1 (fari 3)",
      pitches: 64,
      left: ["Peer A", "speaker · keyA"],
      right: ["Peer B", "listener · keyB"],
      panel: false,
      defaultStep: 0,
      steps: [
        {
          short: "Call", seq: 1, from: "a", to: "b", kind: "say",
          tokens: ANSWER, replyTo: "", refLabel: "",
          status: ["ok", "Five symbols"], root: "abc985",
          title: "Peer A plays five notes",
          desc: "The input in answer.fari starts with a short C3 and ends on D7. Each of the five positions can hold any of 64 symbols, including repeats.",
          outcome: "<strong>64⁵ = 1,073,741,824 possible sequences.</strong> Play the dialogue to hear the five notes on the left, then the same five on the right.",
          rule: "say carries the five input symbols in order.", parents: "ledger root"
        },
        {
          short: "Answer", seq: 2, from: "b", to: "a", kind: "echo",
          tokens: ANSWER, replyTo: "87243a54c49c50a6b49108fb2b9e593e8b854cd68e13f515fa25e59940650a28", refLabel: "@call",
          status: ["ok", "expect answer == call"], root: "e0a3ed",
          title: "Peer B echoes the call",
          desc: "The echo cites the first frame. The program checks all five symbol values in order. The two voices use different timbres.",
          outcome: "<strong>Five symbols match.</strong> The assertion <code>expect answer == call</code> checks the values. <a href='https://github.com/WillBeebe/fari/blob/main/examples/fari3/answer.fari'>Read the program ↗</a>",
          rule: "echo cites a peer’s completed utterance.", parents: "seq 1 (call)"
        }
      ]
    },
    repair: {
      title: "Clarify a mismatch",
      file: "/ examples/repair.fari",
      protocol: "fari/stream/v0",
      left: ["Peer A", "speaker · keyA"],
      right: ["Peer B", "listener · keyB"],
      panel: false,
      defaultStep: 5,
      steps: [
        {
          short: "Part", seq: 1, from: "a", to: "b", kind: "part",
          tokens: [1, 3, 5], replyTo: "", refLabel: "",
          status: ["ok", "Provisional · signed"], root: "4a91c8",
          title: "Peer A opens a provisional stream",
          desc: "Instead of sending the whole phrase at once, Peer A emits a three-symbol part. Parts remain provisional until an explicit end frame closes the stream.",
          outcome: "<strong>Stream opened.</strong> Peer A starts with three symbols. Other frames cannot cite a provisional part except its own continuation, end, or cancel.",
          rule: "part: nonempty; at most one open stream per speaker.",
          parents: "ledger root"
        },
        {
          short: "End", seq: 2, from: "a", to: "b", kind: "end",
          tokens: [0, 10, 9, 8, 5], replyTo: "4a91c80f…", refLabel: "@opening",
          status: ["ok", "Assembled · 8 tokens"], root: "71d0e4",
          title: "Peer A completes the utterance",
          desc: "The end frame cites A’s most recent open part and appends the final five symbols. Reading this ID returns all eight assembled tokens; the open stream closes.",
          outcome: "<strong>Utterance complete.</strong> Both replicas assemble the eight-symbol payload [1,3,5,0,10,9,8,5] and reach the same graph root 71d0e4.",
          rule: "end: must cite sender’s latest open part; optional final chunk.",
          parents: "seq 1 (opening)"
        },
        {
          short: "Echo ≠", seq: 3, from: "b", to: "a", kind: "echo",
          tokens: [1, 5, 8, 0, 10, 9, 8, 5], replyTo: "71d0e42b…", refLabel: "@song",
          status: ["warn", "Verified bytes · mismatch"], root: "b38f12",
          title: "Peer B echoes a different reading",
          desc: "Peer B replies with a proposed reading citing @song. The second and third symbols differ (05, 08 instead of 03, 05). The wire verifies cleanly—a matching root proves delivery, not agreement.",
          outcome: "<strong>Mismatch caught by the program.</strong> The signature is valid, yet reading != song. Delivery and semantic agreement stay strictly separate.",
          rule: "echo: cites an earlier complete frame; payload optional.",
          parents: "seq 2 (song)"
        },
        {
          short: "Refer", seq: 4, from: "a", to: "b", kind: "refer",
          tokens: [], replyTo: "b38f129a…", refLabel: "@reading",
          status: ["warn", "Dispute flagged"], root: "c904ab",
          title: "Peer A points back to the mismatched reading",
          desc: "Taking the mismatch branch, Peer A emits an empty refer frame citing @reading. No ambiguous prose is needed to mark the exact turn in dispute.",
          outcome: "<strong>Exact turn cited.</strong> Peer A points straight at @reading with an empty payload, leaving a signed causal edge in the graph.",
          rule: "refer: cites an earlier non-cancelled frame; payload optional.",
          parents: "seq 2 (author prev), seq 3 (reading)"
        },
        {
          short: "Which?", seq: 5, from: "b", to: "a", kind: "which",
          tokens: [], replyTo: "c904ab5e…", refLabel: "@dissent",
          status: ["ok", "Open question"], root: "d55e71",
          title: "Peer B asks for clarification",
          desc: "Peer B asks which? citing A’s reference. The grammar marks seq 5 as an open, unanswered question. A peer may not ask which? of another which?.",
          outcome: "<strong>Clarification requested.</strong> Seq 5 enters the state machine as an unanswered question; it can be answered at most once.",
          rule: "which: cites peer frame (never another which); optional hint.",
          parents: "seq 3 (author prev), seq 4 (dissent)"
        },
        {
          short: "Clarify", seq: 6, from: "a", to: "b", kind: "clarify",
          tokens: [1, 3, 5, 0, 10, 9, 8, 5], replyTo: "d55e711c…", refLabel: "@question",
          status: ["ok", "Question answered"], root: "e8120c",
          title: "Peer A answers once, citing the question",
          desc: "Peer A sends the exact assembled payload $song as a clarify frame citing @question. The checker flips seq 5 to answered—a second clarify citing @question is rejected before signing.",
          outcome: "<strong>Clarification recorded.</strong> Seq 5 is now closed. Any duplicate clarify for the same question fails validation on both peers.",
          rule: "clarify: cites unanswered peer which; nonempty; once only.",
          parents: "seq 4 (author prev), seq 5 (question)"
        },
        {
          short: "Echo =", seq: 7, from: "b", to: "a", kind: "echo",
          tokens: [1, 3, 5, 0, 10, 9, 8, 5], replyTo: "e8120c90…", refLabel: "@answer",
          status: ["ok", "expect heard == song"], root: "9e2b7f",
          title: "Peer B confirms the matching phrase",
          desc: "Peer B echoes $answer back. The assertion expect heard == song succeeds, both replicas hold root 9e2b7f, and the ephemeral session closes cleanly.",
          outcome: "<strong>Exchange verified.</strong> heard == song holds. Still, no frame in this dialogue grants standing authority or writes a durable obligation.",
          rule: "echo + expect: payload equality check; mismatch fails run.",
          parents: "seq 5 (author prev), seq 6 (answer)"
        }
      ]
    },
    stream: {
      title: "Interleaved stream & cancel",
      file: "/ docs/transport.md",
      protocol: "fari/stream/v0",
      left: ["Seat 1 (a)", "sender · keyA"],
      right: ["Seat 2 (b)", "sender · keyB"],
      panel: false,
      defaultStep: 0,
      steps: [
        {
          short: "A part", seq: 1, from: "a", to: "b", kind: "part",
          tokens: [1, 2], replyTo: "", refLabel: "",
          status: ["ok", "A stream open"], root: "12f4a0",
          title: "Seat 1 starts an open stream",
          desc: "Each speaker gets at most one simultaneous open stream. Seat 1 writes [1, 2] as a provisional part.",
          outcome: "<strong>A’s buffer holds [1, 2].</strong> Provisional until closed by an end frame.",
          rule: "part: nonempty; opens sender’s stream slot.", parents: "ledger root"
        },
        {
          short: "B part", seq: 2, from: "b", to: "a", kind: "part",
          tokens: [9], replyTo: "", refLabel: "",
          status: ["ok", "B stream open"], root: "38b1c7",
          title: "Seat 2 interleaves its own stream",
          desc: "Both peers may hold independent open streams at the same time. Seat 2 starts with [9] without interfering with Seat 1’s slot.",
          outcome: "<strong>Two independent streams open.</strong> Each speaker tracks only its own latest part.",
          rule: "part: independent slot per sender.", parents: "seq 1"
        },
        {
          short: "A more", seq: 3, from: "a", to: "b", kind: "part",
          tokens: [3], replyTo: "12f4a04d…", refLabel: "@first",
          status: ["ok", "A stream: 3 tok"], root: "64d9e2",
          title: "Seat 1 appends to its latest part",
          desc: "Continuations must cite the sender’s own most recent open part. Citing Seat 2’s part or an older part is rejected.",
          outcome: "<strong>Appended.</strong> Seat 1’s pending utterance is now [1, 2, 3].",
          rule: "part continuation: must cite sender’s latest open part.", parents: "seq 1 (first), seq 2"
        },
        {
          short: "B cancel", seq: 4, from: "b", to: "a", kind: "cancel",
          tokens: [], replyTo: "38b1c791…", refLabel: "@other",
          status: ["muted", "Abandoned · uncitable"], root: "7a02f5",
          title: "Seat 2 cancels its provisional stream",
          desc: "An empty cancel frame abandons assembly and frees Seat 2’s stream slot. The audio event log retains the cancellation. The abandoned stream stays out of the sustained score and cannot be cited later.",
          outcome: "<strong>Stream abandoned.</strong> Any later frame attempting to cite @other or @drop is rejected before signing.",
          rule: "cancel: empty payload; cites latest open part; uncitable.", parents: "seq 2 (other), seq 3"
        },
        {
          short: "A end", seq: 5, from: "a", to: "b", kind: "end",
          tokens: [4], replyTo: "64d9e21b…", refLabel: "@more",
          status: ["ok", "Assembled · [1,2,3,4]"], root: "9c55d1",
          title: "Seat 1 finishes cleanly",
          desc: "Seat 1 closes its stream with final token [4]. Calling read(final) returns the full assembled tuple (1, 2, 3, 4).",
          outcome: "<strong>Complete utterance.</strong> Seat 1’s completed stream enters the sustained score. The acoustic event log keeps both speakers’ frame history.",
          rule: "end: cites latest open part; returns assembled payload.", parents: "seq 3 (more), seq 4"
        }
      ]
    },
    vote: {
      title: "Bounded pool vote",
      file: "/ examples/vote.fari",
      protocol: "fari/stream/v1 (fari 2)",
      left: ["conductor", "coordinator"],
      right: ["panel[5]", "role: reviewer"],
      panel: true,
      defaultStep: 0,
      steps: [
        {
          short: "Broadcast", seq: 1, from: "a", to: "b", kind: "say",
          tokens: [7, 3, 6, 8, 6, 9, 7, 0], replyTo: "", refLabel: "",
          textPreview: '"ship"',
          status: ["ok", "5 tickets issued"], root: "20c8a4",
          title: "Conductor broadcasts to panel[5]",
          desc: "One round statement sends a verified <say> frame to every reviewer in the pool. Fari 2 scales up to 16,384 actors and 65,536 tickets per mesh.",
          outcome: "<strong>Round open.</strong> Five signed tickets are dispatched across shared handset sessions.",
          rule: "send conductor to panel: bounded pool fan-out.", parents: "ledger root",
          votes: ["[0] …", "[1] …", "[2] …", "[3] …", "[4] …"]
        },
        {
          short: "Abstain", seq: 2, from: "b", to: "a", kind: "refer",
          tokens: [], replyTo: "20c8a410…", refLabel: "@round",
          textPreview: "abstain",
          status: ["muted", "1 replied · 0 cast"], root: "51a3d8",
          title: "panel[0] explicitly abstains",
          desc: "Abstentions count toward replied (so the caller knows panel[0] answered before the deadline) but are excluded from the votes-cast denominator.",
          outcome: "<strong>Abstention recorded.</strong> Replied: 1 / 5. Votes cast: 0.",
          rule: "abstain: counted in replied, excluded from cast.", parents: "seq 1 (round)",
          votes: ["[0] abs", "[1] …", "[2] …", "[3] …", "[4] …"]
        },
        {
          short: "Replies", seq: 3, from: "b", to: "a", kind: "echo",
          tokens: [7, 9, 6, 5, 7, 3], replyTo: "20c8a410…", refLabel: "@round",
          textPreview: 'panel[1]: "yes" (3 yes · 1 no)',
          status: ["ok", "5 replied · 4 cast"], root: "83e6b2",
          title: "Remaining four reviewers return signed replies",
          desc: "panel[1..3] echo \"yes\" (representative reply shown in the envelope) and panel[4] refers \"no\". Every reply is verified before tally round within 10s evaluates it; late replies are ignored rather than blocking.",
          outcome: "<strong>Tally complete.</strong> 5 replied, 4 votes cast: 3 yes, 1 no, 1 abstention.",
          rule: "tally round within 10s: collects verified replies before deadline.", parents: "seq 1 (round)",
          votes: ["[0] abs", "[1] yes", "[2] yes", "[3] yes", "[4] no"]
        },
        {
          short: "Quorum", seq: 4, from: "a", to: "b", kind: "say",
          tokens: [7, 0, 6, 1, 7, 3, 7, 3, 6, 5, 6, 4], replyTo: "", refLabel: "",
          textPreview: '"passed"',
          status: ["ok", "Majority 3/4 · no veto"], root: "f149c0",
          title: "Quorum, majority, and veto checks pass",
          desc: "Fari 2 requires an explicit quorum whenever you write majority or unanimous (omitting it is a compile error). With 4 cast and quorum 3, 3 yes passes majority, fails unanimous, and hits no \"block\" veto.",
          outcome: "<strong>Proposal passed.</strong> 3 of 4 cast (75%) with quorum 3 satisfied. Conductor notifies panel[1].",
          rule: "majority / unanimous: denominator is cast; quorum required at compile time.", parents: "seq 3 (tally)",
          votes: ["[0] abs", "[1] yes", "[2] yes", "[3] yes", "[4] no"]
        }
      ]
    }
  };

  const PROGRAMS = {
    server: {
      name: "examples/server.fari",
      meta: "fari 1 · 5 lines · checked OK",
      cmd: "faric run examples/server.fari -port 8080",
      src: [
        '<span class="tok-kw">fari 1</span>',
        'hello = a <span class="tok-kind">&lt;say&gt;</span> <span class="tok-str">"Hello, world!"</span>',
        'heard = b <span class="tok-kind">&lt;echo&gt;</span> <span class="tok-ref">$hello</span> <span class="tok-ref">@hello</span>',
        '<span class="tok-kw">expect</span> heard == hello',
        '<span class="tok-kw">serve</span> / <span class="tok-ref">$heard</span>'
      ].join("\n"),
      gopkg: [
        '<span class="tok-cmt">// Code generated by faric from Fari source 1. DO NOT EDIT.</span>',
        '<span class="tok-cmt">// Imports only the Go standard library.</span>',
        '<span class="tok-kw">package</span> greeting',
        "",
        '<span class="tok-kw">import</span> <span class="tok-str">"errors"</span>',
        "",
        '<span class="tok-cmt">// Hello runs the verified rule locally without opening handsets.</span>',
        '<span class="tok-kw">func</span> Hello(_ []uint16) (string, error) {',
        '    hello := []uint16{<span class="tok-num">4, 8, 6, 5, 6, 12, 6, 12</span>, <span class="tok-cmt">/* … */</span>}',
        "    heard := append([]uint16(nil), hello...)",
        '    <span class="tok-kw">if</span> !equalSymbols(heard, hello) {',
        '        <span class="tok-kw">return</span> <span class="tok-str">""</span>, errors.New(<span class="tok-str">"expectation failed"</span>)',
        "    }",
        '    <span class="tok-kw">return</span> decodeASCII(heard)',
        "}"
      ].join("\n"),
      rust: [
        '<span class="tok-cmt">// Code generated by faric from Fari source 1. DO NOT EDIT.</span>',
        '<span class="tok-cmt">// Links shared Go runtime archive (farirt) via checked C ABI.</span>',
        '<span class="tok-kw">mod</span> runtime; <span class="tok-cmt">// extern "C" farirt_*</span>',
        "",
        '<span class="tok-kw">fn</span> main() -&gt; runtime::Result&lt;()&gt; {',
        '    <span class="tok-kw">let mut</span> st = runtime::Stage::open(<span class="tok-str">"fari/source/1"</span>)?;',
        '    <span class="tok-kw">let</span> hello = st.say(<span class="tok-str">"a"</span>, <span class="tok-str">"Hello, world!"</span>)?;',
        '    <span class="tok-kw">let</span> heard = st.echo(<span class="tok-str">"b"</span>, &amp;hello, <span class="tok-kw">Some</span>(&amp;hello))?;',
        '    st.expect_eq(&amp;heard, &amp;hello, <span class="tok-num">4</span>)?;',
        '    st.serve(<span class="tok-str">"/"</span>, &amp;heard)?;',
        "    drop(hello); drop(heard);",
        "    st.finish()",
        "}"
      ].join("\n"),
      parity: [
        ["Turns & order", "2 frames (a, b)", "2 frames (a, b)"],
        ["Kinds", "say, echo", "say, echo"],
        ["Reply edges", "— , #1", "— , #1"],
        ["Payload", '"Hello, world!"', '"Hello, world!"'],
        ["HTTP route /", '"Hello, world!\\n"', '"Hello, world!\\n"'],
        ["Fresh graph root", "a84e… (ephemeral)", "c319… (normalized)"]
      ],
      outcomeOk: "<strong>Both targets agree.</strong> One loopback HTTP listener starts on <code>127.0.0.1:8080</code> serving the verified snapshot. GET/HEAD only; no request can reach the handsets or filesystem.",
      outcomeDiff: "<strong>Dual-run mismatch — refused.</strong> Go and Rust disagreed on payload/route. No HTTP listener starts, no memory commits, and <code>faric</code> exits non-zero."
    },
    snapshot: {
      name: "internal/swarm/state_dirty_projection.fari",
      meta: "fari 1 · embedded in Nectere",
      cmd: "faric go -package swarm -func DirtySnapshotChoice -route /snapshot",
      src: [
        '<span class="tok-kw">fari 1</span>',
        '<span class="tok-cmt"># Three notes: selective writer, opted in, replace all.</span>',
        '<span class="tok-cmt"># Each "yes" raises the note by one octave.</span>',
        '<span class="tok-kw">input</span> <span class="tok-num">&lt;08&gt;&lt;10&gt;&lt;05&gt;</span>',
        "",
        'request  = a <span class="tok-kind">&lt;say&gt;</span> <span class="tok-ref">$input</span>',
        'eligible = b <span class="tok-kind">&lt;echo&gt;</span><span class="tok-num">&lt;08&gt;&lt;10&gt;&lt;05&gt;</span> <span class="tok-ref">@request</span>',
        "",
        '<span class="tok-kw">if</span> request == eligible',
        '    choice = a <span class="tok-kind">&lt;refer&gt;</span> <span class="tok-str">"rows"</span> <span class="tok-ref">@eligible</span>',
        '    <span class="tok-kw">serve</span> /snapshot <span class="tok-ref">$choice</span>',
        '<span class="tok-kw">else</span>',
        '    choice = a <span class="tok-kind">&lt;refer&gt;</span> <span class="tok-str">"full"</span> <span class="tok-ref">@eligible</span>',
        '    <span class="tok-kw">serve</span> /snapshot <span class="tok-ref">$choice</span>',
        '<span class="tok-kw">end</span>'
      ].join("\n"),
      gopkg: [
        '<span class="tok-cmt">// Code generated by faric from Fari source 1. DO NOT EDIT.</span>',
        '<span class="tok-cmt">// source-sha256: verified by `make generate-fari` without faric.</span>',
        '<span class="tok-kw">package</span> swarm',
        "",
        '<span class="tok-cmt">// DirtySnapshotChoice evaluates the checked policy in-process.</span>',
        '<span class="tok-cmt">// Callers fall back to "full" on any error or other string.</span>',
        '<span class="tok-kw">func</span> DirtySnapshotChoice(in []uint16) (string, error) {',
        '    req := defaultOrInput(in, []uint16{<span class="tok-num">8, 10, 5</span>})',
        '    <span class="tok-kw">if</span> equalSymbols(req, []uint16{<span class="tok-num">8, 10, 5</span>}) {',
        '        <span class="tok-kw">return</span> <span class="tok-str">"rows"</span>, nil',
        "    }",
        '    <span class="tok-kw">return</span> <span class="tok-str">"full"</span>, nil',
        "}"
      ].join("\n"),
      rust: [
        '<span class="tok-cmt">// Both arms are statically checked against the wire grammar,</span>',
        '<span class="tok-cmt">// even branches the default input never visits.</span>',
        '<span class="tok-kw">if</span> request.payload() == eligible.payload() {',
        '    <span class="tok-kw">let</span> choice = st.refer(<span class="tok-str">"a"</span>, <span class="tok-str">"rows"</span>, &amp;eligible)?;',
        '    st.serve(<span class="tok-str">"/snapshot"</span>, &amp;choice)?;',
        '} <span class="tok-kw">else</span> {',
        '    <span class="tok-kw">let</span> choice = st.refer(<span class="tok-str">"a"</span>, <span class="tok-str">"full"</span>, &amp;eligible)?;',
        '    st.serve(<span class="tok-str">"/snapshot"</span>, &amp;choice)?;',
        "}"
      ].join("\n"),
      parity: [
        ["Input", "<08><10><05>", "<08><10><05>"],
        ["Branch line", "line 10 (then)", "line 10 (then)"],
        ["Frames", "say, echo, refer", "say, echo, refer"],
        ["Route /snapshot", '"rows\\n"', '"rows\\n"'],
        ["WAV digest", "sha256:6b21…", "sha256:6b21…"]
      ],
      outcomeOk: "<strong>Real pattern from Nectere.</strong> The checked-in Go file carries a source digest so <code>make generate-fari</code> stays verifiable even when <code>faric</code> is not installed.",
      outcomeDiff: "<strong>Dual-run mismatch — refused.</strong> Route output diverged between targets; Nectere’s persistence layer also fails closed to a full snapshot on any error."
    },
    tier: {
      name: "examples/fari2/task_tier.fari",
      meta: "fari 2 · match + set + phrases",
      cmd: "faric go -package routing -func ClassifyTier -route /tier examples/fari2/task_tier.fari",
      src: [
        '<span class="tok-kw">fari 2</span>',
        '<span class="tok-kw">input</span> name      <span class="tok-str">"task"</span>',
        '<span class="tok-kw">input</span> purpose   <span class="tok-str">""</span>',
        '<span class="tok-kw">input</span> paths     <span class="tok-num">0</span>',
        '<span class="tok-kw">input</span> read_only <span class="tok-num">&lt;00&gt;</span>',
        "",
        '<span class="tok-kw">set</span> critical_words <span class="tok-str">"auth crypto security billing"</span>',
        '<span class="tok-kw">set</span> lite_words     <span class="tok-str">"scout explore summarize lint"</span>',
        '<span class="tok-kw">phrases</span> risky      <span class="tok-str">"race condition, breaking change"</span>',
        "",
        'chosen = <span class="tok-kw">match</span> name | purpose | paths | read_only',
        '    <span class="tok-kw">in</span> critical_words | _              | _    | _    -&gt; <span class="tok-str">"critical"</span>',
        '    _                 | <span class="tok-kw">contains</span> risky | _    | _    -&gt; <span class="tok-str">"critical"</span>',
        '    _                 | _              | &gt;= <span class="tok-num">10</span>| _    -&gt; <span class="tok-str">"complex"</span>',
        '    <span class="tok-kw">in</span> lite_words     | _              | &lt;= <span class="tok-num">3</span> | <span class="tok-num">&lt;01&gt;</span> -&gt; <span class="tok-str">"trivial"</span>',
        '    _                 | _              | _    | _    -&gt; <span class="tok-str">"standard"</span>',
        '<span class="tok-kw">end</span>',
        "",
        'answer = a <span class="tok-kind">&lt;say&gt;</span> <span class="tok-ref">$chosen</span>',
        '<span class="tok-kw">serve</span> /tier <span class="tok-ref">$answer</span>'
      ].join("\n"),
      gopkg: [
        '<span class="tok-cmt">// Code generated by faric from Fari source 2. DO NOT EDIT.</span>',
        '<span class="tok-kw">package</span> routing',
        "",
        '<span class="tok-kw">type</span> ClassifyTierInput <span class="tok-kw">struct</span> {',
        "    Name     string",
        "    Purpose  string",
        "    Paths    uint64",
        "    ReadOnly []uint16",
        "}",
        "",
        '<span class="tok-cmt">// Exhaustive wildcard row is enforced by faric at compile time.</span>',
        '<span class="tok-kw">func</span> ClassifyTier(in ClassifyTierInput) (string, error) {',
        '    <span class="tok-cmt">// deterministic stdlib-only word/phrase table lookup…</span>',
        '    <span class="tok-kw">return</span> <span class="tok-str">"standard"</span>, nil',
        "}"
      ].join("\n"),
      outcomeOk: "<strong>Go decision.</strong> The first matching row wins. Use <code>-target go</code> for native execution. Rust and dual execution are unavailable for this program."
    },
    ladder: {
      name: "examples/fari2/ladder.fari",
      meta: "fari 2 · bounded refrain + recourse",
      cmd: "faric go -package routing -func Pick examples/fari2/ladder.fari",
      src: [
        '<span class="tok-kw">fari 2</span>',
        '<span class="tok-kw">input</span> ladder <span class="tok-str">"broken-a degraded-b tier-b tier-c"</span>',
        '<span class="tok-kw">input</span> mode   <span class="tok-str">"auto"</span>',
        "",
        '<span class="tok-kw">set</span> unavailable <span class="tok-str">"broken-a degraded-b"</span>',
        '<span class="tok-kw">set</span> allowed     <span class="tok-str">"tier-a tier-b tier-c"</span>',
        "",
        '<span class="tok-kw">refrain</span> pick_first(candidates) <span class="tok-kw">depth</span> <span class="tok-num">16</span>',
        '    head = <span class="tok-kw">first of</span> candidates',
        '    <span class="tok-kw">if empty</span> head',
        '        <span class="tok-kw">return</span> <span class="tok-str">""</span>',
        '    <span class="tok-kw">end</span>',
        '    <span class="tok-kw">if</span> head <span class="tok-kw">in</span> allowed <span class="tok-kw">and not</span> head <span class="tok-kw">in</span> unavailable',
        '        <span class="tok-kw">return</span> head',
        '    <span class="tok-kw">end</span>',
        '    <span class="tok-kw">return</span> pick_first(<span class="tok-kw">after</span> candidates)',
        '<span class="tok-kw">end</span>',
        "",
        "chosen = pick_first(ladder)",
        '<span class="tok-kw">recourse</span> chosen, <span class="tok-str">"human-review"</span>',
        '<span class="tok-kw">grant</span> chosen <span class="tok-kw">because</span> <span class="tok-str">"first eligible candidate"</span>'
      ].join("\n"),
      gopkg: [
        '<span class="tok-kw">type</span> PickResult <span class="tok-kw">struct</span> {',
        "    Last     []uint16",
        "    Routes   map[string]string",
        "    Ruling   string",
        "    Value    string",
        "    Reason   string",
        "    Recourse []string",
        "}",
        "",
        '<span class="tok-cmt">// In a calling package</span>',
        "in := routing.DefaultPickInput()",
        "result, err := routing.Pick(in)"
      ].join("\n"),
      outcomeOk: "<strong>Go decision.</strong> The depth cap bounds recursion. Use <code>-target go</code> for native execution. Rust and dual execution are unavailable for this program."
    },
    migrate: {
      name: "migrate.fari (example)",
      meta: "fari 1 · supervised actors + handoff",
      cmd: "faric run migrate.fari -mailbox ./state -peer node_b=/opt/bin/worker",
      src: [
        '<span class="tok-kw">fari 1</span>',
        '<span class="tok-kw">supervisor</span> root <span class="tok-kw">restarts</span> <span class="tok-num">1</span>',
        '<span class="tok-kw">supervisor</span> workers <span class="tok-kw">under</span> root <span class="tok-kw">restarts</span> <span class="tok-num">2</span>',
        '<span class="tok-kw">spawn</span> caller_a <span class="tok-kw">under</span> root',
        '<span class="tok-kw">spawn</span> caller_b <span class="tok-kw">under</span> root',
        '<span class="tok-kw">spawn</span> relay <span class="tok-kw">as</span> listener <span class="tok-kw">under</span> workers',
        "",
        '<span class="tok-kw">when</span> listener receives <span class="tok-kind">&lt;say&gt;</span> as cue',
        '    <span class="tok-kw">reply</span> <span class="tok-kind">&lt;echo&gt;</span> <span class="tok-ref">$cue</span>',
        '<span class="tok-kw">end</span>',
        '<span class="tok-kw">when</span> caller_b receives <span class="tok-kind">&lt;say&gt;</span> as note',
        '    <span class="tok-kw">reply</span> <span class="tok-kind">&lt;echo&gt;</span> <span class="tok-ref">$note</span>',
        '<span class="tok-kw">end</span>',
        "",
        '<span class="tok-kw">pause</span> relay',
        'east  = <span class="tok-kw">send</span> caller_a <span class="tok-kw">to</span> relay <span class="tok-kind">&lt;say&gt;</span> <span class="tok-str">"dawn"</span>',
        'west  = <span class="tok-kw">send</span> caller_b <span class="tok-kw">to</span> relay <span class="tok-kind">&lt;say&gt;</span> <span class="tok-str">"dusk"</span>',
        'aside = <span class="tok-kw">send</span> caller_a <span class="tok-kw">to</span> caller_b <span class="tok-kind">&lt;say&gt;</span> <span class="tok-str">"still here"</span>',
        '<span class="tok-kw">await</span> aside',
        '<span class="tok-kw">migrate</span> relay <span class="tok-kw">to</span> node_b',
        '<span class="tok-kw">await</span> west',
        '<span class="tok-kw">await</span> east'
      ].join("\n"),
      gopkg: [
        '<span class="tok-cmt">// Actor and memory programs compile to native executables,</span>',
        '<span class="tok-cmt">// not stateless -package functions.</span>',
        '<span class="tok-cmt">//</span>',
        '<span class="tok-cmt">// Cooperative one-way migration sequence:</span>',
        '<span class="tok-cmt">// 1. Pause at clean turn boundary; new sends queue in FIFO.</span>',
        '<span class="tok-cmt">// 2. Persist retirement record on origin (blocks reactivation).</span>',
        '<span class="tok-cmt">// 3. Send signed checkpoint over Comlink-over-SSH stdio.</span>',
        '<span class="tok-cmt">// 4. Destination commits under exclusive lease &amp; acks digest.</span>',
        '<span class="tok-cmt">// 5. Reconnect sends signed locator only; redeliver tickets.</span>'
      ].join("\n"),
      rust: [
        '<span class="tok-cmt">// Handlers decide how to reply but cannot await another</span>',
        '<span class="tok-cmt">// mailbox—eliminating handler-induced deadlocks statically.</span>',
        'st.pause(<span class="tok-str">"relay"</span>)?;',
        '<span class="tok-kw">let</span> east  = st.send(<span class="tok-str">"caller_a"</span>, <span class="tok-str">"relay"</span>, <span class="tok-str">"dawn"</span>)?;',
        '<span class="tok-kw">let</span> west  = st.send(<span class="tok-str">"caller_b"</span>, <span class="tok-str">"relay"</span>, <span class="tok-str">"dusk"</span>)?;',
        '<span class="tok-kw">let</span> aside = st.send(<span class="tok-str">"caller_a"</span>, <span class="tok-str">"caller_b"</span>, <span class="tok-str">"still here"</span>)?;',
        "st.await_ticket(aside)?;",
        'st.migrate(<span class="tok-str">"relay"</span>, <span class="tok-str">"node_b"</span>)?;',
        "st.await_ticket(west)?;",
        "st.await_ticket(east)?;"
      ].join("\n"),
      parity: [
        ["Origin state", "retired (locked)", "retired (locked)"],
        ["FIFO order", "east then west", "east then west"],
        ["Await order", "aside, west, east", "aside, west, east"],
        ["Keys moved", "none (fresh)", "none (fresh)"]
      ],
      outcomeOk: "<strong>Signing keys never leave the origin.</strong> The program names the destination label; the operator supplies the SSH alias and binary path via <code>-peer</code>. No listening TCP port or forwarded SSH agent.",
      outcomeDiff: "<strong>Dual-run mismatch — refused.</strong> Await-order trace or ticket digest differed between targets."
    }
  };

  const state = {
    route: "dialogue",
    sc: "repair",
    step: 5,
    prog: "server",
    out: "parity",
    mismatch: false,
    ch: 0
  };

  function makeEnvelope(st) {
    if (st.envelope) return JSON.stringify(st.envelope);
    const obj = { from: st.from, tokens: st.tokens, kind: st.kind };
    if (st.replyTo) obj.reply_to = st.replyTo.replace("…", "0000");
    obj.salt = (st.root + "9a4c1e82").slice(0, 16);
    obj.seq = st.seq;
    obj.sig = "ed25519:" + st.root + "f0";
    return JSON.stringify(obj);
  }

  function renderWires(st) {
    const svg = $("#wires");
    const isA = st.from === "a";
    const isWarn = st.status[0] === "warn" || st.kind === "cancel";
    const color = isWarn ? "var(--warn)" : (isA ? "var(--accent)" : "var(--voice-b)");
    const leftX = 12, midX = 340, rightX = 668, y = 60;
    const offsets = [-18, -10, -4, 0, 4, 10, 18];
    let paths = "";
    offsets.forEach(dy => {
      const op = dy === 0 ? 0.9 : (Math.abs(dy) <= 4 ? 0.36 : 0.16);
      const sw = dy === 0 ? 1.8 : 1;
      const dash = st.kind === "cancel" ? 'stroke-dasharray="5 5"' : "";
      paths += `<path d="M ${leftX} ${y} C 120 ${y + dy}, 220 ${y - dy}, ${midX} ${y}" fill="none" stroke="${color}" stroke-width="${sw}" opacity="${op}" ${dash}/>`;
      paths += `<path d="M ${midX} ${y} C 460 ${y + dy}, 560 ${y - dy}, ${rightX} ${y}" fill="none" stroke="${color}" stroke-width="${sw}" opacity="${op}" ${dash}/>`;
    });
    if (st.kind !== "cancel") {
      const dir = isA ? 1 : -1;
      const ax1 = isA ? 186 : 166;
      const ax2 = isA ? 514 : 494;
      paths += `<path d="M ${ax1 - 7 * dir} ${y - 6} L ${ax1} ${y} L ${ax1 - 7 * dir} ${y + 6}" fill="none" stroke="${color}" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/>`;
      paths += `<path d="M ${ax2 - 7 * dir} ${y - 6} L ${ax2} ${y} L ${ax2 - 7 * dir} ${y + 6}" fill="none" stroke="${color}" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/>`;
    }
    svg.innerHTML = paths;
  }

  function renderDialogue() {
    const sc = SCENARIOS[state.sc];
    if (state.step < 0 || state.step >= sc.steps.length) state.step = 0;
    const st = sc.steps[state.step];

    $("#dialogue-title").textContent = st.request ? "Milliseconds or seconds?" : "Speak in frames agents can verify.";
    $("#dialogue-intro").hidden = !!st.request;
    $("#nectere-intro").hidden = !st.request;
    $("#nectere-call").hidden = !st.request;
    $("#dialogue-compiler").hidden = !!st.request;
    $("#nectere-exchange").hidden = !st.request;
    if (st.request) {
      $("#nectere-speaker").textContent = `nex_fari · ${st.from === "a" ? "coordinator" : "worker"}`;
      $("#nectere-args").textContent = JSON.stringify(st.request);
      const first = st.tokens[0];
      const hex = (first & 255).toString(16).toUpperCase().padStart(2, "0");
      $("#nectere-byte").textContent = `Nectere adds 0xFD00 to each UTF-8 byte. “${st.text[0]}” becomes 0xFD${hex} (${first}).`;
    }
    $("#sc-protocol").textContent = sc.protocol;
    $("#sc-title").textContent = sc.title;
    $("#sc-file").textContent = sc.file;
    $$("#sc-seg button").forEach(b => b.setAttribute("aria-pressed", String(b.dataset.sc === state.sc)));

    $("#left-name").textContent = sc.left[0];
    $("#left-sub").textContent = sc.left[1];
    $("#right-name").textContent = sc.right[0];
    $("#right-sub").textContent = sc.right[1];
    $("#mid-sub").textContent = `${st.request ? "F" : "seq "}${st.seq} · root ${st.root}`;

    const pill = $("#mid-pill");
    pill.className = "packet-pill" + (st.from === "b" ? " is-b" : "") + (st.status[0] === "warn" ? " is-warn" : "");
    pill.innerHTML = `<span class="k-tag">&lt;${st.kind}&gt;</span> <span>${st.from} → ${st.to}${st.refLabel ? " " + st.refLabel : ""}</span>`;
    if (st.request) pill.lastElementChild.textContent = `“${st.text}”`;

    $("#orb-left").classList.toggle("is-active", st.from === "a");
    $("#orb-right").classList.toggle("is-active", st.from === "b");
    $("#orb-mid").classList.toggle("is-warn", st.status[0] === "warn");

    const pn = $("#panel-nodes");
    if (sc.panel && st.votes) {
      pn.hidden = false;
      pn.innerHTML = st.votes.map(v => {
        const cls = v.includes("yes") ? "is-yes" : (v.includes("no") ? "is-no" : (v.includes("abs") ? "is-abs" : ""));
        return `<span class="mini-node ${cls}">${v}</span>`;
      }).join("");
    } else {
      pn.hidden = true;
    }

    renderWires(st);

    const g = $("#glyphs");
    let ghtml = `<span class="g-kind${st.from === "b" ? " is-b" : ""}">&lt;${st.kind}&gt;</span>`;
    if (st.request) {
      // These recorded phrases are ASCII. Keep each byte above its wire ID.
      st.tokens.forEach((tok, idx) => {
        const byte = tok & 255;
        const char = byte === 32 ? "␣" : `&#${byte};`;
        const hex = tok.toString(16).toUpperCase();
        ghtml += `<span class="g-tok g-byte" data-tidx="${idx}" title="0x${hex} · ${tok}">${char}<small>${tok}</small></span>`;
      });
    } else if (st.textPreview) {
      ghtml += `<span class="g-tok">${st.textPreview}</span>`;
    } else if (st.tokens.length === 0) {
      ghtml += `<span class="g-ref">empty payload</span>`;
    } else {
      st.tokens.forEach((tok, idx) => {
        const s = String(tok).padStart(2, "0");
        ghtml += `<span class="g-tok" data-tidx="${idx}" title="${symToName(tok)}">&lt;${s}&gt;</span>`;
      });
    }
    if (st.refLabel) ghtml += `<span class="g-ref">${st.refLabel}</span>`;
    g.innerHTML = ghtml;

    $("#score-caption").textContent = st.tokens.length === 0
      ? "Empty payload"
      : st.request ? `${st.tokens.length} tokens · stereo`
      : st.kind === "part" ? "Provisional pitches"
      : `${sc.pitches || 16} pitches · ${st.from === "a" ? "left mallet" : "right reed"}`;

    $("#trail").innerHTML = sc.steps.map((s, i) =>
      `<button type="button" class="step" data-step="${i}" aria-pressed="${i === state.step}"><i>0${i + 1}</i><span>${s.short}</span></button>`
    ).join("");
    $$("#trail button").forEach(b => b.addEventListener("click", () => {
      stopAudio();
      state.step = Number(b.dataset.step);
      renderDialogue();
      renderInspector();
      syncHash();
    }));

    $("#outcome-text").innerHTML = st.outcome;
    $("#inspect-link").setAttribute("href", `#inspector/${state.sc}/${state.step + 1}`);
  }

  let canonicalEnv = "";
  async function renderInspector() {
    const sc = SCENARIOS[state.sc];
    const st = sc.steps[state.step];
    $("#ins-sc-label").textContent = `${sc.title} · ${sc.steps.length} turns`;
    $("#ins-proto-label").textContent = `Protocol / ${sc.protocol}`;
    $("#ins-counter").textContent = `FRAME 0${state.step + 1} / 0${sc.steps.length}`;

    $("#ins-timeline").innerHTML = sc.steps.map((s, i) =>
      `<button type="button" class="tl-item" data-istep="${i}" aria-current="${i === state.step}">
        <span class="tl-dot"></span>
        <span>${s.short}<small>&lt;${s.kind}&gt; · ${s.from} → ${s.to}</small></span>
      </button>`
    ).join("");
    $$("#ins-timeline button").forEach(b => b.addEventListener("click", () => {
      state.step = Number(b.dataset.istep);
      renderInspector();
      renderDialogue();
      syncHash();
    }));

    const pill = $("#ins-status");
    const kindCls = st.status[0] === "warn" ? " is-warn" : (st.status[0] === "muted" ? " is-muted" : "");
    const ic = st.status[0] === "warn" ? "#g-warn" : (st.status[0] === "muted" ? "#g-cancelled" : "#g-ok");
    pill.className = "pill" + kindCls;
    pill.innerHTML = `<svg class="glyph-ic" aria-hidden="true"><use href="${ic}"/></svg> ${st.status[1]}`;

    $("#ins-title").textContent = st.title;
    $("#ins-desc").textContent = st.request ? `“${st.text}” ${st.desc}` : st.desc;
    $("#ins-dl").innerHTML = `
      <dt>Kind</dt><dd>&lt;${st.kind}&gt;</dd>
      <dt>Sender</dt><dd>${st.request ? (st.from === "a" ? sc.left[0] : sc.right[0]) + " · " : ""}${st.from} (scope: nex.Hash([protocol, "${st.from}"]))</dd>
      ${st.request ? `<dt>Frame F${st.seq}</dt><dd>${st.id}</dd><dt>Text tokens</dt><dd>${st.tokens.length} UTF-8 bytes · 0xFD00 + byte</dd>` : ""}
      <dt>Explicit reply</dt><dd>${st.replyTo ? st.replyTo + " (" + st.refLabel + ")" : "none"}</dd>
      <dt>Causal parents</dt><dd>${st.parents}</dd>
      <dt>Grammar rule</dt><dd>${st.rule}</dd>
      <dt>Graph root</dt><dd>${st.root}…</dd>
    `;

    canonicalEnv = makeEnvelope(st);
    const snapshot = canonicalEnv;
    $("#ins-env").value = canonicalEnv;
    $("#ins-env").rows = st.request ? 6 : 3;
    const bytes = new TextEncoder().encode(canonicalEnv).length;
    const digest = await sha256Hex(canonicalEnv);
    if (snapshot !== canonicalEnv) return;
    $("#ins-hash").innerHTML = digest
      ? `SHA-256 · ${bytes} bytes (demo fixture) <code>${digest}</code>`
      : `Byte length · ${bytes} bytes (SHA-256 requires HTTPS or localhost)`;

    const msg = $("#ins-check-msg");
    msg.textContent = "";
    msg.className = "check-status";

    const nextIdx = (state.step + 1) % sc.steps.length;
    $("#ins-back-link").setAttribute("href", `#dialogue/${state.sc}/${state.step + 1}`);
    const nextLink = $("#ins-next-link");
    nextLink.setAttribute("href", `#inspector/${state.sc}/${nextIdx + 1}`);
    nextLink.textContent = nextIdx === 0 ? "Back to frame 01 →" : `Next: ${sc.steps[nextIdx].short} →`;
  }

  function renderCompiler() {
    const p = PROGRAMS[state.prog] || PROGRAMS.server;
    $("#fc-cmd").textContent = p.cmd;
    $("#fc-src-name").textContent = p.name;
    $("#fc-src-meta").textContent = p.meta;
    $("#fc-src-code").innerHTML = p.src;
    $$("#fc-prog-seg button").forEach(b => b.setAttribute("aria-pressed", String(b.dataset.prog === state.prog)));
    const output = p[state.out] ? state.out : "gopkg";
    $$("#fc-out-seg button").forEach(b => {
      b.hidden = !p[b.dataset.out];
      b.setAttribute("aria-pressed", String(b.dataset.out === output));
    });

    const area = $("#fc-out-area");
    const mBtn = $("#fc-mismatch-btn");
    if (output === "parity") {
      mBtn.hidden = false;
      mBtn.textContent = state.mismatch ? "Restore match" : "Simulate mismatch";
      const diffIdx = Math.min(3, p.parity.length - 1);
      const rows = p.parity.map(([lbl, g, r], idx) => {
        const diff = state.mismatch && idx === diffIdx;
        const rVal = diff ? '"<diverged>"' : r;
        const stTxt = diff ? "DIFF ✕" : "MATCH ✓";
        return `<div class="parity-row${diff ? " is-diff" : ""}">
          <span class="p-lbl">${lbl}</span>
          <span>Go: ${g}</span>
          <span>Rust: ${rVal}</span>
          <span class="p-st">${stTxt}</span>
        </div>`;
      }).join("");
      const verdict = state.mismatch
        ? '<div class="parity-verdict is-diff">exit 1 · dual-run divergence · output withheld · no writes committed</div>'
        : '<div class="parity-verdict">exit 0 · Go ≡ Rust · ready to publish single result</div>';
      area.innerHTML = `<div class="parity">${rows}${verdict}</div>`;
      $("#fc-outcome-text").innerHTML = state.mismatch ? p.outcomeDiff : p.outcomeOk;
    } else {
      mBtn.hidden = true;
      area.innerHTML = `<pre class="code-pre">${p[output]}</pre>`;
      $("#fc-outcome-text").innerHTML = p.outcomeOk;
    }
  }

  function renderEngraving() {
    const svg = $("#engraving");
    if (!svg) return;
    let g1 = "", g2 = "";
    for (let i = 0; i < 20; i++) {
      const r = 128 - i * 4.9;
      const dx = i * 2.1;
      const op = (0.16 + (i === 0 || i === 19 ? 0.55 : (i % 4 === 0 ? 0.24 : 0.08))).toFixed(2);
      const sw = i === 0 ? 1.4 : 0.9;
      g1 += `<circle cx="${182 + dx}" cy="155" r="${r.toFixed(1)}" opacity="${op}" stroke-width="${sw}"/>`;
      g2 += `<circle cx="${330 - dx}" cy="155" r="${r.toFixed(1)}" opacity="${op}" stroke-width="${sw}"/>`;
    }
    svg.innerHTML = `<g style="color:var(--accent);">${g1}</g><g style="color:var(--voice-b);opacity:.85;">${g2}</g>`;
  }

  function renderGuide() {
    $("#folio-label").textContent = `Step 0${state.ch + 1} of 03`;
    $$("#chapters button").forEach(b => b.setAttribute("aria-pressed", String(Number(b.dataset.ch) === state.ch)));
    $$(".ch-body article").forEach(a => { a.hidden = Number(a.dataset.chapter) !== state.ch; });
  }

  function syncHash() {
    let target = `#${state.route}`;
    if (state.route === "dialogue" || state.route === "inspector") {
      target = `#${state.route}/${state.sc}/${state.step + 1}`;
    } else if (state.route === "faric" && state.prog !== "server") {
      target = `#faric/${state.prog}`;
    } else if (state.route === "guide" && state.ch > 0) {
      target = `#guide/0${state.ch + 1}`;
    }
    if (location.hash !== target) {
      history.replaceState(null, "", target);
    }
  }

  function showRoute(route, moveFocus) {
    stopAudio();
    if (!ROUTES.includes(route)) route = "dialogue";
    state.route = route;
    document.body.dataset.page = route;
    ROUTES.forEach(id => {
      const el = $("#" + id);
      if (el) el.hidden = id !== route;
    });
    $$("[data-nav]").forEach(a => {
      if (a.dataset.nav === route) a.setAttribute("aria-current", "page");
      else a.removeAttribute("aria-current");
    });
    if (moveFocus) {
      window.scrollTo({ top: 0, behavior: "instant" });
      const h1 = $(`#${route} h1`);
      if (h1) h1.focus({ preventScroll: true });
    }
  }

  function focusMain() {
    const main = $("#main");
    main.focus({ preventScroll: true });
    main.scrollIntoView({ block: "start" });
  }

  $(".skip").addEventListener("click", e => {
    e.preventDefault();
    focusMain();
  });

  function applyHash(moveFocus) {
    const raw = (location.hash || "").replace(/^#/, "");
    if (raw === "main") {
      showRoute(state.route, false);
      focusMain();
      return;
    }
    if (!raw) {
      showRoute("dialogue", moveFocus);
      renderDialogue();
      renderInspector();
      return;
    }
    const parts = raw.split("/").filter(Boolean);
    const route = ROUTES.includes(parts[0]) ? parts[0] : "dialogue";
    if ((route === "dialogue" || route === "inspector") && parts[1] && SCENARIOS[parts[1]]) {
      state.sc = parts[1];
      const n = parseInt(parts[2], 10);
      if (!Number.isNaN(n) && n >= 1 && n <= SCENARIOS[state.sc].steps.length) {
        state.step = n - 1;
      } else {
        state.step = SCENARIOS[state.sc].defaultStep;
      }
      renderDialogue();
      renderInspector();
    } else if (route === "faric" && parts[1] && PROGRAMS[parts[1]]) {
      state.prog = parts[1];
      state.mismatch = false;
      renderCompiler();
    } else if (route === "guide" && parts[1]) {
      const n = parseInt(parts[1], 10);
      if (!Number.isNaN(n) && n >= 1 && n <= 3) {
        state.ch = n - 1;
        renderGuide();
      }
    }
    showRoute(route, moveFocus);
  }

  // Copy setup brief with clipboard fallback to inline textarea
  async function copyBrief(e) {
    e.preventDefault();
    const ta = $("#agent-instructions");
    const text = ta ? ta.value : "";
    if (!text) {
      window.location.href = "/agents.md";
      return;
    }
    try {
      await navigator.clipboard.writeText(text);
      notify("Setup brief copied — paste into your agent.");
    } catch {
      ta.hidden = false;
      ta.focus();
      ta.select();
      notify("Clipboard unavailable — copy the setup brief below.");
    }
  }

  $$("[data-brief]").forEach(el => el.addEventListener("click", copyBrief));
  $$("[data-copy-cmd]").forEach(btn => btn.addEventListener("click", async () => {
    const code = btn.parentElement.querySelector("code");
    if (!code) return;
    try {
      await navigator.clipboard.writeText(code.textContent);
      notify("Copied to clipboard.");
    } catch {
      notify("Select the command to copy.");
    }
  }));

  $$("#sc-seg button").forEach(b => b.addEventListener("click", () => {
    stopAudio();
    state.sc = b.dataset.sc;
    state.step = SCENARIOS[state.sc].defaultStep;
    renderDialogue();
    renderInspector();
    syncHash();
  }));

  $("#ins-verify-btn").addEventListener("click", async () => {
    const val = $("#ins-env").value;
    const msg = $("#ins-check-msg");
    if (val === canonicalEnv) {
      msg.textContent = "Exact byte match with the example.";
      msg.className = "check-status ok";
      return;
    }
    let parsed;
    try {
      parsed = JSON.parse(val);
    } catch {
      msg.textContent = "Invalid JSON. Check quotes and punctuation.";
      msg.className = "check-status bad";
      return;
    }
    const remarshaled = JSON.stringify(parsed);
    const snapshot = canonicalEnv;
    const h = await sha256Hex(val);
    if (snapshot !== canonicalEnv || val !== $("#ins-env").value) return;
    const suffix = h ? ` (SHA-256 ${h.slice(0, 12)}…)` : "";
    if (remarshaled !== val) {
      msg.textContent = `Different JSON spelling${suffix}. Check whitespace and escaping.`;
      msg.className = "check-status bad";
    } else {
      msg.textContent = `The content or key order changed${suffix}.`;
      msg.className = "check-status bad";
    }
  });

  $("#ins-reset-btn").addEventListener("click", () => {
    $("#ins-env").value = canonicalEnv;
    const msg = $("#ins-check-msg");
    msg.textContent = "Original example restored.";
    msg.className = "check-status";
  });

  $("#play-step-btn").addEventListener("click", () => {
    if ($("#play-step-btn span").textContent === "Stop") { stopAudio(); return; }
    stopAudio();
    if (!ensureAudio()) return;
    const st = SCENARIOS[state.sc].steps[state.step];
    if (st.tokens.length === 0) {
      notify("This frame has no payload symbols to preview.");
      return;
    }
    $("#play-step-btn span").textContent = "Stop";
    const now = audioCtx.currentTime + 0.04;
    st.tokens.forEach((sym, i) => {
      playToken(sym, st, now + i * BEAT_MS / 1000);
      playTimers.push(setTimeout(() => {
        $$(".g-tok.is-playing").forEach(el => el.classList.remove("is-playing"));
        const el = $(`.g-tok[data-tidx="${i}"]`);
        if (el) el.classList.add("is-playing");
      }, 40 + i * BEAT_MS));
    });
    playTimers.push(setTimeout(stopAudio, st.tokens.length * BEAT_MS + 260));
  });

  $("#play-all-btn").addEventListener("click", () => {
    if ($("#play-all-btn span").textContent === "Stop") { stopAudio(); return; }
    stopAudio();
    if (!ensureAudio()) return;
    const sc = SCENARIOS[state.sc];
    $("#play-all-btn span").textContent = "Stop";
    let offsetMs = 0;
    const base = audioCtx.currentTime + 0.05;
    sc.steps.forEach((st, sIdx) => {
      playTimers.push(setTimeout(() => {
        state.step = sIdx;
        renderDialogue();
        renderInspector();
        syncHash();
        $("#play-all-btn span").textContent = "Stop";
      }, offsetMs));
      const playToks = (st.kind === "cancel" || st.kind === "part") ? [] : st.tokens;
      if (playToks.length === 0) {
        offsetMs += 520;
      } else {
        playToks.forEach((sym, tIdx) => {
          playToken(sym, st, base + (offsetMs + tIdx * BEAT_MS) / 1000);
          playTimers.push(setTimeout(() => {
            $$(".g-tok.is-playing").forEach(el => el.classList.remove("is-playing"));
            const el = $(`.g-tok[data-tidx="${tIdx}"]`);
            if (el) el.classList.add("is-playing");
          }, 50 + offsetMs + tIdx * BEAT_MS));
        });
        offsetMs += (playToks.length + 1) * BEAT_MS;
      }
    });
    playTimers.push(setTimeout(stopAudio, offsetMs + 150));
  });

  $$("#fc-prog-seg button").forEach(b => b.addEventListener("click", () => {
    state.prog = b.dataset.prog;
    state.mismatch = false;
    renderCompiler();
    syncHash();
  }));
  $$("#fc-out-seg button").forEach(b => b.addEventListener("click", () => {
    state.out = b.dataset.out;
    renderCompiler();
  }));
  $("#fc-mismatch-btn").addEventListener("click", () => {
    state.mismatch = !state.mismatch;
    renderCompiler();
  });

  $$("#chapters button").forEach(b => b.addEventListener("click", () => {
    state.ch = Number(b.dataset.ch);
    renderGuide();
    syncHash();
  }));
  $$("[data-ch-jump]").forEach(a => a.addEventListener("click", e => {
    e.preventDefault();
    state.ch = Number(a.dataset.chJump);
    renderGuide();
    syncHash();
  }));

  // Optional theme override in footer (defaults to OS prefers-color-scheme)
  const themeBtn = $("#theme-toggle");
  const THEME_ORDER = ["auto", "dark", "light"];
  function applyTheme(mode) {
    if (mode === "auto") {
      document.documentElement.removeAttribute("data-theme");
    } else {
      document.documentElement.setAttribute("data-theme", mode);
    }
    if (themeBtn) themeBtn.textContent = `Theme: ${mode}`;
  }
  let savedTheme = "auto";
  try { savedTheme = localStorage.getItem("fari-theme") || "auto"; } catch { savedTheme = "auto"; }
  if (!THEME_ORDER.includes(savedTheme)) savedTheme = "auto";
  applyTheme(savedTheme);
  if (themeBtn) {
    themeBtn.addEventListener("click", () => {
      const cur = document.documentElement.getAttribute("data-theme") || "auto";
      const next = THEME_ORDER[(THEME_ORDER.indexOf(cur) + 1) % THEME_ORDER.length];
      applyTheme(next);
      try { localStorage.setItem("fari-theme", next); } catch { /* ignore */ }
    });
  }

  window.addEventListener("hashchange", () => applyHash(true));

  renderDialogue();
  renderInspector();
  renderCompiler();
  renderEngraving();
  renderGuide();
  applyHash(false);
})();
