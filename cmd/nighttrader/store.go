package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Settings are the non-secret choices, remembered between runs. Real-money mode is never remembered.
type Settings struct {
	Pair          string  `json:"pair"`
	Capital       float64 `json:"capital"`
	FeeName       string  `json:"feeName"`
	MakerPct      float64 `json:"makerPct"`
	TakerPct      float64 `json:"takerPct"`
	SpacingPct    float64 `json:"spacingPct"`
	RangePct      float64 `json:"rangePct"`
	MinNetPct     float64 `json:"minNetPct"`
	UseWindow     bool    `json:"useWindow"`
	WindowStart   string  `json:"windowStart"`
	WindowEnd     string  `json:"windowEnd"`
	Repeat        bool    `json:"repeat"`
	FlattenAtEnd  bool    `json:"flattenAtEnd"`
	MaxLossPct    float64 `json:"maxLossPct"`
	RangeBreakPct float64 `json:"rangeBreakPct"`
	FlattenOnStop bool    `json:"flattenOnStop"`
	RememberKeys  bool    `json:"rememberKeys"`
	Width, Height int     `json:"-"`
}

func defaultSettings() Settings {
	return Settings{Pair: "XBTUSD", Capital: 500, FeeName: "Kraken Pro (entry tier)", MakerPct: 0.25, TakerPct: 0.40, SpacingPct: 1.0, RangePct: 8, MinNetPct: 0.20,
		UseWindow: true, WindowStart: "22:00", WindowEnd: "06:00", Repeat: false, FlattenAtEnd: true, MaxLossPct: 5, RangeBreakPct: 1, FlattenOnStop: true}
}

func dataDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	d := filepath.Join(base, "NightTrader")
	return d, os.MkdirAll(d, 0o700)
}

func loadSettings() Settings {
	s := defaultSettings()
	if d, err := dataDir(); err == nil {
		if b, err := os.ReadFile(filepath.Join(d, "settings.json")); err == nil {
			json.Unmarshal(b, &s)
		}
	}
	return s
}

func saveSettings(s Settings) {
	if d, err := dataDir(); err == nil {
		if b, err := json.MarshalIndent(s, "", "  "); err == nil {
			os.WriteFile(filepath.Join(d, "settings.json"), b, 0o600)
		}
	}
}

// keysFile holds the API key and secret, encrypted for the current Windows user (DPAPI).
func saveKeys(key, secret string) error {
	d, err := dataDir()
	if err != nil {
		return err
	}
	enc, err := protect([]byte(key + "\n" + secret))
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d, "keys.dat"), enc, 0o600)
}

func loadKeys() (key, secret string) {
	d, err := dataDir()
	if err != nil {
		return
	}
	b, err := os.ReadFile(filepath.Join(d, "keys.dat"))
	if err != nil {
		return
	}
	plain, err := unprotect(b)
	if err != nil {
		return
	}
	for i := 0; i < len(plain); i++ {
		if plain[i] == '\n' {
			return string(plain[:i]), string(plain[i+1:])
		}
	}
	return
}

func deleteKeys() {
	if d, err := dataDir(); err == nil {
		os.Remove(filepath.Join(d, "keys.dat"))
	}
}
