package main

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Mods come as folders, zip files or SCS's own HashFS archives (versions 1 and 2), the last two both named .scs.
// The HashFS formats follow TruckLib.HashFs by sk-zk.

const maxEntry = 32 << 20

type archive interface {
	names() []string          // without a leading slash
	list(dir string) []string // the files right inside a folder, without its name
	has(path string) bool
	read(path string) ([]byte, error)
	complete() bool // false when the archive hides names of its files
	Close() error
}

var errNoFile = errors.New("no such file in the archive")

func openArchive(path string) (archive, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return openFolder(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	head := make([]byte, 64)
	n, _ := io.ReadFull(f, head)
	if n >= 20 && string(head[:4]) == "SCS#" {
		a, err := openHashFS(f, head[:n], info.Size())
		if err != nil {
			f.Close()
			return nil, err
		}
		return a, nil
	}
	a, err := openZip(f, info.Size())
	if err != nil {
		f.Close()
		return nil, err
	}
	return a, nil
}

func inside(names []string, dir string) (out []string) {
	for _, n := range names {
		if rest, ok := strings.CutPrefix(n, dir+"/"); ok && !strings.Contains(rest, "/") {
			out = append(out, rest)
		}
	}
	return
}

// ---- folder ----

type folderArchive struct {
	root  string
	files map[string]string
}

func openFolder(root string) (archive, error) {
	a := &folderArchive{root, map[string]string{}}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(root, path)
			a.files[strings.ToLower(filepath.ToSlash(rel))] = path
		}
		return nil
	})
	return a, err
}

func (a *folderArchive) names() []string          { return sortedKeys(a.files) }
func (a *folderArchive) list(dir string) []string { return inside(a.names(), dir) }
func (a *folderArchive) has(path string) bool     { return a.files[path] != "" }
func (a *folderArchive) complete() bool           { return true }
func (a *folderArchive) Close() error             { return nil }
func (a *folderArchive) read(path string) ([]byte, error) {
	real := a.files[path]
	if real == "" {
		return nil, errNoFile
	}
	info, err := os.Stat(real)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxEntry {
		return nil, errors.New("too large")
	}
	return os.ReadFile(real)
}

// ---- zip ----

type zipArchive struct {
	f     *os.File
	files map[string]*zip.File
}

