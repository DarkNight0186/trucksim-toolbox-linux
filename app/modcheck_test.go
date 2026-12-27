package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type world struct {
	t       *testing.T
	d       documentFolder
	library string
}

// newWorld is a home folder with Steam and an empty native ETS2.
func newWorld(t *testing.T) *world {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	forgetLibraries()
	t.Cleanup(forgetLibraries)
	steam := filepath.Join(home, ".local/share/Steam")
	docs := filepath.Join(home, ".local/share/Euro Truck Simulator 2")
	for _, d := range []string{steam + "/steamapps/common", docs + "/mod", docs + "/profiles/4A6F"} {
		os.MkdirAll(d, 0755)
	}
	return &world{t, documentFolder{key: "ets2", path: docs, kind: "native"}, steam}
}

func manifest(name, made string) string {
	m := "SiiNunit\n{\nmod_package : .package_name\n{\n\tpackage_version: \"1.0\"\n\tdisplay_name: \"" + name + "\"\n\tcategory[]: \"truck\"\n"
	if made != "" {
		m += "\tcompatible_versions[]: \"" + made + "\"\n"
	}
	return m + "}\n}\n"
}

func (w *world) log(end string, mods []string, lines ...string) {
	b := &strings.Builder{}
	fmt.Fprintf(b, "************ : log created on : %s\n", time.Now().Format("Monday January 02 2006 @ 15:04:05"))
	b.WriteString("00:00:00.000 : [sys] running on x86_64 / Linux\n00:00:00.858 : Euro Truck Simulator 2 init ver.1.62.1.3s (rev. e03a6b98df74)\n")
	if len(mods) > 0 {
		fmt.Fprintf(b, "00:00:20.000 : [mods] Active %d mods (local: 1, workshop: 1)\n", len(mods))
	}
	profile := "SiiNunit\n{\nuser_profile : _nameless.1 {\n active_mods: " + fmt.Sprint(len(mods)) + "\n"
	for i := len(mods) - 1; i >= 0; i-- { // the log's order is not the profile's
		pack, name, _ := strings.Cut(mods[i], "|")
		if id := workshopID(pack); id != "" {
			fmt.Fprintf(b, "00:00:20.001 : [mods] Active workshop mod ID %s (name: %s, version: 1.0, author: A (B))\n", id, name)
		} else {
			fmt.Fprintf(b, "00:00:20.001 : [mods] Active local mod %s (name: %s, version: 1.0, author: A)\n", pack, name)
		}
	}
	for i, m := range mods {
		profile += fmt.Sprintf(" active_mods[%d]: \"%s\"\n", i, m)
	}
	for _, l := range lines {
		b.WriteString(l + "\n")
	}
	b.WriteString(end)
	os.WriteFile(w.d.path+"/game.log.txt", []byte(b.String()), 0644)
	os.WriteFile(w.d.path+"/profiles/4A6F/profile.sii", []byte(profile+"}\n\n}\n"), 0644)
}

const quitEnd = "00:03:00.000 : quit\n00:03:00.100 : [sys] process shutdown\n"

func (w *world) check() *checkResult {
	r := runCheck(w.d)
	w.t.Logf("%s/%s: %s | %s | suspects %+v", r.Outcome, r.Level, r.Headline, r.Text, r.Suspects)
	return r
}

