package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The logbook turns the plugin's events into jobs. It knows nothing about shared memory, so tests can feed it by hand.

type cost struct {
	Kind     string `json:"kind"` // toll, fine, ferry, train
	Amount   int64  `json:"amount"`
	Detail   string `json:"detail,omitempty"`
	GameTime uint32 `json:"gameTime"`
	At       int64  `json:"at"`
	Game     string `json:"game,omitempty"` // only for costs outside a job
}

type job struct {
	ID          int64   `json:"id"` // when it was first seen, in ms; made unique
	Game        string  `json:"game"`
	Kind        string  `json:"kind"` // job, car_job, bus_job
	Key         string  `json:"key"`
	Status      string  `json:"status"` // open, delivered, cancelled
	Cargo       string  `json:"cargo"`
	Mass        float64 `json:"mass,omitempty"` // kg
	From        string  `json:"from"`
	FromCompany string  `json:"fromCompany,omitempty"`
	To          string  `json:"to"`
	ToCompany   string  `json:"toCompany,omitempty"`
	Market      string  `json:"market,omitempty"`
	Truck       string  `json:"truck,omitempty"`
	Income      int64   `json:"income"` // what was offered
	PlannedKm   float64 `json:"plannedKm,omitempty"`
	Due         uint32  `json:"due,omitempty"` // game minutes
	StartedAt   int64   `json:"startedAt"`
	StartTime   uint32  `json:"startTime"`
	EndedAt     int64   `json:"endedAt,omitempty"`
	EndTime     uint32  `json:"endTime,omitempty"`
	Revenue     int64   `json:"revenue"` // what was paid
	Penalty     int64   `json:"penalty,omitempty"`
	XP          int64   `json:"xp,omitempty"`
	Damage      float64 `json:"damage,omitempty"` // 0..1
	Km          float64 `json:"km,omitempty"`
	Minutes     int64   `json:"minutes,omitempty"`
	FuelUsed    float64 `json:"fuelUsed,omitempty"`   // litres measured while the program was running
	FuelKm      float64 `json:"fuelKm,omitempty"`     // the distance over which that was measured
	FuelPaid    float64 `json:"fuelPaid,omitempty"`   // what the measured fuel cost at the pump, as far as that is known
	FuelPriced  float64 `json:"fuelPriced,omitempty"` // the litres of FuelUsed that FuelPaid covers
	Costs       []cost  `json:"costs,omitempty"`
	Note        string  `json:"note,omitempty"`
}

type lastClock struct {
	Game string `json:"game"`
	Time uint32 `json:"time"`
}

type cursor struct {
	Session int64  `json:"session"`
	Seq     uint32 `json:"seq"`
}

type fuelPrices struct {
	ETS2 float64 `json:"ets2"` // per litre
	ATS  float64 `json:"ats"`
}

type logbookFile struct {
	Version  int                `json:"version"`
	Jobs     []*job             `json:"jobs"`
	Loose    []cost             `json:"loose"` // costs without a job
	Fuel     fuelPrices         `json:"fuel"`
	Fixed    bool               `json:"fixed"` // use the user's price for all fuel
	Stops    []*fuelStop        `json:"stops"`
	Tank     map[string]float64 `json:"tank"`     // average price per litre of what is in the tank, for each game
	Balances map[string]balance `json:"balances"` // the last save of each profile
	Samples  []sample           `json:"samples"`  // how well balances could be explained
	Cursor   cursor             `json:"cursor"`
	Current  int64              `json:"current"`  // the job that is being driven, or 0
	Ended    int64              `json:"ended"`    // the job whose configuration was cleared last; its result comes next
	Reopened int64              `json:"reopened"` // a finished job that appeared again
	WentBack bool               `json:"wentBack"` // the game clock went back since the last delivery
	Clock    lastClock          `json:"clock"`    // the last game time that was seen
	Resync   bool               `json:"resync"`   // the game was started again and may have loaded an older save
}

type event struct {
	kind     string
	at       int64
	gameTime uint32
	x, z     float64
	values   map[string]string
}

type logbook struct {
	mu       sync.Mutex
	path     string
	file     logbookFile
	revision int
	dirty    bool
	saved    time.Time
	problem  string     // why the last save failed
	writing  sync.Mutex // one write at a time, and never while mu is held: a slow disk must not stop the page
}

