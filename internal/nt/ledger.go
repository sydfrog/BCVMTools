package nt

import (
	"fmt"
	"math"
	"time"
)

// Ledger keeps honest books: every fill's fee is charged, profit is only counted when inventory is
// sold, and equity is marked to the latest price. Average-cost accounting.
type Ledger struct {
	StartQuote  float64
	Cash        float64 // quote currency balance (including cash reserved by open buys)
	Base        float64 // base asset held
	cost        float64 // total cost of the base held (incl. buy fees)
	Realized    float64 // net profit from completed sells (after all fees)
	FeesPaid    float64 // all fees paid, in quote
	Buys, Sells int
	Cycles      int // sells that closed inventory (completed buy->sell cycles)
	Peak        float64
	MaxDD       float64 // max drawdown of equity from its peak, in % of StartQuote
	Fills       []Fill
	seen        map[string]bool
}

func NewLedger(startQuote float64) *Ledger {
	return &Ledger{StartQuote: startQuote, Cash: startQuote, Peak: startQuote, seen: map[string]bool{}}
}

// Apply records a fill (ignoring duplicates by ID).
func (l *Ledger) Apply(f Fill) {
	if f.ID != "" {
		if l.seen[f.ID] {
			return
		}
		l.seen[f.ID] = true
	}
	value := f.Price * f.Vol
	l.FeesPaid += f.Fee
	switch f.Side {
	case Buy:
		l.Cash -= value + f.Fee
		l.Base += f.Vol
		l.cost += value + f.Fee
		l.Buys++
	case Sell:
		avg := 0.0
		if l.Base > 0 {
			avg = l.cost / l.Base
		}
		l.Cash += value - f.Fee
		l.Realized += (value - f.Fee) - avg*f.Vol
		l.cost -= avg * f.Vol
		l.Base -= f.Vol
		if l.Base < 1e-12 {
			l.Base, l.cost = 0, 0
		}
		l.Sells++
		l.Cycles++
	}
	l.Fills = append(l.Fills, f)
}

func (l *Ledger) Equity(price float64) float64 { return l.Cash + l.Base*price }

// Mark updates peak / drawdown for the given price and returns equity.
func (l *Ledger) Mark(price float64) float64 {
	eq := l.Equity(price)
	if eq > l.Peak {
		l.Peak = eq
	}
	if l.StartQuote > 0 {
		if dd := (l.Peak - eq) / l.StartQuote * 100; dd > l.MaxDD {
			l.MaxDD = dd
		}
	}
	return eq
}

// NetPnL is total profit/loss including the unrealised value of inventory.
func (l *Ledger) NetPnL(price float64) float64 { return l.Equity(price) - l.StartQuote }

func (l *Ledger) AvgCost() float64 {
	if l.Base <= 0 {
		return 0
	}
	return l.cost / l.Base
}

func (l *Ledger) Summary(price float64) string {
	return fmt.Sprintf("equity %.2f (start %.2f)  net %+.2f (%+.2f%%)  realised %+.2f  fees %.2f  buys %d sells %d  max drawdown %.2f%%",
		l.Equity(price), l.StartQuote, l.NetPnL(price), l.NetPnL(price)/math.Max(l.StartQuote, 1e-9)*100,
		l.Realized, l.FeesPaid, l.Buys, l.Sells, l.MaxDD)
}

// TradesCSVHeader / Row export fills for record keeping (each disposal can be a taxable event).
const TradesCSVHeader = "time,side,price,volume,value,fee_quote,order_type,order_id,trade_id"

func (f Fill) CSVRow() string {
	typ := "limit(maker)"
	if f.Market {
		typ = "market(taker)"
	}
	return fmt.Sprintf("%s,%s,%.8f,%.8f,%.8f,%.8f,%s,%s,%s", f.T.UTC().Format(time.RFC3339), f.Side, f.Price, f.Vol, f.Price*f.Vol, f.Fee, typ, f.OrderID, f.ID)
}
