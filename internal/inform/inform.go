// Package inform implements the UniFi inform packet codec ("TNBU"), a byte-for-byte
// port of the reference implementation uhg/inform.py from the Python emulator
// (~/unifi-hotspot-gateway). Verified against UniFi Network 10.6.x controllers.
//
// Wire format (big-endian):
//
//	0   4  magic 0x544E4255 "TNBU"
//	4   4  packet version (0)
//	8   6  device MAC
//	14  2  flags   1=encrypted 2=zlib 4=snappy 8=AES-GCM
//	16 16  IV
//	32  4  data version (1)
//	36  4  payload length
//	40  n  payload
//
// Encryption:
//   - CBC: AES-128-CBC, PKCS#7, key = hex(authkey), IV = header IV.
//   - GCM: AES-128-GCM, nonce = the FULL 16-byte header IV (Go defaults to a 12-byte
//     nonce, so NewGCMWithNonceSize(block, 16) is mandatory here), 128-bit tag appended
//     to the ciphertext, AAD = the 40-byte header (with payload length = len(ct+tag)).
//
// Compression (applied before encryption): zlib (flag 2). snappy (flag 4) is unsupported,
// matching the reference.
package inform

import (
	"bytes"
	"compress/zlib"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	Magic          uint32 = 0x544E4255 // "TNBU"
	DefaultAuthkey        = "ba86f2bbe107c7c57eb5f2690775c712"
	HeaderSize            = 40

	FlagEncrypted = 1
	FlagZlib      = 2
	FlagSnappy    = 4
	FlagGCM       = 8
)

// ErrInform wraps every protocol-level failure (bad magic/length, wrong key, …),
// mirroring the reference's single InformError type.
var ErrInform = errors.New("inform")

// Packet is a decoded inform packet (payload is plaintext, already decompressed).
type Packet struct {
	MAC         [6]byte
	Flags       int
	IV          [16]byte
	Payload     []byte
	Version     int
	DataVersion int
}

// MACBytes parses "aa:bb:cc:dd:ee:ff" / "aa-bb-..." / "aabbcc..." into 6 bytes.
func MACBytes(mac string) ([6]byte, error) {
	var out [6]byte
	s := strings.NewReplacer(":", "", "-", "").Replace(mac)
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 6 {
		return out, fmt.Errorf("%w: bad MAC %q", ErrInform, mac)
	}
	copy(out[:], b)
	return out, nil
}

func header(mac [6]byte, flags int, iv [16]byte, length, version, dataVersion int) []byte {
	buf := make([]byte, HeaderSize)
	binary.BigEndian.PutUint32(buf[0:], Magic)
	binary.BigEndian.PutUint32(buf[4:], uint32(version))
	copy(buf[8:14], mac[:])
	binary.BigEndian.PutUint16(buf[14:], uint16(flags))
	copy(buf[16:32], iv[:])
	binary.BigEndian.PutUint32(buf[32:], uint32(dataVersion))
	binary.BigEndian.PutUint32(buf[36:], uint32(length))
	return buf
}

// EncodeOpts mirrors the keyword arguments of the reference encode(): gcm, compress, iv.
// The zero value is NOT the default; use DefaultEncodeOpts() for gcm=true, compress=true.
type EncodeOpts struct {
	GCM      bool
	Compress bool
	IV       []byte // optional; exactly 16 bytes when set, else a random IV is generated
}

// DefaultEncodeOpts returns the reference defaults (gcm=true, compress=true, random IV).
func DefaultEncodeOpts() EncodeOpts { return EncodeOpts{GCM: true, Compress: true} }

func decodeKey(authkey string) ([]byte, error) {
	key, err := hex.DecodeString(authkey)
	if err != nil || len(key) != 16 {
		return nil, fmt.Errorf("%w: bad authkey (need 32 hex chars)", ErrInform)
	}
	return key, nil
}

