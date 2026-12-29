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

test('Fari 5 examples produce real application results', async () => {
  for (const [name, expected] of [
    ['orbital_rescue.fari', /Dock/],
    ['consensus_signal.fari', /true/],
    ['signal_remix.fari', /Signal acquired/],
    ['million8_capsule.fari', /999999/],
  ]) {
    const events = await run(FariExamples[name]);
    assert.match(events.at(-1).output, expected);
  }
  const signal = FariExamples['signal_remix.fari'];
  const trace = await run(signal);
  const steps = trace.filter(event => event.step).map(event => signal.split('\n')[event.step - 1]);
  assert.ok(steps.some(line => line.includes('Signal acquired')));
  assert.ok(!steps.some(line => line.includes('Listening in the dark')));
  const results = [];
  for await (const event of new FariRun().events(FariExamples['million8_capsule.fari'], 'verify_capsule')) results.push(event);
  assert.match(results.at(-1).output, /Ok/);
});

test('instrumental soundtracks render distinct audio for the same Fari notes', () => {
  const sound = require('./dist/player/sound.js');
  const ctx = {
    sampleRate: 16000,
    createBuffer(channels, length) {
      const data = Array.from({length: channels}, () => new Float32Array(length));
      return {getChannelData: channel => data[channel]};
    },
  };
  const cell = {left: 8, right: null, duration: 0.3, level: 1};
  const samples = ['classic', 'symphony', 'cathedral'].map(mode =>
    sound.buffer(ctx, cell, 1, mode).getChannelData(0));
  for (const channel of samples) {
    assert.ok(channel.every(Number.isFinite));
    assert.ok(channel.some(sample => Math.abs(sample) > 0.01));
  }
  assert.notDeepEqual(samples[0], samples[1]);
  assert.notDeepEqual(samples[1], samples[2]);
});
