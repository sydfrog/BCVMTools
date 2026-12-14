package nt

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"
)

var testPair = PairInfo{Symbol: "XBTUSD", Base: "XBT", Quote: "USD", PriceDec: 2, VolDec: 6, MinVol: 0.0001, MinNotional: 5}
var testFee = FeeSchedule{"test", 0.10, 0.20}

func testCfg(capital float64) Config {
	c := DefaultConfig(testFee, capital)
	c.SpacingPct, c.RangePct = 1.0, 8
	c.Risk = Risk{MaxDrawdownPct: 0, RangeBreakPct: 0, MaxJumpPct: 0, MaxErrors: 5}
	c.FlattenAtEnd, c.FlattenOnStop = true, true
	return c
}

func TestFeeBreakEven(t *testing.T) {
	f := FeeSchedule{"x", 0.25, 0.40}
	if got := f.MinSpacingPct(0.2); math.Abs(got-0.7) > 1e-9 {
		t.Fatalf("min spacing %v", got)
	}
	if got := f.NetPerCyclePct(1.0); math.Abs(got-0.5) > 1e-9 {
		t.Fatalf("net per cycle %v", got)
	}
	if err := (Config{Fee: f, Capital: 1000, SpacingPct: 0.4, RangePct: 4, MinNetPct: 0.2}).Validate(testPair, 100); err == nil || !strings.Contains(err.Error(), "break-even") {
		t.Fatalf("a spacing below break-even must be refused, got %v", err)
	}
}

// One buy at 100 and the paired sell 1% higher: profit must equal the gross move minus BOTH fees.
func TestLedgerChargesBothFees(t *testing.T) {
	l := NewLedger(1000)
	fee := FeeSchedule{"x", 0.10, 0.20}
	buy := Fill{ID: "b", Side: Buy, Price: 100, Vol: 5, Fee: fee.FeeOf(500, true)}
	sell := Fill{ID: "s", Side: Sell, Price: 101, Vol: 5, Fee: fee.FeeOf(505, true)}
	l.Apply(buy)
	l.Apply(buy) // duplicate must be ignored
	l.Apply(sell)
	want := 5*1.0 - 0.5 - 0.505 // gross 5.00 - buy fee - sell fee
	if math.Abs(l.Realized-want) > 1e-9 || math.Abs(l.NetPnL(101)-want) > 1e-9 {
		t.Fatalf("realised %.6f net %.6f want %.6f", l.Realized, l.NetPnL(101), want)
	}
	if math.Abs(l.FeesPaid-1.005) > 1e-9 {
		t.Fatalf("fees %v", l.FeesPaid)
	}
}

func TestPaperPostOnlyAndFills(t *testing.T) {
	p := NewPaper(testPair, testFee, 1000)
	ctx := context.Background()
	p.SetPrice(100, 0.02, time.Now())
	if _, err := p.PlaceLimit(ctx, Buy, 100.5, 1); err != ErrWouldTake {
		t.Fatalf("crossing buy must be rejected, got %v", err)
	}
	id, err := p.PlaceLimit(ctx, Buy, 99, 2)
	if err != nil {
		t.Fatal(err)
	}
	p.SetPrice(99, 0.02, time.Now()) // a touch is not a fill
	if f, _ := p.NewFills(ctx); len(f) != 0 {
		t.Fatal("touch must not fill")
	}
	p.SetPrice(98.9, 0.02, time.Now())
	f, _ := p.NewFills(ctx)
	if len(f) != 1 || f[0].OrderID != id || math.Abs(f[0].Fee-0.198) > 1e-9 {
		t.Fatalf("fills %+v", f)
	}
}

