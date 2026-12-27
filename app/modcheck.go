package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The check reads what the game wrote down, finds the mods behind the error messages and says how sure that is.
// It changes nothing.

type logLine struct {
	at   float64 // seconds since the start
	tag  string  // ERROR, WARNING or empty
	text string
}

type gameLogFile struct {
	lines   []logLine
	version string
	active  []*mod
	ended   bool
	started time.Time
	plugins []string
}

var (
	lineSyntax    = regexp.MustCompile(`^(\d+):(\d\d):(\d\d\.\d+) : (?:<(ERROR|WARNING)> ?)?(.*)$`)
	versionSyntax = regexp.MustCompile(` init ver\.(\d+(?:\.\d+)+)`)
	activeHeader  = regexp.MustCompile(`^\[mods\] Active \d+ mods? `)
	activeSyntax  = regexp.MustCompile(`^\[mods\] Active (?:workshop mod ID (\d+)|local mod (.+?)) \(name: (.*), version: (.*?), author: (.*)\)$`)
	endSyntax     = regexp.MustCompile(`^(?:quit|exit)$|^\[sys\] process.* shutdown`)
	createdSyntax = regexp.MustCompile(`log created on : \w+ +(\w+) +(\d+) +(\d+) +@ +(\d+:\d+:\d+)`)
	pluginSyntax  = regexp.MustCompile(`^loading '([^']+)' '[^']*[/\\]plugins[/\\]`)
)

const maxLog = 128 << 20

func readGameLog(path string) (*gameLogFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var data []byte
	if info.Size() <= maxLog {
		data, err = io.ReadAll(io.LimitReader(f, maxLog))
	} else {
		// A log flooded with errors: the start has the version and the mods, the end has the crash.
		const start = 16 << 20
		data = make([]byte, maxLog)
		if _, err = f.ReadAt(data[:start], 0); err == nil {
			_, err = f.ReadAt(data[start:], info.Size()-(maxLog-start))
		}
	}
	if err != nil {
		return nil, err
	}
	return parseGameLog(data), nil
}

func parseGameLog(data []byte) *gameLogFile {
	g := &gameLogFile{}
	if m := createdSyntax.FindSubmatch(data[:min(len(data), 4096)]); m != nil {
		g.started, _ = time.ParseInLocation("January 2 2006 15:04:05", string(bytes.Join(m[1:], []byte(" "))), time.Local)
	}
	for _, l := range strings.Split(string(data), "\n") {
		l = strings.ToValidUTF8(strings.TrimRight(l, "\r "), "\uFFFD")
		m := lineSyntax.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		h, _ := strconv.Atoi(m[1])
		min, _ := strconv.Atoi(m[2])
		s, _ := strconv.ParseFloat(m[3], 64)
		line := logLine{at: float64(h*3600+min*60) + s, tag: m[4], text: m[5]}
		g.lines = append(g.lines, line)
		if g.version == "" && strings.Contains(line.text, " init ver.") {
			if v := versionSyntax.FindStringSubmatch(line.text); v != nil {
				g.version = v[1]
			}
		}
		if !strings.HasPrefix(line.text, "[mods]") {
			// nothing about the mods
		} else if activeHeader.MatchString(line.text) {
			g.active = nil // another profile was loaded; the last one counts
		} else if a := activeSyntax.FindStringSubmatch(line.text); a != nil {
			mod := &mod{Package: a[2], Name: a[3], Version: a[4], Author: a[5], Workshop: a[1]}
			if n, err := strconv.ParseUint(a[1], 10, 64); err == nil {
				mod.Package = fmt.Sprintf("%s%016X", workshopPrefix, n)
			}
			g.active = append(g.active, mod)
		}
		if strings.HasPrefix(line.text, "loading ") {
			if p := pluginSyntax.FindStringSubmatch(line.text); p != nil {
				g.plugins = append(g.plugins, p[1])
			}
		}
	}
	for _, l := range g.lines[max(0, len(g.lines)-40):] {
		g.ended = g.ended || endSyntax.MatchString(l.text)
	}
	return g
}