const logbookVersion = 1

func openLogbook(path string) (*logbook, error) {
	b := &logbook{path: path, file: logbookFile{Version: 1, Fuel: fuelPrices{1.5, 1.05}}, revision: 1}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &b.file); err != nil {
		// Never start over silently: keep the damaged file and use yesterday's copy.
		kept := path + ".damaged-" + time.Now().Format("20060102-150405")
		if err := os.Rename(path, kept); err != nil {
			return nil, err
		}
		logf("the logbook is damaged and was kept as %s", kept)
		empty := logbookFile{Version: logbookVersion, Fuel: fuelPrices{1.5, 1.05}}
		b.file = empty
		if old, err := os.ReadFile(path + ".bak"); err == nil {
			if json.Unmarshal(old, &b.file) == nil {
				logf("restored the logbook from its backup")
			} else {
				b.file = empty // half of a damaged backup is worse than none
			}
		}
	}
	if b.file.Version > logbookVersion {
		// A newer program wrote it. This one would drop what it does not know, so the original is kept.
		writeAtomically(fmt.Sprintf("%s.version-%d", path, b.file.Version), data)
	}
	b.file.Version = logbookVersion
	b.repair()
	return b, nil
}

// repair makes sure that nothing in the file can trip the program later.
func (b *logbook) repair() {
	f := &b.file
	f.Jobs = slices.DeleteFunc(f.Jobs, func(j *job) bool { return j == nil })
	f.Stops = slices.DeleteFunc(f.Stops, func(s *fuelStop) bool { return s == nil || s.Litres <= 0 })
	if f.Current != 0 && b.find(f.Current) == nil {
		f.Current = 0
	}
}

// save writes atomically and keeps one copy that is at least a day old.
func (b *logbook) save(force bool) {
	b.writing.Lock()
	defer b.writing.Unlock()
	b.mu.Lock()
	if !b.dirty || !force && time.Since(b.saved) < time.Minute {
		b.mu.Unlock()
		return
	}
	data, err := json.Marshal(b.file)
	b.dirty, b.saved = false, time.Now()
	b.mu.Unlock()
	if err == nil {
		err = writeAtomically(b.path, data)
	}
	b.mu.Lock()
	b.problem = ""
	if err != nil {
		b.dirty, b.problem = true, err.Error() // the page shows it; the next try comes in a minute
	}
	b.mu.Unlock()
	if err != nil {
		logOnce("save", "cannot save the logbook: %v", err)
		return
	}
	if s, err := os.Stat(b.path + ".bak"); err != nil || time.Since(s.ModTime()) > 24*time.Hour {
		writeAtomically(b.path+".bak", data)
	}
}

