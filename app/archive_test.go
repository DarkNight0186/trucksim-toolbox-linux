package main

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCityHash(t *testing.T) {
	if h := cityHash64([]byte("käsefondue.txt")); h != 8645157520230346068 {
		t.Error(h)
	}
}

// sampleV2 is a version 2 archive with one plain and one compressed file.
func sampleV2() []byte {
	le := binary.LittleEndian
	pack := func(b []byte) []byte {
		var z bytes.Buffer
		w := zlib.NewWriter(&z)
		w.Write(b)
		w.Close()
		return z.Bytes()
	}
	listing := func(names ...string) []byte {
		b := le.AppendUint32(nil, uint32(len(names)))
		for _, n := range names {
			b = append(b, byte(len(n)))
		}
		return append(b, strings.Join(names, "")...)
	}
	body, table, meta := make([]byte, 64), []byte{}, []byte{}
	add := func(path string, content []byte, kind byte, compress bool) {
		stored, flag := content, uint32(0)
		if compress {
			stored, flag = pack(content), 1<<28
		}
		table = le.AppendUint64(table, cityHash64([]byte(path)))
		table = le.AppendUint32(table, uint32(len(meta)/4))
		table = le.AppendUint32(table, 1)
		meta = append(meta, 0, 0, 0, kind)
		for _, v := range []uint32{uint32(len(stored)) | flag, uint32(len(content)), 0, uint32(len(body) / 16)} {
			meta = le.AppendUint32(meta, v)
		}
		body = append(body, stored...)
		body = append(body, make([]byte, 16-len(body)%16)...)
	}
	add("", listing("/somedir", "plain.txt"), 129, false)
	add("somedir", listing("long.txt"), 129, true)
	add("plain.txt", []byte("my hovercraft"), 128, false)
	add("somedir/long.txt", bytes.Repeat([]byte("eels "), 600), 128, true)
	t, m := pack(table), pack(meta)
	head := append([]byte("SCS#\x02\x00\x00\x00CITY"), 0, 0, 0, 0)
	le.PutUint32(head[12:], 4)
	head = le.AppendUint32(head, uint32(len(t)))
	head = le.AppendUint32(head, uint32(len(meta)/4))
	head = le.AppendUint32(head, uint32(len(m)))
	head = le.AppendUint64(head, uint64(len(body)))
	head = le.AppendUint64(head, uint64(len(body)+len(t)))
	copy(body, head)
	return append(append(body, t...), m...)
}

func TestHashFSv2(t *testing.T) {
	p := filepath.Join(t.TempDir(), "m.scs")
	os.WriteFile(p, sampleV2(), 0644)
	a, err := openArchive(p)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if !a.has("plain.txt") || !a.has("somedir/long.txt") || a.has("somedir") || a.has("nope") || !a.complete() || len(a.names()) != 2 {
		t.Error(a.names())
	}
	if b, err := a.read("somedir/long.txt"); err != nil || len(b) != 3000 {
		t.Error(len(b), err)
	}
}

// writeV1 packs files the way the old scs_packer did.
func writeV1(path string, files map[string]string, listings bool) {
	var body bytes.Buffer
	var table bytes.Buffer
	n := 0
	add := func(name, text string, flags uint32) {
		binary.Write(&table, binary.LittleEndian, []uint64{cityHash64([]byte(name)), uint64(20 + body.Len())})
		binary.Write(&table, binary.LittleEndian, []uint32{flags, 0, uint32(len(text)), uint32(len(text))})
		body.WriteString(text)
		n++
	}
	dirs := map[string]map[string]bool{}
	for name, text := range files {
		add(name, text, 0)
		child := name
		mark := ""
		for {
			dir := filepath.Dir(child)
			if dir == "." {
				dir = ""
			}
			if dirs[dir] == nil {
				dirs[dir] = map[string]bool{}
			}
			dirs[dir][mark+filepath.Base(child)] = true
			if dir == "" {
				break
			}
			child, mark = dir, "*"
		}
	}
	for dir, names := range dirs {
		if listings {
			text := ""
			for _, n := range sortedKeys(names) {
				text += n + "\n"
			}
			add(dir, text, 1)
		}
	}
	var out bytes.Buffer
	out.WriteString("SCS#\x01\x00\x00\x00CITY")
	binary.Write(&out, binary.LittleEndian, uint32(n))
	// The header is 24 bytes long; keep the body right behind it.
	binary.Write(&out, binary.LittleEndian, uint64(24+body.Len()))
	all := out.Bytes()
	rows := table.Bytes()
	for i := 8; i < len(rows); i += 32 {
		binary.LittleEndian.PutUint64(rows[i:], binary.LittleEndian.Uint64(rows[i:])+4)
	}
	os.WriteFile(path, append(append(all, body.Bytes()...), rows...), 0644)
}

