package main

import (
	_ "embed"
	"encoding/json"
	"math"
	"sort"
	"sync"
)

// The game does not say in which country the truck is. Its maps are drawn in a real projection, though, whose numbers are in the
// game's def/climate.sii. Turned back into longitude and latitude, a position can be looked up in real borders.

//go:embed borders.json
var borderData []byte

type shape struct {
	code                   string
	ring                   []float64 // lon, lat, lon, lat, …
	left, low, right, high float64
}

var borders = sync.OnceValue(func() map[string][]shape {
	var in map[string]map[string][][]int
	if err := json.Unmarshal(borderData, &in); err != nil {
		panic(err)
	}
	out := map[string][]shape{}
	for game, codes := range in {
		for code, rings := range codes {
			for _, r := range rings {
				s := shape{code: code, left: 999, low: 999, right: -999, high: -999}
				for i := 0; i+1 < len(r); i += 2 {
					x, y := float64(r[i])/100, float64(r[i+1])/100
					s.ring = append(s.ring, x, y)
					s.left, s.right, s.low, s.high = min(s.left, x), max(s.right, x), min(s.low, y), max(s.high, y)
				}
				out[game] = append(out[game], s)
			}
		}
		// Smallest first, so that a country inside another one is found.
		sort.Slice(out[game], func(a, b int) bool {
			x, y := out[game][a], out[game][b]
			if p, q := (x.right-x.left)*(x.high-x.low), (y.right-y.left)*(y.high-y.low); p != q {
				return p < q
			}
			return x.code < y.code
		})
	}
	return out
})

func radians(d float64) float64 { return d * math.Pi / 180 }

// earth turns a position of the game into longitude and latitude (Lambert's conformal conic projection, on a sphere).
func earth(game string, x, z float64) (lon, lat float64) {
	lat1, lat2, lat0, lon0, fx, fz := 37.0, 65.0, 50.0, 15.0, 0.0001729241463, -0.000171570875
	if game == "ats" {
		lat1, lat2, lat0, lon0, fx, fz = 33, 45, 39, -96, 0.000176689948, -0.00017706234
	} else {
		column, row := math.Floor(x/4000), math.Floor(z/4000)
		x, z = x-16660, z-4150
		// Great Britain and Ireland are drawn at a larger scale than the rest.
		if column <= -8 && row <= -2 && !(column == -8 && row == -2) && row >= -14 {
			x, z = (x-31100/2)*0.75, (z-5500/2)*0.75
		}
	}
	t := func(lat float64) float64 { return math.Tan(math.Pi/4 + radians(lat)/2) }
	n := math.Log(math.Cos(radians(lat1))/math.Cos(radians(lat2))) / math.Log(t(lat2)/t(lat1))
	f := math.Cos(radians(lat1)) * math.Pow(t(lat1), n) / n
	r0 := f / math.Pow(t(lat0), n)
	east, north := radians(x*fx), radians(z*fz)
	r := math.Hypot(east, r0-north)
	if r == 0 {
		return lon0, 90
	}
	return lon0 + math.Atan2(east, r0-north)/n*180/math.Pi, (2*math.Atan(math.Pow(f/r, 1/n)) - math.Pi/2) * 180 / math.Pi
}

func (s *shape) contains(x, y float64) bool {
	if x < s.left || x > s.right || y < s.low || y > s.high {
		return false
	}
	in := false
	n := len(s.ring)
	for i, j := 0, n-2; i < n; j, i = i, i+2 {
		if (s.ring[i+1] > y) != (s.ring[j+1] > y) && x < (s.ring[j]-s.ring[i])*(y-s.ring[i+1])/(s.ring[j+1]-s.ring[i+1])+s.ring[i] {
			in = !in
		}
	}
	return in
}

// distance to the outline in kilometres, good enough for short ones.
func (s *shape) distance(x, y float64) float64 {
	k := math.Cos(radians(y))
	best := math.Inf(1)
	for i := 0; i+3 < len(s.ring); i += 2 {
		ax, ay, bx, by := (s.ring[i]-x)*k, s.ring[i+1]-y, (s.ring[i+2]-x)*k, s.ring[i+3]-y
		dx, dy := bx-ax, by-ay
		u := 0.0
		if l := dx*dx + dy*dy; l > 0 {
			u = max(0, min(1, -(ax*dx+ay*dy)/l))
		}
		best = min(best, math.Hypot(ax+u*dx, ay+u*dy))
	}
	return best * 111.2
}

type nearCountry struct {
	Code string  `json:"code"`
	Km   float64 `json:"km"` // 0 inside
}

// The game's map is squeezed, so a road near a border can lie on the wrong side of the real one.
const borderKm = 60

// countriesAt lists the country of a position first, then the neighbours it could be mistaken for.
func countriesAt(game string, x, z float64) []nearCountry {
	lon, lat := earth(game, x, z)
	best := map[string]float64{}
	inside := ""
	for i := range borders()[game] {
		s := &borders()[game][i]
		d := 0.0
		if s.contains(lon, lat) {
			if inside == "" {
				inside = s.code
			}
		}
		if inside != s.code {
			d = s.distance(lon, lat)
		}
		if old, ok := best[s.code]; !ok || d < old {
			best[s.code] = d
		}
	}
	if inside != "" {
		best[inside] = 0
	}
	var out []nearCountry
	for code, d := range best {
		out = append(out, nearCountry{code, math.Round(d)})
	}
	sort.Slice(out, func(a, b int) bool {
		if (out[a].Code == inside) != (out[b].Code == inside) {
			return out[a].Code == inside
		}
		if out[a].Km != out[b].Km {
			return out[a].Km < out[b].Km
		}
		return out[a].Code < out[b].Code
	})
	n := 0
	for n < len(out) && (n == 0 || out[n].Km <= borderKm) {
		n++
	}
	return out[:n]
}