// ---- what messages mean ----

type rule struct {
	id           string
	match        *regexp.Regexp
	title        string
	explain, fix string
	weight       float64 // how likely it is that this ends the game
}

func re(s string) *regexp.Regexp { return regexp.MustCompile(`(?i)` + s) }

// The first rule that matches wins.
var rules = []rule{
	{"gone", re(`disappeared from hard drive`), "A Workshop mod is active but not on this PC", "The profile uses a Workshop mod that Steam has removed or not finished downloading.",
		"Subscribe to it again and let Steam finish, or take it out in the game's Mod Manager.", 3},
	{"archive", re(`\[(?:zipfs|hashfs)\].*(?:corrupt|damaged|invalid|fail|unable|error|unsupported)|(?:corrupt|damaged|invalid|unsupported).*\.(?:scs|zip)\b`), "A mod file is damaged",
		"The game could not read a mod's file. The download may have stopped halfway, or the file was packed for a different game version.", "Delete the file and download it again.", 4},
	{"company", re(`company\.permanent|permanent company data`), "A company is missing from the map", "A map or company mod expects a company that no active mod provides. This is a common crash when a map loads or a job starts.",
		"Check that every part of the map is active, that all parts belong to the same version, and that they are in the order the author gives.", 4},
	{"ferry", re(`\bferry\b`), "A ferry connection is missing", "A map expects a port that no active mod provides, mostly because a part of a map or a link between two maps is missing.",
		"Check that every part of the map and its connectors are active and belong to the same version.", 1.5},
	{"graphics", re(`\[(?:dx9|dx11|dx12|gl|ogl|gfx|vk|vulkan|opengl)\]|vertex buffer|video memory|device lost|device removed`), "A problem with graphics", "The graphics driver refused something. This can be a full video memory, the driver itself, or very large textures in a mod.",
		"Lower the texture quality and mirror settings, update the graphics driver, and try without large graphics mods.", 2},
	{"memory", re(`out of memory|failed to allocate|unable to allocate|memory pool`), "The game ran out of memory", "Large maps and many mods together need more memory than the game had set aside.",
		"Close other programs, or run with fewer large mods.", 3},
	{"map", re(`prefab|sector|instance cluster|road look|road_look|\[map\]|map item|\bitem 0x|spawn point`), "Map data does not fit", "Two maps, or a map and the game version, disagree about the same place. The game can crash when you get near it.",
		"Check the map's version against your game version, and the order of the map mods. Keep maps at the bottom unless the author says otherwise.", 2.5},
	{"model", re(`model descriptor|model geometry|\.pm[dgacb]\b|\bmodel\b`), "A 3D model is missing or broken", "A truck, trailer or building uses a model that is missing or was made for a different game version.",
		"Update the mod. If you drive or own the vehicle, change to a standard truck and trailer before you remove the mod.", 2.5},
	{"texture", re(`\.(?:tobj|dds|mat)\b|texture|material|shader|\beffect\b`), "A texture or material is missing", "This mostly shows as black, white or pink surfaces and rarely ends the game.", "Update the mod. It does no harm while the game runs.", 0.5},
	{"sound", re(`\.bank\b|\.soundref|sound|fmod`), "A sound is missing", "Something stays silent. This rarely ends the game.", "Update the mod, or ignore it.", 0.3},
	{"accessory", re(`accessor(?:y|ies)|/def/vehicle/`), "A vehicle part does not fit", "A part of a truck or trailer is missing or was made for another game version. The game can crash when the vehicle is shown in the garage or the dealer.",
		"Update the mod, and sell or change the vehicle before you remove it.", 1.8},
	{"attribute", re(`unknown attribute`), "A mod uses settings that this game version does not know", "The mod was written for another game version. The game skips these settings.", "Look for an update. It mostly does no harm.", 0.2},
	{"file", re(`failed to open|can ?not open|unable to open|not found|does not exist|missing file`), "A file is missing", "Something refers to a file that neither the game nor an active mod contains.", "Check that the mod is complete, including any base pack it needs, and up to date.", 1},
	{"unit", re(`\bunit\b|\bunable to (?:find|resolve)|link pointer|dangling`), "A definition is missing or broken", "A mod refers to something that does not exist, mostly because another mod or DLC is missing or a version does not fit.",
		"Check the mod's page for required mods and DLCs.", 1.2},
	{"other", re(`.`), "Other errors", "Messages that this program has no explanation for.", "Search the web for the exact message.", 0.5},
}

