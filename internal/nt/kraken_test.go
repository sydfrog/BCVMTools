package nt

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// The worked example from Kraken's REST API documentation ("Authentication").
func TestKrakenSignatureVector(t *testing.T) {
	secret := "kQH5HW/8p1uGOVjbgWA7FunAmGO8lsSUXNsu3eow76sz84Q18fWxnyRzBHCd3pd5nE9qa99HAZtuZuj6F1huXg=="
	post := "nonce=1616492376594&ordertype=limit&pair=XBTUSD&price=37500&type=buy&volume=1.25"
	got, err := Sign("/0/private/AddOrder", "1616492376594", post, secret)
	if err != nil {
		t.Fatal(err)
	}
	want := "4/dpxb3iT4tp/ZCVEwSnEsLxx0bqyhLpdfOpc6fn7OR8+UClSV5n9E6aSS8MPtnRfp32bAb0nmbRn6H8ndwLUQ=="
	if got != want {
		t.Fatalf("signature mismatch:\n got  %s\n want %s", got, want)
	}
}

// mockKraken is a tiny stand-in for the exchange that also verifies every private request is signed.
type mockKraken struct {
	mu     sync.Mutex
	t      *testing.T
	secret string
	orders map[string]url.Values
	next   int
	fills  []map[string]any
	nonces []string
}

func (m *mockKraken) handler(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	reply := func(v any) { json.NewEncoder(w).Encode(map[string]any{"error": []string{}, "result": v}) }
	fail := func(msg string) { json.NewEncoder(w).Encode(map[string]any{"error": []string{msg}}) }
	if strings.HasPrefix(r.URL.Path, "/0/private/") {
		r.ParseForm()
		post := r.PostForm.Encode()
		want, _ := Sign(r.URL.Path, r.PostForm.Get("nonce"), post, m.secret)
		if r.Header.Get("API-Sign") != want || r.Header.Get("API-Key") != "KEY" {
			fail("EAPI:Invalid signature")
			return
		}
		m.nonces = append(m.nonces, r.PostForm.Get("nonce"))
	}
	switch r.URL.Path {
	case "/0/public/AssetPairs":
		reply(map[string]any{"XXBTZUSD": map[string]any{"altname": "XBTUSD", "base": "XXBT", "quote": "ZUSD", "pair_decimals": 1, "lot_decimals": 8, "ordermin": "0.0001", "costmin": "0.5"}})
	case "/0/public/Ticker":
		reply(map[string]any{"XXBTZUSD": map[string]any{"a": []string{"100.1", "1", "1"}, "b": []string{"99.9", "1", "1"}, "c": []string{"100.0", "1"}}})
	case "/0/public/OHLC":
		reply(map[string]any{"XXBTZUSD": [][]any{{1700000000, "100", "101", "99", "100.5", "100.2", "5", 10}, {1700000900, "100.5", "102", "100", "101", "100.8", "5", 10}, {1700001800, "1", "1", "1", "1", "1", "1", 1}}, "last": 1700001800})
	case "/0/private/Balance":
		reply(map[string]string{"XXBT": "0.5", "ZUSD": "1234.56"})
	case "/0/private/AddOrder":
		if r.PostForm.Get("validate") == "true" {
			reply(map[string]any{"descr": map[string]string{"order": "validated"}})
			return
		}
		var px float64
		fmt.Sscanf(r.PostForm.Get("price"), "%f", &px)
		if r.PostForm.Get("type") == "buy" && px > 140 {
			fail("EOrder:Post only order")
			return
		}
		if r.PostForm.Get("ordertype") == "limit" && r.PostForm.Get("oflags") != "post" {
			fail("EGeneral:test expects post-only limit orders")
			return
		}
		m.next++
		id := fmt.Sprintf("OID%d", m.next)
		m.orders[id] = r.PostForm
		reply(map[string]any{"txid": []string{id}})
	case "/0/private/CancelOrder":
		id := r.PostForm.Get("txid")
		if _, ok := m.orders[id]; !ok {
			fail("EOrder:Unknown order")
			return
		}
		delete(m.orders, id)
		reply(map[string]any{"count": 1})
	case "/0/private/OpenOrders":
		open := map[string]any{}
		for id, f := range m.orders {
			open[id] = map[string]any{"descr": map[string]string{"pair": "XBTUSD", "type": f.Get("type"), "price": f.Get("price")}, "vol": f.Get("volume")}
		}
		reply(map[string]any{"open": open})
	case "/0/private/TradesHistory":
		tr := map[string]any{}
		for i, f := range m.fills {
			tr[fmt.Sprintf("T%d", i)] = f
		}
		reply(map[string]any{"trades": tr, "count": len(tr)})
	default:
		http.NotFound(w, r)
	}
}

