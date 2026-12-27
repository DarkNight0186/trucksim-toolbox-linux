package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// What fuel really cost. The game's interface tells how much was filled up and where, but not the price. Two sources fill the gap:
//
//  1. Country prices. The game's files hold one fuel price per country, and so do mods that change them.
//  2. The bank balance. Two saves around a fuel stop show how much money is gone; what remains after pay, tolls, fines and ferries
//     is the fuel, unless something else was paid as well.
//
// The first always gives an answer but can pick the wrong side of a border. The second is exact but often mixed up with other
// payments. So the balance decides where it agrees with the price of the country or of a neighbour.

type fuelStop struct {
	At       int64   `json:"at"`
	Game     string  `json:"game"`
	GameTime uint32  `json:"gameTime"`
	Job      int64   `json:"job,omitempty"`
	Litres   float64 `json:"litres"`
	X        float64 `json:"x"`
	Z        float64 `json:"z"`
	Country  string  `json:"country,omitempty"`
	Price    float64 `json:"price"`          // the price in use, per litre
	How      string  `json:"how"`            // country, balance, set (the user's price), free; empty until it is worked out
	Listed   float64 `json:"listed"`         // by the country's price
	Seen     float64 `json:"seen"`           // by the balance
	Share    float64 `json:"share"`          // how much of the tank this stop filled
	Near     []offer `json:"near,omitempty"` // the prices this could have been
}

type offer struct {
	Country string  `json:"country"`
	Price   float64 `json:"price"`
}

type balance struct {
	Money    int64  `json:"money"`
	GameTime uint32 `json:"gameTime"`
	At       int64  `json:"at"`
}

// sample compares two saves, to judge how much of the balance the logbook explains.
type sample struct {
	At     int64   `json:"at"`
	Game   string  `json:"game"`
	Rest   int64   `json:"rest"` // money gone that no event explains
	Litres float64 `json:"litres"`
	Listed float64 `json:"listed"` // what the litres cost by country prices
}

// refuelled runs with the lock held.
func (b *logbook) refuelled(game string, e event) {
	litres := e.num("amount")
	if litres < 0.5 {
		return
	}
	s := &fuelStop{At: e.at, Game: game, GameTime: e.gameTime, Litres: litres, X: e.x, Z: e.z}
	if j := b.find(b.file.Current); j != nil {
		s.Job = j.ID
		if j.Market == "quick_job" {
			s.How = "free"
		}
	}
	b.file.Stops = append(b.file.Stops, s)
}

// price works out the stops that have no price yet. level is the fuel in the tank now, or 0 when unknown.
func (b *logbook) price(level float64, prices func(game string) map[string]countryPrice) {
	b.mu.Lock()
	var open []*fuelStop
	for _, s := range b.file.Stops {
		if s.How == "" {
			open = append(open, s)
		}
	}
	b.mu.Unlock()
	for _, s := range open {
		known := prices(s.Game) // reads the game's files: not under the lock
		near := offers(s.Game, s.X, s.Z, known)
		b.mu.Lock()
		s.Near, s.Share = near, 1
		if level > s.Litres {
			s.Share = s.Litres / level
		}
		if len(near) > 0 {
			s.Country, s.Listed, s.Price, s.How = near[0].Country, near[0].Price, near[0].Price, "country"
		} else {
			s.How, s.Price = "set", b.file.Fuel.of(s.Game)
		}
		b.mixTank(s, s.Price)
		b.changed()
		b.mu.Unlock()
	}
}

func (p fuelPrices) of(game string) float64 {
	if game == "ats" {
		return p.ATS
	}
	return p.ETS2
}

func (b *logbook) mixTank(s *fuelStop, price float64) {
	if b.file.Tank == nil {
		b.file.Tank = map[string]float64{}
	}
	old := b.file.Tank[s.Game]
	if old == 0 {
		old = b.file.Fuel.of(s.Game)
	}
	b.file.Tank[s.Game] = old*(1-s.Share) + price*s.Share
}

