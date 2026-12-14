//go:build windows

package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/lxn/walk"

	"github.com/sydfrog/bcvmtools/internal/nt"
)

var (
	uiFont, uiBold *walk.Font
	muted          = walk.RGB(96, 106, 120)
	red            = walk.RGB(190, 40, 40)
)

func box(parent walk.Container, l walk.Layout) *walk.Composite {
	c, _ := walk.NewComposite(parent)
	c.SetLayout(l)
	return c
}
func hbox(spacing int) *walk.BoxLayout {
	l := walk.NewHBoxLayout()
	l.SetMargins(walk.Margins{})
	l.SetSpacing(spacing)
	return l
}
func vbox(spacing int) *walk.BoxLayout {
	l := walk.NewVBoxLayout()
	l.SetMargins(walk.Margins{})
	l.SetSpacing(spacing)
	return l
}
func group(parent walk.Container, title string) walk.Container {
	g, _ := walk.NewGroupBox(parent)
	g.SetTitle(title)
	l := walk.NewVBoxLayout()
	l.SetMargins(walk.Margins{HNear: 10, VNear: 6, HFar: 10, VFar: 8})
	l.SetSpacing(6)
	g.SetLayout(l)
	return g
}
func button(parent walk.Container, text, tip string, w int) *walk.PushButton {
	b, _ := walk.NewPushButton(parent)
	b.SetText(text)
	b.SetToolTipText(tip)
	b.SetMinMaxSize(walk.Size{Width: w, Height: 28}, walk.Size{})
	return b
}
func caption(parent walk.Container, text string) *walk.Composite {
	c := box(parent, vbox(2))
	l, _ := walk.NewLabel(c)
	l.SetText(text)
	l.SetTextColor(muted)
	return c
}
func textField(parent walk.Container, cap string, w int, pw bool, v string) *walk.LineEdit {
	e, _ := walk.NewLineEdit(caption(parent, cap))
	e.SetPasswordMode(pw)
	e.SetText(v)
	e.SetMinMaxSize(walk.Size{Width: w, Height: 24}, walk.Size{Width: w})
	return e
}
func numField(parent walk.Container, cap string, w, dec int, lo, hi, v float64) *walk.NumberEdit {
	e, _ := walk.NewNumberEdit(caption(parent, cap))
	e.SetDecimals(dec)
	e.SetRange(lo, hi)
	e.SetValue(v)
	e.SetMinMaxSize(walk.Size{Width: w, Height: 24}, walk.Size{Width: w})
	return e
}
func check(parent walk.Container, text string, on bool) *walk.CheckBox {
	c, _ := walk.NewCheckBox(parent)
	c.SetText(text)
	c.SetChecked(on)
	return c
}

func parseHM(s string) (h, m int, err error) {
	if _, err = fmt.Sscanf(strings.TrimSpace(s), "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("%q is not a time like 22:00", s)
	}
	return h, m, nil
}

type app struct {
	mw                                                  *walk.MainWindow
	mode                                                *walk.ComboBox
	key, secret                                         *walk.LineEdit
	remember, liveOK                                    *walk.CheckBox
	pair                                                *walk.LineEdit
	capital, maker, taker, spacing, rng, minNet         *walk.NumberEdit
	maxLoss, rangeBreak                                 *walk.NumberEdit
	feeBox, dataBox                                     *walk.ComboBox
	info                                                *walk.Label
	useWindow, repeat, flatEnd, flatStop                *walk.CheckBox
	wStart, wEnd                                        *walk.LineEdit
	testBtn, suggestBtn, backtestBtn, startBtn, stopBtn *walk.PushButton
	stat                                                map[string]*walk.Label
	logBox                                              *walk.TextEdit
	inputs                                              []walk.Window

	mu      sync.Mutex
	running bool
	cancel  context.CancelFunc
	done    chan struct{}
}

func (a *app) live() bool { return a.mode.CurrentIndex() == 1 }

func (a *app) logf(f string, args ...any) {
	line := time.Now().Format("15:04:05 ") + fmt.Sprintf(f, args...) + "\r\n"
	a.mw.Synchronize(func() {
		a.logBox.AppendText(line)
	})
}

func (a *app) msg(title, text string, icon walk.MsgBoxStyle) { walk.MsgBox(a.mw, title, text, icon) }

