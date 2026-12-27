package main

import (
	"bytes"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

//go:embed web/page.html
var page []byte

//go:embed web/logo.svg
var logo []byte

func isLocal(r *http.Request) bool {
	host := r.Host
	if i := strings.LastIndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	return host == "127.0.0.1" || host == "localhost" // a browser tricked by DNS rebinding sends another name
}

// ServeHTTP answers only this PC. Changes need a header that other web sites cannot send without being asked first.
func (p *program) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Program", appID)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	if !isLocal(r) {
		http.Error(w, "Not Found", 404)
		return
	}
	switch r.URL.Path {
	case "/":
		h.Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
		return
	case "/logo.svg":
		h.Set("Content-Type", "image/svg+xml")
		w.Write(logo)
		return
	}
	command, ok := strings.CutPrefix(r.URL.Path, "/api/")
	if !ok {
		http.Error(w, "Not Found", 404)
		return
	}
	if r.Header.Get("X-Local") != "1" {
		http.Error(w, "Forbidden", 403)
		return
	}
	var answer any
	if r.Method == "GET" {
		answer = p.get(command)
	} else if r.Method == "POST" {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		answer = p.post(command, r)
	}
	if answer == nil {
		http.Error(w, "Not Found", 404)
		return
	}
	h.Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(answer)
}

func (p *program) get(command string) any {
	switch command {
	case "state":
		p.seen.Store(time.Now().Unix())
		return p.state()
	case "logbook":
		p.book.mu.Lock()
		defer p.book.mu.Unlock()
		b, err := json.Marshal(map[string]any{"revision": p.book.revision, "jobs": p.book.file.Jobs, "loose": p.book.file.Loose, "fuel": p.book.file.Fuel, "fixed": p.book.file.Fixed, "stops": p.book.file.Stops, "current": p.book.file.Current})
		if err != nil {
			return nil
		}
		return json.RawMessage(b)
	case "check":
		p.mu.Lock()
		defer p.mu.Unlock()
		return map[string]any{"checks": p.checks, "result": p.check}
	case "fuelreport":
		return map[string]any{"text": fuelReport(p.book)}
	}
	return nil
}

func (p *program) state() map[string]any {
	home, _ := os.UserHomeDir()
	installs := []map[string]any{}
	for _, g := range findGames() {
		installs = append(installs, map[string]any{"key": g.key, "proton": g.proton, "installed": g.installed() && !g.outdated(), "folder": filepath.Dir(filepath.Dir(g.folder)),
			"flatpak": strings.Contains(g.folder, "/com.valvesoftware.Steam/")})
	}
	folders := []map[string]any{}
	for _, d := range documentFolders() {
		if !d.at.IsZero() {
			folders = append(folders, map[string]any{"key": d.key, "kind": d.kind, "path": d.path, "at": d.at.UnixMilli()})
		}
	}
	var running any
	if g := game.info(); g != nil {
		running = map[string]any{"key": g.key, "proton": g.proton, "data": readTelemetry().active}
	}
	p.book.mu.Lock()
	revision, current, problem := p.book.revision, p.book.current(), p.book.problem
	p.book.mu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	return map[string]any{"version": version, "home": home, "game": running, "installs": installs, "folders": folders, "search": p.search.state(), "revision": revision, "current": current, "saveProblem": problem, "otherPlugin": otherPlugin.Load(),
		"checks": p.checks, "checking": p.checking, "crashed": p.crashed, "background": startsWithDesktop()}
}

func (p *program) post(command string, r *http.Request) any {
	q := r.URL.Query()
	note := func(format string, args ...any) any {
		s := p.state()
		s["note"] = fmt.Sprintf(format, args...)
		return s
	}
	id, _ := strconv.ParseInt(q.Get("id"), 10, 64)
	switch command {
	case "show":
		if !p.pageOnly {
			p.window.show(q.Get("token"))
		}
	case "check":
		folders := documentFolders()
		for _, d := range folders {
			if q.Get("folder") == d.path || q.Get("folder") == "" && !d.at.IsZero() {
				if p.beginCheck() {
					go p.finishCheck(d)
				}
				return p.state()
			}
		}
		return note("No game folder with a log found. Start the game once.")
	case "seen":
		p.mu.Lock()
		p.crashed = ""
		p.mu.Unlock()
	case "note":
		var in struct{ Note string }
		if json.NewDecoder(r.Body).Decode(&in) != nil || !p.book.setNote(id, in.Note) {
			return note("The job is gone.")
		}
		p.book.save(true)
	case "delete":
		if p.book.remove(id) {
			p.book.save(true)
		}
	case "deletecost":
		amount, _ := strconv.ParseInt(q.Get("amount"), 10, 64)
		if p.book.removeLoose(id, q.Get("kind"), amount) {
			p.book.save(true)
		}
	case "fuel":
		a, err1 := strconv.ParseFloat(q.Get("ets2"), 64)
		b, err2 := strconv.ParseFloat(q.Get("ats"), 64)
		if err1 != nil || err2 != nil || !(a >= 0 && a <= 1000 && b >= 0 && b <= 1000) {
			return note("Enter a price as a number, for example 1.50.")
		}
		p.book.setFuel(fuelPrices{a, b}, q.Get("fixed") == "1")
		p.book.save(true)
	case "export":
		file, err := p.export(q.Get("game"))
		if err != nil {
			return note("Could not write the file: %v", err)
		}
		return note("Saved as %s", file)
	case "background":
		on := q.Get("on") == "1"
		if err := setStartWithDesktop(on); err != nil {
			return note("Could not change it: %v", err)
		}
		p.background.Store(on)
		if on {
			return note("Recording now starts when you log in.")
		}
		return note("Recording now runs only while this program is open.")
	case "setup":
		if failures := installPlugins(findGames()); len(failures) > 0 {
			return note("Could not install the plugin. %s", strings.Join(failures, " "))
		}
		return note("Plugin installed. Restart the game if it is running.")
	case "search":
		p.search.start()
	case "addgame":
		root := gameRootOf(q.Get("path"))
		if root == "" {
			return note("There is no ETS2 or ATS in this folder. Choose the folder that contains bin and base.scs.")
		}
		if err := saveGame(root); err != nil {
			return note("Could not remember the folder: %v", err)
		}
		return note("Game added.")
	case "quit":
		time.AfterFunc(300*time.Millisecond, p.quit)
	default:
		return nil
	}
	return p.state()
}

