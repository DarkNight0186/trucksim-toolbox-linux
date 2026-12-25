package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func country(token, name string, price float64, pos string) string {
	return fmt.Sprintf("country_data : country.data.%s\n{\n\tcountry_id: 1\n\n\tname: \"%s\"\n\tname_localized: \"@@x@@\"\n\tiso_country_code: x\n\n\tpos: (%s)\n\n\tfuel_price: %.3f\t# $6.339/gallonUS\n\n\ttime_zone: 60\t\t# minutes\n}\n", token, name, pos, price)
}

func TestCountryPrices(t *testing.T) {
	w := newWorld(t)
	root := w.library + "/steamapps/common/Euro Truck Simulator 2"
	os.MkdirAll(root+"/bin/linux_x64", 0755)
	os.WriteFile(root+"/bin/linux_x64/eurotrucks2", []byte("x"), 0755)
	os.MkdirAll(os.Getenv("HOME")+"/.steam", 0755)
	os.Symlink(w.library, os.Getenv("HOME")+"/.steam/root")
	writeV1(root+"/def.scs", map[string]string{"def/country/germany.sui": country("germany", "Germany", 1.7, "10000, 0, -5000"), "def/country/czech.sui": country("czech", "Czech Republic", 1.45, "18000, 0, 3000"), "def/x.sii": "y"}, true)
	writeZip(root+"/dlc_north.scs", map[string]string{"def/country/uk.sui": country("uk", "United Kingdom", 1.9, "-40000, 0, -12000"), "def/country.dlc_north.sii": "z"})
	os.WriteFile(root+"/broken.scs", []byte("nothing"), 0644)
	writeZip(w.d.path+"/mod/real_fuel.scs", map[string]string{"def/country/germany.sui": country("germany", "Germany", 2.105, "10000, 0, -5000")})
	w.log(quitEnd, []string{"real_fuel|Real Fuel"})
	paths, names := gameArchives("ets2")
	prices, problems := readPrices("ets2", paths, names)
	if len(prices) != 3 || prices["de"].Price != 2.105 || prices["de"].From != "Real Fuel" || prices["cz"].Price != 1.45 || prices["gb"].X != -40000 || len(problems) != 1 {
		t.Fatalf("%+v %v %v", prices, problems, paths)
	}
	near := offers("ets2", 10123, -9877, prices)
	if len(near) != 1 || near[0].Country != "Germany" {
		t.Error(near)
	}
	if c, ok := parseCountry("ets2", []byte(country("farland", "Far Land", 1, "0, 0, 0"))); !ok || c.Code != "?farland" {
		t.Error(c)
	}
	report := fuelReport(testBook(t))
	if !strings.Contains(report, "3 countries") || strings.Contains(report, os.Getenv("HOME")) {
		t.Error(report)
	}
}

func fuelBook(t *testing.T) (*logbook, func(string) map[string]countryPrice) {
	b := testBook(t)
	return b, func(string) map[string]countryPrice {
		return map[string]countryPrice{"de": {Code: "de", Name: "Germany", Price: 2}, "pl": {Code: "pl", Name: "Poland", Price: 1.5}, "cz": {Code: "cz", Name: "Czech Republic", Price: 1.7}}
	}
}

func refuel(at int64, gt uint32, litres string, x, z float64) event {
	e := ev("player.refuel", at, gt, "amount", litres)
	e.x, e.z = x, z
	return e
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.005 }