// Messages that have nothing to do with mods.
var harmless = re(`^\[(?:sdk|steam|net|http|curl|online|telemetry|di8|input|trackir|hid|joy|evdev|sdl)\]|trackir|steamworks|achievement`)

type finding struct {
	Rule    string   `json:"rule"`
	Title   string   `json:"title"`
	Explain string   `json:"explain"`
	Fix     string   `json:"fix"`
	Count   int      `json:"count"`
	AtEnd   bool     `json:"atEnd"`
	Mods    []string `json:"mods"`
	Lines   []string `json:"lines"`

	weight float64
}

type suspect struct {
	Name    string   `json:"name"`
	Reasons []string `json:"reasons"`

	score float64
	index int
}

type conflict struct {
	Winner string   `json:"winner"`
	Loser  string   `json:"loser"`
	Count  int      `json:"count"`
	Files  []string `json:"files"`
}

type checkResult struct {
	Game      string     `json:"game"`
	Kind      string     `json:"kind"`
	Folder    string     `json:"folder"`
	Version   string     `json:"version"`
	LogAt     int64      `json:"logAt"`
	Profile   string     `json:"profile"`
	Outcome   string     `json:"outcome"` // crashed, stopped, closed, running, nolog
	Level     string     `json:"level"`   // likely, possible, unknown, ok
	Headline  string     `json:"headline"`
	Text      string     `json:"text"`
	Steps     []string   `json:"steps"`
	Suspects  []suspect  `json:"suspects"`
	Findings  []finding  `json:"findings"`
	Mods      []*mod     `json:"mods"` // highest priority first
	Conflicts []conflict `json:"conflicts"`
	Everyone  int        `json:"everyone"` // files that more than eight mods change
	LastLines []string   `json:"lastLines"`
	Notes     []string   `json:"notes"`
	Took      float64    `json:"took"`
}

var (
	pathSyntax   = regexp.MustCompile(`/[A-Za-z0-9_][\w./\-]*\.[A-Za-z][A-Za-z0-9]{1,7}\b`)
	deviceSyntax = regexp.MustCompile(`<([^<>|]+?) *\| *>?`)
	unitSyntax   = regexp.MustCompile(`\b[a-z][a-z0-9_]*(?:\.[a-z0-9_]+)+\b`)
)

const (
	tailLines   = 40
	tailSeconds = 10
	maxTokens   = 60
	scanTime    = 20 * time.Second
)

type owned struct {
	mods []int
	sure bool
}

type checker struct {
	mods    []*mod // lowest priority first
	score   []float64
	reasons []map[string]bool
	mention map[string][]int // text that no mod contains as a file -> mods whose definitions mention it
	marks   [][]string       // how a message can name each mod
	answers map[string]owned // logs repeat the same message thousands of times
}

