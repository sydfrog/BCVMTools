package nt

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

var ErrWouldTake = errors.New("post-only order would cross the book")

// Paper is a simulated exchange: no real money, real-looking behaviour. Limit orders fill when the
// price trades strictly through them (a touch is not a fill), at the limit price, with the maker fee;
// market orders pay the taker fee plus slippage; post-only orders that would cross are rejected.
type Paper struct {
	mu       sync.Mutex
	pair     PairInfo
	fee      FeeSchedule
	free     float64 // free quote
	reserved float64 // quote reserved by open buys
	base     float64
	orders   map[string]*Order
	fills    []Fill
	q        Quote
	now      time.Time
	seq      int
	SlipPct  float64 // market-order slippage in percent
}

func NewPaper(pair PairInfo, fee FeeSchedule, startQuote float64) *Paper {
	return &Paper{pair: pair, fee: fee, free: startQuote, orders: map[string]*Order{}, SlipPct: 0.05}
}

func (p *Paper) Name() string   { return "Paper (simulated)" }
func (p *Paper) Pair() PairInfo { return p.pair }

// SetPrice feeds a new price (with optional spread) and fills any orders the price traded through.
func (p *Paper) SetPrice(last, spreadPct float64, t time.Time) {
	half := last * spreadPct / 200
	p.SetQuote(Quote{Bid: last - half, Ask: last + half, Last: last}, t)
}

// SetQuote feeds a full quote and fills any orders the price traded through.
func (p *Paper) SetQuote(q Quote, t time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now = t
	p.q = q
	last := q.Last
	for id, o := range p.orders {
		hit := (o.Side == Buy && last < o.Price) || (o.Side == Sell && last > o.Price)
		if !hit {
			continue
		}
		value := o.Price * o.Vol
		fee := p.fee.FeeOf(value, true)
		if o.Side == Buy {
			p.reserved -= value
			p.free -= fee // the fee is paid on top of the reserved value
			p.base += o.Vol
		} else {
			p.free += value - fee
			p.base -= o.Vol
		}
		p.seq++
		p.fills = append(p.fills, Fill{ID: fmt.Sprintf("PT%06d", p.seq), OrderID: id, Side: o.Side, Price: o.Price, Vol: o.Vol, Fee: fee, T: t})
		delete(p.orders, id)
	}
}

func (p *Paper) Price(ctx context.Context) (Quote, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.q.Last == 0 {
		return Quote{}, errors.New("no price yet")
	}
	return p.q, nil
}

func (p *Paper) Balances(ctx context.Context) (float64, float64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.base, p.free + p.reserved, nil
}

func (p *Paper) PlaceLimit(ctx context.Context, side Side, price, vol float64) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if vol <= 0 || price <= 0 {
		return "", errors.New("bad order")
	}
	if vol < p.pair.MinVol {
		return "", fmt.Errorf("volume %g below minimum %g", vol, p.pair.MinVol)
	}
	if p.pair.MinNotional > 0 && price*vol < p.pair.MinNotional {
		return "", fmt.Errorf("order value %.2f below minimum %.2f", price*vol, p.pair.MinNotional)
	}
	if side == Buy && price >= p.q.Ask || side == Sell && price <= p.q.Bid {
		return "", ErrWouldTake
	}
	if side == Buy {
		need := price * vol * (1 + p.fee.MakerPct/100)
		if p.free < need {
			return "", fmt.Errorf("insufficient quote funds: need %.2f, free %.2f", need, p.free)
		}
		p.free -= price * vol
		p.reserved += price * vol
	} else {
		used := 0.0
		for _, o := range p.orders {
			if o.Side == Sell {
				used += o.Vol
			}
		}
		if p.base-used < vol-1e-12 {
			return "", errors.New("insufficient base funds")
		}
	}
	p.seq++
	id := fmt.Sprintf("PO%06d", p.seq)
	p.orders[id] = &Order{ID: id, Side: side, Price: price, Vol: vol}
	return id, nil
}

func (p *Paper) PlaceMarket(ctx context.Context, side Side, vol float64) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	slip := p.SlipPct / 100
	px := p.q.Ask * (1 + slip)
	if side == Sell {
		px = p.q.Bid * (1 - slip)
	}
	value := px * vol
	fee := p.fee.FeeOf(value, false)
	if side == Buy {
		if p.free < value+fee {
			return "", errors.New("insufficient quote funds")
		}
		p.free -= value + fee
		p.base += vol
	} else {
		if p.base < vol-1e-12 {
			return "", errors.New("insufficient base funds")
		}
		p.base -= vol
		p.free += value - fee
	}
	p.seq++
	id := fmt.Sprintf("PM%06d", p.seq)
	p.fills = append(p.fills, Fill{ID: id, OrderID: id, Side: side, Price: px, Vol: vol, Fee: fee, T: p.now, Market: true})
	return id, nil
}

func (p *Paper) Cancel(ctx context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	o, ok := p.orders[id]
	if !ok {
		return nil
	}
	if o.Side == Buy {
		p.reserved -= o.Price * o.Vol
		p.free += o.Price * o.Vol
	}
	delete(p.orders, id)
	return nil
}

func (p *Paper) OpenOrders(ctx context.Context) ([]Order, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]Order, 0, len(p.orders))
	for _, o := range p.orders {
		out = append(out, *o)
	}
	return out, nil
}

func (p *Paper) NewFills(ctx context.Context) ([]Fill, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f := p.fills
	p.fills = nil
	return f, nil
}
