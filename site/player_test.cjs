// Run "go -C wire run ./cmd/farisite build" first. Exercise the actual assets shipped by
// the static site with Node's WebAssembly runtime, without a local faric.
'use strict';
const assert = require('node:assert/strict');
const { test } = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const dir = path.join(__dirname, 'dist/player');
const read = file => fs.readFileSync(path.join(dir, file));
const load = file => vm.runInThisContext(read(file).toString(), {filename: file});

load('wasm_exec.js');
load('examples.js');
load('execution.js');
const ready = (async () => {
  const go = new Go();
  const {instance} = await WebAssembly.instantiate(read('fari.wasm'), go.importObject);
  go.run(instance);
})();

// Run the bridge in-process so tests also exercise FariRun's trace decoding.
global.Worker = class {
  async postMessage({source, decision}) {
    await ready;
    this.onmessage({data: JSON.parse(playFari(source, decision))});
  }
  terminate() {}
};

async function run(source, events = []) {
  for await (const event of new FariRun().events(source, '')) events.push(event);
  return events;
}

test('every example executes and its notes map to the displayed source', async () => {
  for (const [name, source] of Object.entries(FariExamples)) {
    const rows = source.split('\n');
    const events = await run(source);
    assert.ok(events.some(event => event.step), name);
    for (const event of events) {
      if (event.step) assert.ok(rows[event.step - 1]?.trim(), name);
      if (!event.Tokens || ['part', 'cancel'].includes(event.Kind)) continue;
      const notes = [...FariRun.notes(event, rows)];
      assert.deepEqual(notes.map(item => item.note), event.Tokens, name);
      for (const {line, col, width, note} of notes) {
        const text = rows[line - 1];
        assert.ok(width && col >= 0 && col + width <= text.length, name + ' line ' + line);
        const span = text.slice(col, col + width);
        if (span.startsWith('<')) assert.equal(Number(span.slice(1, -1)), note);
      }
    }
  }
});

test('comparisons, edits, loop passes and early exits change playback', async () => {
  const loop = FariExamples['echo_loop.fari'];
  const full = await run(loop);
  const early = await run(loop.replace('answer != call', 'answer == call'));
  assert.deepEqual(full.filter(e => e.iteration).map(e => e.iteration), [1, 2, 3]);
  assert.equal(full.filter(e => e.test === false).length, 3);
  assert.equal(early.filter(e => e.iteration).length, 1);
  assert.ok(early.some(e => e.test === true));
  assert.ok(!early.some(e => e.Name === 'coda'));
  const changed = await run(FariExamples['task_tier.fari'].replace('"task"', '"billing"'));
  assert.match(changed.at(-1).output, /critical/);
});

test('errors preserve the failing line and oversized programs fail early', async () => {
  const events = [];
  await assert.rejects(run('fari 2\ninput n 0\ncue = a <say><01>\nexpect 1 divided by n > 5', events), /division by zero/);
  assert.deepEqual(events.at(-1), {step: 4});
  await assert.rejects(run('fari 3\nunknown instruction'), /line 2:/);
  await assert.rejects(run('fari 3\n#' + 'é'.repeat(32768)), /64 KiB/);
});
