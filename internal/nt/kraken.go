package nt

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Kraken implements Exchange for Kraken spot over its documented REST API.
//
// IMPORTANT: this client was verified against Kraken's published signing example and against a mock
// server, NOT against the live exchange. Run the paper mode and the "Test connection" check (which
// only validates an order without placing it) before trusting it with money.
type Kraken struct {
	BaseURL string
	Key     string
	Secret  string // base64, as shown by Kraken
	HTTP    *http.Client

	pair PairInfo
	mu   sync.Mutex
	// ids of orders this bot placed; only their fills are reported
	mine      map[string]bool
	seenFill  map[string]bool
	since     int64
	lastNonce int64
	pairKey   string // key Kraken uses in responses (e.g. XXBTZUSD)
}

func NewKraken(key, secret string) *Kraken {
	return &Kraken{BaseURL: "https://api.kraken.com", Key: key, Secret: secret, HTTP: &http.Client{Timeout: 30 * time.Second},
		mine: map[string]bool{}, seenFill: map[string]bool{}, since: time.Now().Add(-time.Minute).Unix()}
}

func (k *Kraken) Name() string   { return "Kraken" }
func (k *Kraken) Pair() PairInfo { return k.pair }

// Sign computes API-Sign: base64( HMAC-SHA512( path + SHA256(nonce + postdata), base64decode(secret) ) ).
func Sign(path, nonce, postData, secretB64 string) (string, error) {
	key, err := base64.StdEncoding.DecodeString(secretB64)
	if err != nil {
		return "", errors.New("the API secret is not valid base64")
	}
	h := sha256.Sum256([]byte(nonce + postData))
	m := hmac.New(sha512.New, key)
	m.Write([]byte(path))
	m.Write(h[:])
	return base64.StdEncoding.EncodeToString(m.Sum(nil)), nil
}

type apiResp struct {
	Error  []string        `json:"error"`
	Result json.RawMessage `json:"result"`
}

