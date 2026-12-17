package actor

import (
	"fmt"
	"os"
)

// TraceStep reports an executed actor instruction. Actor handlers and waits
// share deadlines, so they must never wait for player acknowledgments.
func TraceStep(line int) {
	fmt.Fprintf(os.Stderr, "{\"step\":%d}\n", line)
}

// TraceTest reports a condition once, preserving its result.
func TraceTest(line int, value bool) bool {
	fmt.Fprintf(os.Stderr, "{\"step\":%d,\"test\":%t}\n", line, value)
	return value
}