func TestCheckNamesTheMod(t *testing.T) {
	w := newWorld(t)
	writeZip(w.d.path+"/mod/volvo.scs", map[string]string{"manifest.sii": manifest("My Volvo", "1.62.*"), "vehicle/truck/volvo/int.pmd": "x", "def/vehicle/truck/volvo/data.sii": "a", "def/economy_data.sii": "1"})
	writeV1(w.d.path+"/mod/economy.scs", map[string]string{"manifest.sii": manifest("Economy", ""), "def/economy_data.sii": "2"}, true)
	mods := []string{"volvo|My Volvo", "economy|Economy"}
	bad := "00:02:59.900 : <ERROR> [model] Unable to load model geometry '/vehicle/truck/volvo/int.pmd'"
	w.log("", mods, "00:01:00.000 : <ERROR> [sdk] prism::sdk::lookup_channel: channel 'truck.x.y' not found", bad)
	r := w.check()
	if r.Outcome != "stopped" || r.Level != "likely" || r.Headline != "Most likely: My Volvo" || r.Version != "1.62.1.3" || r.Profile != "Jo" {
		t.Errorf("%+v", r)
	}
	if len(r.Findings) != 1 || !r.Findings[0].AtEnd || r.Findings[0].Rule != "model" {
		t.Errorf("%+v", r.Findings)
	}
	if len(r.Conflicts) != 1 || r.Conflicts[0].Winner != "Economy" || r.Conflicts[0].Files[0] != "def/economy_data.sii" || r.Mods[0].Name != "Economy" {
		t.Errorf("%+v", r.Conflicts)
	}
	// The same message early in a session that was closed normally is no crash.
	w.log(quitEnd, mods, bad)
	if r := w.check(); r.Outcome != "closed" || r.Level != "ok" {
		t.Errorf("%+v", r)
	}
	os.WriteFile(w.d.path+"/game.crash.txt", []byte("x"), 0644)
	os.Chtimes(w.d.path+"/game.crash.txt", time.Now(), time.Now().Add(time.Minute))
	if r := w.check(); r.Outcome != "crashed" {
		t.Error("a newer crash report was ignored")
	}
}

func TestCheckFindsMentions(t *testing.T) {
	w := newWorld(t)
	content := w.library + "/steamapps/workshop/content/227300/3280000000"
	os.MkdirAll(content, 0755)
	os.WriteFile(content+"/versions.sii", []byte("SiiNunit\n{\npackage_version_info : .old\n{\n package_name: \"161_content\"\n compatible_versions[]: \"1.61.*\"\n}\npackage_version_info : .new\n{\n package_name: \"162_content\"\n compatible_versions[]: \"1.62.*\"\n}\n}\n"), 0644)
	writeZip(content+"/161_content.scs", map[string]string{"manifest.sii": manifest("Old", "")})
	writeZip(content+"/162_content.scs", map[string]string{"manifest.sii": manifest("City Map", ""), "def/city/x.sii": "company: company.permanent.adm"})
	writeZip(w.d.path+"/mod/late.scs", map[string]string{"manifest.sii": manifest("Late", "1.50.*")})
	pack := fmt.Sprintf("%s%016X", workshopPrefix, 3280000000)
	w.log("", []string{pack + "|City Map", "late|Late", "nofile|No File"}, "00:02:59.900 : <ERROR> Missing permanent company data (company.permanent.adm)!")
	r := w.check()
	if r.Headline != "Most likely: City Map" || r.Findings[0].Rule != "company" {
		t.Errorf("%+v", r)
	}
	byName := map[string]*mod{}
	for _, m := range r.Mods {
		byName[m.Name] = m
	}
	if !byName["Late"].Outdated || byName["No File"].Problem != "missing" || byName["City Map"].Outdated || !strings.HasSuffix(byName["City Map"].Path, "162_content.scs") {
		t.Errorf("%+v %+v", byName["Late"], byName["City Map"])
	}
}

