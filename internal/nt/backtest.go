package nt

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type BacktestResult struct {
	Candles                int
	Start, End             time.Time
	StartPrice, EndPrice   float64
	Net, NetPct            float64
	Fees                   float64
	Buys, Sells            int
	MaxDD                  float64
	BuyHoldNet, BuyHoldPct float64 // buying at the start and selling at the end, with taker fees
	StoppedBy              string
	Fills                  []Fill
}

func (r BacktestResult) String() string {
	return fmt.Sprintf("%d candles  %s -> %s  price %.2f -> %.2f\n"+
		"  grid bot:   net %+.2f (%+.2f%%)  fees paid %.2f  buys %d sells %d  max drawdown %.2f%%  %s\n"+
		"  buy & hold: net %+.2f (%+.2f%%)",
		r.Candles, r.Start.Format("2006-01-02 15:04"), r.End.Format("2006-01-02 15:04"), r.StartPrice, r.EndPrice,
		r.Net, r.NetPct, r.Fees, r.Buys, r.Sells, r.MaxDD, stopNote(r.StoppedBy), r.BuyHoldNet, r.BuyHoldPct)
}

func stopNote(s string) string {
	if s == "" {
		return ""
	}
	return "STOPPED: " + s
}

// Backtest replays candles through the real engine on the paper exchange. Within each candle the
// price path is open -> (low, high in the less favourable order for the grid) -> close, so a candle
// never fills more than a live market plausibly would. Fees (maker for limit fills, taker for market
// orders) and spread are charged exactly as in live trading. Past results do not predict future ones.
func Backtest(candles []Candle, cfg Config, pair PairInfo, log func(string)) (BacktestResult, error) {
	var res BacktestResult
	if len(candles) < 2 {
		return res, errors.New("need at least 2 candles")
	}
	if err := cfg.Validate(pair, candles[0].O); err != nil {
		return res, err
	}
	if log == nil {
		log = func(string) {}
	}
	paper := NewPaper(pair, cfg.Fee, cfg.Capital)
	eng := NewEngine(paper, cfg, cfg.Capital)
	eng.Log = log
	ctx := context.Background()
	step := candles[1].T.Sub(candles[0].T)
	const spread = 0.02
	for _, c := range candles {
		path := []float64{c.O, c.L, c.H, c.C}
		if c.C < c.O { // down candle: assume it rallied first, then fell: worst case for buy-the-dip
			path = []float64{c.O, c.H, c.L, c.C}
		}
		for k, p := range path {
			t := c.T.Add(step * time.Duration(k) / 4)
			paper.SetPrice(p, spread, t)
			if err := eng.Tick(ctx, t); err != nil {
				return res, err
			}
			if eng.Done() {
				break
			}
		}
		if eng.Done() {
			break
		}
	}
	last := candles[len(candles)-1]
	paper.SetPrice(last.C, spread, last.T.Add(step))
	eng.Stop(ctx, "end of backtest")
	st := eng.Snapshot()
	led := eng.Ledger
	res = BacktestResult{Candles: len(candles), Start: candles[0].T, End: last.T, StartPrice: candles[0].O, EndPrice: last.C,
		Net: led.NetPnL(last.C), Fees: led.FeesPaid, Buys: led.Buys, Sells: led.Sells, MaxDD: led.MaxDD, Fills: led.Fills}
	res.NetPct = res.Net / cfg.Capital * 100
	if st.StopReason != "" && st.StopReason != "end of backtest" {
		res.StoppedBy = st.StopReason
	}
	// buy & hold with the same capital, paying the taker fee to get in and out
	qty := cfg.Capital / (1 + cfg.Fee.TakerPct/100) / candles[0].O
	res.BuyHoldNet = qty*last.C*(1-cfg.Fee.TakerPct/100) - cfg.Capital
	res.BuyHoldPct = res.BuyHoldNet / cfg.Capital * 100
	return res, nil
}