// maxSamples is enough to see a pattern and keeps the file small.
const maxSamples = 40

// newBalance takes the balance of a new save and compares it with the save before.
func (b *logbook) newBalance(game, profile string, now balance) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f := &b.file
	if f.Balances == nil {
		f.Balances = map[string]balance{}
	}
	old, ok := f.Balances[profile]
	if ok && old == now {
		return
	}
	f.Balances[profile] = now
	b.dirty = true
	if !ok || now.GameTime <= old.GameTime || now.At <= old.At {
		return // the first save, or an older one was loaded in between
	}
	in := func(g string, t uint32, at int64) bool {
		return g == game && t > old.GameTime && t <= now.GameTime && at > old.At-600_000 && at <= now.At+60_000
	}
	rest := old.Money - now.Money
	for _, j := range f.Jobs {
		if j.Status != "open" && in(j.Game, j.EndTime, j.EndedAt) {
			rest += j.Revenue - j.Penalty
		}
		for _, c := range j.Costs {
			if in(j.Game, c.GameTime, c.At) {
				rest -= c.Amount
			}
		}
	}
	for _, c := range f.Loose {
		if in(c.Game, c.GameTime, c.At) {
			rest -= c.Amount
		}
	}
	var stops []*fuelStop
	s := sample{At: now.At, Game: game, Rest: rest}
	for _, x := range f.Stops {
		if x.How != "free" && x.How != "" && in(x.Game, x.GameTime, x.At) {
			stops = append(stops, x)
			s.Litres += x.Litres
			s.Listed += x.Litres * x.Listed
		}
	}
	f.Samples = append(f.Samples, s)
	f.Samples = f.Samples[max(0, len(f.Samples)-maxSamples):]
	if len(stops) == 0 {
		return
	}
	defer b.changed()
	if len(stops) == 1 {
		stops[0].judge(float64(rest), b)
		return
	}
	// Several stops: the sum can confirm the listed prices, but not tell a single one.
	if s.Listed > 0 && math.Abs(float64(rest)-s.Listed) <= s.Listed*0.02+2 {
		for _, x := range stops {
			x.Seen, x.How = x.Listed*float64(rest)/s.Listed, "balance"
		}
	}
}

// judge decides with the money that is gone since the save before the stop.
func (s *fuelStop) judge(paid float64, b *logbook) {
	s.Seen = paid / s.Litres
	best := offer{}
	for _, o := range s.Near {
		// The game rounds to whole euros or dollars, and the plugin measures the litres to about one in a hundred.
		if d := math.Abs(o.Price*s.Litres - paid); d <= o.Price*s.Litres*0.02+2 && (best.Price == 0 || d < math.Abs(best.Price*s.Litres-paid)) {
			best = o
		}
	}
	switch {
	case best.Price > 0:
		s.Country = best.Country
	case len(s.Near) == 0 && s.Seen > 0.3 && s.Seen < 5:
	default:
		return // something else was paid too
	}
	b.mixTank(&fuelStop{Game: s.Game, Share: s.Share}, b.file.Tank[s.Game]+(s.Seen-s.Price))
	s.Price, s.How = s.Seen, "balance"
}

// ---- country prices ----

type countryPrice struct {
	Code  string // of the borders: "de", for ATS the state: "ca"
	Name  string
	Price float64
	X, Z  float64 // the middle of the country on the game's map
	From  string  // the mod that sets it, or empty
}

var positionSyntax = regexp.MustCompile(`(?m)^\s*pos\s*:\s*\(\s*(-?[\d.]+)\s*,\s*(-?[\d.]+)\s*,\s*(-?[\d.]+)\s*\)`)

