package nt

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"
)

// Risk holds the hard limits. They exist because grid trading loses in a strong downtrend.
type Risk struct {
	MaxDrawdownPct float64 // stop when equity is this % of the starting capital below the start (0 = off)
	RangeBreakPct  float64 // stop when price falls this % below the lowest grid level (0 = off)
	MaxJumpPct     float64 // stop when price jumps more than this % between two polls (bad data / flash crash)
	MaxErrors      int     // stop after this many consecutive API errors
}

type Config struct {
	Fee           FeeSchedule
	Capital       float64 // quote currency to deploy (the most the bot will ever use)
	SpacingPct    float64 // % gap between a buy and the sell it is paired with
	RangePct      float64 // how far below the starting price the lowest buy sits (%)
	MinNetPct     float64 // a completed cycle must clear at least this % after both fees
	Risk          Risk
	Window        *Window // nil = trade continuously
	Repeat        bool    // start a fresh session at the next window opening
	FlattenAtEnd  bool    // sell leftover inventory at market when a session ends
	FlattenOnStop bool    // sell inventory at market when the bot is stopped or a limit trips
	PollEvery     time.Duration
}

func DefaultConfig(fee FeeSchedule, capital float64) Config {
	sp := math.Max(fee.MinSpacingPct(0.20), 0.6)
	return Config{
		Fee: fee, Capital: capital, SpacingPct: roundTo(sp, 2), RangePct: roundTo(sp*8, 1), MinNetPct: 0.20,
		Risk:         Risk{MaxDrawdownPct: 5, RangeBreakPct: 1, MaxJumpPct: 10, MaxErrors: 5},
		FlattenAtEnd: true, FlattenOnStop: true, PollEvery: 20 * time.Second,
	}
}

func (c Config) Levels() int {
	if c.SpacingPct <= 0 {
		return 0
	}
	return int(math.Ceil(c.RangePct/c.SpacingPct - 1e-9))
}

// Validate refuses settings that cannot make money after fees or that are unsafe.
func (c Config) Validate(p PairInfo, price float64) error {
	switch {
	case c.Capital <= 0:
		return errors.New("capital must be greater than zero")
	case c.SpacingPct <= 0 || c.RangePct < c.SpacingPct:
		return errors.New("range must be at least one grid spacing")
	case c.Levels() > 200:
		return fmt.Errorf("%d grid levels is too many (max 200): widen the spacing", c.Levels())
	}
	if min := c.Fee.MinSpacingPct(c.MinNetPct); c.SpacingPct < min {
		return fmt.Errorf("grid spacing %.3f%% is below the break-even of %.3f%% (2 x %.3f%% maker fee + %.2f%% minimum profit): every completed cycle would lose money. Raise the spacing or use a cheaper venue",
			c.SpacingPct, min, c.Fee.MakerPct, c.MinNetPct)
	}
	n := float64(c.Levels())
	per := c.Capital / n
	if p.MinNotional > 0 && per < p.MinNotional {
		return fmt.Errorf("each grid level would hold %.2f, below the exchange minimum order of %.2f: use more capital, fewer levels or a wider spacing", per, p.MinNotional)
	}
	if price > 0 && p.MinVol > 0 && per/price < p.MinVol {
		return fmt.Errorf("each grid level would buy %.8f, below the exchange minimum volume %.8f", per/price, p.MinVol)
	}
	if c.Risk.MaxDrawdownPct < 0 || c.Risk.MaxDrawdownPct > 100 {
		return errors.New("max drawdown must be between 0 and 100")
	}
	return nil
}

// Status is a snapshot for the UI.
type Status struct {
	State                  string
	Price, Center, Lowest  float64
	Equity, NetPnL, NetPct float64
	Realized, Fees         float64
	Base, AvgCost, Cash    float64
	Buys, Sells, Cycles    int
	MaxDD                  float64
	OpenBuys, OpenSells    int
	NextStart              time.Time
	StopReason             string
}

type gridOrder struct {
	idx  int
	side Side
	vol  float64
}

