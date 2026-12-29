// Package player exposes the bounded Fari evaluator shared by the browser
// player and the local site server.
package player

import (
	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
)

type Result struct {
	Events []compiler.PlayEvent `json:"events"`
	Error  string               `json:"error,omitempty"`
}

func Trace(source []byte, decision string) Result {
	if len(source) > 64*1024 {
		return Result{Error: "The browser player accepts up to 64 KiB of Fari."}
	}
	var events []compiler.PlayEvent
	var err error
	if frontend.IsApplication(source) {
		events, err = playApplication(source, decision)
	} else {
		events, err = compiler.Play(source, decision)
	}
	result := Result{Events: events}
	if err != nil {
		result.Error = err.Error()
	}
	return result
}