// ask shows a Yes/No box on the UI thread and waits for the answer (safe to call from a goroutine).
func (a *app) ask(title, text string) bool {
	ch := make(chan bool, 1)
	a.mw.Synchronize(func() {
		ch <- walk.MsgBox(a.mw, title, text, walk.MsgBoxYesNo|walk.MsgBoxIconQuestion) == walk.DlgCmdYes
	})
	return <-ch
}

func (a *app) feeSchedule() nt.FeeSchedule {
	return nt.FeeSchedule{Name: a.feeBox.Text(), MakerPct: a.maker.Value(), TakerPct: a.taker.Value()}
}

func (a *app) config() (nt.Config, error) {
	cfg := nt.DefaultConfig(a.feeSchedule(), a.capital.Value())
	cfg.SpacingPct, cfg.RangePct, cfg.MinNetPct = a.spacing.Value(), a.rng.Value(), a.minNet.Value()
	cfg.Risk = nt.Risk{MaxDrawdownPct: a.maxLoss.Value(), RangeBreakPct: a.rangeBreak.Value(), MaxJumpPct: 10, MaxErrors: 5}
	cfg.FlattenAtEnd, cfg.FlattenOnStop, cfg.Repeat = a.flatEnd.Checked(), a.flatStop.Checked(), a.repeat.Checked()
	if a.useWindow.Checked() {
		sh, sm, err := parseHM(a.wStart.Text())
		if err != nil {
			return cfg, err
		}
		eh, em, err := parseHM(a.wEnd.Text())
		if err != nil {
			return cfg, err
		}
		cfg.Window = &nt.Window{StartH: sh, StartM: sm, EndH: eh, EndM: em}
	}
	return cfg, nil
}

func (a *app) refreshInfo() {
	cfg, err := a.config()
	if err != nil {
		a.info.SetTextColor(red)
		a.info.SetText(err.Error())
		return
	}
	f := cfg.Fee
	n := cfg.Levels()
	txt := fmt.Sprintf("Break-even spacing: %.2f%% (2 x %.3f%% maker fee + %.2f%% minimum profit).   %d grid levels, about %.2f per level.\nProfit per completed cycle after both fees: about %+.2f%% of that level.",
		f.MinSpacingPct(cfg.MinNetPct), f.MakerPct, cfg.MinNetPct, n, cfg.Capital/math.Max(float64(n), 1), f.NetPerCyclePct(cfg.SpacingPct))
	if cfg.SpacingPct < f.MinSpacingPct(cfg.MinNetPct) {
		a.info.SetTextColor(red)
		txt = "SPACING TOO TIGHT: every cycle would lose money after fees. " + txt
	} else {
		a.info.SetTextColor(muted)
	}
	a.info.SetText(txt)
}

func (a *app) setStat(k, v string) {
	if l := a.stat[k]; l != nil {
		l.SetText(v)
	}
}

func (a *app) showStatus(s nt.Status, symbol string) {
	a.setStat("State", s.State)
	if s.StopReason != "" {
		a.setStat("State", s.State+" - "+s.StopReason)
	} else if !s.NextStart.IsZero() {
		a.setStat("State", s.State+" (next start "+s.NextStart.Format("Mon 15:04")+")")
	}
	a.setStat("Price", fmt.Sprintf("%.4f", s.Price))
	a.setStat("Grid", fmt.Sprintf("%.4f down to %.4f", s.Center, s.Lowest))
	a.setStat("Position", fmt.Sprintf("%.6f held (avg cost %.4f), cash %.2f", s.Base, s.AvgCost, s.Cash))
	a.setStat("Orders", fmt.Sprintf("%d buys, %d sells open", s.OpenBuys, s.OpenSells))
	a.setStat("Equity", fmt.Sprintf("%.2f", s.Equity))
	a.setStat("Net profit/loss", fmt.Sprintf("%+.2f (%+.2f%%)  after all fees", s.NetPnL, s.NetPct))
	a.setStat("Fees paid", fmt.Sprintf("%.2f", s.Fees))
	a.setStat("Trades", fmt.Sprintf("%d buys, %d sells (%d completed cycles)", s.Buys, s.Sells, s.Cycles))
	a.setStat("Worst drawdown", fmt.Sprintf("%.2f%%", s.MaxDD))
}

