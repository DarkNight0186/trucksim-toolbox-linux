package main

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func ev(kind string, at int64, gt uint32, kv ...string) event {
	e := event{kind: kind, at: at, gameTime: gt, values: map[string]string{}}
	for i := 0; i+1 < len(kv); i += 2 {
		e.values[kv[i]] = kv[i+1]
	}
	return e
}

func start(at int64, gt uint32, income string) event {
	return ev("config.job", at, gt, "cargo.id", "cheese", "cargo", "Käse", "source.city.id", "berlin", "source.city", "Berlin", "destination.city.id", "koln", "destination.city", "Köln",
		"income", income, "delivery.time", "3000", "planned_distance.km", "570", "cargo.mass", "20500", "job.market", "cargo_market")
}

func testBook(t *testing.T) *logbook {
	b, err := openLogbook(filepath.Join(t.TempDir(), "x", "logbook.json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDelivery(t *testing.T) {
	b := testBook(t)
	play := func(es ...event) {
		for _, e := range es {
			b.apply("ets2", e, "Scania S")
		}
	}
	play(start(1000, 1500, "25000"), ev("config.car_job", 1001, 1500), start(1100, 1510, "25000"))
	play(ev("player.tollgate.paid", 1200, 1600, "pay.amount", "42"), ev("player.fined", 1300, 1700, "fine.offence", "speeding", "fine.amount", "550"),
		ev("player.use.ferry", 1400, 1800, "pay.amount", "300", "source.name", "Calais", "target.name", "Dover"))
	b.drive(100, 300, "")
	play(ev("config.job", 1500, 2000), ev("job.delivered", 1500, 2000, "revenue", "24000", "earned.xp", "900", "cargo.damage", "0.02", "distance.km", "580.5", "delivery.time", "500"))
	if len(b.file.Jobs) != 1 {
		t.Fatal(len(b.file.Jobs))
	}
	j := b.file.Jobs[0]
	if j.Status != "delivered" || j.spent() != 892 || j.Revenue != 24000 || j.Km != 580.5 || j.Truck != "Scania S" || j.Costs[2].Detail != "Calais → Dover" || j.Minutes != 500 {
		t.Errorf("%+v", j)
	}
	if p := b.file.profit(j); p != 24000-892-150 {
		t.Error(p)
	}
	play(ev("player.fined", 1600, 2100, "fine.offence", "red_signal", "fine.amount", "400"))
	if len(b.file.Loose) != 1 || b.file.Loose[0].Game != "ets2" {
		t.Error(b.file.Loose)
	}
	// The next job, cancelled.
	play(start(1700, 2200, "9000"), ev("config.job", 1800, 2300), ev("job.cancelled", 1800, 2300, "cancel.penalty", "1200"))
	if j := b.file.Jobs[1]; j.Status != "cancelled" || b.file.profit(j) != -1200 {
		t.Errorf("%+v", j)
	}
}

func TestLoadingAnOlderSave(t *testing.T) {
	for name, order := range map[string][]event{
		"clock first":  {ev("clock.back", 2000, 1650, "from", "2000"), start(2001, 1650, "25000")},
		"job first":    {start(2000, 2000, "25000"), ev("clock.back", 2001, 1650, "from", "2000")},
		"already back": {start(2000, 1650, "25000")},
	} {
		b := testBook(t)
		for _, e := range append([]event{start(1000, 1500, "25000"), ev("player.tollgate.paid", 1200, 1600, "pay.amount", "42"), ev("player.fined", 1300, 1700, "fine.amount", "550"),
			ev("config.job", 1500, 2000), ev("job.delivered", 1500, 2000, "revenue", "24000")}, order...) {
			b.apply("ets2", e, "")
		}
		if len(b.file.Jobs) != 1 || b.file.Jobs[0].Status != "open" || b.file.Jobs[0].Revenue != 0 || b.file.Jobs[0].spent() != 42 || b.file.Current != b.file.Jobs[0].ID {
			t.Errorf("%s: %+v current %d", name, b.file.Jobs[0], b.file.Current)
		}
		b.apply("ets2", ev("config.job", 3000, 2100), "")
		b.apply("ets2", ev("job.delivered", 3000, 2100, "revenue", "24500"), "")
		if len(b.file.Jobs) != 1 || b.file.Jobs[0].Revenue != 24500 {
			t.Errorf("%s: delivered twice: %+v", name, b.file.Jobs)
		}
	}
}

func TestOtherProfile(t *testing.T) {
	b := testBook(t)
	for _, e := range []event{start(1000, 90000, "25000"), ev("player.tollgate.paid", 1200, 90100, "pay.amount", "42"), ev("clock.back", 1300, 1500, "from", "90100"), start(1301, 1500, "777")} {
		b.apply("ets2", e, "")
	}
	if len(b.file.Jobs) != 2 || b.file.Jobs[0].spent() != 42 || b.file.Current != b.file.Jobs[1].ID {
		t.Error("another profile changed the first job")
	}
	b.apply("ets2", start(1400, 90101, "25000"), "")
	if len(b.file.Jobs) != 2 || b.file.Current != b.file.Jobs[0].ID {
		t.Error("the open job was not resumed")
	}
}

func TestQuickJobAndMissedStart(t *testing.T) {
	b := testBook(t)
	b.apply("ats", ev("job.delivered", 1500, 2000, "revenue", "24000", "distance.km", "100"), "Peterbilt 579")
	if len(b.file.Jobs) != 1 || b.file.Jobs[0].Status != "delivered" || b.file.Jobs[0].Cargo != "" {
		t.Error("a delivery without a start must still count")
	}
	j := &job{Game: "ets2", Market: "quick_job", FuelUsed: 100, Revenue: 1000}
	if b.file.profit(j) != 1000 {
		t.Error("the fuel of a quick job is paid by the employer")
	}
}

func TestSaving(t *testing.T) {
	b := testBook(t)
	b.apply("ets2", start(1000, 1500, "25000"), "")
	b.save(true)
	again, err := openLogbook(b.path)
	if err != nil || len(again.file.Jobs) != 1 || again.file.Current != 1000 {
		t.Fatal(err, again)
	}
	os.WriteFile(b.path, []byte("{broken"), 0600)
	again, err = openLogbook(b.path)
	if err != nil || len(again.file.Jobs) != 1 {
		t.Error("the backup was not used", err)
	}
	if kept, _ := filepath.Glob(b.path + ".damaged-*"); len(kept) != 1 {
		t.Error("the damaged file is gone")
	}
	if !again.setNote(1000, "hi") || !again.remove(1000) || again.remove(1000) {
		t.Error("note or delete")
	}
}

// After a crash the game starts again and loads the last autosave; its first messages do not carry a time yet.
func TestOlderSaveAfterRestart(t *testing.T) {
	b := testBook(t)
	play := func(es ...event) {
		for _, e := range es {
			b.apply("ets2", e, "")
		}
	}
	play(start(1000, 1500, "25000"), ev("player.tollgate.paid", 1200, 1600, "pay.amount", "42"), ev("player.tollgate.paid", 1300, 1700, "pay.amount", "50"))
	b.newSession()
	play(start(5000, 0, "25000"))
	b.clock("ets2", 1650)
	play(ev("player.tollgate.paid", 5300, 1700, "pay.amount", "50"))
	if len(b.file.Jobs) != 1 || b.file.Jobs[0].spent() != 92 {
		t.Errorf("a toll counts twice: %+v", b.file.Jobs[0])
	}
	b.drive(90, 300, "")
	play(ev("config.job", 6000, 2000), ev("job.delivered", 6000, 2000, "revenue", "24000", "distance.km", "200"))
	if j := b.file.Jobs[0]; j.FuelUsed != 60 {
		t.Error("fuel of the part driven twice", j.FuelUsed)
	}
	b.newSession()
	play(start(7000, 0, "25000"), ev("player.fined", 7100, 1950, "fine.amount", "10"), ev("config.job", 8000, 2005), ev("job.delivered", 8000, 2005, "revenue", "23000"))
	if len(b.file.Jobs) != 1 || b.file.Jobs[0].Revenue != 23000 || b.file.Jobs[0].Status != "delivered" || len(b.file.Loose) != 0 {
		t.Errorf("the repeated delivery: %+v", b.file.Jobs)
	}
	// Another profile after a restart must not touch the open job of the first.
	play(start(9000, 5000, "700"), ev("player.tollgate.paid", 9100, 5100, "pay.amount", "42"))
	b.newSession()
	play(ev("config.job", 9200, 0), start(9300, 100, "800"))
	b.clock("ets2", 110)
	if b.file.Jobs[1].spent() != 42 || len(b.file.Jobs) != 3 {
		t.Error("another profile changed an open job")
	}
}

// A value that is no number must never keep the logbook from being saved.
func TestBadNumbers(t *testing.T) {
	b := testBook(t)
	b.apply("ets2", start(1000, 1500, "25000"), "")
	r := &recorder{book: b, last: telemetry{active: true, game: "ets2", fuel: 100, odometer: 5}}
	r.measure(telemetry{active: true, game: "ets2", fuel: finite(math.NaN()), odometer: 6})
	b.apply("ets2", ev("job.delivered", 0, 1600, "revenue", "5", "cargo.damage", "nan", "distance.km", "inf"), "")
	b.save(true)
	if b.problem != "" || b.file.Jobs[0].EndedAt == 0 {
		t.Error(b.problem, b.file.Jobs[0])
	}
	// A disk problem is reported, and saving goes on once it is gone.
	b.path = "/proc/nowhere/logbook.json"
	b.changed()
	b.save(true)
	if b.problem == "" || !b.dirty {
		t.Error("a failed save went unnoticed")
	}
	b.path = filepath.Join(t.TempDir(), "logbook.json")
	b.save(true)
	if b.problem != "" || b.dirty {
		t.Error(b.problem)
	}
}

func TestCostsWithoutJobAfterOlderSave(t *testing.T) {
	now := time.Now().UnixMilli()
	b := testBook(t)
	toll := func(at int64, gt uint32) { b.apply("ets2", ev("player.tollgate.paid", at, gt, "pay.amount", "42"), "") }
	toll(now, 1600)
	toll(now, 1700)
	b.apply("ets2", ev("clock.back", now, 1650, "from", "1750"), "")
	if len(b.file.Loose) != 1 {
		t.Error(b.file.Loose)
	}
	toll(now, 1700)
	b.clock("ets2", 1800)
	b.newSession() // after a crash there is no message about the clock
	b.clock("ets2", 1650)
	if len(b.file.Loose) != 1 {
		t.Error(b.file.Loose)
	}
	b.newSession()
	b.clock("ets2", 90000) // another profile
	b.newSession()
	b.clock("ets2", 1000)
	if len(b.file.Loose) != 1 {
		t.Error("another profile changed the costs")
	}
	if b.removeLoose(now, "fine", 42) || !b.removeLoose(now, "toll", 42) || len(b.file.Loose) != 0 {
		t.Error("delete")
	}
}

func TestStrangeFiles(t *testing.T) {
	p := filepath.Join(t.TempDir(), "logbook.json")
	os.WriteFile(p, []byte(`{"version":9,"jobs":[null,{"id":5}],"stops":[null],"current":7,"new":1}`), 0600)
	b, err := openLogbook(p)
	if err != nil || len(b.file.Jobs) != 1 || b.file.Current != 0 {
		t.Fatal(err, b)
	}
	if kept, _ := os.ReadFile(p + ".version-9"); len(kept) == 0 {
		t.Error("the file of a newer version was not kept")
	}
	os.WriteFile(p, []byte("{"), 0600)
	os.WriteFile(p+".bak", []byte(`{"jobs":[{"id":5}],"loose":3}`), 0600)
	if b, err := openLogbook(p); err != nil || len(b.file.Jobs) != 0 || b.file.Fuel.ETS2 != 1.5 {
		t.Error(err, b)
	}
}
