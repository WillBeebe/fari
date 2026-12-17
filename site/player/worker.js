'use strict';

// One run per worker. Terminating it cancels even a synchronous WASM call
// and releases the Go heap, including the source and all message payloads.
importScripts('./wasm_exec.js');
self.onmessage = async ({ data: { source, decision } }) => {
  try {
    const go = new Go();
    const response = await fetch('./fari.wasm');
    if (!response.ok) throw new Error('Could not load the player.');
    const { instance } = WebAssembly.instantiateStreaming && response.headers.get('Content-Type') === 'application/wasm'
      ? await WebAssembly.instantiateStreaming(response, go.importObject)
      : await WebAssembly.instantiate(await response.arrayBuffer(), go.importObject);
    // Go registers playFari synchronously and then parks on the JS event loop.
    go.run(instance);
    self.postMessage(JSON.parse(self.playFari(source, decision)));
  } catch {
    self.postMessage({error: 'Could not run Fari. Reload the page or try a smaller example.'});
  }
};
