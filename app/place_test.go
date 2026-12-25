package main

import (
	"math"
	"testing"
)

func TestEarth(t *testing.T) {
	// Berlin and Calais in ETS2; the numbers come from the projection's published use in map tools.
	for _, c := range []struct{ x, z, lon, lat float64 }{{10123, -9877, 13.3, 52.4}, {-31000, -5400, 1.9, 51}} {
		if lon, lat := earth("ets2", c.x, c.z); math.Abs(lon-c.lon) > 0.8 || math.Abs(lat-c.lat) > 0.6 {
			t.Errorf("%v: %.2f %.2f", c, lon, lat)
		}
	}
	if c := countriesAt("ets2", 10123, -9877); c[0].Code != "de" || c[0].Km != 0 {
		t.Error(c)
	}
	if c := countriesAt("ats", 8367, 19871); c[0].Code != "ar" && c[1].Code != "ar" { // Fort Smith, right at the border
		t.Error(c)
	}
}