var countryCodes = map[string]string{"albania": "al", "austria": "at", "belgium": "be", "bosnia": "ba", "belarus": "by", "bulgaria": "bg", "croatia": "hr", "cyprus": "cy", "czech": "cz", "denmark": "dk",
	"estonia": "ee", "finland": "fi", "france": "fr", "georgia": "ge", "germany": "de", "greece": "gr", "hungary": "hu", "iceland": "is", "ireland": "ie", "italy": "it", "kosovo": "xk", "latvia": "lv",
	"lithuania": "lt", "luxembourg": "lu", "macedonia": "mk", "moldova": "md", "montenegro": "me", "netherlands": "nl", "holland": "nl", "norway": "no", "poland": "pl", "portugal": "pt", "romania": "ro",
	"russia": "ru", "serbia": "rs", "slovakia": "sk", "slovenia": "si", "spain": "es", "sweden": "se", "switzerland": "ch", "turkey": "tr", "ukraine": "ua", "uk": "gb", "britain": "gb", "united_kingdom": "gb"}

var stateCodes = map[string]string{"alabama": "al", "arizona": "az", "arkansas": "ar", "california": "ca", "colorado": "co", "connecticut": "ct", "delaware": "de", "florida": "fl", "georgia": "ga", "idaho": "id",
	"illinois": "il", "indiana": "in", "iowa": "ia", "kansas": "ks", "kentucky": "ky", "louisiana": "la", "maine": "me", "maryland": "md", "massachusetts": "ma", "michigan": "mi", "minnesota": "mn",
	"mississippi": "ms", "missouri": "mo", "montana": "mt", "nebraska": "ne", "nevada": "nv", "new_hampshire": "nh", "new_jersey": "nj", "new_mexico": "nm", "new_york": "ny", "north_carolina": "nc",
	"north_dakota": "nd", "ohio": "oh", "oklahoma": "ok", "oregon": "or", "pennsylvania": "pa", "rhode_island": "ri", "south_carolina": "sc", "south_dakota": "sd", "tennessee": "tn", "texas": "tx",
	"utah": "ut", "vermont": "vt", "virginia": "va", "washington": "wa", "west_virginia": "wv", "wisconsin": "wi", "wyoming": "wy"}

func codeOf(game, token, name string) string {
	table := countryCodes
	if game == "ats" {
		table = stateCodes
	}
	for _, n := range []string{strings.ToLower(strings.ReplaceAll(name, " ", "_")), token} {
		if c := table[n]; c != "" {
			return c
		}
	}
	if game == "ets2" {
		for _, n := range sortedKeys(table) {
			if len(n) > 2 && (strings.Contains(token, n) || strings.Contains(strings.ToLower(name), n)) {
				return table[n]
			}
		}
	}
	return ""
}

func parseCountry(game string, text []byte) (c countryPrice, ok bool) {
	if plain, _, err := decodeSiiBytes(text); err == nil {
		text = plain
	}
	m := countryUnit.FindSubmatch(text)
	v := siiValues(text)
	price, err := strconv.ParseFloat(first(v["fuel_price"]), 64)
	if m == nil || err != nil || price <= 0 {
		return c, false
	}
	c = countryPrice{Name: first(v["name"]), Price: price}
	if c.Name == "" {
		c.Name = string(m[1])
	}
	if c.Code = codeOf(game, string(m[1]), c.Name); c.Code == "" {
		c.Code = "?" + string(m[1]) // a country that only a map mod knows
	}
	if p := positionSyntax.FindSubmatch(text); p != nil {
		c.X, _ = strconv.ParseFloat(string(p[1]), 64)
		c.Z, _ = strconv.ParseFloat(string(p[3]), 64)
	}
	return c, true
}

var countryUnit = regexp.MustCompile(`country_data\s*:\s*country\.data\.(\w+)`)

