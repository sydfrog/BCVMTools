// Package nt is the engine of NightTrader: a fee-aware, risk-limited grid trading bot with a paper
// exchange, a backtester and a Kraken client. Nothing here can guarantee a profit; see README.
package nt

import (
	"context"
	"math"
	"time"
)

type Side string

const (
	Buy  Side = "buy"
	Sell Side = "sell"
)

// Candle is one OHLC bar.
type Candle struct {
	T          time.Time
	O, H, L, C float64
	V          float64
}

// PairInfo describes a market and its order rules.
type PairInfo struct {
	Symbol      string // e.g. XBTUSD
	Base, Quote string // asset codes as the exchange knows them
	PriceDec    int    // price decimals
	VolDec      int    // volume decimals
	MinVol      float64
	MinNotional float64 // minimum order value in quote currency (0 = none)
}

type Order struct {
	ID    string
	Side  Side
	Price float64
	Vol   float64
}

// Fill is one executed trade. Fee is always expressed in the quote currency.
type Fill struct {
	ID      string
	OrderID string
	Side    Side
	Price   float64
	Vol     float64
	Fee     float64
	T       time.Time
	Market  bool // true if the order took liquidity (taker)
}

type Quote struct{ Bid, Ask, Last float64 }

// Exchange is everything the engine needs from a venue.
type Exchange interface {
	Name() string
	Pair() PairInfo
	Price(ctx context.Context) (Quote, error)
	Balances(ctx context.Context) (base, quote float64, err error)
	// PlaceLimit places a post-only (maker) limit order.
	PlaceLimit(ctx context.Context, side Side, price, vol float64) (string, error)
	PlaceMarket(ctx context.Context, side Side, vol float64) (string, error)
	Cancel(ctx context.Context, id string) error
	OpenOrders(ctx context.Context) ([]Order, error)
	// NewFills returns fills that happened since the previous call.
	NewFills(ctx context.Context) ([]Fill, error)
}

func roundDown(v float64, dec int) float64 {
	p := math.Pow(10, float64(dec))
	return math.Floor(v*p+1e-9) / p
}

func roundTo(v float64, dec int) float64 {
	p := math.Pow(10, float64(dec))
	return math.Round(v*p) / p
}