func TestCheckStaysHonest(t *testing.T) {
	w := newWorld(t)
	writeZip(w.d.path+"/mod/a.scs", map[string]string{"manifest.sii": manifest("A", ""), "vehicle/a.pmd": "x"})
	mods := []string{"a|A"}
	many := []string{}
	for i := range 500 {
		many = append(many, fmt.Sprintf("00:00:%02d.000 : <ERROR> [model] broken '/vehicle/a.pmd'", 21+i/50))
	}
	w.log("", mods, append(many, "00:30:00.000 : Game has been auto-saved.")...)
	if r := w.check(); r.Level != "unknown" || len(r.Suspects) != 1 {
		t.Errorf("early noise was taken for a cause: %+v", r)
	}
	w.log("", mods, "00:03:42.036 : <ERROR> [dx11] Failed to lock vertex buffer range of 8484748 bytes at offset 0. [0x80004005]")
	if r := w.check(); r.Level != "possible" || len(r.Suspects) != 0 || r.Findings[0].Rule != "graphics" {
		t.Errorf("%+v", r)
	}
	w.log("", mods, "00:03:42.036 : <ERROR> [unit] File '<D:/steam/steamapps/common/Euro Truck Simulator 2/dlc_balkan_e.scs | >/def/country/romania/traffic.dlc_balkan_e.sii' is broken")
	if r := w.check(); r.Level != "unknown" || len(r.Suspects) != 0 {
		t.Errorf("a DLC file was blamed on a mod: %+v", r)
	}
	w.log("", nil)
	if r := w.check(); r.Headline != "No mod was active" {
		t.Errorf("%+v", r)
	}
	os.Remove(w.d.path + "/game.log.txt")
	if r := w.check(); r.Outcome != "nolog" {
		t.Errorf("%+v", r)
	}
}

func TestVersions(t *testing.T) {
	for p, want := range map[string]bool{"1.62.*": true, "1.62.1.*": true, "1.62": true, "*": true, "1.61.*": false, "1.6.*": false, "1.62.2.*": false} {
		if versionFits("1.62.1.3", []string{p}) != want {
			t.Error(p)
		}
	}
	if siiText(`K\xc3\xb6ln \"x\"`) != `Köln "x"` {
		t.Error(siiText(`K\xc3\xb6ln \"x\"`))
	}
}

func TestFloodedLog(t *testing.T) {
	w := newWorld(t)
	mods, lines := []string{}, []string{}
	for i := range 150 {
		n := fmt.Sprintf("mod%d", i)
		writeZip(w.d.path+"/mod/"+n+".scs", map[string]string{"manifest.sii": manifest(n, ""), "def/" + n + ".sii": "x"})
		mods = append(mods, n+"|"+n)
	}
	for i := range 60000 {
		lines = append(lines, fmt.Sprintf("00:10:00.000 : <ERROR> [model] broken '/vehicle/x%d.pmd'", i%3000))
	}
	w.log("", mods, append(lines, "00:20:00.000 : <ERROR> [model] broken '"+w.d.path+"/mod/mod149.scs'")...)
	begin := time.Now()
	r := w.check()
	if took := time.Since(begin); took > 5*time.Second {
		t.Error("too slow:", took)
	}
	if r.Headline != "Most likely: mod149" {
		t.Error(r.Headline)
	}
}

// Some game versions may end their log in another way. The plugin still says that it was unloaded.
func TestCleanEndByPlugin(t *testing.T) {
	w := newWorld(t)
	shmDir = t.TempDir()
	defer func() { shmDir = "/dev/shm" }()
	put := func(active byte, session int64) {
		tele, head := make(raw, telemetryBytes), make(raw, eventsHeader)
		tele[atActive], tele[atGame] = active, active
		head[0] = eventsVersion
		binary.LittleEndian.PutUint64(head[16:], uint64(session))
		os.WriteFile(shmDir+"/TSGPSTelemetry", tele, 0600)
		os.WriteFile(shmDir+"/TSGPSEvents", head, 0600)
	}
	w.log("", nil, "00:01:00.000 : something new at the end")
	put(0, time.Now().UnixMilli())
	if r := w.check(); r.Outcome != "closed" {
		t.Error(r.Outcome)
	}
	put(1, time.Now().UnixMilli())
	if r := w.check(); r.Outcome != "stopped" {
		t.Error("a crash was taken for a normal end")
	}
	put(0, time.Now().Add(-time.Hour).UnixMilli())
	if r := w.check(); r.Outcome != "stopped" {
		t.Error("the end of another session was used")
	}
}
