package main

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// The recorder reads the files that the game plugin writes to /dev/shm. It never writes there.
// Offsets come from plugin/scs-telemetry/inc/scs-telemetry-common.hpp; tests/layout.cpp checks them against the compiler.

const (
	telemetryBytes = 4400
	atActive       = 0
	atPaused       = 4
	atGame         = 52
	atTime         = 64
	atFuel         = 1000
	atOdometer     = 1056
	atTruckBrand   = 2364
	atTruckName    = 2492

	eventsHeader     = 32
	eventsCapacity   = 512
	eventsAttributes = 24
	eventSize        = 72 + eventsAttributes*(64+48)
	eventsVersion    = 2
)

var shmDir = "/dev/shm"

type raw []byte

func (r raw) u32(at int) uint32 { return binary.LittleEndian.Uint32(r[at:]) }
func (r raw) i64(at int) int64  { return int64(binary.LittleEndian.Uint64(r[at:])) }
func (r raw) f32(at int) float64 {
	return float64(math.Float32frombits(r.u32(at)))
}
func (r raw) f64(at int) float64 { return math.Float64frombits(binary.LittleEndian.Uint64(r[at:])) }
func (r raw) str(at, size int) string {
	s := string(r[at : at+size])
	if i := strings.IndexByte(s, 0); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(strings.ToValidUTF8(s, ""))
}

