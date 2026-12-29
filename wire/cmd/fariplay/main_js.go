//go:build js && wasm

// Command fariplay exposes the browser player to a dedicated Web Worker.
// Rebuild the site asset with farisite wasm-refresh.
package main

import (
	"encoding/json"
	"syscall/js"

	"github.com/WillBeebe/fari/wire/internal/player"
)

func trace(_ js.Value, args []js.Value) any {
	result := player.Trace([]byte(args[0].String()), args[1].String())
	data, err := json.Marshal(result)
	if err != nil {
		return `{"error":"Could not encode the execution trace."}`
	}
	return string(data)
}

func main() {
	js.Global().Set("playFari", js.FuncOf(trace))
	select {}
}