func runCheck(d documentFolder) *checkResult {
	begin := time.Now()
	r := &checkResult{Game: d.key, Kind: d.kind, Folder: d.path, Steps: []string{}, Suspects: []suspect{}, Findings: []finding{}, Mods: []*mod{}, Conflicts: []conflict{},
		LastLines: []string{}, Notes: []string{}}
	defer func() { r.Took = time.Since(begin).Seconds() }()
	logPath := filepath.Join(d.path, "game.log.txt")
	g, err := readGameLog(logPath)
	if err != nil {
		g = &gameLogFile{}
		r.Outcome = "nolog"
	} else {
		if s, err := os.Stat(logPath); err == nil {
			r.LogAt = s.ModTime().UnixMilli()
		}
		r.Outcome = outcome(d, g, logPath)
	}
	r.Version = g.version
	c := &checker{mods: g.active}
	c.order(r, readProfiles(d), len(g.active) > 0)
	for _, m := range c.mods {
		m.inspect(d, g.version)
		if m.content != nil {
			defer func() {
				m.content.Close()
				m.content = nil
			}()
		}
	}
	c.score = make([]float64, len(c.mods))
	c.reasons = make([]map[string]bool, len(c.mods))
	for i := range c.reasons {
		c.reasons[i] = map[string]bool{}
	}
	c.examine(r, g)
	c.conflicts(r)
	crash := ""
	if r.Outcome == "crashed" {
		b, _ := os.ReadFile(filepath.Join(d.path, "game.crash.txt"))
		crash = string(b)
	}
	c.judge(r, g, crash)
	for i := len(c.mods) - 1; i >= 0; i-- {
		c.mods[i].def = nil // the result stays in memory, the file lists need not
		r.Mods = append(r.Mods, c.mods[i])
	}
	if g.lines != nil {
		for _, l := range g.lines[max(0, len(g.lines)-25):] {
			r.LastLines = append(r.LastLines, l.String())
		}
	}
	return r
}

func (l logLine) String() string {
	tag := ""
	if l.tag != "" {
		tag = "<" + l.tag + "> "
	}
	text := l.text
	if len(text) > 400 {
		text = strings.ToValidUTF8(text[:400], "") + "…"
	}
	return fmt.Sprintf("%02d:%02d:%06.3f  %s%s", int(l.at)/3600, int(l.at)/60%60, l.at-float64(int(l.at)/60*60), tag, text)
}

func outcome(d documentFolder, g *gameLogFile, logPath string) string {
	if i := game.info(); i != nil && i.key == d.key && filepath.Join(i.home, gameFolders[d.key]) == d.path {
		return "running"
	}
	started := g.started
	if s, err := os.Stat(logPath); err == nil && started.IsZero() {
		started = s.ModTime().Add(-time.Minute)
	}
	if s, err := os.Stat(filepath.Join(d.path, "game.crash.txt")); err == nil && s.ModTime().After(started) {
		return "crashed"
	}
	if g.ended {
		return "closed"
	}
	if s, err := os.Stat(logPath); err == nil && cleanEnd(started, s.ModTime()) {
		return "closed" // the log of this game version ends differently, but the plugin was told to stop
	}
	return "stopped"
}

// order puts the mods in the profile's order: the log lists what is active, the profile knows the priority.
func (c *checker) order(r *checkResult, profiles []profile, fromLog bool) {
	sort.SliceStable(profiles, func(a, b int) bool { return profiles[a].at > profiles[b].at })
	if !fromLog {
		if len(profiles) > 0 {
			r.Profile, c.mods = profiles[0].Name, profiles[0].mods
			if len(c.mods) > 0 && r.Outcome != "nolog" {
				r.Notes = append(r.Notes, "The log ends before the game listed its mods. This list comes from the profile that was saved last.")
			}
		}
		return
	}
	byName := map[string]*mod{}
	for _, m := range c.mods {
		byName[strings.ToLower(m.Package)] = m
	}
	best, most := -1, 0
	for i, p := range profiles {
		same := 0
		for _, m := range p.mods {
			if byName[strings.ToLower(m.Package)] != nil {
				same++
			}
		}
		if same > most {
			best, most = i, same
		}
	}
	if best < 0 || most < len(c.mods) {
		r.Notes = append(r.Notes, "No saved profile has exactly the mods of the log, so the order of some mods is not certain.")
	}
	if best < 0 {
		return
	}
	r.Profile = profiles[best].Name
	var ordered []*mod
	for _, m := range profiles[best].mods {
		if k := strings.ToLower(m.Package); byName[k] != nil {
			ordered = append(ordered, byName[k])
			delete(byName, k)
		}
	}
	for _, m := range c.mods {
		if byName[strings.ToLower(m.Package)] != nil {
			ordered = append(ordered, m)
		}
	}
	c.mods = ordered
}