// openShared opens a plugin file if it is ours: anyone may create files in /dev/shm.
func openShared(name string) *os.File {
	f, err := os.OpenFile(filepath.Join(shmDir, name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		f.Close()
		return nil
	}
	return f
}

type telemetry struct {
	active, paused bool
	game           string
	time           uint32 // game minutes
	fuel, odometer float64
	truck          string
}

func readTelemetry() (t telemetry) {
	f := openShared("TSGPSTelemetry")
	if f == nil {
		return
	}
	defer f.Close()
	r := make(raw, telemetryBytes)
	if _, err := f.ReadAt(r, 0); err != nil {
		return
	}
	t.active, t.paused = r[atActive] != 0, r[atPaused] != 0
	t.game = map[uint32]string{1: "ets2", 2: "ats"}[r.u32(atGame)]
	t.time = r.u32(atTime)
	t.fuel, t.odometer = finite(r.f32(atFuel)), finite(r.f32(atOdometer))
	brand, name := r.str(atTruckBrand, 64), r.str(atTruckName, 64)
	t.truck = strings.TrimSpace(brand + " " + strings.TrimSpace(strings.TrimPrefix(name, brand)))
	return
}

// otherPlugin is true while the game runs a plugin version whose data this program does not know.
var otherPlugin atomic.Bool

// readEvents returns what happened since the cursor. The plugin clears the list at every game start, which gives a new session.
func readEvents(c cursor) (out []event, next cursor, missed bool) {
	f := openShared("TSGPSEvents")
	if f == nil {
		return nil, c, false
	}
	defer f.Close()
	head := make(raw, eventsHeader)
	if _, err := f.ReadAt(head, 0); err != nil || head.u32(0) == 0 { // 0: the game is just starting
		return nil, c, false
	}
	if head.u32(0) != eventsVersion || head.u32(4) != eventsCapacity {
		otherPlugin.Store(true)
		return nil, c, false
	}
	otherPlugin.Store(false)
	last, session := head.u32(8), head.i64(16)
	if session != c.Session {
		c = cursor{Session: session}
	}
	if last < c.Seq {
		c.Seq = 0
	}
	if last-c.Seq > eventsCapacity {
		c.Seq, missed = last-eventsCapacity, true
	}
	for c.Seq < last {
		seq := c.Seq + 1
		at := int64(eventsHeader) + int64((seq-1)%eventsCapacity)*eventSize
		r := make(raw, eventSize)
		if _, err := f.ReadAt(r, at); err != nil {
			break
		}
		var again [4]byte
		if _, err := f.ReadAt(again[:], at); err != nil {
			break
		}
		if r.u32(0) != seq || binary.LittleEndian.Uint32(again[:]) != seq {
			if r.u32(0) > seq { // overwritten meanwhile
				c.Seq, missed = seq, true
				continue
			}
			break
		}
		e := event{at: r.i64(8), gameTime: r.u32(16), x: finite(r.f64(24)), z: finite(r.f64(32)), kind: r.str(40, 32), values: map[string]string{}}
		for i := range min(int(r.u32(4)), eventsAttributes) {
			a := 72 + i*(64+48)
			if name := r.str(a, 64); name != "" {
				e.values[name] = r.str(a+64, 48)
			}
		}
		out = append(out, e)
		c.Seq = seq
	}
	return out, c, missed
}

type recorder struct {
	book *logbook
	last telemetry
	game string
	fuel fuelWatch
}

// step runs once a second.
func (r *recorder) step() {
	t := readTelemetry()
	if t.game != "" {
		r.game = t.game
	}
	r.book.mu.Lock()
	from := r.book.file.Cursor
	r.book.mu.Unlock()
	events, next, missed := readEvents(from)
	if missed {
		logf("some events were overwritten before they could be read")
	}
	if len(events) > 0 && r.game == "" {
		r.game = lastPlayed() // the game is closed already and no longer says which one it is
	}
	if next.Session != from.Session {
		r.book.newSession()
	}
	for _, e := range events {
		r.book.apply(r.game, e, t.truck)
	}
	if next != from {
		r.book.mu.Lock()
		r.book.file.Cursor = next
		r.book.dirty = true
		r.book.mu.Unlock()
	}
	if t.active && !t.paused && next.Session == from.Session { // right after a start, t can still be of the session before
		r.book.clock(r.game, t.time)
	}
	r.fuel.step(r.book, t)
	r.measure(t)
	r.last = t
	r.book.save(len(events) > 0)
}

// safeStep keeps recording should one second go wrong.
func (r *recorder) safeStep() {
	defer func() {
		if e := recover(); e != nil {
			logOnce("step", "a step of the recorder failed: %v", e)
		}
	}()
	r.step()
}

// measure adds the fuel burnt since the last second. Jumps are refuelling, a new truck or a loaded save, not driving.
func (r *recorder) measure(t telemetry) {
	if !t.active || !r.last.active || t.paused || t.game != r.last.game || t.truck != r.last.truck {
		return
	}
	km, litres := t.odometer-r.last.odometer, r.last.fuel-t.fuel
	if km < 0 || km > 5 || litres < 0 || litres > 5 || km == 0 && litres == 0 {
		return
	}
	r.book.drive(litres, km, t.truck)
}

// cleanEnd is true when the plugin was unloaded in order during the session of this log. A crash leaves it marked as active.
func cleanEnd(started, ended time.Time) bool {
	f := openShared("TSGPSEvents")
	if f == nil {
		return false
	}
	defer f.Close()
	head := make(raw, eventsHeader)
	if _, err := f.ReadAt(head, 0); err != nil || head.u32(0) == 0 {
		return false
	}
	session := time.UnixMilli(head.i64(16))
	if session.Before(started.Add(-2*time.Second)) || session.After(ended.Add(2*time.Second)) {
		return false // of another session
	}
	if f := openShared("TSGPSTelemetry"); f != nil {
		defer f.Close()
		r := make(raw, atGame+4)
		_, err := f.ReadAt(r, 0)
		return err == nil && r[atActive] == 0 && r.u32(atGame) == 0
	}
	return false
}

// lastPlayed is the game that wrote its log last.
func lastPlayed() string {
	best, newest := "ets2", time.Time{}
	for _, d := range documentFolders() {
		if s, err := os.Stat(filepath.Join(d.path, "game.log.txt")); err == nil && s.ModTime().After(newest) {
			best, newest = d.key, s.ModTime()
		}
	}
	return best
}
