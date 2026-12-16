// Command wire transfers Fari v0 frames between two local-only Comlink
// handsets. All identities, graph state and the Unix sockets last one run.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/WillBeebe/comlink/experiments/fari/wire/link"
)

func main() {
	bundle := flag.String("bundle", "", "SHA-256 binding the ordered pair and bundle")
	flag.Parse()
	if err := link.Bridge(*bundle, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "wire:", err)
		os.Exit(1)
	}
}
