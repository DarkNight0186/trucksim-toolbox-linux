package main

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// mod is one entry of the profile's list of active mods.
type mod struct {
	Package    string   `json:"package"`
	Name       string   `json:"name"`
	Version    string   `json:"version"`
	Author     string   `json:"author"`
	Workshop   string   `json:"workshop,omitempty"` // Steam Workshop number
	Path       string   `json:"path,omitempty"`
	Categories []string `json:"categories,omitempty"`
	Made       []string `json:"madeFor,omitempty"` // compatible_versions of its manifest
	Outdated   bool     `json:"outdated"`
	Problem    string   `json:"problem,omitempty"`
	Hidden     bool     `json:"hidden"` // some file names cannot be read
	Files      int      `json:"files"`

	content archive
	def     []string
}

const workshopPrefix = "mod_workshop_package."

func workshopID(pack string) string {
	hexID, ok := strings.CutPrefix(pack, workshopPrefix)
	if !ok {
		return ""
	}
	n, err := strconv.ParseUint(hexID, 16, 64)
	if err != nil {
		return ""
	}
	return strconv.FormatUint(n, 10)
}

// ---- small SII reader: attributes of plain text units ----

var siiAttribute = regexp.MustCompile(`(?m)^\s*([\w.]+)(\[\d*\])?\s*:\s*(?:"((?:[^"\\]|\\.)*)"|([^\s#{}]+))\s*(?:#.*|//.*)?\r?$`)
var siiEscape = regexp.MustCompile(`(?:\\x[0-9a-fA-F]{2})+|\\["\\]`)

func siiText(s string) string {
	return strings.ToValidUTF8(siiEscape.ReplaceAllStringFunc(s, func(m string) string {
		if !strings.HasPrefix(m, `\x`) {
			return m[1:]
		}
		b, _ := hex.DecodeString(strings.ReplaceAll(m, `\x`, ""))
		return string(b)
	}), "\uFFFD")
}

func siiValues(text []byte) map[string][]string {
	out := map[string][]string{}
	for _, m := range siiAttribute.FindAllSubmatch(text, -1) {
		v := string(m[4])
		if v == "" {
			v = siiText(string(m[3]))
		}
		out[string(m[1])] = append(out[string(m[1])], v)
	}
	return out
}

func first(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

// versionFits follows the game: "1.62.*" fits 1.62.1.3, and a mod that names no version fits always.
func versionFits(version string, patterns []string) bool {
	if version == "" || len(patterns) == 0 {
		return true
	}
	have := strings.Split(version, ".")
next:
	for _, p := range patterns {
		for i, part := range strings.Split(strings.TrimSpace(p), ".") {
			if part == "*" {
				return true
			}
			if i >= len(have) || have[i] != part {
				continue next
			}
		}
		return true
	}
	return false
}

// ---- finding mods ----

func modFile(folder, name string) string {
	for _, end := range []string{".scs", ".zip", ""} {
		p := filepath.Join(folder, name+end)
		if _, err := os.Stat(p); err == nil && name != "" {
			return p
		}
	}
	return ""
}

func plainName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}

// workshopContent picks the part of a Workshop folder that this game version loads. versions.sii names one part per version.
func workshopContent(dir, version string) (path string, made []string) {
	text, err := os.ReadFile(filepath.Join(dir, "versions.sii"))
	if err == nil {
		type part struct {
			name string
			made []string
		}
		var parts []part
		for _, unit := range strings.Split(string(text), "package_version_info")[1:] {
			v := siiValues([]byte(unit))
			if n := first(v["package_name"]); plainName(n) {
				parts = append(parts, part{n, v["compatible_versions"]})
			}
		}
		for pass := range 3 {
			for _, p := range parts {
				if pass == 0 && len(p.made) > 0 && version != "" && versionFits(version, p.made) || pass == 1 && len(p.made) == 0 || pass == 2 {
					if f := modFile(dir, p.name); f != "" {
						return f, p.made
					}
				}
			}
		}
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if n := strings.ToLower(e.Name()); strings.HasSuffix(n, ".scs") || strings.HasSuffix(n, ".zip") {
			return filepath.Join(dir, e.Name()), nil
		}
	}
	for _, e := range entries {
		if e.IsDir() && existing(dir, e.Name(), "manifest.sii") != "" {
			return filepath.Join(dir, e.Name()), nil
		}
	}
	if len(entries) > 0 {
		return dir, nil
	}
	return "", nil
}