func (a *app) setRunning(r bool) {
	a.mu.Lock()
	a.running = r
	a.mu.Unlock()
	for _, w := range a.inputs {
		w.SetEnabled(!r)
	}
	if !r {
		a.syncEnabled()
	}
	a.startBtn.SetEnabled(!r)
	a.stopBtn.SetEnabled(r)
	preventSleep(r)
}

func (a *app) saveAll() {
	s := Settings{Pair: strings.TrimSpace(a.pair.Text()), Capital: a.capital.Value(), FeeName: a.feeBox.Text(), MakerPct: a.maker.Value(), TakerPct: a.taker.Value(),
		SpacingPct: a.spacing.Value(), RangePct: a.rng.Value(), MinNetPct: a.minNet.Value(), UseWindow: a.useWindow.Checked(),
		WindowStart: a.wStart.Text(), WindowEnd: a.wEnd.Text(), Repeat: a.repeat.Checked(), FlattenAtEnd: a.flatEnd.Checked(),
		MaxLossPct: a.maxLoss.Value(), RangeBreakPct: a.rangeBreak.Value(), FlattenOnStop: a.flatStop.Checked(), RememberKeys: a.remember.Checked()}
	saveSettings(s)
	if a.remember.Checked() && strings.TrimSpace(a.key.Text()) != "" {
		if err := saveKeys(strings.TrimSpace(a.key.Text()), strings.TrimSpace(a.secret.Text())); err != nil {
			a.logf("Could not store the API keys securely: %v", err)
		}
	} else if !a.remember.Checked() {
		deleteKeys()
	}
}

func (a *app) krakenFromFields() *nt.Kraken {
	return nt.NewKraken(strings.TrimSpace(a.key.Text()), strings.TrimSpace(a.secret.Text()))
}

// syncEnabled re-applies the enabled state that depends on other choices.
func (a *app) syncEnabled() {
	a.liveOK.SetEnabled(a.live())
	on := a.useWindow.Checked()
	a.wStart.SetEnabled(on)
	a.wEnd.SetEnabled(on)
	a.repeat.SetEnabled(on)
}

func (a *app) lockUI(on bool, what string) {
	for _, w := range a.inputs {
		w.SetEnabled(!on)
	}
	if !on {
		a.syncEnabled()
	}
	a.startBtn.SetEnabled(!on)
	if on {
		a.setStat("State", what)
	}
}

// ---- actions ---------------------------------------------------------------------------------

func (a *app) testConnection() {
	sym := strings.TrimSpace(a.pair.Text())
	k := a.krakenFromFields()
	if k.Key == "" || k.Secret == "" {
		a.msg("Test connection", "Enter the Kraken API key and secret first.", walk.MsgBoxIconInformation)
		return
	}
	a.lockUI(true, "testing connection...")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		var report []string
		err := func() error {
			if err := k.Load(ctx, sym); err != nil {
				return err
			}
			p := k.Pair()
			report = append(report, fmt.Sprintf("Market %s found (min order %g, price decimals %d).", sym, p.MinVol, p.PriceDec))
			q, err := k.Price(ctx)
			if err != nil {
				return err
			}
			report = append(report, fmt.Sprintf("Price now %.4f.", q.Last))
			b, qu, err := k.Balances(ctx)
			if err != nil {
				return fmt.Errorf("reading balances failed: %w (the key needs the 'Query Funds' permission)", err)
			}
			report = append(report, fmt.Sprintf("Balance: %.8f %s and %.2f %s.", b, p.Base, qu, p.Quote))
			vol := math.Max(p.MinVol, math.Max(p.MinNotional, 5)/(q.Last*0.5)*1.05)
			if err := k.ValidateOrder(ctx, q.Last*0.5, vol); err != nil {
				return fmt.Errorf("order validation failed: %w (the key needs 'Create & modify orders' and must NOT need withdrawal rights)", err)
			}
			report = append(report, "Order validation passed (nothing was placed).")
			return nil
		}()
		a.mw.Synchronize(func() {
			a.lockUI(false, "idle")
			a.setStat("State", "idle")
			text := strings.Join(report, "\n")
			if err != nil {
				a.logf("Connection test FAILED: %v", err)
				a.msg("Test connection", text+"\n\nFAILED: "+err.Error(), walk.MsgBoxIconError)
				return
			}
			a.logf("Connection test passed.")
			a.msg("Test connection", text+"\n\nEverything needed to trade works. REMINDER: create the API key WITHOUT withdrawal permission.", walk.MsgBoxIconInformation)
		})
	}()
}