func (c *checker) blame(i int, score float64, reason string) {
	c.score[i] += score
	c.reasons[i][reason] = true
}

// owners finds the mods that a message points to. sure means that the message names the mod or a file inside it.
func (c *checker) owners(text string) (found []int, sure bool) {
	if a, ok := c.answers[text]; ok {
		return a.mods, a.sure
	}
	found, sure = c.findOwners(text)
	if c.answers == nil {
		c.answers = map[string]owned{}
	}
	if len(c.answers) < 50_000 {
		c.answers[text] = owned{found, sure}
	}
	return
}

func (c *checker) findOwners(text string) (found []int, sure bool) {
	if c.marks == nil {
		for _, m := range c.mods {
			p := strings.ToLower(m.Package)
			if m.Workshop != "" {
				c.marks = append(c.marks, []string{p, "/workshop/content/227300/" + m.Workshop + "/", "/workshop/content/270880/" + m.Workshop + "/"})
			} else {
				c.marks = append(c.marks, []string{"/mod/" + p + ".scs", "/mod/" + p + ".zip", "/mod/" + p + "/", " " + p + ".scs", "'" + p + ".scs", "] " + p + ".zip"})
			}
		}
	}
	lower := strings.ToLower(strings.ReplaceAll(text, `\`, "/"))
	if strings.Contains(lower, ".scs") || strings.Contains(lower, ".zip") || strings.Contains(lower, "/mod/") || strings.Contains(lower, "workshop") {
		for i, marks := range c.marks {
			for _, m := range marks {
				if strings.Contains(lower, m) {
					return []int{i}, true
				}
			}
		}
	}
	rest := deviceSyntax.ReplaceAllString(text, "")
	if m := deviceSyntax.FindStringSubmatch(text); m != nil && strings.Contains(lower, ".scs") {
		return nil, true // the file belongs to the game or a DLC
	}
	for _, p := range pathSyntax.FindAllString(rest, -1) {
		p = strings.ToLower(strings.TrimPrefix(p, "/"))
		for i := len(c.mods) - 1; i >= 0; i-- {
			if c.mods[i].contains(p) {
				return []int{i}, true // of several, the one with the highest priority is loaded
			}
		}
	}
	seen := map[int]bool{}
	for _, t := range tokens(text) {
		for _, i := range c.mention[t] {
			if !seen[i] {
				seen[i] = true
				found = append(found, i)
			}
		}
	}
	if len(found) > 3 { // everyone uses it: that says nothing
		return nil, false
	}
	return found, false
}

// tokens are the names in a message that a mod's definitions could mention.
func tokens(text string) (out []string) {
	text = deviceSyntax.ReplaceAllString(text, "")
	for _, p := range pathSyntax.FindAllString(text, -1) {
		out = append(out, strings.ToLower(p))
	}
	for _, u := range unitSyntax.FindAllString(pathSyntax.ReplaceAllString(text, " "), -1) {
		if len(u) >= 8 && !strings.HasSuffix(u, ".scs") && !strings.HasSuffix(u, ".sii") {
			out = append(out, u)
		}
	}
	return
}

// scan looks through the mods' text files for names that no mod has as a file.
func (c *checker) scan(wanted []string) (complete bool) {
	c.mention = map[string][]int{}
	if len(wanted) == 0 {
		return true
	}
	limit := time.Now().Add(scanTime)
	for i, m := range c.mods {
		if m.content == nil {
			continue
		}
		seen := map[string]bool{}
		for _, n := range m.content.names() {
			if e := filepath.Ext(n); e != ".sii" && e != ".sui" && e != ".mat" {
				continue
			}
			if time.Now().After(limit) {
				return false
			}
			b, err := m.content.read(n)
			if err != nil {
				continue
			}
			b = bytes.ToLower(b)
			for _, w := range wanted {
				if !seen[w] && bytes.Contains(b, []byte(w)) {
					seen[w] = true
					c.mention[w] = append(c.mention[w], i)
				}
			}
		}
	}
	return true
}

func ruleFor(text string) *rule {
	for i := range rules {
		if rules[i].match.MatchString(text) {
			return &rules[i]
		}
	}
	return &rules[len(rules)-1]
}

func (c *checker) examine(r *checkResult, g *gameLogFile) {
	type hit struct {
		line logLine
		tail bool
	}
	var hits []hit
	end := 0.0
	if len(g.lines) > 0 {
		end = g.lines[len(g.lines)-1].at
	}
	abnormal := r.Outcome == "crashed" || r.Outcome == "stopped"
	quiet, meaning := map[string]bool{}, map[string]*rule{}
	for i, l := range g.lines {
		if l.tag == "" {
			continue
		}
		known, ok := quiet[l.text]
		if !ok {
			known = harmless.MatchString(l.text)
			quiet[l.text] = known
		}
		if l.tag != "ERROR" && !(l.tag == "WARNING" && strings.Contains(l.text, "unknown attribute")) || known {
			continue
		}
		hits = append(hits, hit{l, abnormal && l.tag == "ERROR" && i >= len(g.lines)-tailLines && end-l.at <= tailSeconds})
	}
	// Names from the end of the log come first: they matter most and the scan has a limit.
	var wanted []string
	known := map[string]bool{}
	for i := len(hits) - 1; i >= 0 && len(wanted) < maxTokens; i-- {
		if _, sure := c.owners(hits[i].line.text); sure {
			continue
		}
		for _, t := range tokens(hits[i].line.text) {
			if !known[t] {
				known[t] = true
				wanted = append(wanted, t)
			}
		}
	}
	complete := c.scan(wanted)
	c.answers = nil // the scan adds what was not known before
	if !complete {
		r.Notes = append(r.Notes, "Your mods are large. The search through their files was stopped after 20 seconds, so a link between an error and a mod can be missing.")
	}
	byRule := map[string]*finding{}
	mods := map[string]map[string]bool{}
	early := make([]float64, len(c.mods))
	for _, h := range hits {
		rule := meaning[h.line.text]
		if rule == nil {
			rule = ruleFor(h.line.text)
			meaning[h.line.text] = rule
		}
		f := byRule[rule.id]
		if f == nil {
			f = &finding{Rule: rule.id, Title: rule.title, Explain: rule.explain, Fix: rule.fix, Mods: []string{}, weight: rule.weight}
			byRule[rule.id], mods[rule.id] = f, map[string]bool{}
		}
		f.Count++
		f.AtEnd = f.AtEnd || h.tail
		if h.tail || len(f.Lines) < 30 {
			f.Lines = append(f.Lines, h.line.String())
			if len(f.Lines) > 60 {
				f.Lines = f.Lines[1:]
			}
		}
		owners, sure := c.owners(h.line.text)
		for _, i := range owners {
			mods[rule.id][c.mods[i].Name] = true
			score := rule.weight
			if !sure {
				score /= 2
			}
			how := "the log has errors about its files: "
			if !sure {
				how = "it uses something that the log reports as missing: "
			}
			if h.tail {
				how = "an error right before the end is about its files: "
				if !sure {
					how = "it uses something that was reported as missing right before the end: "
				}
				c.blame(i, score*3, how+strings.ToLower(rule.title[:1])+rule.title[1:])
				continue
			}
			// Hundreds of small errors do not add up to a crash.
			if early[i] += score / 4; early[i] <= 2 {
				c.score[i] += score / 4
			}
			c.reasons[i][how+strings.ToLower(rule.title[:1])+rule.title[1:]] = true
		}
	}
	for id, f := range byRule {
		for n := range mods[id] {
			f.Mods = append(f.Mods, n)
		}
		sort.Strings(f.Mods)
		r.Findings = append(r.Findings, *f)
	}
	sort.Slice(r.Findings, func(a, b int) bool {
		x, y := r.Findings[a], r.Findings[b]
		if x.AtEnd != y.AtEnd {
			return x.AtEnd
		}
		if x.weight != y.weight {
			return x.weight > y.weight
		}
		return x.Rule < y.Rule
	})
	for i, m := range c.mods {
		if m.Outdated {
			c.blame(i, 3, "it says it was made for "+strings.Join(m.Made, ", ")+", and you play "+g.version)
		}
		switch m.Problem {
		case "missing":
			c.blame(i, 2, "it is active, but its file is not on this PC")
		case "unreadable":
			c.blame(i, 2, "its file could not be read: it is damaged or packed in an unusual way")
		}
	}
}

// conflicts lists definition files that several mods change. The highest one wins; that is often intended.
func (c *checker) conflicts(r *checkResult) {
	owners := map[string][]int{}
	for i, m := range c.mods {
		for _, n := range m.def {
			if o := owners[n]; len(o) == 0 || o[len(o)-1] != i {
				owners[n] = append(o, i)
			}
		}
	}
	type pair struct{ winner, loser int }
	pairs := map[pair][]string{}
	for n, o := range owners {
		if len(o) < 2 {
			continue
		}
		if len(o) > 8 {
			r.Everyone++
			continue
		}
		for _, loser := range o[:len(o)-1] {
			p := pair{o[len(o)-1], loser}
			pairs[p] = append(pairs[p], n)
		}
	}
	for p, files := range pairs {
		sort.Strings(files)
		r.Conflicts = append(r.Conflicts, conflict{c.mods[p.winner].Name, c.mods[p.loser].Name, len(files), files[:min(len(files), 200)]})
	}
	sort.Slice(r.Conflicts, func(a, b int) bool {
		x, y := r.Conflicts[a], r.Conflicts[b]
		if x.Count != y.Count {
			return x.Count > y.Count
		}
		return x.Winner+x.Loser < y.Winner+y.Loser
	})
	r.Conflicts = r.Conflicts[:min(len(r.Conflicts), 60)]
}

var crashPlugin = regexp.MustCompile(`(?i)[/\\]plugins[/\\]([^/\\\s]+\.(?:so|dll))`)

// likelyScore is reached by one serious error at the very end that names the mod, not by early noise or an old version alone.
const likelyScore = 3.5

func (c *checker) judge(r *checkResult, g *gameLogFile, crash string) {
	for i, s := range c.score {
		if s > 0 {
			r.Suspects = append(r.Suspects, suspect{c.mods[i].Name, sortedKeys(c.reasons[i]), s, i})
		}
	}
	sort.SliceStable(r.Suspects, func(a, b int) bool { return r.Suspects[a].score > r.Suspects[b].score })
	r.Suspects = r.Suspects[:min(len(r.Suspects), 12)]
	name := map[string]string{"ets2": "ETS2", "ats": "ATS"}[r.Game]
	switch r.Outcome {
	case "nolog":
		r.Level, r.Headline, r.Text = "unknown", "There is no game log yet", "Start "+name+" once. The check reads the log that the game writes."
		return
	case "running":
		r.Level, r.Headline, r.Text = "ok", name+" is running", "If it crashes, this page checks the log by itself."
		return
	case "closed":
		r.Level, r.Headline, r.Text = "ok", "The game was closed normally", "Nothing points to a crash in the last session."
		if n := len(r.Suspects); n > 0 {
			r.Text += fmt.Sprintf(" %d of your mods still caused messages worth a look.", n)
			if n == 1 {
				r.Text = "Nothing points to a crash in the last session. One of your mods still caused messages worth a look."
			}
		}
		return
	}
	ended := "The game crashed. "
	if r.Outcome == "stopped" {
		ended = "The log stops without a normal ending, so the game crashed, froze or was killed. "
	}
	halves := []string{"Copy your profile in the game's profile menu, so your own stays safe.", "In the copy, turn off half of your mods and try again. Keep the parts of a map together.",
		"If it still crashes, the cause is in the half that is on. If not, it is in the other half. Halve again until one mod is left."}
	var top []suspect
	for _, s := range r.Suspects {
		if s.score >= likelyScore && s.score*2 >= r.Suspects[0].score {
			top = append(top, s)
		}
	}
	atEnd := (*finding)(nil)
	for i := range r.Findings {
		if r.Findings[i].AtEnd {
			atEnd = &r.Findings[i]
			break
		}
	}
	// The first frames of the crash report say where it happened. A plugin there is stronger evidence than any log line.
	head := strings.Join(strings.SplitN(crash, "\n", 15)[:min(14, strings.Count(crash, "\n")+1)], "\n")
	if m := crashPlugin.FindStringSubmatch(head); m != nil {
		r.Level, r.Headline = "possible", "The plugin "+m[1]+" may be the cause"
		r.Text = ended + "Its name is near the top of the game's crash report. Plugins are separate from mods."
		r.Steps = []string{"Move " + m[1] + " out of the game's plugins folder and try again.", "If that helps, look for an update of the program it belongs to."}
		return
	}
	switch {
	case len(top) == 1:
		r.Level, r.Headline = "likely", "Most likely: "+top[0].Name
		r.Text = ended + "The evidence points to this mod. It is not a proof: an error can also show up in one mod while another one causes it."
		r.Steps = append([]string{"Copy your profile in the game's profile menu, so your own stays safe.", "In the copy, turn off " + top[0].Name + " and try again."}, fixes(r, atEnd)...)
	case len(top) > 1:
		names := []string{}
		for _, s := range top[:min(3, len(top))] {
			names = append(names, s.Name)
		}
		r.Level, r.Headline = "possible", "One of these: "+strings.Join(names, ", ")
		r.Text = ended + "The evidence points to more than one mod. They may also not work together."
		r.Steps = append([]string{"Copy your profile in the game's profile menu, so your own stays safe.", "In the copy, turn these mods off one at a time, starting with the first."}, fixes(r, atEnd)...)
	case atEnd != nil && (atEnd.Rule == "graphics" || atEnd.Rule == "memory"):
		r.Level, r.Headline = "possible", atEnd.Title
		r.Text = ended + atEnd.Explain
		r.Steps = []string{atEnd.Fix}
	case len(c.mods) == 0:
		r.Level, r.Headline = "unknown", "No mod was active"
		r.Text = ended + "Without mods, the cause is in the game's files, a plugin, the graphics driver or the system."
		r.Steps = []string{"In Steam, open the game's properties, then Installed Files, and verify the game files.", "Update the graphics driver."}
		if len(g.plugins) > 0 {
			r.Steps = append(r.Steps, "Try without plugins. Loaded were: "+strings.Join(g.plugins, ", ")+".")
		}
	case atEnd != nil:
		r.Level, r.Headline = "unknown", atEnd.Title
		r.Text = ended + "The last error could not be linked to one of your mods. " + atEnd.Explain
		r.Steps = append([]string{atEnd.Fix}, halves...)
	case len(r.Suspects) > 0:
		r.Level, r.Headline = "unknown", "The log does not name the cause"
		r.Text = ended + "There is no error right before the end. Some mods stand out for other reasons, so start with those."
		r.Steps = append([]string{"Update or turn off the mods listed below first."}, halves...)
	default:
		r.Level, r.Headline = "unknown", "The log does not name the cause"
		r.Text = ended + "None of its messages points to a mod."
		r.Steps = halves
	}
}

func fixes(r *checkResult, atEnd *finding) []string {
	if atEnd != nil {
		return []string{atEnd.Fix}
	}
	return []string{"Look for a version of the mod that fits " + r.Version + "."}
}