// readPrices reads the country files of the game and of the active mods, lowest priority first.
func readPrices(game string, archives []string, names map[string]string) (out map[string]countryPrice, problems []string) {
	type file struct {
		text []byte
		from string
	}
	files := map[string]file{}
	for _, path := range archives {
		a, err := openArchive(path)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", filepath.Base(path), err))
			continue
		}
		for _, dir := range []string{"def/country", "base/def/country"} {
			for _, n := range a.list(dir) {
				if e := filepath.Ext(n); e != ".sui" && e != ".sii" {
					continue
				}
				if b, err := a.read(dir + "/" + n); err == nil {
					files[n] = file{b, names[path]}
				} else {
					problems = append(problems, fmt.Sprintf("%s, %s: %v", filepath.Base(path), n, err))
				}
			}
		}
		a.Close()
	}
	out = map[string]countryPrice{}
	for _, n := range sortedKeys(files) {
		if c, ok := parseCountry(game, files[n].text); ok {
			c.From = files[n].from
			out[c.Code] = c
		}
	}
	return
}

// gameArchives lists the game's own files that can hold definitions, and the active mods on top.
func gameArchives(game string) (paths []string, names map[string]string) {
	names = map[string]string{}
	for _, g := range findGames() {
		if g.key != game {
			continue
		}
		found, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(g.folder)), "*.scs"))
		sort.Slice(found, func(a, b int) bool { // DLCs add to the base
			x, y := strings.HasPrefix(filepath.Base(found[a]), "dlc_"), strings.HasPrefix(filepath.Base(found[b]), "dlc_")
			if x != y {
				return y
			}
			return found[a] < found[b]
		})
		paths = found
		break
	}
	for _, d := range documentFolders() {
		if d.key != game || d.at.IsZero() {
			continue
		}
		g, err := readGameLog(filepath.Join(d.path, "game.log.txt"))
		if err != nil {
			break
		}
		c := &checker{mods: g.active}
		c.order(&checkResult{}, readProfiles(d), len(g.active) > 0)
		for _, m := range c.mods {
			if m.locate(d, g.version); m.Path != "" {
				paths = append(paths, m.Path)
				names[m.Path] = m.Name
			}
		}
		break
	}
	return
}

// offers are the prices that a position could have: its country first, then its neighbours.
func offers(game string, x, z float64, known map[string]countryPrice) (out []offer) {
	for _, c := range countriesAt(game, x, z) {
		if p, ok := known[c.Code]; ok {
			out = append(out, offer{p.Name, p.Price})
		} else if len(out) == 0 && c.Km == 0 {
			break // right country, but the game has no price for it: a map mod with other borders
		}
	}
	if len(out) > 0 {
		return
	}
	best := math.Inf(1)
	for _, k := range sortedKeys(known) {
		if p := known[k]; p.X != 0 || p.Z != 0 {
			if d := math.Hypot(p.X-x, p.Z-z); d < best {
				best, out = d, []offer{{p.Name, p.Price}}
			}
		}
	}
	return
}

// ---- watching ----

type fuelWatch struct {
	prices map[string]map[string]countryPrice
	loaded map[string]time.Time
	pid    map[string]int // the game process that the prices were read for
	looked time.Time
	seen   map[string]time.Time
	busy   chan struct{}
}

// step runs once a second. Reading archives and saves can take seconds, so that happens on the side.
func (w *fuelWatch) step(book *logbook, t telemetry) {
	if w.busy == nil {
		w.busy = make(chan struct{}, 1)
		w.prices, w.loaded, w.seen, w.pid = map[string]map[string]countryPrice{}, map[string]time.Time{}, map[string]time.Time{}, map[string]int{}
	}
	select {
	case w.busy <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() {
			if e := recover(); e != nil {
				logOnce("fuel", "the fuel prices failed: %v", e)
			}
			<-w.busy
		}()
		level := 0.0
		if t.active {
			level = t.fuel
		}
		book.price(level, w.known)
		pause := time.Minute
		if game.running() {
			pause = 5 * time.Second
		}
		if time.Since(w.looked) > pause {
			w.looked = time.Now()
			w.saves(book)
		}
	}()
}

