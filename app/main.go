// TruckSim Toolbox for Linux: an automatic logbook and a mod crash check for ETS2 and ATS.
package main

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	appID   = "trucksim-toolbox-linux"
	appName = "TruckSim Toolbox"
)

var version = "dev"

const usage = `TruckSim Toolbox for Linux: logbook and mod check for ETS2 and ATS

Usage: trucksim-toolbox-linux [command] [options]

  run               open the window and record deliveries (default)
    --background    record without a window
    --page          no window: print the address of the page
    --port N        port of the page, reachable from this PC only (default 31388)
  check [ets2|ats]  check the last game session in the terminal
  fuel              show what the game says about fuel prices and your spending
  setup [folder]    install the game plugin into every game found, or into the given game folder
  remove [folder]   remove the game plugin again
  version           print the version
`

func main() {
	command, args := "run", os.Args[1:]
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		command, args = args[0], args[1:]
	}
	switch command {
	case "run":
		run(args)
	case "check":
		os.Exit(checkInTerminal(args))
	case "fuel":
		book, err := openLogbook(filepath.Join(dataDir(), "logbook.json"))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Print(fuelReport(book))
	case "setup", "remove":
		for _, a := range args {
			full, _ := filepath.Abs(a)
			if root := gameRootOf(full); root == "" {
				fmt.Fprintf(os.Stderr, "No ETS2 or ATS in %s\n", a)
			} else if err := saveGame(root); err != nil {
				fmt.Fprintln(os.Stderr, err)
			}
		}
		games := findGames()
		if len(games) == 0 {
			fmt.Fprintln(os.Stderr, "No ETS2 or ATS found. Start the program and search on its Setup page, or pass the game folder.")
			os.Exit(3)
		}
		if command == "remove" {
			removePlugins(games)
		} else if len(installPlugins(games)) > 0 {
			os.Exit(1)
		}
	case "version":
		fmt.Println(version)
	default:
		fmt.Print(usage)
		if command != "help" {
			os.Exit(2)
		}
	}
}

func checkInTerminal(args []string) int {
	for _, d := range documentFolders() {
		if len(args) > 0 && args[0] != d.key {
			continue
		}
		r := runCheck(d)
		fmt.Printf("%s\n\n%s\n%s\n", d.path, r.Headline, r.Text)
		for _, s := range r.Suspects {
			fmt.Printf("\n  %s\n", s.Name)
			for _, why := range s.Reasons {
				fmt.Printf("    - %s\n", why)
			}
		}
		for i, s := range r.Steps {
			fmt.Printf("\n%d. %s", i+1, s)
		}
		fmt.Println()
		return 0
	}
	fmt.Fprintln(os.Stderr, "No game folder with a log found. Start the game once.")
	return 3
}

type program struct {
	book       *logbook
	search     *gameSearch
	window     *pageWindow
	background atomic.Bool // keep running without a window
	pageOnly   bool
	seen       atomic.Int64 // when a page last asked for the state

	mu       sync.Mutex
	check    *checkResult
	checking bool
	checks   int
	crashed  string // headline of a crash that the user has not looked at yet
}

func run(args []string) {
	flags := flag.NewFlagSet("run", flag.ExitOnError)
	flags.Usage = func() { fmt.Print(usage) }
	port := flags.Int("port", 31388, "")
	background := flags.Bool("background", false, "")
	pageOnly := flags.Bool("page", false, "")
	flags.Parse(args)
	address := fmt.Sprintf("http://127.0.0.1:%d/", *port)
	token := os.Getenv("XDG_ACTIVATION_TOKEN")
	if token == "" {
		token = os.Getenv("DESKTOP_STARTUP_ID")
	}
	// The port also makes sure that only one copy writes the logbook.
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		if askRunning(address, token, *background) {
			return
		}
		fmt.Fprintf(os.Stderr, "Cannot use port %d: %v\n", *port, err)
		notify(appName+" cannot start", fmt.Sprintf("Another program uses port %d.", *port))
		os.Exit(1)
	}
	book, err := openLogbook(filepath.Join(dataDir(), "logbook.json"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "Cannot open the logbook:", err)
		notify(appName+" cannot start", "The logbook cannot be opened: "+err.Error())
		os.Exit(1)
	}
	p := &program{book: book, search: &gameSearch{}, pageOnly: *pageOnly}
	p.background.Store(*background)
	p.seen.Store(time.Now().Unix())
	p.window = &pageWindow{url: address, closed: p.windowClosed}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-stop
		p.quit()
	}()
	s := &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		fmt.Fprintln(os.Stderr, s.Serve(listener))
		p.quit()
	}()
	logf("%s %s, page: %s", appName, version, address)
	if len(findGames()) == 0 {
		p.search.start()
	}
	go p.watch()
	if !*background && !*pageOnly {
		p.window.show(token)
	}
	for r := (&recorder{book: book}); ; {
		r.safeStep()
		if game.running() {
			time.Sleep(time.Second)
		} else {
			time.Sleep(3 * time.Second) // the plugin keeps the last events for us
		}
	}
}

