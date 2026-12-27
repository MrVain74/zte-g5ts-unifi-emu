// Command interop-enc encodes a fixed inform packet to stdout for cross-implementation
// interop checks against the Python reference (uhg/inform.py). See scripts/interop_check.sh.
//
//	go run ./cmd/interop-enc [-gcm=true] [-compress=true]
package main

import (
	"flag"
	"os"

	"g5ts-agent/internal/inform"
)

func main() {
	gcm := flag.Bool("gcm", true, "use AES-GCM")
	compress := flag.Bool("compress", true, "zlib-compress")
	flag.Parse()
	mac, _ := inform.MACBytes("74:ac:b9:aa:bb:01")
	pkt, err := inform.Encode([]byte(`{"interop":"go->py","n":7}`), mac, inform.DefaultAuthkey,
		inform.EncodeOpts{GCM: *gcm, Compress: *compress})
	if err != nil {
		panic(err)
	}
	os.Stdout.Write(pkt)
}
