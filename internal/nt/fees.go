package nt

import "fmt"

// FeeSchedule holds a venue's trading fees in percent of trade value (0.25 means 0.25%).
type FeeSchedule struct {
	Name     string
	MakerPct float64
	TakerPct float64
}

// ExampleFees are starting points for comparing venues. They are ONLY examples of typical
// entry-level spot fees: exchanges change them and discount by volume, so always check the
// current schedule for your own account and edit the numbers.
var ExampleFees = []FeeSchedule{
	{"Kraken Pro (entry tier)", 0.25, 0.40},
	{"Binance spot (entry tier)", 0.10, 0.10},
	{"Bybit spot (entry tier)", 0.10, 0.10},
	{"KuCoin spot (entry tier)", 0.10, 0.10},
	{"Coinbase Advanced (entry tier)", 0.40, 0.60},
	{"Custom", 0.20, 0.30},
}

// FeeOf returns the fee in quote currency for a trade of the given value.
func (f FeeSchedule) FeeOf(value float64, maker bool) float64 {
	pct := f.TakerPct
	if maker {
		pct = f.MakerPct
	}
	return value * pct / 100
}

// RoundTripMakerPct is the cost of one buy plus one sell when both are maker orders.
func (f FeeSchedule) RoundTripMakerPct() float64 { return 2 * f.MakerPct }

// MinSpacingPct is the smallest grid spacing (the % gap between a buy and its paired sell) that still
// leaves minNetPct profit after both fees. Anything tighter loses money on every completed cycle.
func (f FeeSchedule) MinSpacingPct(minNetPct float64) float64 {
	// buy at p, sell at p*(1+s): net% ~= s - 2*maker (fees on both legs, small second-order term ignored)
	return f.RoundTripMakerPct() + minNetPct
}

// NetPerCyclePct is the approximate profit of one completed buy/sell cycle after fees.
func (f FeeSchedule) NetPerCyclePct(spacingPct float64) float64 {
	return spacingPct - f.RoundTripMakerPct()
}

func (f FeeSchedule) String() string {
	return fmt.Sprintf("%s: maker %.3f%% / taker %.3f%%", f.Name, f.MakerPct, f.TakerPct)
}
