// Command mockctl is a minimal UniFi controller for the network test: it adopts the first
// device that informs and assigns a GRE tunnel address in system_cfg. The authkey is random
// per run and never printed. GET /forget makes it forget the device. Test use only.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"sync"

	"g5ts-agent/internal/inform"
)

func main() {
	addr, tunnelIP, mask := os.Args[1], os.Args[2], os.Args[3]
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		log.Fatal(err)
	}
	key := hex.EncodeToString(b)
	var mu sync.Mutex
	seen, forgotten := 0, false
	http.HandleFunc("/forget", func(http.ResponseWriter, *http.Request) { mu.Lock(); forgotten = true; mu.Unlock() })
	http.HandleFunc("/inform", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		if forgotten {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		use := key
		p, err := inform.Decode(body, key)
		if err != nil {
			if p, err = inform.Decode(body, inform.DefaultAuthkey); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			use = inform.DefaultAuthkey
		}
		var in map[string]any
		_ = json.Unmarshal(p.Payload, &in)
		var out map[string]any
		switch {
		case use != key && seen == 0:
			seen++
			log.Print("first contact -> 404 (pending)")
			w.WriteHeader(http.StatusNotFound)
			return
		case use != key:
			log.Print("adopting -> setparam mgmt_cfg")
			out = map[string]any{"_type": "setparam", "mgmt_cfg": "authkey=" + key + "\ncfgversion=c1\nuse_aes_gcm=true\n"}
		case in["cfgversion"] != "c2":
			log.Print("provisioning -> setparam system_cfg")
			out = map[string]any{"_type": "setparam", "cfgversion": "c2",
				"system_cfg": "mbb.mode=failover\nmbb.gre.tunnel.ip=" + tunnelIP + "\nmbb.gre.tunnel.netmask=" + mask + "\n"}
		default:
			out = map[string]any{"_type": "noop", "interval": 1}
		}
		j, _ := json.Marshal(out)
		mac, _ := in["mac"].(string)
		m, _ := inform.MACBytes(mac)
		resp, err := inform.Encode(j, m, use, inform.DefaultEncodeOpts())
		if err != nil {
			log.Fatal(err)
		}
		_, _ = w.Write(resp)
	})
	log.Fatal(http.ListenAndServe(addr, nil))
}
