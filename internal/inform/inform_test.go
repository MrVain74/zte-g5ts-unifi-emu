package inform

import (
	"bytes"
	"encoding/hex"
	"testing"
)

// Interop vectors generated from the proven Python reference (uhg/inform.py) on the dev host:
//
//	key = DEFAULT_AUTHKEY, mac = 74:ac:b9:aa:bb:01, iv = 00010203...0f
//	payload = {"hello":"world","n":42}
//
// The uncompressed cases are deterministic (AES-CBC/GCM with a fixed IV), so the Go
// encoder MUST reproduce them byte-for-byte — this is the byte-exact compatibility proof.
// The zlib cases are only round-tripped (zlib output may differ between impls), proving
// Go can decode what the Python reference produced.
const (
	vKey       = DefaultAuthkey
	vMAC       = "74:ac:b9:aa:bb:01"
	vIVHex     = "000102030405060708090a0b0c0d0e0f"
	vPlainHex  = "7b2268656c6c6f223a22776f726c64222c226e223a34327d"
	vCBCUncomp = "544e42550000000074acb9aabb010001000102030405060708090a0b0c0d0e0f000000010000002036a1b795c3889e2b923313492fa79532ea71172f588e1c7e5533f59d387ec532"
	vGCMUncomp = "544e42550000000074acb9aabb010009000102030405060708090a0b0c0d0e0f0000000100000028d23528a36a0db5501a5cf7c4b9944a627edd375c8dc0fbdd415581847c24ecdaed61f29e9f9e1815"
	vGCMZlib   = "544e42550000000074acb9aabb01000b000102030405060708090a0b0c0d0e0f0000000100000030d18beb90cc2917bbe92932f9e137018a1bae8b2f7da77b920a8e554f541cf49a76374c7aa263a7acd205fac27086a76a"
	vCBCZlib   = "544e42550000000074acb9aabb010003000102030405060708090a0b0c0d0e0f0000000100000030ad2a2ce7bb081bca52b4536dbe32e9916a7f8e27f8a3b6cd74c0f9d5dfee2dc5c5fcc8b2270222000f9d85a71b434ae7"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("bad hex: %v", err)
	}
	return b
}

func testMAC(t *testing.T) [6]byte {
	m, err := MACBytes(vMAC)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestEncodeMatchesPythonVectorsUncompressed is the core byte-exact interop proof.
func TestEncodeMatchesPythonVectorsUncompressed(t *testing.T) {
	iv := mustHex(t, vIVHex)
	plain := mustHex(t, vPlainHex)
	mac := testMAC(t)

	cbc, err := Encode(plain, mac, vKey, EncodeOpts{GCM: false, Compress: false, IV: iv})
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(cbc); got != vCBCUncomp {
		t.Errorf("CBC uncompressed mismatch:\n got %s\nwant %s", got, vCBCUncomp)
	}

	gcm, err := Encode(plain, mac, vKey, EncodeOpts{GCM: true, Compress: false, IV: iv})
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(gcm); got != vGCMUncomp {
		t.Errorf("GCM uncompressed mismatch:\n got %s\nwant %s", got, vGCMUncomp)
	}
}

// TestDecodePythonVectors proves Go decodes every packet the Python reference produced.
func TestDecodePythonVectors(t *testing.T) {
	plain := mustHex(t, vPlainHex)
	for name, v := range map[string]string{
		"CBC_UNCOMP": vCBCUncomp, "GCM_UNCOMP": vGCMUncomp,
		"GCM_ZLIB": vGCMZlib, "CBC_ZLIB": vCBCZlib,
	} {
		pkt, err := Decode(mustHex(t, v), vKey)
		if err != nil {
			t.Fatalf("%s: decode: %v", name, err)
		}
		if !bytes.Equal(pkt.Payload, plain) {
			t.Errorf("%s: payload mismatch:\n got %x\nwant %x", name, pkt.Payload, plain)
		}
	}
}

func TestRoundTrip(t *testing.T) {
	mac := testMAC(t)
	for _, tc := range []struct {
		name string
		opts EncodeOpts
		pl   []byte
	}{
		{"gcm+zlib", EncodeOpts{GCM: true, Compress: true}, []byte(`{"a":1}`)},
		{"gcm-raw", EncodeOpts{GCM: true, Compress: false}, bytes.Repeat([]byte("x"), 100)},
		{"cbc+zlib", EncodeOpts{GCM: false, Compress: true}, []byte(`{"a":1}`)},
		{"cbc-raw", EncodeOpts{GCM: false, Compress: false}, bytes.Repeat([]byte("y"), 100)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pkt, err := Encode(tc.pl, mac, vKey, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.HasPrefix(pkt, []byte("TNBU")) {
				t.Fatal("no TNBU magic")
			}
			dec, err := Decode(pkt, vKey)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(dec.Payload, tc.pl) {
				t.Errorf("payload mismatch: got %x want %x", dec.Payload, tc.pl)
			}
		})
	}
}

func TestFlagsOnEncode(t *testing.T) {
	mac := testMAC(t)
	pkt, err := Encode([]byte(`{"a":1}`), mac, vKey, DefaultEncodeOpts())
	if err != nil {
		t.Fatal(err)
	}
	_, _, flags, _, dver, length, err := ParseHeader(pkt)
	if err != nil {
		t.Fatal(err)
	}
	if flags != FlagEncrypted|FlagGCM|FlagZlib {
		t.Errorf("flags = %d, want %d", flags, FlagEncrypted|FlagGCM|FlagZlib)
	}
	if dver != 1 {
		t.Errorf("data version = %d, want 1", dver)
	}
	if length != len(pkt)-HeaderSize {
		t.Errorf("length = %d, want %d", length, len(pkt)-HeaderSize)
	}
}

func TestGCMHeaderAuthenticated(t *testing.T) {
	mac := testMAC(t)
	pkt, err := Encode([]byte("{}"), mac, vKey, DefaultEncodeOpts())
	if err != nil {
		t.Fatal(err)
	}
	pkt[9] ^= 1 // flip a MAC bit inside the authenticated header
	if _, err := Decode(pkt, vKey); err == nil {
		t.Error("expected GCM to reject a tampered header")
	}
}

func TestWrongKey(t *testing.T) {
	mac := testMAC(t)
	pkt, err := Encode([]byte("{}"), mac, vKey, DefaultEncodeOpts())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(pkt, "00000000000000000000000000000000"); err == nil {
		t.Error("expected decode with wrong key to fail")
	}
}

func TestBadMAC(t *testing.T) {
	if _, err := MACBytes("zz:zz"); err == nil {
		t.Error("expected bad MAC error")
	}
}