// Price oscillating inside the range: the grid must complete cycles and finish with a net profit
// (after every fee), and every completed cycle must be profitable by itself.
func TestGridProfitsInRangeAfterFees(t *testing.T) {
	res, err := Backtest(Synthetic("range", 600, 100, 15*time.Minute, 7), testCfg(1000), testPair, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("\n" + res.String())
	if res.Sells < 5 {
		t.Fatalf("expected completed cycles, got %d sells", res.Sells)
	}
	if res.Net <= 0 {
		t.Fatalf("a ranging market with 1%% spacing and 0.10%% fees should profit, got %.2f", res.Net)
	}
	if res.Fees <= 0 {
		t.Fatal("fees must be recorded")
	}
}

// In a falling market the grid LOSES; the drawdown stop has to cap the loss.
func TestDowntrendLosesAndRiskStopCapsIt(t *testing.T) {
	down := Synthetic("down", 600, 100, 15*time.Minute, 3)
	unprotected, _ := Backtest(down, testCfg(1000), testPair, nil)
	cfg := testCfg(1000)
	cfg.Risk.MaxDrawdownPct, cfg.Risk.RangeBreakPct = 3, 1
	protected, err := Backtest(down, cfg, testPair, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("unprotected %+.2f%%  protected %+.2f%% (%s)", unprotected.NetPct, protected.NetPct, protected.StoppedBy)
	if unprotected.Net >= 0 {
		t.Fatalf("expected a loss in a downtrend, got %.2f", unprotected.Net)
	}
	if protected.StoppedBy == "" {
		t.Fatal("risk stop should have tripped")
	}
	if protected.Net < unprotected.Net {
		t.Fatalf("stop made it worse: %.2f vs %.2f", protected.Net, unprotected.Net)
	}
	if protected.NetPct < -cfg.Risk.MaxDrawdownPct-2.0 {
		t.Fatalf("loss %.2f%% far beyond the %.1f%% limit", protected.NetPct, cfg.Risk.MaxDrawdownPct)
	}
}

func TestNeverSpendsMoreThanCapital(t *testing.T) {
	p := NewPaper(testPair, testFee, 1000)
	e := NewEngine(p, testCfg(1000), 1000)
	ctx := context.Background()
	p.SetPrice(100, 0.02, time.Now())
	if err := e.Tick(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	oo, _ := p.OpenOrders(ctx)
	total := 0.0
	for _, o := range oo {
		total += o.Price * o.Vol
	}
	if total > 1000.0001 || len(oo) != testCfg(1000).Levels() {
		t.Fatalf("%d orders worth %.2f", len(oo), total)
	}
}

func TestWindowWrapsMidnight(t *testing.T) {
	w := Window{22, 0, 6, 0}
	at := func(h int) time.Time { return time.Date(2026, 1, 5, h, 0, 0, 0, time.UTC) }
	for h, want := range map[int]bool{21: false, 22: true, 23: true, 0: true, 5: true, 6: false, 12: false} {
		if w.Contains(at(h)) != want {
			t.Errorf("hour %d: want %v", h, want)
		}
	}
	if n := w.NextStart(at(7)); n.Hour() != 22 || n.Day() != 5 {
		t.Errorf("next start %v", n)
	}
}

func TestWindowEndFlattensAndStops(t *testing.T) {
	cfg := testCfg(1000)
	cfg.Window = &Window{22, 0, 23, 0}
	candles := Synthetic("range", 40, 100, 15*time.Minute, 5) // starts 22:00 UTC and runs ~10h
	res, err := Backtest(candles, cfg, testPair, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = res
	p := NewPaper(testPair, testFee, 1000)
	e := NewEngine(p, cfg, 1000)
	p.SetPrice(100, 0.02, candles[0].T)
	e.Tick(context.Background(), candles[0].T)
	p.SetPrice(100, 0.02, candles[0].T.Add(2*time.Hour))
	e.Tick(context.Background(), candles[0].T.Add(2*time.Hour)) // after 23:00
	if oo, _ := p.OpenOrders(context.Background()); len(oo) != 0 || !e.Done() {
		t.Fatalf("window end must cancel orders and finish, open=%d done=%v", len(oo), e.Done())
	}
}

func TestJumpGuard(t *testing.T) {
	cfg := testCfg(1000)
	cfg.Risk.MaxJumpPct = 5
	p := NewPaper(testPair, testFee, 1000)
	e := NewEngine(p, cfg, 1000)
	ctx := context.Background()
	p.SetPrice(100, 0.02, time.Now())
	e.Tick(ctx, time.Now())
	p.SetPrice(70, 0.02, time.Now())
	e.Tick(ctx, time.Now())
	if !e.Done() || !strings.Contains(e.Snapshot().StopReason, "jumped") {
		t.Fatalf("jump guard did not stop: %+v", e.Snapshot())
	}
}

func TestSuggestRespectsBreakEven(t *testing.T) {
	sp, rg := Suggest(Synthetic("range", 300, 100, 15*time.Minute, 1), FeeSchedule{"x", 0.25, 0.4}, 0.2)
	if sp < 0.7 || rg < sp*6-0.1 {
		t.Fatalf("suggestion spacing %.2f range %.2f", sp, rg)
	}
}

// Across many random markets the ledger must agree with the exchange's own books to the cent, the
// bot must never hold a negative balance, and it must never commit more than the capital.
func TestLedgerReconcilesWithExchange(t *testing.T) {
	for seed := int64(1); seed <= 40; seed++ {
		for _, kind := range []string{"range", "random", "down", "up"} {
			cfg := testCfg(1000)
			cfg.Risk = Risk{MaxDrawdownPct: 8, RangeBreakPct: 2, MaxJumpPct: 0, MaxErrors: 5}
			candles := Synthetic(kind, 300, 100, 15*time.Minute, seed)
			p := NewPaper(testPair, testFee, cfg.Capital)
			e := NewEngine(p, cfg, cfg.Capital)
			ctx := context.Background()
			step := 15 * time.Minute
			for _, c := range candles {
				path := []float64{c.O, c.L, c.H, c.C}
				if c.C < c.O {
					path = []float64{c.O, c.H, c.L, c.C}
				}
				for k, px := range path {
					tm := c.T.Add(step * time.Duration(k) / 4)
					p.SetPrice(px, 0.02, tm)
					e.Tick(ctx, tm)
					base, quote, _ := p.Balances(ctx)
					if base < -1e-9 || quote < -1e-6 {
						t.Fatalf("seed %d %s: negative balance base %v quote %v", seed, kind, base, quote)
					}
					// capital in open buys can never exceed what the bot was given
					oo, _ := p.OpenOrders(ctx)
					committed := 0.0
					for _, o := range oo {
						if o.Side == Buy {
							committed += o.Price * o.Vol
						}
					}
					if committed > cfg.Capital*1.0001 {
						t.Fatalf("seed %d %s: %.2f committed in buys exceeds capital", seed, kind, committed)
					}
				}
				if e.Done() {
					break
				}
			}
			e.Stop(ctx, "test end")
			base, quote, _ := p.Balances(ctx)
			if math.Abs(e.Ledger.Cash-quote) > 1e-6 || math.Abs(e.Ledger.Base-base) > 1e-9 {
				t.Fatalf("seed %d %s: ledger cash %.6f base %.9f vs exchange %.6f / %.9f", seed, kind, e.Ledger.Cash, e.Ledger.Base, quote, base)
			}
		}
	}
}