// locate finds the mod's file.
func (m *mod) locate(d documentFolder, version string) (made []string) {
	if m.Workshop != "" {
		for _, l := range steamLibraries() {
			if m.Path, made = workshopContent(filepath.Join(l, "steamapps/workshop/content", gameApps[d.key], m.Workshop), version); m.Path != "" {
				break
			}
		}
	} else if plainName(m.Package) {
		m.Path = modFile(filepath.Join(d.path, "mod"), m.Package)
	}
	return
}

// inspect opens the mod's file and reads its manifest. The caller closes content.
func (m *mod) inspect(d documentFolder, version string) {
	made := m.locate(d, version)
	if m.Path == "" {
		m.Problem = "missing"
		return
	}
	a, err := openArchive(m.Path)
	if err != nil {
		m.Problem = "unreadable"
		logOnce("mod "+m.Path, "cannot read %s: %v", m.Path, err)
		return
	}
	m.content, m.Hidden = a, !a.complete()
	names := a.names()
	m.Files = len(names)
	for _, n := range names {
		if n = strings.TrimPrefix(n, "base/"); strings.HasPrefix(n, "def/") {
			m.def = append(m.def, n)
		}
	}
	if text, err := a.read("manifest.sii"); err == nil {
		if plain, _, err := decodeSiiBytes(text); err == nil {
			text = plain
		}
		v := siiValues(text)
		if n := first(v["display_name"]); n != "" && (m.Name == "" || m.Name == m.Package) {
			m.Name = n
		}
		if m.Version == "" {
			m.Version = first(v["package_version"])
		}
		if m.Author == "" {
			m.Author = first(v["author"])
		}
		m.Categories, m.Made = v["category"], v["compatible_versions"]
	}
	if len(m.Made) == 0 {
		m.Made = made
	}
	m.Outdated = !versionFits(version, m.Made)
	if m.Name == "" {
		m.Name = m.Package
	}
}

func (m *mod) contains(path string) bool {
	return m.content != nil && (m.content.has(path) || m.content.has("base/"+path))
}

// ---- profiles ----

type profile struct {
	Name string `json:"name"`
	mods []*mod // lowest priority first, as the game stores them
	at   int64
}

func readProfiles(d documentFolder) (out []profile) {
	folders, _ := filepath.Glob(filepath.Join(d.path, "profiles/*"))
	more, _ := filepath.Glob(filepath.Join(d.path, "steam_profiles/*"))
	folders = append(folders, more...)
	for _, root := range steamRoots() {
		more, _ := filepath.Glob(filepath.Join(root, "userdata/*", gameApps[d.key], "remote/profiles/*"))
		folders = append(folders, more...)
	}
	for _, f := range folders {
		file := existing(f, "profile.sii")
		if file == "" {
			continue
		}
		text, _, err := decodeSii(file)
		if err != nil {
			logOnce(file, "cannot read %s: %v", file, err)
			continue
		}
		p := profile{Name: decodeName(filepath.Base(f))}
		if s, err := os.Stat(file); err == nil {
			p.at = s.ModTime().UnixMilli()
		}
		for _, v := range siiValues(text)["active_mods"] {
			pack, name, ok := strings.Cut(v, "|")
			if ok {
				p.mods = append(p.mods, &mod{Package: pack, Name: name, Workshop: workshopID(pack)})
			}
		}
		out = append(out, p)
	}
	return
}
