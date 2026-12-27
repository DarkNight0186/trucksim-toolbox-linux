package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
)

const pluginName = "trucksim-gps-telemetry"

//go:embed plugins/trucksim-gps-telemetry.so
var nativePlugin []byte

//go:embed plugins/trucksim-gps-telemetry.dll
var protonPlugin []byte

// gameInstall is one executable that can load a plugin; a game folder holds the Linux or the Windows build, or both.
type gameInstall struct {
	key    string
	proton bool
	folder string // <game>/bin/<platform>
}

func (g gameInstall) pluginPath() string {
	name := pluginName + ".so"
	if g.proton {
		name = pluginName + ".dll"
	}
	return filepath.Join(g.folder, "plugins", name)
}

func (g gameInstall) plugin() []byte {
	if g.proton {
		return protonPlugin
	}
	return nativePlugin
}

// installed is true for any copy: the telemetry program for TruckSim GPS installs the same plugin and keeps it up to date.
func (g gameInstall) installed() bool { return existing(g.pluginPath()) != "" }

// installedMark is an empty file named after a plugin version that this program installed.
func installedMark(plugin []byte) string {
	return filepath.Join(configDir(), "plugins", fmt.Sprintf("%x", sha256.Sum256(plugin)))
}

// outdated is true for an older copy that this program installed. Any other copy belongs to the telemetry program.
func (g gameInstall) outdated() bool {
	now, err := os.ReadFile(g.pluginPath())
	return err == nil && !bytes.Equal(now, g.plugin()) && existing(installedMark(now)) != ""
}

func (g gameInstall) label() string {
	if g.proton {
		return gameFolders[g.key] + " (Proton)"
	}
	return gameFolders[g.key] + " (native Linux)"
}

func findGames(extra ...string) []gameInstall {
	roots := map[string][]string{}
	for _, l := range steamLibraries() {
		for key, name := range gameFolders {
			roots[key] = append(roots[key], filepath.Join(l, "steamapps/common", name))
		}
	}
	for _, e := range append(savedGames(), extra...) {
		roots["ets2"], roots["ats"] = append(roots["ets2"], e), append(roots["ats"], e)
	}
	var out []gameInstall
	seen := map[string]bool{}
	for _, key := range []string{"ets2", "ats"} {
		exe := map[string]string{"ets2": "eurotrucks2", "ats": "amtrucks"}[key]
		for _, root := range roots[key] {
			for _, proton := range []bool{false, true} {
				folder, file := filepath.Join(root, "bin/linux_x64"), exe
				if proton {
					folder, file = filepath.Join(root, "bin/win_x64"), exe+".exe"
				}
				real, err := filepath.EvalSymlinks(filepath.Join(folder, file))
				if err == nil && !seen[real] {
					seen[real] = true
					out = append(out, gameInstall{key, proton, folder})
				}
			}
		}
	}
	return out
}

func installPlugins(games []gameInstall) (failures []string) {
	for _, g := range games {
		path := g.pluginPath()
		if g.installed() && !g.outdated() {
			logf("%s: plugin is installed", g.label())
			continue
		}
		// Write next to the target and rename: a running game keeps the file that it loaded.
		err := os.MkdirAll(filepath.Dir(path), 0755)
		if err == nil {
			if err = os.WriteFile(path+".new", g.plugin(), 0755); err == nil {
				err = os.Rename(path+".new", path)
			}
		}
		if err != nil {
			logf("%s: cannot install the plugin: %v", g.label(), err)
			failures = append(failures, fmt.Sprintf("%s: %v", g.label(), err))
			continue
		}
		if err := writeAtomically(installedMark(g.plugin()), nil); err != nil {
			logf("cannot remember the plugin version: %v", err)
		}
		logf("%s: installed %s (restart the game if it is running)", g.label(), path)
	}
	return failures
}

// removePlugins leaves the plugin alone while the telemetry program still needs it.
func removePlugins(games []gameInstall) {
	home, _ := os.UserHomeDir()
	if existing(home, ".local/bin/trucksimgps-linux") != "" {
		logf("the game plugin stays: your telemetry program for TruckSim GPS uses it too")
		return
	}
	for _, g := range games {
		if err := os.Remove(g.pluginPath()); err == nil {
			logf("%s: removed %s", g.label(), g.pluginPath())
		} else if !os.IsNotExist(err) {
			logf("%s: %v", g.label(), err)
		}
	}
}