// known reads the prices again after each start of the game: mods may have changed.
func (w *fuelWatch) known(key string) map[string]countryPrice {
	pid := 0
	if g := game.info(); g != nil {
		pid = g.pid
	}
	if w.prices[key] == nil || pid != w.pid[key] || time.Since(w.loaded[key]) > 6*time.Hour {
		paths, names := gameArchives(key)
		prices, problems := readPrices(key, paths, names)
		for _, p := range problems {
			logOnce("price "+p, "fuel prices: %s", p)
		}
		w.prices[key], w.loaded[key], w.pid[key] = prices, time.Now(), pid
	}
	return w.prices[key]
}

func saveFiles(d documentFolder) (out []string) {
	for _, p := range []string{"profiles/*/save/*/game.sii", "steam_profiles/*/save/*/game.sii"} {
		found, _ := filepath.Glob(filepath.Join(d.path, p))
		out = append(out, found...)
	}
	for _, root := range steamRoots() {
		found, _ := filepath.Glob(filepath.Join(root, "userdata/*", gameApps[d.key], "remote/profiles/*/save/*/game.sii"))
		out = append(out, found...)
	}
	return
}

var (
	moneySyntax = regexp.MustCompile(`(?m)^\s*money_account\s*:\s*(-?\d+)`)
	timeSyntax  = regexp.MustCompile(`(?m)^\s*game_time\s*:\s*(\d+)`)
)

func readBalance(path string) (b balance, text []byte, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return b, nil, err
	}
	if text, _, err = decodeSii(path); err != nil {
		return b, nil, err
	}
	money, minutes := moneySyntax.FindSubmatch(text), timeSyntax.FindSubmatch(text)
	if money == nil || minutes == nil {
		return b, text, fmt.Errorf("no balance or time in the save")
	}
	b.Money, _ = strconv.ParseInt(string(money[1]), 10, 64)
	n, _ := strconv.ParseUint(string(minutes[1]), 10, 32)
	b.GameTime, b.At = uint32(n), info.ModTime().UnixMilli()
	return b, text, nil
}

// saves reads every save that is newer than the last one seen, oldest first. A file that is still being written waits a moment.
func (w *fuelWatch) saves(book *logbook) {
	type file struct {
		path, key string
		at        time.Time
	}
	var fresh []file
	for _, d := range documentFolders() {
		for _, p := range saveFiles(d) {
			s, err := os.Stat(p)
			if err != nil || time.Since(s.ModTime()) < 3*time.Second {
				continue
			}
			if old, ok := w.seen[p]; !ok || s.ModTime().After(old) {
				w.seen[p] = s.ModTime()
				// Older saves say nothing new; only the last day matters on the first look.
				if ok || time.Since(s.ModTime()) < 24*time.Hour {
					fresh = append(fresh, file{p, d.key, s.ModTime()})
				}
			}
		}
	}
	slices.SortFunc(fresh, func(a, b file) int { return a.at.Compare(b.at) })
	for _, f := range fresh {
		profile := filepath.Dir(filepath.Dir(filepath.Dir(f.path)))
		book.mu.Lock()
		last := book.file.Balances[profile].At
		book.mu.Unlock()
		if f.at.UnixMilli() <= last {
			continue
		}
		now, _, err := readBalance(f.path)
		if err != nil {
			logOnce("save "+f.path, "cannot read the balance of %s: %v", f.path, err)
			continue
		}
		book.newBalance(f.key, profile, now)
	}
}

// ---- report ----