type Engine struct {
	Ex     Exchange
	Cfg    Config
	Ledger *Ledger
	Log    func(string)
	// OnFill is called for every fill (used to append the trade log).
	OnFill func(Fill)

	mu         sync.Mutex
	active     bool
	center     float64
	orders     map[string]*gridOrder // our open orders by exchange order id
	buyAt      map[int]bool          // levels that currently have an open buy
	carry      float64               // base volume too small to sell yet
	errs       int
	lastPrice  float64
	lastQuote  Quote
	state      string
	stopReason string
	done       bool
	nextStart  time.Time
}

func NewEngine(ex Exchange, cfg Config, startQuote float64) *Engine {
	return &Engine{Ex: ex, Cfg: cfg, Ledger: NewLedger(startQuote), Log: func(string) {}, orders: map[string]*gridOrder{}, buyAt: map[int]bool{}, state: "idle"}
}

func (e *Engine) logf(f string, a ...any) { e.Log(fmt.Sprintf(f, a...)) }

func (e *Engine) levelPrice(i int) float64 {
	return roundTo(e.center*math.Pow(1+e.Cfg.SpacingPct/100, float64(i)), e.Ex.Pair().PriceDec)
}

// perLevel is the quote value of one buy, leaving room for its maker fee so that the whole grid
// (orders plus fees) never needs more than the configured capital.
func (e *Engine) perLevel() float64 {
	return e.Cfg.Capital / float64(e.Cfg.Levels()) / (1 + e.Cfg.Fee.MakerPct/100)
}

// Snapshot returns the current status.
func (e *Engine) Snapshot() Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	px := e.lastPrice
	st := Status{State: e.state, Price: px, Center: e.center, Cash: e.Ledger.Cash, Base: e.Ledger.Base, AvgCost: e.Ledger.AvgCost(),
		Realized: e.Ledger.Realized, Fees: e.Ledger.FeesPaid, Buys: e.Ledger.Buys, Sells: e.Ledger.Sells, Cycles: e.Ledger.Cycles,
		MaxDD: e.Ledger.MaxDD, NextStart: e.nextStart, StopReason: e.stopReason}
	if px > 0 {
		st.Equity = e.Ledger.Equity(px)
		st.NetPnL = e.Ledger.NetPnL(px)
		st.NetPct = st.NetPnL / math.Max(e.Ledger.StartQuote, 1e-9) * 100
	}
	if e.center > 0 {
		st.Lowest = roundTo(e.center*math.Pow(1+e.Cfg.SpacingPct/100, -float64(e.Cfg.Levels())), e.Ex.Pair().PriceDec)
	}
	for _, o := range e.orders {
		if o.side == Buy {
			st.OpenBuys++
		} else {
			st.OpenSells++
		}
	}
	return st
}

func (e *Engine) Done() bool { e.mu.Lock(); defer e.mu.Unlock(); return e.done }

// Preflight checks the account is ready: no stray orders on the pair.
func (e *Engine) Preflight(ctx context.Context) error {
	oo, err := e.Ex.OpenOrders(ctx)
	if err != nil {
		return err
	}
	if len(oo) > 0 {
		return fmt.Errorf("%d open order(s) already exist on %s. Cancel them first (the bot only manages its own orders)", len(oo), e.Ex.Pair().Symbol)
	}
	return nil
}

