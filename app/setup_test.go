package main

import (
	"os"
	"testing"
)

func TestPluginUpdates(t *testing.T) {
	newWorld(t)
	g := gameInstall{key: "ets2", folder: t.TempDir()}
	content := func() string { b, _ := os.ReadFile(g.pluginPath()); return string(b) }
	installPlugins([]gameInstall{g})
	if content() != string(nativePlugin) || g.outdated() {
		t.Fatal("not installed")
	}
	// A copy from the telemetry program stays as it is.
	os.WriteFile(g.pluginPath(), []byte("theirs"), 0755)
	installPlugins([]gameInstall{g})
	if content() != "theirs" {
		t.Error("the plugin of the other program was replaced")
	}
	// An older copy of our own is updated.
	writeAtomically(installedMark([]byte("theirs")), nil)
	if !g.outdated() {
		t.Error("not seen as outdated")
	}
	installPlugins([]gameInstall{g})
	if content() != string(nativePlugin) {
		t.Error("not updated")
	}
}
