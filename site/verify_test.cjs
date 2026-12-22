"use strict";
// The page checks recorded messages in the browser. These tests run the same code
// in Node: every recorded message must verify, and every altered one must be refused.
// site_test.go compares the grammar rules with Go.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const { Checker, replica } = require("./verify.js");

const source = fs.readFileSync(path.join(__dirname, "site.js"), "utf8");
const grab = (name, open, close) => {
  const found = source.match(new RegExp(`const ${name} = (\\${open}[\\s\\S]*?\\n?\\${close});\\n`));
  assert.ok(found, `site.js has no ${name}`);
  return JSON.parse(found[1]);
};
const calls = grab("CALLS", "{", "}");
calls.nectere.turns = grab("NECTERE_CAPTURE", "[", "]");

const clone = value => JSON.parse(JSON.stringify(value));
// The signature needs Ed25519 in WebCrypto, which Node 22 has.
const refuses = async (call, text, message) => {
  const side = await replica(call);
  await assert.rejects(side.open(text), error => {
    assert.match(error.message, message);
    return true;
  });
};

test("every recorded message verifies in order", async () => {
  let count = 0;
  for (const [name, call] of Object.entries(calls)) {
    const side = await replica(call);
    for (const [i, turn] of call.turns.entries()) {
      const got = await side.open(JSON.stringify(turn.envelope));
      assert.equal(got.id, turn.id, `${name} message ${i + 1} id`);
      assert.equal(got.root, turn.root, `${name} message ${i + 1} root`);
      count++;
    }
  }
  assert.equal(count, 25);
});

test("an altered message is refused with the message Go gives", async () => {
  const call = calls.repair, first = call.turns[0].envelope, text = JSON.stringify(first);
  await refuses(call, text.replace(",", ", "), /noncanonical envelope/);
  await refuses(call, JSON.stringify({ ...first, tokens: [1, 3, 6] }), /invalid commitment or signature/);
  await refuses(call, JSON.stringify({ ...first, seq: 2 }), /unexpected sender or sequence/);
  await refuses(call, JSON.stringify({ ...first, kind: "end" }), /no pending stream for this sender/);
  await refuses(call, JSON.stringify({ ...first, kind: "shout" }), /unknown Fari frame kind/);
  await refuses(call, text.slice(0, -3), /invalid envelope/);
});

test("a message cannot move to another conversation or place", async () => {
  await refuses(calls.repair, JSON.stringify(calls.stream.turns[0].envelope), /invalid commitment or signature/);
  const swapped = clone(calls.repair);
  await refuses(swapped, JSON.stringify(swapped.turns[1].envelope), /unexpected sender or sequence/);
});

test("the grammar refuses what the engineering page says it refuses", () => {
  const page = fs.readFileSync(path.join(__dirname, "engineering.html"), "utf8");
  const reasons = [...page.matchAll(/<li data-no="([^"]+)">/g)].map(m => m[1]);
  const tricks = JSON.parse(page.match(/const TRICKS = (\[.*\]);/)[1]);
  assert.equal(reasons.length, 13);
  assert.equal(tricks.length, reasons.length);
  const id = n => (n + 1).toString(16).padStart(64, "0");
  tricks.forEach((steps, i) => {
    const checker = new Checker("fari/stream/v0");
    let sent = 0, last = "";
    for (const [from, kind, count, at] of steps) {
      if (kind === "hang up") { last = checker.finish(); continue; }
      const reply = at === "" ? "" : at === "?" ? "f".repeat(64) : id(at);
      last = checker.accept(from, kind, count, reply, id(sent));
      if (!last) sent++;
    }
    assert.equal(last, reasons[i]);
  });
});