func (a *app) suggest() {
	sym := strings.TrimSpace(a.pair.Text())
	a.lockUI(true, "fetching recent prices...")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		c, err := nt.NewKraken("", "").Candles(ctx, sym, 15)
		a.mw.Synchronize(func() {
			a.lockUI(false, "idle")
			a.setStat("State", "idle")
			if err != nil {
				a.msg("Suggest", "Could not fetch recent prices: "+err.Error(), walk.MsgBoxIconWarning)
				return
			}
			fee := a.feeSchedule()
			sp, rg := nt.Suggest(c, fee, a.minNet.Value())
			a.spacing.SetValue(sp)
			a.rng.SetValue(rg)
			a.refreshInfo()
			a.logf("Suggested from %d recent 15-minute bars of %s: spacing %.2f%%, range %.1f%%. Run a backtest before trusting it.", len(c), sym, sp, rg)
		})
	}()
}

func (a *app) backtest() {
	cfg, err := a.config()
	if err != nil {
		a.msg("Backtest", err.Error(), walk.MsgBoxIconWarning)
		return
	}
	sym := strings.TrimSpace(a.pair.Text())
	choice := a.dataBox.CurrentIndex()
	var csvPath string
	if choice == 4 {
		dlg := new(walk.FileDialog)
		dlg.Title, dlg.Filter = "Choose a price history CSV (time,open,high,low,close[,volume])", "CSV files (*.csv)|*.csv"
		if ok, _ := dlg.ShowOpen(a.mw); !ok {
			return
		}
		csvPath = dlg.FilePath
	}
	a.lockUI(true, "backtesting...")
	go func() {
		var (
			candles []nt.Candle
			label   string
			err     error
		)
		switch choice {
		case 0:
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			candles, err = nt.NewKraken("", "").Candles(ctx, sym, 15)
			cancel()
			label = fmt.Sprintf("REAL Kraken %s 15-minute prices (%d bars)", sym, len(candles))
		case 1:
			candles, label = nt.Synthetic("range", 700, 100, 15*time.Minute, 42), "SYNTHETIC ranging market (a best case, not real)"
		case 2:
			candles, label = nt.Synthetic("down", 700, 100, 15*time.Minute, 42), "SYNTHETIC falling market (a worst case, not real)"
		case 3:
			candles, label = nt.Synthetic("up", 700, 100, 15*time.Minute, 42), "SYNTHETIC rising market (not real)"
		case 4:
			f, e := os.Open(csvPath)
			if e != nil {
				err = e
				break
			}
			candles, err = nt.ParseCSV(f)
			f.Close()
			label = "CSV " + filepath.Base(csvPath)
		}
		pair := nt.PairInfo{Symbol: sym, PriceDec: 2, VolDec: 8, MinVol: 0.00005, MinNotional: 5}
		if choice == 0 && err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			k := nt.NewKraken("", "")
			if k.Load(ctx, sym) == nil {
				pair = k.Pair()
			}
			cancel()
		}
		var res nt.BacktestResult
		if err == nil {
			cfg.Window = nil // a backtest replays every bar
			res, err = nt.Backtest(candles, cfg, pair, nil)
		}
		a.mw.Synchronize(func() {
			a.lockUI(false, "idle")
			a.setStat("State", "idle")
			if err != nil {
				a.logf("Backtest failed: %v", err)
				a.msg("Backtest", err.Error(), walk.MsgBoxIconWarning)
				return
			}
			a.logf("BACKTEST on %s\r\n   %s", label, strings.ReplaceAll(res.String(), "\n", "\r\n   "))
			verdict := "The bot would have made money on this data."
			if res.Net <= 0 {
				verdict = "The bot would have LOST money on this data."
			}
			a.msg("Backtest result", fmt.Sprintf("%s\n\n%s\n\nFees paid: %.2f.\nPast results do not predict the future.", label, verdict+"\n"+res.String(), res.Fees), walk.MsgBoxIconInformation)
		})
	}()
}

