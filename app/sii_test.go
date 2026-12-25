package main

import (
	"bytes"
	"compress/zlib"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"math"
	"testing"
)

type sink struct{ bytes.Buffer }

func (s *sink) put(v ...any) *sink {
	for _, x := range v {
		switch x := x.(type) {
		case string:
			binary.Write(s, binary.LittleEndian, uint32(len(x)))
			s.WriteString(x)
		default:
			binary.Write(s, binary.LittleEndian, x)
		}
	}
	return s
}

func encodeToken(t string) (v uint64) {
	const table = "0123456789abcdefghijklmnopqrstuvwxyz_"
	for i := len(t) - 1; i >= 0; i-- {
		v = v*38 + uint64(bytes.IndexByte([]byte(table), t[i])) + 1
	}
	return
}

func sampleBinary(extraType uint32) []byte {
	s := &sink{}
	s.WriteString("BSII")
	s.put(uint32(3))
	s.put(uint32(0), byte(1), uint32(1), "economy", uint32(0x39), "player", uint32(0x27), "game_time", uint32(0x27), "none", uint32(0x02), "names", uint32(0x35), "flag", uint32(0x05), "ratio", uint32(0x37), "mode", uint32(2), uint32(0), "off", uint32(1), "on", uint32(0))
	s.put(uint32(0), byte(1), uint32(2), "player", uint32(0x03), "hq_city", uint32(0x3A), "trucks", uint32(0x31), "money", uint32(0))
	if extraType != 0 {
		s.put(uint32(0), byte(1), uint32(3), "odd", extraType, "thing", uint32(0))
	}
	s.put(uint32(1), byte(0xFF), uint64(0x000001a20b30c400), byte(0xFF), uint64(0x55), uint32(77), uint32(math.MaxUint32), uint32(3), "abc", "K\u00f6ln Ost", "", byte(1), float32(0.5), uint32(1))
	if extraType != 0 {
		s.put(uint32(3), byte(1), encodeToken("odd"), []byte{9, 9, 9, 9, 9, 9, 9})
	}
	s.put(uint32(2), byte(0xFF), uint64(0x55), encodeToken("berlin"), uint32(2), byte(2), encodeToken("truck"), encodeToken("a1"), byte(0), int64(-5))
	s.put(uint32(0), byte(0))
	return s.Bytes()
}

func encryptSample(plain []byte) []byte {
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	w.Write(plain)
	w.Close()
	body := z.Bytes()
	pad := aes.BlockSize - len(body)%aes.BlockSize
	body = append(body, bytes.Repeat([]byte{byte(pad)}, pad)...)
	iv := bytes.Repeat([]byte{7}, 16)
	c, _ := aes.NewCipher(siiKey)
	cipher.NewCBCEncrypter(c, iv).CryptBlocks(body, body)
	out := append([]byte("ScsC"), make([]byte, 32)...)
	out = append(out, iv...)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(plain)))
	return append(out, body...)
}

func TestBinarySave(t *testing.T) {
	for name, data := range map[string][]byte{"plain": sampleBinary(0), "encrypted": encryptSample(sampleBinary(0)), "unknown type": sampleBinary(0x4F)} {
		text, report, err := decodeSiiBytes(data)
		if err != nil || !bytes.Contains(text, []byte("hq_city: berlin")) {
			t.Fatal(name, err, string(text))
		}
		if (name == "unknown type") != (report.skippedSpans == 1 && len(report.unknown) == 1) {
			t.Errorf("%s: report %+v", name, report)
		}
	}
}

func TestDamagedSavesNeverPanic(t *testing.T) {
	good := sampleBinary(0)
	for i := range good {
		decodeSiiBytes(good[:i])
		bad := append([]byte{}, good...)
		bad[i] ^= 0xFF
		decodeSiiBytes(bad)
	}
	enc := encryptSample(good)
	for i := range enc {
		decodeSiiBytes(enc[:i])
	}
}