func TestFuelByCountryAndBalance(t *testing.T) {
	const m = 60_000
	b, prices := fuelBook(t)
	b.newBalance("ets2", "p", balance{100000, 1000, 1000 * m})
	b.apply("ets2", start(1001*m, 1100, "25000"), "")
	b.apply("ets2", refuel(1002*m, 1200, "500", 10123, -9877), "")
	b.price(1000, prices)
	s := b.file.Stops[0]
	if s.How != "country" || s.Country != "Germany" || s.Price != 2 || s.Share != 0.5 || !near(b.file.Tank["ets2"], 1.75) {
		t.Fatalf("%+v %v", s, b.file.Tank)
	}
	b.drive(100, 300, "")
	if j := b.file.Jobs[0]; !near(b.file.fuelCost(j), 175) {
		t.Error(b.file.fuelCost(j))
	}
	// The balance proves a price of 1.50 only if a neighbour near enough has it; deep in Germany it is ignored.
	b.newBalance("ets2", "p", balance{100000 - 750, 1300, 1003 * m})
	if s.How != "country" || !near(s.Seen, 1.5) {
		t.Errorf("%+v", s)
	}
	// Confirmed together with a toll and a delivery in the same time.
	b.apply("ets2", ev("player.tollgate.paid", 1004*m, 1350, "pay.amount", "40"), "")
	b.apply("ets2", refuel(1005*m, 1400, "400", 10123, -9877), "")
	b.price(0, prices)
	b.apply("ets2", ev("config.job", 1006*m, 1500), "")
	b.apply("ets2", ev("job.delivered", 1006*m, 1500, "revenue", "24000", "distance.km", "500"), "")
	b.newBalance("ets2", "p", balance{99250 - 40 - 801 + 24000, 1500, 1006*m + 500})
	if s := b.file.Stops[1]; s.How != "balance" || !near(s.Price, 801.0/400) {
		t.Errorf("%+v %+v", s, b.file.Samples)
	}
	// Repairs at the same time: the balance does not fit, the country's price stays.
	b.apply("ets2", refuel(1007*m, 1600, "100", 10123, -9877), "")
	b.price(0, prices)
	b.newBalance("ets2", "p", balance{b.file.Balances["p"].Money - 200 - 3500, 1700, 1008 * m})
	if s := b.file.Stops[2]; s.How != "country" || s.Price != 2 {
		t.Errorf("%+v", s)
	}
	// An older save was loaded: no comparison across it.
	n := len(b.file.Samples)
	b.newBalance("ets2", "p", balance{5, 1650, 1009 * m})
	if len(b.file.Samples) != n {
		t.Error("compared with a save from the future")
	}
}

func TestBalancePicksTheSideOfTheBorder(t *testing.T) {
	b, prices := fuelBook(t)
	// Find a place in Germany close to Poland.
	x, z := 0.0, 0.0
	for x = 10000; x < 25000; x += 100 {
		if c := countriesAt("ets2", x, -9877); c[0].Code == "de" && len(c) > 1 && c[1].Code == "pl" && c[1].Km < 20 {
			z = -9877
			break
		}
	}
	if z == 0 {
		t.Fatal("no such place")
	}
	b.newBalance("ets2", "p", balance{100000, 1000, 60_000_000})
	b.apply("ets2", refuel(60_100_000, 1200, "300", x, z), "")
	b.price(300, prices)
	b.newBalance("ets2", "p", balance{100000 - 450, 1300, 60_200_000})
	if s := b.file.Stops[0]; s.Listed != 2 || s.How != "balance" || s.Country != "Poland" || !near(s.Price, 1.5) || !near(b.file.Tank["ets2"], 1.5) {
		t.Errorf("%+v tank %v", s, b.file.Tank)
	}
}

func TestFuelFallsBack(t *testing.T) {
	b := testBook(t)
	none := func(string) map[string]countryPrice { return nil }
	b.apply("ats", refuel(1000, 1200, "100", 0, 0), "")
	b.price(0, none)
	if s := b.file.Stops[0]; s.How != "set" || s.Price != 1.05 {
		t.Errorf("%+v", s)
	}
	quick := start(2000, 1300, "100")
	quick.values["job.market"] = "quick_job"
	b.apply("ets2", quick, "")
	b.apply("ets2", refuel(3000, 1400, "100", 10123, -9877), "")
	b.price(0, none)
	if s := b.file.Stops[1]; s.How != "free" {
		t.Errorf("%+v", s)
	}
	b.file.Fixed = true
	if c := b.file.fuelCost(&job{Game: "ets2", FuelUsed: 10, FuelPaid: 99, FuelPriced: 10}); c != 15 {
		t.Error(c)
	}
}

func TestSavesAreRead(t *testing.T) {
	w := newWorld(t)
	p := w.d.path + "/profiles/4A6F/save/autosave/game.sii"
	os.MkdirAll(filepath.Dir(p), 0755)
	text := "SiiNunit\n{\neconomy : _nameless.a {\n bank: _nameless.b\n game_time: 1500\n game_time_initial: 3\n}\n\nbank : _nameless.b {\n money_account: %d\n}\n\nprofit_log_entry : _nameless.c {\n fuel: 812\n}\n\n}\n"
	os.WriteFile(p, encryptSample([]byte(fmt.Sprintf(text, 123456))), 0644)
	os.WriteFile(w.d.path+"/game.log.txt", []byte("x"), 0644)
	os.Chtimes(p, time.Now(), time.Now().Add(-10*time.Second))
	f, b := &fuelWatch{seen: map[string]time.Time{}}, testBook(t)
	f.saves(b)
	if got := b.file.Balances[w.d.path+"/profiles/4A6F"]; got.Money != 123456 || got.GameTime != 1500 {
		t.Errorf("%+v", b.file.Balances)
	}
	if r := fuelReport(b); !strings.Contains(r, "field fuel: 1 times, for example 812") {
		t.Error(r)
	}
}