// Encode builds an encrypted inform packet, byte-identical to the reference for a given
// (payload, mac, key, iv) when compression is off; with compression on only the plaintext
// round-trips identically (zlib output may differ between implementations).
func Encode(payload []byte, mac [6]byte, authkey string, opts EncodeOpts) ([]byte, error) {
	key, err := decodeKey(authkey)
	if err != nil {
		return nil, err
	}
	var iv [16]byte
	if opts.IV != nil {
		if len(opts.IV) != 16 {
			return nil, fmt.Errorf("%w: IV must be 16 bytes", ErrInform)
		}
		copy(iv[:], opts.IV)
	} else if _, err := rand.Read(iv[:]); err != nil {
		return nil, err
	}

	flags := FlagEncrypted
	data := payload
	if opts.Compress {
		var buf bytes.Buffer
		zw := zlib.NewWriter(&buf)
		if _, err := zw.Write(data); err != nil {
			return nil, err
		}
		if err := zw.Close(); err != nil {
			return nil, err
		}
		data = buf.Bytes()
		flags |= FlagZlib
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}

	if opts.GCM {
		flags |= FlagGCM
		length := len(data) + 16 // ciphertext + 128-bit tag
		aad := header(mac, flags, iv, length, 0, 1)
		gcm, err := cipher.NewGCMWithNonceSize(block, 16)
		if err != nil {
			return nil, err
		}
		ct := gcm.Seal(nil, iv[:], data, aad) // appends the tag
		return append(aad, ct...), nil
	}

	data = pkcs7Pad(data, aes.BlockSize)
	ct := make([]byte, len(data))
	cipher.NewCBCEncrypter(block, iv[:]).CryptBlocks(ct, data)
	return append(header(mac, flags, iv, len(ct), 0, 1), ct...), nil
}

// ParseHeader decodes the 40-byte header and validates magic + length.
func ParseHeader(buf []byte) (version int, mac [6]byte, flags int, iv [16]byte, dver, length int, err error) {
	if len(buf) < HeaderSize {
		err = fmt.Errorf("%w: short packet", ErrInform)
		return
	}
	if binary.BigEndian.Uint32(buf[0:]) != Magic {
		err = fmt.Errorf("%w: bad magic", ErrInform)
		return
	}
	version = int(binary.BigEndian.Uint32(buf[4:]))
	copy(mac[:], buf[8:14])
	flags = int(binary.BigEndian.Uint16(buf[14:]))
	copy(iv[:], buf[16:32])
	dver = int(binary.BigEndian.Uint32(buf[32:]))
	length = int(binary.BigEndian.Uint32(buf[36:]))
	if length > len(buf)-HeaderSize {
		err = fmt.Errorf("%w: bad length", ErrInform)
		return
	}
	return
}

// Decode parses and decrypts/decompresses an inform packet.
func Decode(buf []byte, authkey string) (*Packet, error) {
	version, mac, flags, iv, dver, length, err := ParseHeader(buf)
	if err != nil {
		return nil, err
	}
	body := buf[HeaderSize : HeaderSize+length]
	key, err := decodeKey(authkey)
	if err != nil {
		return nil, err
	}

	var data []byte
	if flags&FlagEncrypted != 0 {
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, err
		}
		if flags&FlagGCM != 0 {
			gcm, err := cipher.NewGCMWithNonceSize(block, 16)
			if err != nil {
				return nil, err
			}
			data, err = gcm.Open(nil, iv[:], body, buf[:HeaderSize])
			if err != nil {
				return nil, fmt.Errorf("%w: GCM decrypt failed (wrong key?)", ErrInform)
			}
		} else {
			if len(body)%aes.BlockSize != 0 {
				return nil, fmt.Errorf("%w: CBC body not block-aligned", ErrInform)
			}
			dec := make([]byte, len(body))
			cipher.NewCBCDecrypter(block, iv[:]).CryptBlocks(dec, body)
			data, err = pkcs7Unpad(dec, aes.BlockSize)
			if err != nil {
				return nil, fmt.Errorf("%w: CBC padding error (wrong key?)", ErrInform)
			}
		}
	} else {
		data = body
	}

	if flags&FlagZlib != 0 {
		zr, err := zlib.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("%w: zlib header: %v", ErrInform, err)
		}
		out, err := io.ReadAll(zr)
		_ = zr.Close()
		if err != nil {
			return nil, fmt.Errorf("%w: zlib inflate: %v", ErrInform, err)
		}
		data = out
	} else if flags&FlagSnappy != 0 {
		return nil, fmt.Errorf("%w: snappy payloads not supported", ErrInform)
	}

	return &Packet{MAC: mac, Flags: flags, IV: iv, Payload: data, Version: version, DataVersion: dver}, nil
}

func pkcs7Pad(b []byte, block int) []byte {
	n := block - len(b)%block
	pad := bytes.Repeat([]byte{byte(n)}, n)
	return append(append([]byte{}, b...), pad...)
}

func pkcs7Unpad(b []byte, block int) ([]byte, error) {
	if len(b) == 0 || len(b)%block != 0 {
		return nil, errors.New("bad length")
	}
	n := int(b[len(b)-1])
	if n == 0 || n > block || n > len(b) {
		return nil, errors.New("bad padding")
	}
	for _, c := range b[len(b)-n:] {
		if int(c) != n {
			return nil, errors.New("bad padding")
		}
	}
	return b[:len(b)-n], nil
}