func downloads() string {
	home, _ := os.UserHomeDir()
	if out, err := exec.Command("xdg-user-dir", "DOWNLOAD").Output(); err == nil {
		if d := strings.TrimSpace(string(out)); filepath.IsAbs(d) {
			if s, err := os.Stat(d); err == nil && s.IsDir() {
				return d
			}
		}
	}
	return home
}

func (p *program) export(gameKey string) (string, error) {
	p.book.mu.Lock()
	data := exportCSV(&p.book.file, gameKey)
	p.book.mu.Unlock()
	base := filepath.Join(downloads(), "truck-logbook-"+time.Now().Format("2006-01-02"))
	for n := 1; ; n++ {
		name := base + ".csv"
		if n > 1 {
			name = fmt.Sprintf("%s-%d.csv", base, n)
		}
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if os.IsExist(err) && n < 1000 {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(data)
		if e := f.Close(); err == nil {
			err = e
		}
		return name, err
	}
}

func exportCSV(f *logbookFile, gameKey string) []byte {
	var b bytes.Buffer
	b.WriteString("\uFEFF") // so that spreadsheets read the umlauts
	w := csv.NewWriter(&b)
	w.Write([]string{"Game", "Status", "Started", "Finished", "Cargo", "Weight (t)", "From", "From company", "To", "To company", "Job type", "Truck", "Distance (km)", "Game time (min)",
		"Offered", "Paid", "Cancellation fee", "Tolls", "Fines", "Ferries and trains", "Fuel used (l)", "Fuel cost", "Profit", "XP", "Cargo damage (%)", "Note"})
	// A cell that starts like a formula would be run by a spreadsheet.
	safe := func(s string) string {
		if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
			return "'" + s
		}
		return s
	}
	day := func(ms int64) string {
		if ms == 0 {
			return ""
		}
		return time.UnixMilli(ms).Format("2006-01-02 15:04")
	}
	num := func(v float64) string { return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64) }
	for _, j := range f.Jobs {
		if gameKey != "" && j.Game != gameKey {
			continue
		}
		sums := map[string]int64{}
		for _, c := range j.Costs {
			sums[c.Kind] += c.Amount
		}
		profit := num(f.profit(j))
		if j.Status == "open" {
			profit = ""
		}
		w.Write([]string{strings.ToUpper(j.Game), j.Status, day(j.StartedAt), day(j.EndedAt), safe(j.Cargo), num(j.Mass / 1000), safe(j.From), safe(j.FromCompany), safe(j.To), safe(j.ToCompany),
			safe(j.Market), safe(j.Truck), num(j.Km), strconv.FormatInt(j.Minutes, 10), strconv.FormatInt(j.Income, 10), strconv.FormatInt(j.Revenue, 10), strconv.FormatInt(j.Penalty, 10),
			strconv.FormatInt(sums["toll"], 10), strconv.FormatInt(sums["fine"], 10), strconv.FormatInt(sums["ferry"]+sums["train"], 10), num(j.FuelUsed), num(f.fuelCost(j)), profit,
			strconv.FormatInt(j.XP, 10), num(j.Damage * 100), safe(j.Note)})
	}
	for _, c := range f.Loose {
		if gameKey != "" && c.Game != gameKey {
			continue
		}
		row := make([]string, 26)
		row[0], row[1], row[2], row[4] = strings.ToUpper(c.Game), "cost without a job", day(c.At), safe(c.Detail)
		row[map[string]int{"toll": 17, "fine": 18}[c.Kind]+map[string]int{"ferry": 19, "train": 19}[c.Kind]] = strconv.FormatInt(c.Amount, 10)
		row[22] = strconv.FormatInt(-c.Amount, 10)
		w.Write(row)
	}
	w.Flush()
	return b.Bytes()
}
