package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	gameFolders = map[string]string{"ets2": "Euro Truck Simulator 2", "ats": "American Truck Simulator"}
	gameApps    = map[string]string{"ets2": "227300", "ats": "270880"}
	gameProcess = map[string]string{"eurotrucks2": "ets2", "amtrucks": "ats", "eurotrucks2.exe": "ets2", "amtrucks.exe": "ats"}
)

// gameInfo describes the running game process.
type gameInfo struct {
	pid     int
	key     string
	proton  bool
	started time.Time // zero when unknown
	home    string    // the folder that holds "Euro Truck Simulator 2"
	prefix  string    // Wine prefix, Proton only
}

type gameWatch struct {
	mu      sync.Mutex
	scanned time.Time
	current *gameInfo
	homes   map[string]documentFolder // where the games of this session kept their documents, also with -homedir
}

var game = &gameWatch{}

func (g *gameWatch) info() *gameInfo {
	g.mu.Lock()
	defer g.mu.Unlock()
	pause := time.Second
	if g.current == nil {
		pause = 3 * time.Second // looking for a new game reads the name of every process
	}
	if time.Since(g.scanned) > pause {
		g.scan()
		g.scanned = time.Now()
	}
	return g.current
}

func (g *gameWatch) running() bool { return g.info() != nil }

func (g *gameWatch) knownHomes() (out []documentFolder) {
	g.info()
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, k := range sortedKeys(g.homes) {
		out = append(out, g.homes[k])
	}
	return
}

func processName(pid int) string {
	b, _ := os.ReadFile(procPath(pid, "comm"))
	return strings.TrimSpace(string(b))
}

func procPath(pid int, file string) string { return "/proc/" + strconv.Itoa(pid) + "/" + file }

func (g *gameWatch) scan() {
	if g.current != nil && gameProcess[processName(g.current.pid)] == g.current.key {
		return
	}
	previous := g.current
	g.current = nil
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		name := processName(pid)
		if key, ok := gameProcess[name]; ok {
			g.current = describeGame(pid, key, strings.HasSuffix(name, ".exe"))
			if g.homes == nil {
				g.homes = map[string]documentFolder{}
			}
			kind := map[bool]string{true: "Proton", false: "native"}[g.current.proton]
			g.homes[key+kind] = documentFolder{key: key, path: g.current.home, kind: kind}
			logf("%s detected (%s); documents: %s", strings.ToUpper(key), map[bool]string{true: "Proton", false: "native"}[g.current.proton],
				filepath.Join(g.current.home, gameFolders[key]))
			return
		}
	}
	if previous != nil {
		logf("%s closed", strings.ToUpper(previous.key))
	}
}

func describeGame(pid int, key string, proton bool) *gameInfo {
	i := &gameInfo{pid: pid, key: key, proton: proton, started: processStart(pid)}
	env := map[string]string{}
	if b, err := os.ReadFile(procPath(pid, "environ")); err == nil {
		for _, kv := range bytes.Split(b, []byte{0}) {
			if k, v, ok := strings.Cut(string(kv), "="); ok {
				env[k] = v
			}
		}
	}
	if proton {
		if p := env["STEAM_COMPAT_DATA_PATH"]; p != "" {
			i.prefix = filepath.Join(p, "pfx")
		} else if p := env["WINEPREFIX"]; p != "" {
			i.prefix = p
		} else if env["HOME"] != "" {
			i.prefix = filepath.Join(env["HOME"], ".wine")
		}
		i.home = prefixDocuments(i.prefix, key)
	} else if d := env["XDG_DATA_HOME"]; d != "" {
		i.home = d
	} else if h := env["HOME"]; h != "" {
		i.home = filepath.Join(h, ".local/share")
	}
	if b, err := os.ReadFile(procPath(pid, "cmdline")); err == nil {
		if dir := homeDirArgument(strings.Split(string(b), "\x00")); dir != "" {
			if proton {
				dir = unixPath(i.prefix, dir)
			}
			i.home = dir
		}
	}
	if i.home == "" {
		user, _ := os.UserHomeDir()
		i.home = filepath.Join(user, ".local/share")
	}
	return i
}

