package stage

import (
	"fmt"
	"io"
	"os"
)

// Only traced Go programs call these hooks. A player can pace a stream by
// writing one byte per event. Stop before continuing if the player disconnects.
func waitForPlayer() {
	if os.Getenv("FARI_STEP") != "1" {
		return
	}
	var ack [1]byte
	if _, err := io.ReadFull(os.Stdin, ack[:]); err != nil {
		os.Exit(1)
	}
}

// TraceStep reports an instruction reached during execution.
func TraceStep(line int) {
	fmt.Fprintf(os.Stderr, "{\"step\":%d}\n", line)
	waitForPlayer()
}

// TraceTest reports the evaluated result without re-evaluating the condition.
func TraceTest(line int, value bool) bool {
	fmt.Fprintf(os.Stderr, "{\"step\":%d,\"test\":%t}\n", line, value)
	waitForPlayer()
	return value
}

// TraceLoop marks entry into a loop body with a one-based iteration number.
func TraceLoop(line, iteration int) {
	fmt.Fprintf(os.Stderr, "{\"step\":%d,\"iteration\":%d}\n", line, iteration)
	waitForPlayer()
}
