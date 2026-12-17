//go:build js && wasm

// Command fariplay exposes the browser player to a dedicated Web Worker.
// Rebuild the site asset with python3 site/build.py --wasm.
package main

import (
	"encoding/json"
	"syscall/js"

	"github.com/WillBeebe/fari/wire/compiler"
)

type result struct {
	Events []compiler.PlayEvent `json:"events"`
	Error  string               `json:"error,omitempty"`
}

func trace(_ js.Value, args []js.Value) any {
	source := []byte(args[0].String())
	if len(source) > 64*1024 {
		return `{"error":"The browser player accepts up to 64 KiB of Fari."}`
	}
	events, err := compiler.Play(source, args[1].String())
	r := result{Events: events}
	if err != nil {
		r.Error = err.Error()
	}
	data, err := json.Marshal(r)
	if err != nil {
		return `{"error":"Could not encode the execution trace."}`
	}
	return string(data)
}

func main() {
	js.Global().Set("playFari", js.FuncOf(trace))
	select {}
}