// fuelReport shows what both ways found, for the user and for improving them.
func fuelReport(book *logbook) string {
	var b strings.Builder
	home, _ := os.UserHomeDir()
	say := func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		if home != "" {
			line = strings.ReplaceAll(line, home, "~")
		}
		b.WriteString(line + "\n")
	}
	say("%s %s, fuel report", appName, version)
	for _, key := range []string{"ets2", "ats"} {
		paths, names := gameArchives(key)
		if len(paths) == 0 {
			continue
		}
		begin := time.Now()
		prices, problems := readPrices(key, paths, names)
		say("\n%s: %d countries with a fuel price, from %d files in %.1f s", gameFolders[key], len(prices), len(paths), time.Since(begin).Seconds())
		for _, k := range sortedKeys(prices) {
			c := prices[k]
			from := ""
			if c.From != "" {
				from = "  (mod: " + c.From + ")"
			}
			at := ""
			if c.X != 0 || c.Z != 0 {
				if near := countriesAt(key, c.X, c.Z); near[0].Code != c.Code {
					at = "  [its position is found in " + near[0].Code + "]"
				}
			}
			say("  %-4s %-24s %.3f%s%s", c.Code, c.Name, c.Price, from, at)
		}
		for i, p := range problems {
			if i == 10 {
				say("  … %d more problems", len(problems)-10)
				break
			}
			say("  problem: %s", p)
		}
	}
	for _, d := range documentFolders() {
		files := saveFiles(d)
		newest, at := "", time.Time{}
		for _, f := range files {
			if s, err := os.Stat(f); err == nil && s.ModTime().After(at) {
				newest, at = f, s.ModTime()
			}
		}
		if newest == "" {
			continue
		}
		say("\n%s (%s): %d saves", gameFolders[d.key], d.kind, len(files))
		now, text, err := readBalance(newest)
		if err != nil {
			say("  the newest save cannot be used: %v", err)
			continue
		}
		say("  newest save: %s, balance and time found (game time %d)", filepath.Base(filepath.Dir(newest)), now.GameTime)
		for _, l := range fuelLines(text) {
			say("  %s", l)
		}
	}
	book.mu.Lock()
	defer book.mu.Unlock()
	say("\nFuel stops: %d", len(book.file.Stops))
	for _, s := range book.file.Stops[max(0, len(book.file.Stops)-25):] {
		near := []string{}
		for _, o := range s.Near {
			near = append(near, fmt.Sprintf("%s %.3f", o.Country, o.Price))
		}
		say("  %s  %.1f l at %.0f, %.0f  %s: by country %.3f, by balance %.3f, used %.3f (%s)  near: %s", time.UnixMilli(s.At).Format("2006-01-02 15:04"), s.Litres, s.X, s.Z, s.Country, s.Listed, s.Seen, s.Price, s.How,
			strings.Join(near, ", "))
	}
	say("\nBetween saves (money that no event explains):")
	for _, s := range book.file.Samples {
		say("  %s  %s  unexplained %d, fuel %.1f l, by country prices %.0f", time.UnixMilli(s.At).Format("2006-01-02 15:04"), s.Game, s.Rest, s.Litres, s.Listed)
	}
	say("\nProgram log:")
	for _, l := range recentLog() {
		say("  %s", l)
	}
	return b.String()
}

var fuelLine = regexp.MustCompile(`(?m)^\s*(\w*fuel\w*(?:\[\d+\])?)\s*:\s*(\S+)`)

// fuelLines lists the fields of a save that have to do with fuel, once each: the game may note its own fuel costs there.
func fuelLines(text []byte) (out []string) {
	count, sample := map[string]int{}, map[string]string{}
	for _, m := range fuelLine.FindAllSubmatch(text, -1) {
		k := string(m[1])
		if i := strings.IndexByte(k, '['); i >= 0 {
			k = k[:i]
		}
		count[k]++
		if v := string(m[2]); sample[k] == "" || sample[k] == "0" {
			sample[k] = v
		}
	}
	for _, k := range sortedKeys(count) {
		out = append(out, fmt.Sprintf("field %s: %d times, for example %s", k, count[k], sample[k]))
	}
	return out[:min(len(out), 30)]
}