// homeDirArgument finds the game's -homedir option.
func homeDirArgument(args []string) string {
	dir := ""
	for n, a := range args {
		if strings.EqualFold(a, "-homedir") && n+1 < len(args) {
			dir = strings.TrimRight(args[n+1], `/\`)
		}
	}
	if strings.HasPrefix(dir, "/") || len(dir) >= 2 && dir[1] == ':' {
		return dir
	}
	return ""
}

func unixPath(prefix, path string) string {
	if len(path) < 2 || path[1] != ':' {
		return path
	}
	return filepath.Join(prefix, "dosdevices", strings.ToLower(path[:2]), strings.ReplaceAll(path[2:], `\`, "/"))
}

func prefixDocuments(prefix, key string) string {
	found, _ := filepath.Glob(filepath.Join(prefix, "drive_c/users/*/Documents", gameFolders[key]))
	if len(found) > 0 {
		return filepath.Dir(found[0])
	}
	return filepath.Join(prefix, "drive_c/users/steamuser/Documents")
}

func processStart(pid int) time.Time {
	stat, err := os.ReadFile(procPath(pid, "stat"))
	if err != nil {
		return time.Time{}
	}
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	if len(fields) < 20 {
		return time.Time{}
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return time.Time{}
	}
	system, _ := os.ReadFile("/proc/stat")
	_, rest, ok := strings.Cut(string(system), "\nbtime ")
	if !ok {
		return time.Time{}
	}
	boot, err := strconv.ParseInt(strings.Fields(rest)[0], 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(boot+ticks/100, 0) // USER_HZ is 100 on x86-64
}

// documentFolder is one place where a game keeps its profiles, mods and logs. Native, Flatpak and Proton copies each have their own.
type documentFolder struct {
	key, path, kind string
	at              time.Time // when the log was written
}

func documentFolders() (out []documentFolder) {
	user, _ := os.UserHomeDir()
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(user, ".local/share")
	}
	seen := map[string]bool{}
	for _, key := range []string{"ets2", "ats"} {
		add := func(home, kind string) {
			path := filepath.Join(home, gameFolders[key])
			if real, err := filepath.EvalSymlinks(path); err == nil && !seen[real] {
				seen[real] = true
				d := documentFolder{key: key, path: path, kind: kind}
				if s, err := os.Stat(filepath.Join(path, "game.log.txt")); err == nil {
					d.at = s.ModTime()
				}
				out = append(out, d)
			}
		}
		for _, h := range game.knownHomes() {
			if h.key == key {
				add(h.path, h.kind)
			}
		}
		add(data, "native")
		add(filepath.Join(user, ".var/app/com.valvesoftware.Steam/.local/share"), "Flatpak")
		add(filepath.Join(user, ".var/app/com.valvesoftware.Steam/data"), "Flatpak")
		for _, l := range steamLibraries() {
			add(prefixDocuments(filepath.Join(l, "steamapps/compatdata", gameApps[key], "pfx"), key), "Proton")
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].at.After(out[b].at) })
	return
}

// ---- Steam ----

// steamRoots lists every Steam data folder: a PC can have the normal and the Flatpak version side by side.
func steamRoots() (out []string) {
	user, _ := os.UserHomeDir()
	const flatpak = ".var/app/com.valvesoftware.Steam/"
	seen := map[string]bool{}
	for _, p := range []string{".steam/root", ".steam/steam", ".local/share/Steam", ".steam/debian-installation", flatpak + ".local/share/Steam",
		flatpak + "data/Steam", flatpak + ".steam/root", flatpak + ".steam/steam", "snap/steam/common/.local/share/Steam"} {
		r, err := filepath.EvalSymlinks(filepath.Join(user, p))
		if err != nil || seen[r] {
			continue
		}
		if s, err := os.Stat(filepath.Join(r, "steamapps")); err == nil && s.IsDir() {
			seen[r] = true
			out = append(out, r)
		}
	}
	return
}

var libraryPath = regexp.MustCompile(`"path"\s+"([^"]+)"`)

var libraries struct {
	sync.Mutex
	at   time.Time
	list []string
}

// steamLibraries is asked for several times with every look of the page, so it remembers the answer for a moment.
func steamLibraries() []string {
	libraries.Lock()
	defer libraries.Unlock()
	if libraries.at.IsZero() || time.Since(libraries.at) > 5*time.Second {
		libraries.list, libraries.at = readLibraries(), time.Now()
	}
	return libraries.list
}

func forgetLibraries() {
	libraries.Lock()
	libraries.at = time.Time{}
	libraries.Unlock()
}

func readLibraries() (out []string) {
	seen := map[string]bool{}
	add := func(l string) {
		if !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	for _, root := range steamRoots() {
		add(root)
		for _, file := range []string{"steamapps/libraryfolders.vdf", "config/libraryfolders.vdf"} {
			vdf, _ := os.ReadFile(filepath.Join(root, file))
			for _, m := range libraryPath.FindAllStringSubmatch(string(vdf), -1) {
				add(strings.ReplaceAll(m[1], `\\`, `\`))
			}
		}
	}
	// A game found by the search lies in a library too: mods and Proton folders are next to it.
	for _, g := range savedGames() {
		if common := filepath.Dir(g); filepath.Base(common) == "common" && filepath.Base(filepath.Dir(common)) == "steamapps" {
			add(filepath.Dir(filepath.Dir(common)))
		}
	}
	return
}