func openZip(f *os.File, size int64) (archive, error) {
	z, err := zip.NewReader(f, size)
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return nil, err
	}
	a := &zipArchive{f, map[string]*zip.File{}}
	for _, e := range z.File {
		name := strings.ToLower(strings.TrimLeft(strings.ReplaceAll(e.Name, `\`, "/"), "/"))
		if name != "" && !strings.HasSuffix(name, "/") {
			a.files[name] = e
		}
	}
	return a, nil
}

func (a *zipArchive) names() []string          { return sortedKeys(a.files) }
func (a *zipArchive) list(dir string) []string { return inside(a.names(), dir) }
func (a *zipArchive) has(path string) bool     { return a.files[path] != nil }
func (a *zipArchive) complete() bool           { return true }
func (a *zipArchive) Close() error             { return a.f.Close() }

// read ignores the encryption flag and odd method numbers that some mods set to confuse zip tools; the game ignores them too.
func (a *zipArchive) read(path string) ([]byte, error) {
	e := a.files[path]
	if e == nil {
		return nil, errNoFile
	}
	r, err := e.OpenRaw()
	if err != nil {
		return nil, err
	}
	if e.UncompressedSize64 == e.CompressedSize64 && e.Method == zip.Store {
		return limited(r)
	}
	return limited(flate.NewReader(r))
}

func limited(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxEntry+1))
	if err == nil && len(b) > maxEntry {
		err = errors.New("too large")
	}
	return b, err
}

// ---- HashFS ----

type hashEntry struct {
	offset, size, packed int64
	dir, compressed      bool
}

type hashArchive struct {
	f       *os.File
	version int
	salt    uint16
	entries map[uint64][]hashEntry
	paths   map[string]bool // filled by the first look at the names: the game's own archives have hundreds of thousands
	files   int
}

func openHashFS(f *os.File, head []byte, size int64) (archive, error) {
	le := binary.LittleEndian
	a := &hashArchive{f: f, version: int(le.Uint16(head[4:])), salt: le.Uint16(head[6:]), entries: map[uint64][]hashEntry{}}
	if string(head[8:12]) != "CITY" {
		return nil, fmt.Errorf("unknown hash method %q", head[8:12])
	}
	count := int64(le.Uint32(head[12:]))
	var err error
	switch {
	case a.version == 1 && len(head) >= 24:
		err = a.tableV1(count, int64(le.Uint64(head[16:])), size)
	case a.version == 2 && len(head) >= 44:
		err = a.tableV2(count, head, size)
	default:
		err = fmt.Errorf("unknown archive version %d", a.version)
	}
	if err != nil {
		return nil, err
	}
	for _, es := range a.entries {
		if !es[0].dir {
			a.files++
		}
	}
	return a, nil
}

func (a *hashArchive) look() {
	if a.paths != nil {
		return
	}
	a.paths = map[string]bool{}
	a.walk("", 0, map[string]bool{})
	// Many mods leave the listings out; the manifest is nearly always there.
	if a.has("manifest.sii") {
		a.paths["manifest.sii"] = true
	}
}

func (a *hashArchive) list(dir string) (out []string) {
	for _, e := range a.entries[a.hash(dir)] {
		if b, err := a.content(e); e.dir && err == nil {
			for _, n := range a.listing(b) {
				if n[0] != '*' && n[0] != '/' {
					out = append(out, n)
				}
			}
		}
	}
	return
}

func (a *hashArchive) section(at, n, size int64) ([]byte, error) {
	if at < 0 || n < 0 || n > 256<<20 || at+n > size {
		return nil, errors.New("the archive is damaged")
	}
	b := make([]byte, n)
	_, err := a.f.ReadAt(b, at)
	return b, err
}

func (a *hashArchive) tableV1(count, start, size int64) error {
	b, err := a.section(start, count*32, size)
	if err != nil {
		if b, err = a.section(size-count*32, count*32, size); err != nil {
			return err
		}
	}
	le := binary.LittleEndian
	for ; len(b) >= 32; b = b[32:] {
		flags := le.Uint32(b[16:])
		h := le.Uint64(b)
		a.entries[h] = append(a.entries[h], hashEntry{offset: int64(le.Uint64(b[8:])), size: int64(le.Uint32(b[24:])), packed: int64(le.Uint32(b[28:])),
			dir: flags&1 != 0, compressed: flags&2 != 0})
	}
	return nil
}

func (a *hashArchive) tableV2(count int64, head []byte, size int64) error {
	le := binary.LittleEndian
	unpack := func(at, n uint64) ([]byte, error) {
		b, err := a.section(int64(at), int64(n), size)
		if err != nil {
			return nil, err
		}
		z, err := zlib.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		b, err = io.ReadAll(io.LimitReader(z, 256<<20))
		return b, err
	}
	table, err := unpack(le.Uint64(head[28:]), uint64(le.Uint32(head[16:])))
	if err != nil {
		return err
	}
	meta, err := unpack(le.Uint64(head[36:]), uint64(le.Uint32(head[24:])))
	if err != nil {
		return err
	}
	for ; len(table) >= 16; table = table[16:] {
		at, chunks := int(le.Uint32(table[8:]))*4, int(le.Uint16(table[12:]))
		h := le.Uint64(table)
		if chunks == 0 || at+chunks*4 > len(meta) {
			continue
		}
		kind := meta[at+3]
		at += chunks * 4
		e := hashEntry{dir: kind == 129, size: -1} // other kinds, such as textures, only matter by being there
		if (kind == 128 || kind == 129) && at+16 <= len(meta) {
			packed, plain := le.Uint32(meta[at:]), le.Uint32(meta[at+4:])
			e.packed, e.size, e.compressed = int64(packed&0x0FFFFFFF), int64(plain&0x0FFFFFFF), packed>>28&1 != 0
			e.offset = int64(le.Uint32(meta[at+12:])) * 16
		}
		a.entries[h] = append(a.entries[h], e)
	}
	return nil
}

func (a *hashArchive) hash(path string) uint64 {
	if a.salt != 0 {
		path = strconv.Itoa(int(a.salt)) + path
	}
	return cityHash64([]byte(path))
}

func (a *hashArchive) content(e hashEntry) ([]byte, error) {
	if e.size < 0 || e.size > maxEntry {
		return nil, errors.New("not readable")
	}
	n := e.size
	if e.compressed {
		n = e.packed
	}
	if n > maxEntry {
		return nil, errors.New("too large")
	}
	b := make([]byte, n)
	if _, err := a.f.ReadAt(b, e.offset); err != nil {
		return nil, err
	}
	if !e.compressed {
		return b, nil
	}
	z, err := zlib.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return limited(z)
}

// walk follows the folder listings, which are the only place where names are written out.
func (a *hashArchive) walk(dir string, depth int, seen map[string]bool) {
	if depth > 40 || len(a.paths) > 2_000_000 || len(seen) > 500_000 || seen[dir] {
		return
	}
	seen[dir] = true
	for _, e := range a.entries[a.hash(dir)] {
		if !e.dir {
			continue
		}
		b, err := a.content(e)
		if err != nil {
			continue
		}
		for _, name := range a.listing(b) {
			sub := name[0] == '*' || name[0] == '/'
			path := strings.TrimLeft(name, "*/")
			if path == "" {
				continue
			}
			if dir != "" {
				path = dir + "/" + path
			}
			if sub {
				a.walk(path, depth+1, seen)
			} else {
				a.paths[path] = true
			}
		}
	}
}

func (a *hashArchive) listing(b []byte) (out []string) {
	if a.version == 1 {
		return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\r' || r == '\n' })
	}
	if len(b) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(b))
	if n < 0 || n > len(b)-4 {
		return nil
	}
	lengths, rest := b[4:4+n], b[4+n:]
	for _, l := range lengths {
		if int(l) > len(rest) {
			break
		}
		if l > 0 {
			out = append(out, string(rest[:l]))
		}
		rest = rest[l:]
	}
	return
}

func (a *hashArchive) names() []string { a.look(); return sortedKeys(a.paths) }
func (a *hashArchive) has(path string) bool {
	es := a.entries[a.hash(path)]
	return len(es) > 0 && !es[0].dir
}
func (a *hashArchive) complete() bool { a.look(); return len(a.paths) >= a.files }
func (a *hashArchive) Close() error   { return a.f.Close() }
func (a *hashArchive) read(path string) ([]byte, error) {
	for _, e := range a.entries[a.hash(path)] {
		if !e.dir {
			return a.content(e)
		}
	}
	return nil, errNoFile
}