func writeAtomically(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path+".new", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

func (b *logbook) changed() { b.dirty = true; b.revision++ }

func (b *logbook) find(id int64) *job {
	if id == 0 {
		return nil
	}
	for i := len(b.file.Jobs) - 1; i >= 0; i-- {
		if b.file.Jobs[i].ID == id {
			return b.file.Jobs[i]
		}
	}
	return nil
}

func (e event) str(key string) string { return strings.ToValidUTF8(e.values[key], "") }

func (e event) int(key string) int64 {
	n, _ := strconv.ParseInt(e.values[key], 10, 64)
	return n
}

func (e event) num(key string) float64 {
	n, _ := strconv.ParseFloat(e.values[key], 64)
	return finite(n)
}

// finite keeps out values that are no numbers: JSON cannot hold them, and one would stop the logbook from being saved.
func finite(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

// jobKey recognises the same job after a reload. Localised names are left out: the language can change.
func jobKey(game, kind string, e event) string {
	return strings.Join([]string{game, kind, e.str("cargo.id"), e.str("source.city.id"), e.str("source.company.id"), e.str("destination.city.id"),
		e.str("destination.company.id"), e.str("income"), e.str("delivery.time")}, "|")
}

// apply takes one event. The game sends an empty configuration first and the job's result right after it.
func (b *logbook) apply(game string, e event, truck string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f := &b.file
	if e.at <= 0 {
		e.at = time.Now().UnixMilli()
	}
	if e.gameTime > 0 {
		b.resync(e.gameTime - 1) // the save was loaded before this happened
	}
	switch e.kind {
	case "config.job", "config.car_job", "config.bus_job":
		kind := strings.TrimPrefix(e.kind, "config.")
		if len(e.values) == 0 {
			// The game reports "no car job" too while a normal job runs.
			if c := b.find(f.Current); c != nil && c.Kind == kind {
				f.Ended, f.Current = c.ID, 0
				b.changed()
			}
			return
		}
		b.begin(game, kind, e, truck)
	case "job.delivered", "car_job.delivered", "bus_job.completed":
		j := b.finishing(game, strings.SplitN(e.kind, ".", 2)[0], e, truck)
		j.Status, j.EndedAt, j.EndTime = "delivered", e.at, e.gameTime
		j.Revenue, j.XP, j.Damage = e.int("revenue"), e.int("earned.xp"), e.num("cargo.damage")
		j.Km, j.Minutes = e.num("distance.km"), e.int("delivery.time")
		if j.Kind != "job" { // these two report the time of arrival, not a duration
			j.Minutes = 0
			if j.StartTime > 0 && e.gameTime > j.StartTime {
				j.Minutes = int64(e.gameTime - j.StartTime)
			}
		}
		if j.Km > 0 && j.FuelKm > j.Km*1.1 { // parts were driven twice after loading a save; the game only knows one of them
			part := j.Km / j.FuelKm
			j.FuelUsed, j.FuelPaid, j.FuelPriced, j.FuelKm = j.FuelUsed*part, j.FuelPaid*part, j.FuelPriced*part, j.Km
		}
		f.WentBack, f.Reopened = false, 0
	case "job.cancelled", "car_job.cancelled", "bus_job.cancelled":
		j := b.finishing(game, strings.SplitN(e.kind, ".", 2)[0], e, truck)
		j.Status, j.EndedAt, j.EndTime, j.Penalty = "cancelled", e.at, e.gameTime, e.int("cancel.penalty")
		f.WentBack, f.Reopened = false, 0
	case "player.fined":
		b.spend(game, cost{Kind: "fine", Amount: e.int("fine.amount"), Detail: e.str("fine.offence")}, e)
	case "player.tollgate.paid":
		b.spend(game, cost{Kind: "toll", Amount: e.int("pay.amount")}, e)
	case "player.use.ferry", "player.use.train":
		detail := strings.Trim(e.str("source.name")+" → "+e.str("target.name"), " →")
		if e.str("source.name") != "" && e.str("target.name") != "" {
			detail = e.str("source.name") + " → " + e.str("target.name")
		}
		b.spend(game, cost{Kind: strings.TrimPrefix(e.kind, "player.use."), Amount: e.int("pay.amount"), Detail: detail}, e)
	case "player.refuel":
		b.refuelled(game, e)
	case "clock.back":
		b.wentBack(game, e)
	default:
		return
	}
	b.changed()
}

// newSession is called when the game was started again. It says itself which job is on the road, and it may have loaded a save
// that is older than the last delivery, above all after a crash.
func (b *logbook) newSession() {
	b.mu.Lock()
	defer b.mu.Unlock()
	f := &b.file
	f.Current, f.Ended, f.Reopened, f.WentBack, f.Resync = 0, 0, 0, true, true
	b.changed()
}

// clock tells the current game time while driving.
func (b *logbook) clock(game string, gameTime uint32) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if gameTime == 0 {
		return
	}
	f := &b.file
	if f.Resync && f.Clock.Game == game {
		b.undoLoose(game, f.Clock.Time, gameTime, time.Now().UnixMilli())
	}
	f.Clock = lastClock{game, gameTime}
	b.resync(gameTime)
	if f.Current == 0 {
		f.Resync = false // no job is on the road, so there is none to compare
	}
	if j := b.find(b.file.Current); j != nil && j.StartTime == 0 && gameTime > 0 {
		j.StartTime = gameTime // the first messages of a session carry no time
		b.dirty = true
	}
}

// resync drops costs that the loaded save has not seen, as soon as the job and the time are both known.
func (b *logbook) resync(gameTime uint32) {
	f := &b.file
	if j := b.find(f.Current); f.Resync && gameTime > 0 && j != nil {
		f.Resync = false
		b.rewind(j, gameTime)
		b.changed()
	}
}

func (b *logbook) newJob(game, kind string, e event) *job {
	id := e.at
	for b.find(id) != nil {
		id++
	}
	j := &job{ID: id, Game: game, Kind: kind, Status: "open", StartedAt: e.at, StartTime: e.gameTime}
	b.file.Jobs = append(b.file.Jobs, j)
	return j
}

func (b *logbook) begin(game, kind string, e event, truck string) {
	f := &b.file
	key := jobKey(game, kind, e)
	j := b.find(f.Current)
	if j == nil || j.Key != key {
		j = nil
		for i := len(f.Jobs) - 1; i >= 0 && i >= len(f.Jobs)-200; i-- {
			if f.Jobs[i].Key == key && f.Jobs[i].Status == "open" {
				j = f.Jobs[i]
				break
			}
		}
	}
	if j == nil {
		// A finished job that comes back means that an older save was loaded. The clock confirms it, before or after.
		for i := len(f.Jobs) - 1; i >= 0 && i >= len(f.Jobs)-20; i-- {
			if old := f.Jobs[i]; old.Key == key {
				if f.WentBack || e.gameTime > 0 && e.gameTime < old.EndTime {
					b.reopen(old, e.gameTime)
					j = old
				} else {
					f.Reopened = old.ID
					b.changed()
					return
				}
				break
			}
		}
	}
	if j == nil {
		j = b.newJob(game, kind, e)
		j.Key = key
	}
	j.Cargo, j.From, j.To = e.str("cargo"), e.str("source.city"), e.str("destination.city")
	j.FromCompany, j.ToCompany = e.str("source.company"), e.str("destination.company")
	j.Mass, j.Income, j.PlannedKm = e.num("cargo.mass"), e.int("income"), e.num("planned_distance.km")
	j.Due, j.Market = uint32(e.int("delivery.time")), e.str("job.market")
	if j.Market == "" {
		j.Market = e.str("car_job.market")
	}
	if truck != "" {
		j.Truck = truck
	}
	if j.StartTime == 0 {
		j.StartTime = e.gameTime
	}
	f.Current, f.Ended, f.Reopened = j.ID, 0, 0
	b.changed()
}

func (b *logbook) reopen(j *job, gameTime uint32) {
	j.Status, j.EndedAt, j.EndTime, j.Revenue, j.Penalty, j.XP, j.Damage, j.Km, j.Minutes = "open", 0, 0, 0, 0, 0, 0, 0, 0
	if gameTime > 0 {
		b.rewind(j, gameTime)
	}
}

func before(costs []cost, gameTime uint32) []cost {
	var kept []cost
	for _, c := range costs {
		if c.GameTime <= gameTime {
			kept = append(kept, c)
		}
	}
	return kept
}

// finishing is the job that a result belongs to. Without one (the program missed the start) a bare entry is made.
func (b *logbook) finishing(game, kind string, e event, truck string) *job {
	f := &b.file
	for _, id := range []int64{f.Ended, f.Current} {
		if j := b.find(id); j != nil && j.Status == "open" && j.Kind == kind {
			f.Ended = 0
			if f.Current == id {
				f.Current = 0
			}
			return j
		}
	}
	j := b.newJob(game, kind, e)
	j.Truck, j.StartTime = truck, 0
	return j
}

func (b *logbook) spend(game string, c cost, e event) {
	c.GameTime, c.At = e.gameTime, e.at
	if j := b.find(b.file.Current); j != nil {
		j.Costs = append(j.Costs, c)
		return
	}
	c.Game = game
	b.file.Loose = append(b.file.Loose, c)
}

// wentBack undoes what an older save has not seen yet. Changing the profile moves the clock too, so only the current job is touched.
func (b *logbook) wentBack(game string, e event) {
	f := &b.file
	f.WentBack = true
	if old := b.find(f.Reopened); old != nil {
		b.reopen(old, e.gameTime)
		f.Current, f.Reopened = old.ID, 0
		return
	}
	// A jump of more than two game days is most likely another profile, whose clock says nothing about this one.
	from := e.int("from")
	if from-int64(e.gameTime) > 2*24*60 {
		return
	}
	if j := b.find(f.Current); j != nil {
		b.rewind(j, e.gameTime)
	}
	b.undoLoose(game, uint32(max(from, 0)), e.gameTime, e.at)
}

// undoLoose drops what was paid without a job after the save that was loaded: it will be paid again. Only today's payments,
// and only for a jump of up to two game days: another profile can have had the same time.
func (b *logbook) undoLoose(game string, from, to uint32, now int64) {
	if from <= to || from-to > 2*24*60 {
		return
	}
	undone := func(g string, job int64, t uint32, at int64) bool {
		return g == game && job == 0 && t > to && t <= from && now-at < 24*3600_000
	}
	f := &b.file
	loose, stops := len(f.Loose), len(f.Stops)
	f.Loose = slices.DeleteFunc(f.Loose, func(c cost) bool { return undone(c.Game, 0, c.GameTime, c.At) })
	f.Stops = slices.DeleteFunc(f.Stops, func(s *fuelStop) bool { return undone(s.Game, s.Job, s.GameTime, s.At) })
	if loose != len(f.Loose) || stops != len(f.Stops) {
		b.changed()
	}
}

// rewind drops what an older save has not seen.
func (b *logbook) rewind(j *job, gameTime uint32) {
	j.Costs = before(j.Costs, gameTime)
	b.file.Stops = slices.DeleteFunc(b.file.Stops, func(s *fuelStop) bool { return s.Job == j.ID && s.GameTime > gameTime })
}

// drive adds measured fuel and distance to the current job.
func (b *logbook) drive(litres, km float64, truck string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	j := b.find(b.file.Current)
	if j == nil {
		return
	}
	j.FuelUsed += litres
	if price := b.file.Tank[j.Game]; price > 0 {
		j.FuelPaid += litres * price
		j.FuelPriced += litres
	}
	j.FuelKm += km
	if j.Truck == "" {
		j.Truck = truck
	}
	b.dirty = true // no new revision: the page gets the current job with every state, not the whole book
}

// current is a copy of the job on the road.
func (b *logbook) current() *job {
	j := b.find(b.file.Current)
	if j == nil {
		return nil
	}
	c := *j
	c.Costs = slices.Clone(j.Costs)
	return &c
}

// removeLoose deletes a cost without a job.
func (b *logbook) removeLoose(at int64, kind string, amount int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, c := range b.file.Loose {
		if c.At == at && c.Kind == kind && c.Amount == amount {
			b.file.Loose = slices.Delete(b.file.Loose, i, i+1)
			b.changed()
			return true
		}
	}
	return false
}

func (b *logbook) remove(id int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, j := range b.file.Jobs {
		if j.ID == id {
			b.file.Jobs = append(b.file.Jobs[:i:i], b.file.Jobs[i+1:]...)
			if b.file.Current == id {
				b.file.Current = 0
			}
			b.changed()
			return true
		}
	}
	return false
}

func (b *logbook) setNote(id int64, note string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	j := b.find(id)
	if j == nil {
		return false
	}
	if r := []rune(note); len(r) > 2000 {
		note = string(r[:2000])
	}
	j.Note = note
	b.changed()
	return true
}

func (b *logbook) setFuel(p fuelPrices, fixed bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.file.Fuel, b.file.Fixed = p, fixed
	b.changed()
}

// ---- money ----

// fuelCost uses the price at the pumps where the fuel came from, and the user's own price for the rest.
// The employer pays the fuel of a quick job.
func (f *logbookFile) fuelCost(j *job) float64 {
	if j.Market == "quick_job" {
		return 0
	}
	price := f.Fuel.ETS2
	if j.Game == "ats" {
		price = f.Fuel.ATS
	}
	if f.Fixed {
		return j.FuelUsed * price
	}
	return j.FuelPaid + (j.FuelUsed-j.FuelPriced)*price
}

func (j *job) spent() (sum int64) {
	for _, c := range j.Costs {
		sum += c.Amount
	}
	return
}

func (f *logbookFile) profit(j *job) float64 {
	return float64(j.Revenue-j.Penalty-j.spent()) - f.fuelCost(j)
}