func TestKrakenClientAgainstMock(t *testing.T) {
	secret := "kQH5HW/8p1uGOVjbgWA7FunAmGO8lsSUXNsu3eow76sz84Q18fWxnyRzBHCd3pd5nE9qa99HAZtuZuj6F1huXg=="
	m := &mockKraken{t: t, secret: secret, orders: map[string]url.Values{}}
	srv := httptest.NewServer(http.HandlerFunc(m.handler))
	defer srv.Close()
	k := NewKraken("KEY", secret)
	k.BaseURL = srv.URL
	ctx := context.Background()
	if err := k.Load(ctx, "XBTUSD"); err != nil {
		t.Fatal(err)
	}
	if p := k.Pair(); p.Base != "XXBT" || p.Quote != "ZUSD" || p.PriceDec != 1 || p.VolDec != 8 || p.MinVol != 0.0001 {
		t.Fatalf("pair %+v", p)
	}
	q, err := k.Price(ctx)
	if err != nil || q.Bid != 99.9 || q.Ask != 100.1 || q.Last != 100 {
		t.Fatalf("quote %+v %v", q, err)
	}
	b, qu, err := k.Balances(ctx)
	if err != nil || b != 0.5 || qu != 1234.56 {
		t.Fatalf("balances %v %v %v", b, qu, err)
	}
	if err := k.ValidateOrder(ctx, 50, 0.01); err != nil {
		t.Fatal(err)
	}
	if len(m.orders) != 0 {
		t.Fatal("validate must not place an order")
	}
	id, err := k.PlaceLimit(ctx, Buy, 99.123, 0.5)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.orders[id]; got.Get("price") != "99.1" || got.Get("volume") != "0.50000000" || got.Get("oflags") != "post" {
		t.Fatalf("order sent: %v", got)
	}
	oo, _ := k.OpenOrders(ctx)
	if len(oo) != 1 || oo[0].ID != id || oo[0].Side != Buy {
		t.Fatalf("open orders %+v", oo)
	}
	// a fill for our order and one for an order that is not ours
	m.fills = []map[string]any{
		{"ordertxid": id, "time": 1700000100.5, "type": "buy", "ordertype": "limit", "price": "99.1", "fee": "0.12", "vol": "0.5"},
		{"ordertxid": "SOMEONE-ELSE", "time": 1700000100.5, "type": "buy", "ordertype": "limit", "price": "99.1", "fee": "9", "vol": "9"},
	}
	f, err := k.NewFills(ctx)
	if err != nil || len(f) != 1 || f[0].Fee != 0.12 || f[0].Vol != 0.5 || f[0].Side != Buy {
		t.Fatalf("fills %+v %v", f, err)
	}
	if again, _ := k.NewFills(ctx); len(again) != 0 {
		t.Fatal("a fill must be reported once")
	}
	if _, err := k.PlaceLimit(ctx, Buy, 150, 0.5); err != ErrWouldTake {
		t.Fatalf("a post-only rejection must map to ErrWouldTake, got %v", err)
	}
	if err := k.Cancel(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := k.Cancel(ctx, id); err != nil {
		t.Fatalf("cancelling an unknown order must not be an error: %v", err)
	}
	seen := map[string]bool{}
	for _, n := range m.nonces {
		if seen[n] {
			t.Fatalf("nonce %s reused", n)
		}
		seen[n] = true
	}
	c, err := k.Candles(ctx, "XBTUSD", 15)
	if err != nil || len(c) != 2 || c[1].C != 101 { // the still-forming last bar is dropped
		t.Fatalf("candles %+v %v", c, err)
	}
	bad := NewKraken("KEY", "d3Jvbmc=")
	bad.BaseURL = srv.URL
	bad.pair = k.Pair()
	if _, _, err := bad.Balances(ctx); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("a bad signature must be rejected: %v", err)
	}
}

// The whole engine on the Kraken client: grid placed, a fill creates the paired sell.
func TestEngineOnKrakenMock(t *testing.T) {
	secret := "kQH5HW/8p1uGOVjbgWA7FunAmGO8lsSUXNsu3eow76sz84Q18fWxnyRzBHCd3pd5nE9qa99HAZtuZuj6F1huXg=="
	m := &mockKraken{t: t, secret: secret, orders: map[string]url.Values{}}
	srv := httptest.NewServer(http.HandlerFunc(m.handler))
	defer srv.Close()
	k := NewKraken("KEY", secret)
	k.BaseURL = srv.URL
	ctx := context.Background()
	if err := k.Load(ctx, "XBTUSD"); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig(FeeSchedule{"t", 0.10, 0.20}, 1000)
	cfg.SpacingPct, cfg.RangePct = 1, 4
	e := NewEngine(k, cfg, 1000)
	if err := e.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(ctx, timeNow()); err != nil {
		t.Fatal(err)
	}
	if len(m.orders) != 4 {
		t.Fatalf("expected 4 grid buys, got %d", len(m.orders))
	}
	// fill the highest buy (about 99.0)
	var top string
	var topPx float64
	for id, o := range m.orders {
		var px float64
		fmt.Sscanf(o.Get("price"), "%f", &px)
		if px > topPx {
			top, topPx = id, px
		}
	}
	m.fills = []map[string]any{{"ordertxid": top, "time": 1700000100.0, "type": "buy", "ordertype": "limit", "price": fmt.Sprint(topPx), "fee": "0.25", "vol": m.orders[top].Get("volume")}}
	e.Tick(ctx, timeNow())
	sells := 0
	for _, o := range m.orders {
		if o.Get("type") == "sell" {
			sells++
		}
	}
	if sells != 1 || e.Ledger.Buys != 1 || e.Ledger.FeesPaid != 0.25 {
		t.Fatalf("sells %d ledger buys %d fees %v", sells, e.Ledger.Buys, e.Ledger.FeesPaid)
	}
}

func timeNow() time.Time { return time.Now() }