// Tick advances the bot one step at time now. It is also what the backtester drives.
func (e *Engine) Tick(ctx context.Context, now time.Time) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.done {
		return nil
	}
	q, err := e.Ex.Price(ctx)
	if err != nil {
		return e.apiError(ctx, "price", err)
	}
	if q.Last <= 0 {
		return nil
	}
	if e.lastPrice > 0 && e.Cfg.Risk.MaxJumpPct > 0 && math.Abs(q.Last-e.lastPrice)/e.lastPrice*100 > e.Cfg.Risk.MaxJumpPct {
		e.kill(ctx, fmt.Sprintf("price jumped %.1f%% between polls (%.4f -> %.4f): possible bad data or a crash", math.Abs(q.Last-e.lastPrice)/e.lastPrice*100, e.lastPrice, q.Last))
		return nil
	}
	e.lastPrice, e.lastQuote = q.Last, q
	if err := e.collectFills(ctx); err != nil {
		return e.apiError(ctx, "fills", err)
	}
	e.errs = 0
	e.Ledger.Mark(q.Last)

	if w := e.Cfg.Window; w != nil && !w.Contains(now) {
		if e.active {
			e.endSession(ctx, "trading window closed")
		}
		if !e.done {
			e.state = "waiting for " + w.String()
			e.nextStart = w.NextStart(now)
		}
		return nil
	}
	if !e.active {
		if err := e.startSession(ctx, q); err != nil {
			return err
		}
	}
	if e.riskCheck(ctx, q.Last) {
		return nil
	}
	e.maintain(ctx, q)
	return nil
}

func (e *Engine) apiError(ctx context.Context, what string, err error) error {
	e.errs++
	e.logf("API error (%s) %d/%d: %v", what, e.errs, e.Cfg.Risk.MaxErrors, err)
	if e.Cfg.Risk.MaxErrors > 0 && e.errs >= e.Cfg.Risk.MaxErrors {
		e.kill(ctx, fmt.Sprintf("%d consecutive API errors (last: %v)", e.errs, err))
	}
	return nil
}

func (e *Engine) startSession(ctx context.Context, q Quote) error {
	if err := e.Cfg.Validate(e.Ex.Pair(), q.Last); err != nil {
		e.state, e.done, e.stopReason = "stopped", true, err.Error()
		return err
	}
	e.center = q.Last
	e.active = true
	e.state = "trading"
	e.nextStart = time.Time{}
	e.logf("Session started at %.*f: %d buy levels every %.2f%% down to %.*f, %.2f per level (net per cycle about %.2f%% after fees)",
		e.Ex.Pair().PriceDec, e.center, e.Cfg.Levels(), e.Cfg.SpacingPct, e.Ex.Pair().PriceDec, e.levelPrice(-e.Cfg.Levels()), e.perLevel(), e.Cfg.Fee.NetPerCyclePct(e.Cfg.SpacingPct))
	for i := 1; i <= e.Cfg.Levels(); i++ {
		e.placeBuy(ctx, -i, q)
	}
	return nil
}

func (e *Engine) placeBuy(ctx context.Context, idx int, q Quote) {
	if e.buyAt[idx] || -idx > e.Cfg.Levels() {
		return
	}
	px := e.levelPrice(idx)
	if px >= q.Ask && q.Ask > 0 {
		return // not below the market yet: try again later
	}
	vol := roundDown(e.perLevel()/px, e.Ex.Pair().VolDec)
	if vol <= 0 {
		return
	}
	if e.freeCash()+1e-9 < px*vol*(1+e.Cfg.Fee.MakerPct/100) {
		return // never spend more than the capital assigned
	}
	id, err := e.Ex.PlaceLimit(ctx, Buy, px, vol)
	if err != nil {
		if !errors.Is(err, ErrWouldTake) {
			e.logf("buy %.*f x %.*f not placed: %v", e.Ex.Pair().PriceDec, px, e.Ex.Pair().VolDec, vol, err)
		}
		return
	}
	e.orders[id] = &gridOrder{idx: idx, side: Buy, vol: vol}
	e.buyAt[idx] = true
}

func (e *Engine) placeSell(ctx context.Context, idx int, vol float64, q Quote) bool {
	px := e.levelPrice(idx)
	if px <= q.Bid {
		px = roundTo(q.Bid*(1+e.Cfg.Fee.MakerPct/100), e.Ex.Pair().PriceDec) // price already rose past the target: sell just above the bid
		if px <= q.Bid {
			return false
		}
	}
	vol = roundDown(vol, e.Ex.Pair().VolDec)
	if vol <= 0 {
		return false
	}
	id, err := e.Ex.PlaceLimit(ctx, Sell, px, vol)
	if err != nil {
		if !errors.Is(err, ErrWouldTake) {
			e.logf("sell %.*f x %.*f not placed: %v", e.Ex.Pair().PriceDec, px, e.Ex.Pair().VolDec, vol, err)
		}
		return false
	}
	e.orders[id] = &gridOrder{idx: idx, side: Sell, vol: vol}
	return true
}

