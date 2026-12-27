package main

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	logMu   sync.Mutex
	logTail []string
)

// logf prints a line and remembers the last hundred for the report: started from a menu, nobody sees the output.
func logf(format string, args ...any) {
	line := time.Now().Format("01-02 15:04:05") + "  " + fmt.Sprintf(format, args...)
	fmt.Println(line)
	logMu.Lock()
	defer logMu.Unlock()
	if logTail = append(logTail, line); len(logTail) > 100 {
		logTail = append([]string{}, logTail[len(logTail)-100:]...)
	}
}

func recentLog() []string {
	logMu.Lock()
	defer logMu.Unlock()
	return append([]string{}, logTail...)
}

var logged sync.Map

// logOnce logs a repeating problem again only when its text changes.
func logOnce(key, format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	if old, ok := logged.Swap(key, text); !ok || old != text {
		logf("%s", text)
	}
}

func configDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(dir, appID)
}

func dataDir() string {
	if d := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, appID)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local/share", appID)
}

func existing(parts ...string) string {
	p := filepath.Join(parts...)
	if s, err := os.Stat(p); err != nil || s.IsDir() {
		return ""
	}
	return p
}

func subfolders(dir string) (out []string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if s, err := os.Stat(filepath.Join(dir, e.Name())); err == nil && s.IsDir() {
			out = append(out, e.Name())
		}
	}
	return
}

// decodeName turns the hex folder name of a profile into its display name.
func decodeName(id string) string {
	b, err := hex.DecodeString(id)
	if err != nil || len(b) == 0 {
		return id
	}
	return strings.ToValidUTF8(string(b), "\uFFFD")
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
