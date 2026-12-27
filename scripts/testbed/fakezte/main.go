// Command fakezte publishes the read-only ZTE status objects on a private TEST ubusd, so the
// original aarch64 ubus client of the firmware and the arm64 agent can be exercised together.
// It speaks the ubus wire protocol itself (the firmware has no uloop binding for Lua).
// Test data only; never meant for a device.
package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"log"
	"net"
	"os"
)

const (
	msgStatus, msgData, msgInvoke, msgAddObject                 = 1, 2, 5, 6
	attrStatus, attrPath, attrObjID, attrMethod, attrSig        = 1, 2, 3, 4, 6
	attrData                                                    = 7
	typeTable, typeString, typeInt32                     uint32 = 2, 3, 5
)

func pad(b []byte) []byte {
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

func attr(id uint32, data []byte) []byte {
	h := binary.BigEndian.AppendUint32(nil, id<<24|uint32(len(data)+4))
	return pad(append(h, data...))
}

// field is a named blobmsg attribute.
func field(typ uint32, name string, data []byte) []byte {
	n := binary.BigEndian.AppendUint16(nil, uint16(len(name)))
	n = pad(append(append(n, name...), 0))
	return attr(0x80|typ, append(n, data...))
}

func u32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }

func send(c net.Conn, typ byte, seq uint16, peer uint32, attrs ...[]byte) {
	var body []byte
	for _, a := range attrs {
		body = append(body, a...)
	}
	m := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint16([]byte{0, typ}, seq), peer)
	if _, err := c.Write(append(m, attr(0, body)...)); err != nil {
		log.Fatal(err)
	}
}

func recv(c net.Conn) (typ byte, seq uint16, peer uint32, attrs map[uint32][]byte) {
	h := make([]byte, 12)
	if _, err := io.ReadFull(c, h); err != nil {
		log.Fatal(err)
	}
	b := make([]byte, int(binary.BigEndian.Uint32(h[8:])&0xffffff)-4)
	if _, err := io.ReadFull(c, b); err != nil {
		log.Fatal(err)
	}
	attrs = map[uint32][]byte{}
	for len(b) >= 4 {
		v := binary.BigEndian.Uint32(b)
		n := int(v & 0xffffff)
		if n < 4 || n > len(b) {
			break
		}
		attrs[v>>24&0x7f] = b[4:n]
		if n = (n + 3) &^ 3; n > len(b) {
			break
		}
		b = b[n:]
	}
	return h[1], binary.BigEndian.Uint16(h[2:]), binary.BigEndian.Uint32(h[4:]), attrs
}

func main() {
	var objs map[string]map[string]map[string]any // object -> method -> reply
	f, err := os.ReadFile(os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	if err := json.Unmarshal(f, &objs); err != nil {
		log.Fatal(err)
	}
	c, err := net.Dial("unix", os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	recv(c) // HELLO
	ids := map[uint32]string{}
	seq := uint16(1)
	for path, methods := range objs {
		var sig []byte
		for m := range methods {
			args := append(field(typeInt32, "source_module", u32(typeString)), field(typeInt32, "cid", u32(typeInt32))...)
			args = append(args, field(typeInt32, "type", u32(typeInt32))...)
			sig = append(sig, field(typeTable, m, args)...)
		}
		send(c, msgAddObject, seq, 0, attr(attrPath, append([]byte(path), 0)), attr(attrSig, sig))
		for {
			t, _, _, a := recv(c)
			if t == msgData {
				ids[binary.BigEndian.Uint32(a[attrObjID])] = path
			}
			if t == msgStatus {
				if s := binary.BigEndian.Uint32(a[attrStatus]); s != 0 {
					log.Fatalf("add %s: status %d", path, s)
				}
				break
			}
		}
		seq++
	}
	log.Printf("%d Objekte angemeldet", len(ids))
	for {
		t, s, peer, a := recv(c)
		if t != msgInvoke {
			continue
		}
		id := a[attrObjID]
		method := string(a[attrMethod][:len(a[attrMethod])-1])
		path := ids[binary.BigEndian.Uint32(id)]
		log.Printf("Aufruf %s %s", path, method)
		var data []byte
		for k, v := range objs[path][method] {
			switch x := v.(type) {
			case string:
				data = append(data, field(typeString, k, append([]byte(x), 0))...)
			case float64:
				data = append(data, field(typeInt32, k, u32(uint32(int32(x))))...)
			}
		}
		send(c, msgData, s, peer, attr(attrObjID, id), attr(attrData, data))
		send(c, msgStatus, s, peer, attr(attrStatus, u32(0)), attr(attrObjID, id))
	}
}