// freeCash is the capital not reserved by open buys.
func (e *Engine) freeCash() float64 {
	reserved := 0.0
	for _, o := range e.orders {
		if o.side == Buy {
			reserved += e.levelPrice(o.idx) * o.vol
		}
	}
	return e.Ledger.Cash - reserved
}

func (e *Engine) collectFills(ctx context.Context) error {
	fills, err := e.Ex.NewFills(ctx)
	if err != nil {
		return err
	}
	sort.Slice(fills, func(i, j int) bool { return fills[i].T.Before(fills[j].T) })
	for _, f := range fills {
		before := len(e.Ledger.Fills)
		e.Ledger.Apply(f)
		if len(e.Ledger.Fills) == before {
			continue // duplicate
		}
		if e.OnFill != nil {
			e.OnFill(f)
		}
		kind := "maker"
		if f.Market {
			kind = "taker"
		}
		e.logf("FILL %s %.*f x %.*f  fee %.4f (%s)", f.Side, e.Ex.Pair().PriceDec, f.Price, e.Ex.Pair().VolDec, f.Vol, f.Fee, kind)
		o := e.orders[f.OrderID]
		if o == nil {
			continue
		}
		q := e.lastQuote
		switch o.side {
		case Buy:
			delete(e.buyAt, o.idx)
			e.carry += f.Vol
			if e.carry >= math.Max(e.Ex.Pair().MinVol, 1e-12) && e.placeSell(ctx, o.idx+1, e.carry, q) {
				e.carry = 0
			}
		case Sell:
			if !e.active {
				break
			}
			e.placeBuy(ctx, o.idx-1, q)
		}
		if f.Vol >= o.vol-1e-12 {
			delete(e.orders, f.OrderID)
		} else {
			o.vol -= f.Vol
		}
	}
	return nil
}

// maintain retries placements that were rejected earlier and re-centres a stale grid.
func (e *Engine) maintain(ctx context.Context, q Quote) {
	if e.Ledger.Base < math.Max(e.Ex.Pair().MinVol, 1e-12) && e.carry == 0 && q.Last > e.center*(1+2*e.Cfg.SpacingPct/100) {
		// no inventory and the market ran away upwards: the buys are too far below to ever fill, so move the grid up
		e.cancelBuys(ctx)
		e.center = q.Last
		e.logf("Re-centred grid at %.*f (price rose with no inventory)", e.Ex.Pair().PriceDec, e.center)
	}
	for i := 1; i <= e.Cfg.Levels(); i++ {
		e.placeBuy(ctx, -i, q)
	}
	// a carry (or sell that could not be placed) is retried at the level above the average cost
	if e.carry >= math.Max(e.Ex.Pair().MinVol, 1e-12) {
		idx := int(math.Ceil(math.Log(math.Max(e.Ledger.AvgCost(), 1e-9)/e.center)/math.Log(1+e.Cfg.SpacingPct/100))) + 1
		if e.placeSell(ctx, idx, e.carry, q) {
			e.carry = 0
		}
	}
}

func (e *Engine) cancelBuys(ctx context.Context) {
	for id, o := range e.orders {
		if o.side == Buy {
			if err := e.Ex.Cancel(ctx, id); err != nil {
				e.logf("cancel %s failed: %v", id, err)
				continue
			}
			delete(e.orders, id)
			delete(e.buyAt, o.idx)
		}
	}
}

func (e *Engine) cancelAll(ctx context.Context) {
	for id := range e.orders {
		if err := e.Ex.Cancel(ctx, id); err != nil {
			e.logf("cancel %s failed: %v", id, err)
		}
	}
	e.orders = map[string]*gridOrder{}
	e.buyAt = map[int]bool{}
}