func (a *app) start() {
	cfg, err := a.config()
	if err != nil {
		a.msg("Start", err.Error(), walk.MsgBoxIconWarning)
		return
	}
	sym := strings.TrimSpace(a.pair.Text())
	live := a.live()
	if live {
		if !a.liveOK.Checked() {
			a.msg("Real trading", "Tick 'I understand this uses real money and I can lose all of it' first.", walk.MsgBoxIconWarning)
			return
		}
		if strings.TrimSpace(a.key.Text()) == "" || strings.TrimSpace(a.secret.Text()) == "" {
			a.msg("Real trading", "Enter the Kraken API key and secret.", walk.MsgBoxIconWarning)
			return
		}
		win := "all day"
		if cfg.Window != nil {
			win = cfg.Window.String()
		}
		if walk.MsgBox(a.mw, "Start REAL trading?", fmt.Sprintf(
			"This will place REAL orders on Kraken.\n\nMarket: %s\nMoney at risk: up to %.2f (never more)\nGrid: %d buy levels every %.2f%% (about %+.2f%% per cycle after fees)\nWindow: %s\nStops if the loss reaches %.1f%% or the price falls %.1f%% below the grid.\n\nNo strategy can guarantee a profit. Continue?",
			sym, cfg.Capital, cfg.Levels(), cfg.SpacingPct, cfg.Fee.NetPerCyclePct(cfg.SpacingPct), win, cfg.Risk.MaxDrawdownPct, cfg.Risk.RangeBreakPct),
			walk.MsgBoxYesNo|walk.MsgBoxIconWarning) != walk.DlgCmdYes {
			return
		}
	}
	a.saveAll()
	k := a.krakenFromFields()
	a.setRunning(true)
	a.setStat("State", "preparing...")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	a.mu.Lock()
	a.cancel, a.done = cancel, done
	a.mu.Unlock()
	go func() {
		defer close(done)
		finish := func(msg string) {
			a.mw.Synchronize(func() {
				a.setRunning(false)
				if msg != "" {
					a.setStat("State", "stopped - "+msg)
				}
			})
		}
		pctx, pcancel := context.WithTimeout(ctx, 40*time.Second)
		err := k.Load(pctx, sym)
		pcancel()
		if err != nil {
			a.logf("Cannot start: %v", err)
			finish("could not load the market")
			return
		}
		pair := k.Pair()
		var ex nt.Exchange
		var tradeFile string
		if live {
			ex = k
			tradeFile = "trades-live.csv"
		} else {
			ex = &nt.PaperLive{Paper: nt.NewPaper(pair, cfg.Fee, cfg.Capital), Src: k}
			tradeFile = "trades-paper.csv"
		}
		eng := nt.NewEngine(ex, cfg, cfg.Capital)
		eng.Log = func(s string) { a.logf("%s", s) }
		if live {
			bctx, bc := context.WithTimeout(ctx, 30*time.Second)
			_, quote, err := k.Balances(bctx)
			bc()
			if err != nil {
				a.logf("Cannot start: reading the balance failed: %v", err)
				finish("balance check failed")
				return
			}
			if quote < cfg.Capital {
				a.logf("Cannot start: the account holds %.2f %s, less than the %.2f capital.", quote, pair.Quote, cfg.Capital)
				finish("not enough funds")
				return
			}
			if err := eng.Preflight(ctx); err != nil {
				if !a.ask("Existing orders", err.Error()+"\n\nCancel them now and continue?") {
					finish("existing orders")
					return
				}
				n, cerr := k.CancelAllOnPair(ctx)
				if cerr != nil {
					a.logf("Could not cancel the existing orders: %v", cerr)
					finish("could not cancel orders")
					return
				}
				a.logf("Cancelled %d existing order(s).", n)
			}
		}
		if d, err := dataDir(); err == nil {
			path := filepath.Join(d, tradeFile)
			_, statErr := os.Stat(path)
			if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
				defer f.Close()
				if statErr != nil {
					fmt.Fprintln(f, nt.TradesCSVHeader)
				}
				eng.OnFill = func(fl nt.Fill) { fmt.Fprintln(f, fl.CSVRow()) }
				a.logf("Every trade is also saved to %s (keep it for your tax records).", path)
			}
		}
		mode := "PAPER (simulated money, live prices)"
		if live {
			mode = "REAL MONEY on Kraken"
		}
		a.logf("Starting %s, %s, capital %.2f.", mode, sym, cfg.Capital)
		stopStat := make(chan struct{})
		go func() { // refresh the status panel
			t := time.NewTicker(2 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-stopStat:
					return
				case <-t.C:
					s := eng.Snapshot()
					a.mw.Synchronize(func() { a.showStatus(s, sym) })
				}
			}
		}()
		err = eng.Run(ctx)
		close(stopStat)
		s := eng.Snapshot()
		a.mw.Synchronize(func() { a.showStatus(s, sym) })
		a.logf("FINISHED. %s", eng.Ledger.Summary(s.Price))
		if err != nil {
			a.logf("Error: %v", err)
		}
		finish("")
	}()
}

