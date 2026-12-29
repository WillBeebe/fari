'use strict';

class FariRun {
  controller = new AbortController();
  skipping = false;
  steps = 0;
  paused = false;

  async *events(source, decision) {
    const signal = this.controller.signal;
    signal.throwIfAborted();
    const result = await this.trace(source, decision);
    // An <end> frame contains the entire utterance. Keep the earlier source
    // locations so its first notes illuminate the corresponding <part> lines.
    const pending = new Map();
    for (const event of result.events || []) {
      signal.throwIfAborted();
      if (event.Kind === 'part') {
        if (!pending.has(event.From)) pending.set(event.From, []);
        pending.get(event.From).push(event);
      } else if (event.Kind === 'end' || event.Kind === 'cancel') {
        if (event.Kind === 'end') event.parts = pending.get(event.From);
        pending.delete(event.From);
      }
      yield event;
    }
    if (result.error) throw new Error(result.error);
  }

  async trace(source, decision) {
    const signal = this.controller.signal;
    // The local server can return the same trace without transferring the
    // whole interpreter through the desktop's forwarded port.
    if (typeof location !== 'undefined' &&
        ['localhost', '127.0.0.1', '[::1]'].includes(location.hostname)) {
      const timeout = AbortSignal.timeout(10000);
      try {
        const response = await fetch('/player/trace', {
          method: 'POST',
          headers: {'Content-Type': 'application/json'},
          body: JSON.stringify({source, decision}),
          signal: AbortSignal.any([signal, timeout])
        });
        if (response.ok && response.headers.get('Content-Type')?.includes('application/json')) {
          return await response.json();
        }
        if (![404, 405].includes(response.status) && !response.ok) {
          throw new Error('The local Fari evaluator returned HTTP ' + response.status + '.');
        }
      } catch (error) {
        signal.throwIfAborted();
        if (timeout.aborted) throw new Error('The local Fari evaluator timed out after 10 seconds.');
        throw error;
      }
    }
    return this.workerTrace(source, decision);
  }

  async workerTrace(source, decision) {
    const signal = this.controller.signal;
    signal.throwIfAborted();
    const worker = new Worker('/player/worker.js');
    let result, timer, abort;
    try {
      result = await new Promise((resolve, reject) => {
        timer = setTimeout(() => reject(new Error('The player timed out after 20 seconds.')), 20000);
        abort = () => reject(signal.reason);
        signal.addEventListener('abort', abort);
        worker.onmessage = event => resolve(event.data);
        worker.onerror = () => reject(new Error('Could not start the Fari player.'));
        worker.postMessage({source, decision});
      });
    } finally {
      signal.removeEventListener('abort', abort);
      clearTimeout(timer);
      worker.terminate();
    }
    return result;
  }

  // The two players share the mapping from payload symbols to source columns.
  static *notes(frame, rows) {
    let prefix = 0;
    for (const part of frame.parts || []) {
      yield* FariRun.notes(part, rows);
      prefix += part.Tokens?.length || 0;
    }
    const text = rows[frame.Line - 1];
    const payload = text.split(/["#]/, 1)[0];
    const literal = [...payload.matchAll(/<\d\d>/g)];
    const ref = payload.match(/\$\w+/);
    const quote = text[payload.length] === '"' ? payload.length : -1;
    const end = text.indexOf('"', quote + 1);
    const tokens = frame.Tokens || [];
    for (let i = 0; i < tokens.length - prefix; i++) {
      let col, width;
      if (literal[i]) [col, width] = [literal[i].index, 4];
      else if (ref) [col, width] = [ref.index, ref[0].length];
      else if (quote !== -1 && i < (end - quote - 1) * 2)
        [col, width] = [quote + 1 + Math.floor(i / 2), 1];
      yield {note: tokens[i + prefix], line: frame.Line, col, width};
    }
  }

  setPaused(paused) {
    this.paused = paused;
    if (!paused) this.wake?.();
  }

  forward() {
    this.skipping = true;
    this.setPaused(false);
  }

  stop() {
    this.controller.abort();
    this.wake?.();
  }

  async hold(ms, speed) {
    while (!this.skipping && (ms > 0 || this.paused)) {
      this.controller.signal.throwIfAborted();
      if (this.paused) {
        await new Promise(resolve => { this.wake = resolve; });
        this.wake = null;
      } else {
        const before = performance.now();
        await new Promise(resolve => setTimeout(resolve, Math.min(25, ms / speed())));
        ms -= (performance.now() - before) * speed();
      }
    }
    this.controller.signal.throwIfAborted();
  }
}
