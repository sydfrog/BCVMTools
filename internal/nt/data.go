package nt

import (
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ParseCSV reads candles from "time,open,high,low,close[,volume]" (time = unix seconds or RFC3339; a
// header row is optional).
func ParseCSV(r io.Reader) ([]Candle, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	var out []Candle
	for line := 1; ; line++ {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		if len(rec) < 5 {
			return nil, fmt.Errorf("line %d: expected time,open,high,low,close", line)
		}
		var t time.Time
		if ts, err := strconv.ParseFloat(strings.TrimSpace(rec[0]), 64); err == nil {
			t = time.Unix(int64(ts), 0).UTC()
		} else if tt, err := time.Parse(time.RFC3339, strings.TrimSpace(rec[0])); err == nil {
			t = tt
		} else if line == 1 {
			continue // header
		} else {
			return nil, fmt.Errorf("line %d: bad time %q", line, rec[0])
		}
		f := make([]float64, 5)
		for i := 1; i < len(rec) && i <= 5; i++ {
			v, err := strconv.ParseFloat(strings.TrimSpace(rec[i]), 64)
			if err != nil {
				return nil, fmt.Errorf("line %d: bad number %q", line, rec[i])
			}
			f[i-1] = v
		}
		out = append(out, Candle{T: t, O: f[0], H: f[1], L: f[2], C: f[3], V: f[4]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].T.Before(out[j].T) })
	if len(out) < 2 {
		return nil, fmt.Errorf("need at least 2 candles, got %d", len(out))
	}
	return out, nil
}

// Synthetic builds reproducible test data. kind: "range" (mean-reverting), "up", "down" or "random".
func Synthetic(kind string, n int, start float64, interval time.Duration, seed int64) []Candle {
	rng := rand.New(rand.NewSource(seed))
	price := start
	t := time.Date(2026, 1, 1, 22, 0, 0, 0, time.UTC)
	var out []Candle
	const sub = 6
	drift := map[string]float64{"up": 0.0004, "down": -0.0004}[kind]
	for i := 0; i < n; i++ {
		c := Candle{T: t, O: price, H: price, L: price}
		for k := 0; k < sub; k++ {
			shock := rng.NormFloat64() * 0.0022
			switch kind {
			case "range":
				shock += (start - price) / start * 0.05
			default:
				shock += drift / sub * 6
			}
			price *= 1 + shock
			c.H, c.L = math.Max(c.H, price), math.Min(c.L, price)
		}
		c.C = price
		c.V = 1
		out = append(out, c)
		t = t.Add(interval)
	}
	return out
}

// Suggest proposes a grid spacing and range from recent volatility, never below the fee break-even.
func Suggest(c []Candle, fee FeeSchedule, minNetPct float64) (spacing, rng float64) {
	if len(c) == 0 {
		s := fee.MinSpacingPct(minNetPct)
		return roundTo(s*1.5, 2), roundTo(s*8, 1)
	}
	sum := 0.0
	for _, k := range c {
		sum += (k.H - k.L) / k.C * 100
	}
	avg := sum / float64(len(c))
	spacing = math.Max(fee.MinSpacingPct(minNetPct)*1.2, 0.7*avg)
	const win = 32
	var ranges []float64
	for i := 0; i+win <= len(c); i += win / 4 {
		hi, lo := 0.0, math.MaxFloat64
		for _, k := range c[i : i+win] {
			hi, lo = math.Max(hi, k.H), math.Min(lo, k.L)
		}
		ranges = append(ranges, (hi-lo)/c[i+win-1].C*100)
	}
	rng = spacing * 6
	if len(ranges) > 0 {
		sort.Float64s(ranges)
		rng = math.Max(rng, ranges[int(float64(len(ranges)-1)*0.9)])
	}
	return roundTo(spacing, 2), roundTo(math.Min(rng, spacing*60), 1)
}