func (a *app) stop() {
	a.mu.Lock()
	c := a.cancel
	a.mu.Unlock()
	if c != nil {
		a.logf("Stop requested: cancelling orders%s...", map[bool]string{true: " and selling inventory", false: ""}[a.flatStop.Checked()])
		c()
	}
}

func runGUI() error {
	runtime.LockOSThread()
	set := loadSettings()
	uiFont, _ = walk.NewFont("Segoe UI", 9, 0)
	uiBold, _ = walk.NewFont("Segoe UI", 9, walk.FontBold)
	mw, err := walk.NewMainWindow()
	if err != nil {
		return err
	}
	a := &app{mw: mw, stat: map[string]*walk.Label{}}
	mw.SetTitle("NightTrader - overnight grid trading (paper mode by default)")
	if uiFont != nil {
		mw.SetFont(uiFont)
	}
	mw.SetMinMaxSize(walk.Size{Width: 1100, Height: 760}, walk.Size{})
	mw.SetSize(walk.Size{Width: 1240, Height: 860})
	l := walk.NewVBoxLayout()
	l.SetMargins(walk.Margins{HNear: 12, VNear: 10, HFar: 12, VFar: 10})
	l.SetSpacing(8)
	mw.SetLayout(l)

	warn, _ := walk.NewLabel(mw)
	warn.SetTextColor(red)
	warn.SetText("Not financial advice. This bot can LOSE money, especially in a falling market, and fees reduce every trade. Nothing here can guarantee a profit. Start in PAPER mode and run a backtest first.")

	cols := box(mw, hbox(12))
	left := box(cols, vbox(8))
	right := box(cols, vbox(8))
	left.SetMinMaxSize(walk.Size{Width: 560}, walk.Size{Width: 600})

	// 1. account
	g1 := group(left, "1. Account")
	r := box(g1, hbox(10))
	mc := caption(r, "Mode")
	a.mode, _ = walk.NewComboBox(mc)
	a.mode.SetModel([]string{"Paper trading - simulated money, live prices (recommended)", "Kraken - REAL money"})
	a.mode.SetCurrentIndex(0)
	a.mode.SetMinMaxSize(walk.Size{Width: 400, Height: 24}, walk.Size{Width: 400})
	k0, s0 := "", ""
	if set.RememberKeys {
		k0, s0 = loadKeys()
	}
	r2 := box(g1, hbox(10))
	a.key = textField(r2, "Kraken API key (needs: query funds, create/modify & cancel orders. NO withdrawals)", 250, false, k0)
	a.secret = textField(r2, "API secret", 250, true, s0)
	r3 := box(g1, hbox(10))
	a.remember = check(r3, "Remember keys (encrypted for this Windows user)", set.RememberKeys)
	a.testBtn = button(r3, "Test connection", "Checks the key, balance and order rules without placing any order", 130)
	walk.NewHSpacer(r3)
	a.liveOK = check(g1, "I understand real mode uses real money and I can lose all of it", false)

	// 2. market & fees
	g2 := group(left, "2. Market, money and fees")
	r = box(g2, hbox(10))
	a.pair = textField(r, "Market (Kraken code, e.g. XBTUSD, ETHAUD)", 190, false, set.Pair)
	a.capital = numField(r, "Money to deploy (quote currency)", 190, 2, 1, 1e9, set.Capital)
	walk.NewHSpacer(r)
	r = box(g2, hbox(10))
	fc := caption(r, "Fee schedule (examples - check yours!)")
	a.feeBox, _ = walk.NewComboBox(fc)
	var names []string
	for _, f := range nt.ExampleFees {
		names = append(names, f.Name)
	}
	a.feeBox.SetModel(names)
	a.feeBox.SetMinMaxSize(walk.Size{Width: 250, Height: 24}, walk.Size{Width: 250})
	for i, n := range names {
		if n == set.FeeName {
			a.feeBox.SetCurrentIndex(i)
		}
	}
	a.maker = numField(r, "Maker fee %", 90, 3, 0, 5, set.MakerPct)
	a.taker = numField(r, "Taker fee %", 90, 3, 0, 5, set.TakerPct)
	walk.NewHSpacer(r)

	// 3. grid
	g3 := group(left, "3. Grid (buy dips, sell the bounce)")
	r = box(g3, hbox(10))
	a.spacing = numField(r, "Spacing % (buy -> sell gap)", 150, 2, 0.05, 50, set.SpacingPct)
	a.rng = numField(r, "Depth % below start", 130, 1, 0.1, 90, set.RangePct)
	a.minNet = numField(r, "Min profit/cycle %", 130, 2, 0, 10, set.MinNetPct)
	b := box(r, vbox(2))
	sp, _ := walk.NewLabel(b)
	sp.SetText(" ")
	a.suggestBtn = button(b, "Suggest from recent prices", "Fetches recent public prices and proposes a spacing and depth", 190)
	walk.NewHSpacer(r)
	a.info, _ = walk.NewLabel(g3)
	a.info.SetTextColor(muted)

	// 4. schedule & safety
	g4 := group(left, "4. Overnight schedule and safety")
	r = box(g4, hbox(10))
	a.useWindow = check(r, "Trade only between", set.UseWindow)
	a.wStart, _ = walk.NewLineEdit(r)
	a.wStart.SetText(set.WindowStart)
	a.wStart.SetMinMaxSize(walk.Size{Width: 60, Height: 24}, walk.Size{Width: 60})
	t2, _ := walk.NewLabel(r)
	t2.SetText("and")
	a.wEnd, _ = walk.NewLineEdit(r)
	a.wEnd.SetText(set.WindowEnd)
	a.wEnd.SetMinMaxSize(walk.Size{Width: 60, Height: 24}, walk.Size{Width: 60})
	a.repeat = check(r, "repeat every night", set.Repeat)
	walk.NewHSpacer(r)
	a.flatEnd = check(g4, "At the end of the window cancel orders and sell leftover coins (pays the taker fee)", set.FlattenAtEnd)
	a.flatStop = check(g4, "When a safety limit trips or I press Stop, sell the coins (otherwise they are kept)", set.FlattenOnStop)
	r = box(g4, hbox(10))
	a.maxLoss = numField(r, "Stop if loss reaches % of money", 200, 1, 0, 100, set.MaxLossPct)
	a.rangeBreak = numField(r, "Stop if price falls % below grid", 200, 1, 0, 100, set.RangeBreakPct)
	walk.NewHSpacer(r)
	hint, _ := walk.NewLabel(g4)
	hint.SetTextColor(muted)
	hint.SetText("Keep this PC on and online overnight. While trading, NightTrader asks Windows not to sleep. If it does stop, open orders stay on the exchange.")

	// run controls
	r = box(left, hbox(10))
	dc := caption(r, "Backtest data")
	a.dataBox, _ = walk.NewComboBox(dc)
	a.dataBox.SetModel([]string{"Recent REAL prices (Kraken, last ~7 days)", "Synthetic: ranging market (best case)", "Synthetic: falling market (worst case)", "Synthetic: rising market", "CSV file..."})
	a.dataBox.SetCurrentIndex(0)
	a.dataBox.SetMinMaxSize(walk.Size{Width: 270, Height: 24}, walk.Size{Width: 270})
	bb := box(r, vbox(2))
	sp2, _ := walk.NewLabel(bb)
	sp2.SetText(" ")
	a.backtestBtn = button(bb, "Backtest", "Replays the strategy on the chosen prices, charging every fee", 100)
	bs := box(r, vbox(2))
	sp3, _ := walk.NewLabel(bs)
	sp3.SetText(" ")
	a.startBtn = button(bs, "Start", "Start trading (paper or real, as selected)", 110)
	if uiBold != nil {
		a.startBtn.SetFont(uiBold)
	}
	bt := box(r, vbox(2))
	sp4, _ := walk.NewLabel(bt)
	sp4.SetText(" ")
	a.stopBtn = button(bt, "Stop", "Cancel the bot's orders now (and sell coins if ticked above)", 90)
	a.stopBtn.SetEnabled(false)
	walk.NewHSpacer(r)
	walk.NewVSpacer(left)

	// status + log
	gs := group(right, "Status")
	for _, k := range []string{"State", "Price", "Grid", "Position", "Orders", "Equity", "Net profit/loss", "Fees paid", "Trades", "Worst drawdown"} {
		row := box(gs, hbox(8))
		lk, _ := walk.NewLabel(row)
		lk.SetText(k)
		lk.SetTextColor(muted)
		lk.SetMinMaxSize(walk.Size{Width: 120}, walk.Size{Width: 120})
		lv, _ := walk.NewLabel(row)
		lv.SetText("-")
		a.stat[k] = lv
	}
	a.stat["State"].SetText("idle")
	a.logBox, _ = walk.NewTextEdit(right)
	a.logBox.SetReadOnly(true)
	a.logBox.SetMinMaxSize(walk.Size{Height: 200}, walk.Size{})
	a.logBox.AppendText("NightTrader ready. PAPER mode uses simulated money. Run a Backtest first, then paper trade for a few weeks before ever using real money.\r\n")

	a.inputs = []walk.Window{a.mode, a.key, a.secret, a.remember, a.liveOK, a.testBtn, a.pair, a.capital, a.feeBox, a.maker, a.taker, a.spacing, a.rng, a.minNet,
		a.suggestBtn, a.useWindow, a.wStart, a.wEnd, a.repeat, a.flatEnd, a.flatStop, a.maxLoss, a.rangeBreak, a.dataBox, a.backtestBtn}

	// wiring
	a.feeBox.CurrentIndexChanged().Attach(func() {
		if i := a.feeBox.CurrentIndex(); i >= 0 && i < len(nt.ExampleFees) {
			a.maker.SetValue(nt.ExampleFees[i].MakerPct)
			a.taker.SetValue(nt.ExampleFees[i].TakerPct)
		}
		a.refreshInfo()
	})
	for _, n := range []*walk.NumberEdit{a.capital, a.maker, a.taker, a.spacing, a.rng, a.minNet} {
		n.ValueChanged().Attach(a.refreshInfo)
	}
	a.useWindow.CheckedChanged().Attach(func() {
		a.wStart.SetEnabled(a.useWindow.Checked())
		a.wEnd.SetEnabled(a.useWindow.Checked())
		a.repeat.SetEnabled(a.useWindow.Checked())
	})
	a.mode.CurrentIndexChanged().Attach(func() {
		a.liveOK.SetEnabled(a.live())
		if !a.live() {
			a.liveOK.SetChecked(false)
		}
		a.testBtn.SetEnabled(true)
	})
	a.liveOK.SetEnabled(false)
	a.testBtn.Clicked().Attach(a.testConnection)
	a.suggestBtn.Clicked().Attach(a.suggest)
	a.backtestBtn.Clicked().Attach(a.backtest)
	a.startBtn.Clicked().Attach(a.start)
	a.stopBtn.Clicked().Attach(a.stop)
	mw.Closing().Attach(func(cancel *bool, _ walk.CloseReason) {
		a.mu.Lock()
		run, c, d := a.running, a.cancel, a.done
		a.mu.Unlock()
		if run {
			if walk.MsgBox(mw, "Trading is running", "Stop trading and cancel the bot's open orders before closing?", walk.MsgBoxYesNo|walk.MsgBoxIconQuestion) != walk.DlgCmdYes {
				*cancel = true
				return
			}
			c()
			select {
			case <-d:
			case <-time.After(25 * time.Second):
			}
		}
		a.saveAll()
	})
	a.refreshInfo()
	preventSleep(false)
	mw.Show()
	mw.Run()
	return nil
}