// askRunning asks the copy that already runs to show its window. It is false when something else uses the port.
func askRunning(address, token string, background bool) bool {
	r, _ := http.NewRequest("POST", address+"api/show?token="+url.QueryEscape(token), nil)
	if background {
		r, _ = http.NewRequest("GET", address+"api/state", nil)
	}
	r.Header.Set("X-Local", "1")
	answer, err := (&http.Client{Timeout: 5 * time.Second}).Do(r)
	if err != nil {
		return false
	}
	defer answer.Body.Close()
	return answer.StatusCode == 200 && answer.Header.Get("X-Program") == appID
}

func (p *program) quit() {
	p.book.save(true)
	os.Exit(0)
}

// windowClosed ends the program, unless it is to keep recording.
func (p *program) windowClosed() {
	if p.background.Load() || startsWithDesktop() {
		p.background.Store(true)
		return
	}
	if game.info() != nil {
		notify("Still recording", "The logbook keeps recording until you close the game.")
		return // watch ends the program after the game
	}
	p.quit()
}

// watch notices when the game ends, checks the log after a crash, and ends a program that nobody uses.
func (p *program) watch() {
	last := game.info()
	for ; ; time.Sleep(time.Second) {
		now := game.info()
		if last != nil && (now == nil || now.pid != last.pid) {
			time.Sleep(3 * time.Second) // the crash report is written while the game goes down
			p.afterGame(last)
		}
		last = now
		if now == nil && !p.background.Load() && !p.pageOnly && !p.window.isOpen() && time.Now().Unix()-p.seen.Load() > 300 {
			logf("nobody uses the program; it stops")
			p.quit()
		}
	}
}

func (p *program) afterGame(g *gameInfo) {
	path := filepath.Join(g.home, gameFolders[g.key])
	for _, d := range documentFolders() {
		if !sameFile(d.path, path) {
			continue
		}
		logPath := filepath.Join(d.path, "game.log.txt")
		if s, err := os.Stat(logPath); err != nil || s.ModTime().Before(g.started.Add(-2*time.Second)) {
			return // this session wrote no log here
		}
		log, err := readGameLog(logPath)
		if err != nil {
			return
		}
		if o := outcome(d, log, logPath); o != "crashed" && o != "stopped" {
			return
		}
		r := p.runCheck(d)
		if r != nil && (r.Outcome == "crashed" || r.Outcome == "stopped") {
			p.mu.Lock()
			p.crashed = r.Headline
			p.mu.Unlock()
			notify(map[string]string{"ets2": "ETS2", "ats": "ATS"}[g.key]+" ended unexpectedly", r.Headline+". Open "+appName+" for the details.")
		}
		return
	}
}

// runCheck runs one check at a time; it returns nil when one is running already.
func (p *program) runCheck(d documentFolder) *checkResult {
	if !p.beginCheck() {
		return nil
	}
	return p.finishCheck(d)
}

func (p *program) beginCheck() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.checking {
		return false
	}
	p.checking = true
	return true
}

func (p *program) finishCheck(d documentFolder) *checkResult {
	r := safeCheck(d)
	debug.FreeOSMemory() // large mods can need hundreds of megabytes for a moment
	p.mu.Lock()
	p.check, p.checking = r, false
	p.checks++
	p.mu.Unlock()
	return r
}

// safeCheck keeps the recorder alive should a strange mod file trip the check.
func safeCheck(d documentFolder) (r *checkResult) {
	defer func() {
		if e := recover(); e != nil {
			logf("the check failed: %v", e)
			r = &checkResult{Game: d.key, Kind: d.kind, Folder: d.path, Outcome: "nolog", Level: "unknown", Headline: "The check failed",
				Text: fmt.Sprintf("This is a fault in %s, not in your game: %v", appName, e), Steps: []string{}, Suspects: []suspect{}, Findings: []finding{}, Mods: []*mod{},
				Conflicts: []conflict{}, LastLines: []string{}, Notes: []string{}}
		}
	}()
	return runCheck(d)
}

func sameFile(a, b string) bool {
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

func notify(title, text string) {
	if err := launch("notify-send", "--app-name="+appName, "--icon="+appID, title, text); err != nil {
		logf("%s: %s", title, text)
	}
}