func (e *Engine) flatten(ctx context.Context, why string) {
	vol := roundDown(e.Ledger.Base, e.Ex.Pair().VolDec)
	if vol <= 0 || vol < e.Ex.Pair().MinVol {
		return
	}
	e.logf("Selling %.*f at market (%s). A market order pays the taker fee.", e.Ex.Pair().VolDec, vol, why)
	if _, err := e.Ex.PlaceMarket(ctx, Sell, vol); err != nil {
		e.logf("market sell failed: %v", err)
		return
	}
	if fills, err := e.Ex.NewFills(ctx); err == nil {
		for _, f := range fills {
			before := len(e.Ledger.Fills)
			e.Ledger.Apply(f)
			if len(e.Ledger.Fills) > before && e.OnFill != nil {
				e.OnFill(f)
			}
		}
	}
}

func (e *Engine) endSession(ctx context.Context, why string) {
	e.logf("Session ended: %s", why)
	e.cancelAll(ctx)
	if e.Cfg.FlattenAtEnd {
		e.flatten(ctx, "end of session")
	} else if e.Ledger.Base > 0 {
		e.logf("Keeping %.*f in inventory overnight (not flattened).", e.Ex.Pair().VolDec, e.Ledger.Base)
	}
	e.active, e.carry = false, 0
	if !e.Cfg.Repeat {
		e.done, e.state = true, "finished"
		return
	}
	e.state = "waiting"
}

// kill stops everything because a safety limit tripped.
func (e *Engine) kill(ctx context.Context, reason string) {
	e.logf("STOPPED by safety limit: %s", reason)
	e.cancelAll(ctx)
	if e.Cfg.FlattenOnStop {
		e.flatten(ctx, "safety stop")
	}
	e.active, e.done, e.state, e.stopReason = false, true, "stopped", reason
}

func (e *Engine) riskCheck(ctx context.Context, price float64) bool {
	r := e.Cfg.Risk
	if r.MaxDrawdownPct > 0 {
		loss := -e.Ledger.NetPnL(price) / math.Max(e.Ledger.StartQuote, 1e-9) * 100
		if loss >= r.MaxDrawdownPct {
			e.kill(ctx, fmt.Sprintf("loss of %.2f%% reached the %.2f%% limit", loss, r.MaxDrawdownPct))
			return true
		}
	}
	if r.RangeBreakPct > 0 && e.active {
		low := e.center * math.Pow(1+e.Cfg.SpacingPct/100, -float64(e.Cfg.Levels()))
		if price < low*(1-r.RangeBreakPct/100) {
			e.kill(ctx, fmt.Sprintf("price %.4f fell %.1f%% below the lowest grid level %.4f: the market is trending down", price, r.RangeBreakPct, low))
			return true
		}
	}
	return false
}

// Stop cancels the bot's orders (and sells inventory if configured). Safe to call at any time.
func (e *Engine) Stop(ctx context.Context, why string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.done {
		return
	}
	e.logf("Stopping: %s", why)
	e.cancelAll(ctx)
	if e.Cfg.FlattenOnStop {
		e.flatten(ctx, why)
	}
	e.active, e.done, e.state, e.stopReason = false, true, "stopped", why
}

// Run polls until ctx is cancelled or the bot finishes.
func (e *Engine) Run(ctx context.Context) error {
	if e.Cfg.PollEvery <= 0 {
		e.Cfg.PollEvery = 20 * time.Second
	}
	t := time.NewTicker(e.Cfg.PollEvery)
	defer t.Stop()
	for {
		if err := e.Tick(ctx, time.Now()); err != nil {
			e.Stop(context.Background(), err.Error())
			return err
		}
		if e.Done() {
			return nil
		}
		select {
		case <-ctx.Done():
			e.Stop(context.Background(), "stopped by user")
			return nil
		case <-t.C:
		}
	}
}