func (k *Kraken) do(ctx context.Context, method, path string, form url.Values, private bool, out any) error {
	var body io.Reader
	var postData string
	if private {
		k.mu.Lock()
		n := time.Now().UnixMilli()
		if n <= k.lastNonce {
			n = k.lastNonce + 1
		}
		k.lastNonce = n
		k.mu.Unlock()
		nonce := strconv.FormatInt(n, 10)
		if form == nil {
			form = url.Values{}
		}
		form.Set("nonce", nonce)
		postData = form.Encode()
		body = strings.NewReader(postData)
	}
	target := k.BaseURL + path
	if !private && len(form) > 0 {
		target += "?" + form.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	if private {
		sig, err := Sign(path, form.Get("nonce"), postData, k.Secret)
		if err != nil {
			return err
		}
		req.Header.Set("API-Key", k.Key)
		req.Header.Set("API-Sign", sig)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := k.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	var r apiResp
	if err := json.Unmarshal(data, &r); err != nil {
		return fmt.Errorf("unexpected response (HTTP %d): %.200s", resp.StatusCode, string(data))
	}
	if len(r.Error) > 0 {
		return errors.New("Kraken: " + strings.Join(r.Error, "; "))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(r.Result, out)
}

// Load reads the market's rules (decimals, minimums, asset codes). Call once before trading.
func (k *Kraken) Load(ctx context.Context, symbol string) error {
	var res map[string]struct {
		Altname  string `json:"altname"`
		Base     string `json:"base"`
		Quote    string `json:"quote"`
		PairDec  int    `json:"pair_decimals"`
		LotDec   int    `json:"lot_decimals"`
		OrderMin string `json:"ordermin"`
		CostMin  string `json:"costmin"`
	}
	if err := k.do(ctx, "GET", "/0/public/AssetPairs", url.Values{"pair": {symbol}}, false, &res); err != nil {
		return err
	}
	for key, v := range res {
		om, _ := strconv.ParseFloat(v.OrderMin, 64)
		cm, _ := strconv.ParseFloat(v.CostMin, 64)
		k.pairKey = key
		k.pair = PairInfo{Symbol: symbol, Base: v.Base, Quote: v.Quote, PriceDec: v.PairDec, VolDec: v.LotDec, MinVol: om, MinNotional: cm}
		return nil
	}
	return fmt.Errorf("Kraken has no market %q (use its code, e.g. XBTUSD, ETHAUD)", symbol)
}

func (k *Kraken) Price(ctx context.Context) (Quote, error) {
	var res map[string]struct {
		A []string `json:"a"`
		B []string `json:"b"`
		C []string `json:"c"`
	}
	if err := k.do(ctx, "GET", "/0/public/Ticker", url.Values{"pair": {k.pair.Symbol}}, false, &res); err != nil {
		return Quote{}, err
	}
	for _, v := range res {
		if len(v.A) == 0 || len(v.B) == 0 || len(v.C) == 0 {
			break
		}
		a, _ := strconv.ParseFloat(v.A[0], 64)
		b, _ := strconv.ParseFloat(v.B[0], 64)
		c, _ := strconv.ParseFloat(v.C[0], 64)
		return Quote{Bid: b, Ask: a, Last: c}, nil
	}
	return Quote{}, errors.New("empty ticker")
}

func (k *Kraken) Balances(ctx context.Context) (float64, float64, error) {
	var res map[string]string
	if err := k.do(ctx, "POST", "/0/private/Balance", nil, true, &res); err != nil {
		return 0, 0, err
	}
	b, _ := strconv.ParseFloat(res[k.pair.Base], 64)
	q, _ := strconv.ParseFloat(res[k.pair.Quote], 64)
	return b, q, nil
}

func (k *Kraken) fmtPrice(p float64) string { return strconv.FormatFloat(p, 'f', k.pair.PriceDec, 64) }
func (k *Kraken) fmtVol(v float64) string   { return strconv.FormatFloat(v, 'f', k.pair.VolDec, 64) }

func (k *Kraken) add(ctx context.Context, f url.Values, validate bool) (string, error) {
	f.Set("pair", k.pair.Symbol)
	if validate {
		f.Set("validate", "true")
	}
	var res struct {
		TxID []string `json:"txid"`
	}
	if err := k.do(ctx, "POST", "/0/private/AddOrder", f, true, &res); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "post only") {
			return "", ErrWouldTake // the price already moved through the level: retried on the next poll
		}
		return "", err
	}
	if validate {
		return "validated", nil
	}
	if len(res.TxID) == 0 {
		return "", errors.New("Kraken accepted the order but returned no id")
	}
	k.mu.Lock()
	k.mine[res.TxID[0]] = true
	k.mu.Unlock()
	return res.TxID[0], nil
}

// PlaceLimit places a post-only limit order (Kraken rejects it rather than taking liquidity).
func (k *Kraken) PlaceLimit(ctx context.Context, side Side, price, vol float64) (string, error) {
	return k.add(ctx, url.Values{"type": {string(side)}, "ordertype": {"limit"}, "price": {k.fmtPrice(price)}, "volume": {k.fmtVol(vol)}, "oflags": {"post"}}, false)
}

func (k *Kraken) PlaceMarket(ctx context.Context, side Side, vol float64) (string, error) {
	return k.add(ctx, url.Values{"type": {string(side)}, "ordertype": {"market"}, "volume": {k.fmtVol(vol)}}, false)
}

// ValidateOrder asks Kraken to check a far-from-market buy WITHOUT placing it (validate=true). It
// proves the key, its permissions, the signing and the order rules without risking anything.
func (k *Kraken) ValidateOrder(ctx context.Context, price, vol float64) error {
	_, err := k.add(ctx, url.Values{"type": {"buy"}, "ordertype": {"limit"}, "price": {k.fmtPrice(price)}, "volume": {k.fmtVol(vol)}, "oflags": {"post"}}, true)
	return err
}

func (k *Kraken) Cancel(ctx context.Context, id string) error {
	err := k.do(ctx, "POST", "/0/private/CancelOrder", url.Values{"txid": {id}}, true, nil)
	if err != nil && strings.Contains(err.Error(), "Unknown order") {
		return nil
	}
	return err
}

func (k *Kraken) OpenOrders(ctx context.Context) ([]Order, error) {
	var res struct {
		Open map[string]struct {
			Descr struct {
				Pair  string `json:"pair"`
				Type  string `json:"type"`
				Price string `json:"price"`
			} `json:"descr"`
			Vol string `json:"vol"`
		} `json:"open"`
	}
	if err := k.do(ctx, "POST", "/0/private/OpenOrders", nil, true, &res); err != nil {
		return nil, err
	}
	var out []Order
	for id, o := range res.Open {
		if !strings.EqualFold(strings.ReplaceAll(o.Descr.Pair, "/", ""), k.pair.Symbol) && !strings.EqualFold(o.Descr.Pair, k.pairKey) {
			continue
		}
		p, _ := strconv.ParseFloat(o.Descr.Price, 64)
		v, _ := strconv.ParseFloat(o.Vol, 64)
		out = append(out, Order{ID: id, Side: Side(o.Descr.Type), Price: p, Vol: v})
	}
	return out, nil
}

// CancelAllOnPair cancels every open order on the market (used by the "clean start" button).
func (k *Kraken) CancelAllOnPair(ctx context.Context) (int, error) {
	oo, err := k.OpenOrders(ctx)
	if err != nil {
		return 0, err
	}
	for _, o := range oo {
		if err := k.Cancel(ctx, o.ID); err != nil {
			return 0, err
		}
	}
	return len(oo), nil
}

func (k *Kraken) NewFills(ctx context.Context) ([]Fill, error) {
	type trade struct {
		OrderTxID string  `json:"ordertxid"`
		Time      float64 `json:"time"`
		Type      string  `json:"type"`
		OrdType   string  `json:"ordertype"`
		Price     string  `json:"price"`
		Fee       string  `json:"fee"`
		Vol       string  `json:"vol"`
	}
	k.mu.Lock()
	since := k.since
	k.mu.Unlock()
	var out []Fill
	var newest float64
	// Kraken returns at most 50 trades per call: page through all of them
	for ofs, pages := 0, 0; pages < 20; pages++ {
		var res struct {
			Trades map[string]trade `json:"trades"`
			Count  int              `json:"count"`
		}
		form := url.Values{"start": {strconv.FormatInt(since, 10)}, "ofs": {strconv.Itoa(ofs)}}
		if err := k.do(ctx, "POST", "/0/private/TradesHistory", form, true, &res); err != nil {
			return nil, err
		}
		k.mu.Lock()
		for id, t := range res.Trades {
			if t.Time > newest {
				newest = t.Time
			}
			if k.seenFill[id] || !k.mine[t.OrderTxID] {
				continue
			}
			k.seenFill[id] = true
			p, _ := strconv.ParseFloat(t.Price, 64)
			v, _ := strconv.ParseFloat(t.Vol, 64)
			fee, _ := strconv.ParseFloat(t.Fee, 64)
			out = append(out, Fill{ID: id, OrderID: t.OrderTxID, Side: Side(t.Type), Price: p, Vol: v, Fee: fee,
				T: time.Unix(int64(t.Time), 0), Market: t.OrdType == "market"})
		}
		k.mu.Unlock()
		ofs += len(res.Trades)
		if len(res.Trades) == 0 || ofs >= res.Count {
			break
		}
	}
	if newest > 0 { // move the window forward (with margin); duplicates are filtered by trade id
		k.mu.Lock()
		if n := int64(newest) - 300; n > k.since {
			k.since = n
		}
		k.mu.Unlock()
	}
	return out, nil
}

// Candles fetches OHLC bars (interval in minutes: 1,5,15,30,60,240,1440). Kraken returns at most
// about 720 of the most recent bars.
func (k *Kraken) Candles(ctx context.Context, symbol string, interval int) ([]Candle, error) {
	var res map[string]json.RawMessage
	if err := k.do(ctx, "GET", "/0/public/OHLC", url.Values{"pair": {symbol}, "interval": {strconv.Itoa(interval)}}, false, &res); err != nil {
		return nil, err
	}
	for key, raw := range res {
		if key == "last" {
			continue
		}
		var rows [][]json.RawMessage
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, err
		}
		var out []Candle
		for _, r := range rows {
			if len(r) < 7 {
				continue
			}
			var ts float64
			json.Unmarshal(r[0], &ts)
			num := func(i int) float64 {
				var s string
				json.Unmarshal(r[i], &s)
				v, _ := strconv.ParseFloat(s, 64)
				return v
			}
			out = append(out, Candle{T: time.Unix(int64(ts), 0).UTC(), O: num(1), H: num(2), L: num(3), C: num(4), V: num(6)})
		}
		if len(out) > 0 {
			out = out[:len(out)-1] // the last bar is still forming
		}
		return out, nil
	}
	return nil, errors.New("no candle data returned")
}