func writeZip(path string, files map[string]string) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, n := range sortedKeys(files) {
		w, _ := z.Create(n)
		w.Write([]byte(files[n]))
	}
	z.Close()
	os.WriteFile(path, b.Bytes(), 0644)
}

func TestHashFSv1(t *testing.T) {
	files := map[string]string{"manifest.sii": "SiiNunit", "def/company/adm.sii": "x", "a/file/with/a/path/that/is/longer/than/sixty-four/characters/in/total/end.sii": "y"}
	for _, listings := range []bool{true, false} {
		p := filepath.Join(t.TempDir(), "m.scs")
		writeV1(p, files, listings)
		a, err := openArchive(p)
		if err != nil {
			t.Fatal(err)
		}
		for n, want := range files {
			if b, err := a.read(n); err != nil || string(b) != want {
				t.Error(n, string(b), err)
			}
		}
		if a.complete() != listings || listings && len(a.names()) != 3 {
			t.Error(listings, a.complete(), a.names())
		}
		a.Close()
	}
}

func TestDamagedArchivesNeverPanic(t *testing.T) {
	good := sampleV2()
	p := filepath.Join(t.TempDir(), "m.scs")
	try := func(b []byte) {
		os.WriteFile(p, b, 0644)
		if a, err := openArchive(p); err == nil {
			for _, n := range a.names() {
				a.read(n)
			}
			a.Close()
		}
	}
	for i := 0; i < len(good); i += 7 {
		try(good[:i])
		bad := append([]byte{}, good...)
		bad[i] ^= 0xFF
		try(bad)
	}
}

func TestLockedZip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "m.scs")
	writeZip(p, map[string]string{"def/a.sii": "hello hello hello hello"})
	b, _ := os.ReadFile(p)
	// Set the "encrypted" flag in both headers, as some mods do.
	for _, sig := range []struct {
		mark string
		at   int
	}{{"PK\x03\x04", 6}, {"PK\x01\x02", 8}} {
		b[bytes.Index(b, []byte(sig.mark))+sig.at] |= 1
	}
	os.WriteFile(p, b, 0644)
	a, err := openArchive(p)
	if err != nil {
		t.Fatal(err)
	}
	if x, err := a.read("def/a.sii"); err != nil || string(x) != "hello hello hello hello" {
		t.Error(string(x), err)
	}
}

// A folder that lists itself many times must not keep the check busy for ever.
func TestEndlessFolders(t *testing.T) {
	f, _ := os.Create(filepath.Join(t.TempDir(), "x"))
	defer f.Close()
	f.WriteString("*a\n*b\n")
	a := &hashArchive{f: f, version: 1, entries: map[uint64][]hashEntry{}}
	dir := []hashEntry{{dir: true, size: 6}}
	names := []string{""}
	for depth := 0; depth < 14; depth++ {
		var next []string
		for _, n := range names {
			a.entries[a.hash(n)] = dir
			next = append(next, strings.TrimPrefix(n+"/a", "/"), strings.TrimPrefix(n+"/b", "/"))
		}
		names = next
	}
	if len(a.names()) != 0 {
		t.Error(a.names())
	}
}
