/* Checks Fari conversations in the browser. A port of the frame grammar in
   wire/grammar and of the signed envelope in wire/stream, both at v5.0.0.
   It opens no connection and stores nothing. verify_test.cjs replays recorded calls. */
(function (root) {
  "use strict";
  var LIMITS = {
    "fari/stream/v0": { frame: 256, stream: 4096, envelope: 2048 },
    "fari/stream/v1": { frame: 4096, stream: 65536, envelope: 32768 }
  };
  var KINDS = ["say", "part", "end", "cancel", "which", "clarify", "echo", "refer", "teach"];

  /* One side's memory of a conversation: who said what, and whose stream is open. */
  function Checker(protocol) {
    this.lim = LIMITS[protocol || "fari/stream/v0"];
    this.seen = new Map();
    this.open = new Map();
  }

  /* Returns "" when the frame is allowed, or the reason Go gives for refusing it. */
  Checker.prototype.check = function (from, kind, count, replyTo) {
    if ((from !== "a" && from !== "b") || count > this.lim.frame) return "invalid frame";
    if (replyTo && !/^[0-9a-f]{64}$/.test(replyTo)) return "invalid frame";
    var ref = replyTo ? this.seen.get(replyTo) : null;
    if (replyTo && !ref) return "unknown reference in this circuit";
    var part = this.open.get(from);
    if (kind === "part" || kind === "end" || kind === "cancel") {
      if (!part && kind !== "part") return "no pending stream for this sender";
      if (part && replyTo !== part.tail) return "expected the latest part from this sender";
      if ((part ? part.size : 0) + count > this.lim.stream) return "stream exceeds " + this.lim.stream + " tokens";
      if (kind === "cancel" && count > 0) return "cancel carries no tokens";
      if (kind === "part" && count === 0) return "empty part";
      if (part) return "";
    }
    if (ref && (ref.kind === "part" || ref.kind === "cancel")) return "cannot cite unfinished or cancelled speech";
    switch (kind) {
      case "say": case "teach": case "part":
        return count === 0 ? "empty utterance" : "";
      case "refer": case "echo":
        return ref ? "" : "missing reference";
      case "which":
        return !ref || ref.from === from || ref.kind === "which" ? "which must cite a peer utterance" : "";
      case "clarify":
        return !ref || ref.kind !== "which" || ref.from === from || ref.answered || count === 0
          ? "clarify must answer a pending peer question with tokens" : "";
      default:
        return "unknown Fari frame kind";
    }
  };

  Checker.prototype.accept = function (from, kind, count, replyTo, id) {
    var no = this.check(from, kind, count, replyTo);
    if (no) return no;
    this.seen.set(id, { from: from, kind: kind, answered: false });
    if (kind === "part") {
      var before = this.open.get(from);
      this.open.set(from, { tail: id, size: (before ? before.size : 0) + count });
    } else if (kind === "end" || kind === "cancel") {
      this.open.delete(from);
    } else if (kind === "clarify") {
      this.seen.get(replyTo).answered = true;
    }
    return "";
  };

  Checker.prototype.finish = function () {
    return this.open.size ? "unfinished stream requires end or cancel" : "";
  };

  /* ---- signed envelopes ---- */
  var utf8 = new TextEncoder();
  function hex(buffer) {
    return Array.from(new Uint8Array(buffer), function (b) { return b.toString(16).padStart(2, "0"); }).join("");
  }
  function bytes(base64) {
    return Uint8Array.from(root.atob(base64), function (c) { return c.charCodeAt(0); });
  }
  async function sha256(text) {
    return hex(await root.crypto.subtle.digest("SHA-256", utf8.encode(text)));
  }
  /* The same digest as nex.Hash: SHA-256 of the compact JSON. */
  function hash(value) { return sha256(JSON.stringify(value)); }

  /* The exact spelling Go writes: fixed key order, no spaces, empty reply_to left out. */
  function spell(e) {
    var out = { from: e.from, tokens: e.tokens, kind: e.kind };
    if (e.reply_to) out.reply_to = e.reply_to;
    out.salt = e.salt;
    if ("seq" in e) { out.seq = e.seq; out.sig = e.sig; }
    return out;
  }
  function parse(text, lim) {
    if (utf8.encode(text).length > lim.envelope) throw Error("fari: invalid envelope");
    var e;
    try { e = JSON.parse(text); } catch (err) { throw Error("fari: invalid envelope"); }
    var whole = function (v, max) { return Number.isInteger(v) && v >= 0 && v <= max; };
    if (!e || typeof e !== "object" || typeof e.from !== "string" || typeof e.kind !== "string" ||
        typeof e.salt !== "string" || typeof e.sig !== "string" || !Array.isArray(e.tokens) ||
        !e.tokens.every(function (t) { return whole(t, 65535); }) || !whole(e.seq, 2147483647))
      throw Error("fari: invalid envelope");
    if (e.tokens.length > lim.frame) throw Error("fari: frame exceeds " + lim.frame + " tokens");
    if (JSON.stringify(spell(e)) !== text) throw Error("fari: noncanonical envelope");
    return e;
  }

  /* A replica of one call. capture: { protocol, call, bundle, authors: [a, b] }. */
  async function replica(capture) {
    var ids = {}, seats = ["a", "b"];
    for (var i = 0; i < 2; i++)
      ids[seats[i]] = await sha256("nex/message/v1/identity\u0000" +
        JSON.stringify({ signing_key: capture.authors[i].signing_key, encryption_key: capture.authors[i].encryption_key }));
    var ledger = await hash([capture.protocol, capture.call, capture.bundle, ids.a, ids.b]);
    var checker = new Checker(capture.protocol), heads = {}, last = "", count = 0, keys = {};
    async function key(seat) {
      if (!keys[seat]) keys[seat] = await root.crypto.subtle.importKey("raw",
        bytes(capture.authors[seats.indexOf(seat)].signing_key), { name: "Ed25519" }, false, ["verify"]);
      return keys[seat];
    }
    return {
      /* Opens the next envelope. Throws the reason a Go replica would refuse it. */
      open: async function (text) {
        var e = parse(text, checker.lim);
        if (!ids[e.from] || e.seq !== count + 1) throw Error("fari: unexpected sender or sequence");
        if (!/^[0-9a-f]{32}$/.test(e.salt)) throw Error("fari: invalid token list or salt");
        var no = checker.check(e.from, e.kind, e.tokens.length, e.reply_to || "");
        if (no) throw Error("fari: " + no);
        var turn = spell({ from: e.from, tokens: e.tokens, kind: e.kind, reply_to: e.reply_to, salt: e.salt });
        var author = ids[e.from], previous = heads[author] || "", parents = [];
        var record = { ledger: ledger, author: author, scope: await hash([capture.protocol, e.from]), content: await hash({ Seq: e.seq, Turn: turn }) };
        if (previous) record.previous = previous;
        if (last && last !== previous) parents.push(last);
        if (e.reply_to && e.reply_to !== previous && e.reply_to !== last) parents.push(e.reply_to);
        if (parents.length) record.parents = parents.sort();
        var signed = utf8.encode("nex-example/v1/decision/v1/" + await hash(record)), good = false;
        try {
          good = await root.crypto.subtle.verify({ name: "Ed25519" }, await key(e.from), bytes(e.sig), signed);
        } catch (err) {
          if (err && err.name === "NotSupportedError") throw Error("unsupported");
        }
        if (!good) throw Error("decision: invalid commitment or signature");
        var id = await hash({ record: record, signature: e.sig });
        checker.accept(e.from, e.kind, e.tokens.length, e.reply_to || "", id);
        heads[author] = id;
        last = id;
        count++;
        var sorted = {};
        Object.keys(heads).sort().forEach(function (k) { sorted[k] = heads[k]; });
        return { id: id, root: await hash({ Domain: "decision/v1/root", Ledger: ledger, Heads: sorted }), envelope: e };
      }
    };
  }

  var api = { LIMITS: LIMITS, KINDS: KINDS, Checker: Checker, replica: replica, sha256: sha256 };
  root.FariVerify = api;
  if (typeof module === "object" && module.exports) module.exports = api;
})(typeof window === "undefined" ? globalThis : window);
