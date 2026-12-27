// Command interop-dec decodes an inform packet file (produced by the Python reference)
// and prints its plaintext payload, for cross-implementation interop checks.
//
//	go run ./cmd/interop-dec <packet-file>
package main

import (
	"fmt"
	"os"

	"g5ts-agent/internal/inform"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: interop-dec <packet-file>")
		os.Exit(2)
	}
	data, err := os.ReadFile(os.Args[1])
	if err != nil {
		panic(err)
	}
	pkt, err := inform.Decode(data, inform.DefaultAuthkey)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(pkt.Payload))
}
