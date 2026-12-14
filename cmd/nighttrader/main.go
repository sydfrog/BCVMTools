// NightTrader: a fee-aware overnight grid trading bot with a paper mode, a backtester and a Windows
// GUI. It cannot guarantee a profit: read README.md in this folder before using real money.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/sydfrog/bcvmtools/internal/nt"
)

func main() {
	var (
		gui      = flag.Bool("gui", false, "open the graphical interface (default on Windows when no arguments are given)")
		backtest = flag.Bool("backtest", false, "replay the strategy on historical or synthetic prices, with all fees")
		fees     = flag.Bool("fees", false, "print the fee comparison and break-even spacing for each venue")
		data     = flag.String("data", "synthetic:range", "backtest data: synthetic:range|up|down|random, csv:FILE, or kraken:PAIR[:MINUTES]")
		capital  = flag.Float64("capital", 1000, "money to deploy, in the quote currency")
		feeName  = flag.String("fee", "Kraken Pro (entry tier)", "fee schedule name (see -fees), or use -maker/-taker")
		maker    = flag.Float64("maker", -1, "maker fee in percent (overrides -fee)")
		taker    = flag.Float64("taker", -1, "taker fee in percent (overrides -fee)")
		spacing  = flag.Float64("spacing", 0, "grid spacing in percent (0 = suggest)")
		rng      = flag.Float64("range", 0, "grid depth below the start price in percent (0 = suggest)")
		drawdown = flag.Float64("maxloss", 5, "stop after losing this percent of the capital")
		pair     = flag.String("pair", "XBTUSD", "market for kraken: data")
	)
	attachConsole()
	flag.Parse()
	if *gui || (len(os.Args) == 1 && runtime.GOOS == "windows") {
		if err := runGUI(); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}
	fee := pickFee(*feeName, *maker, *taker)
	switch {
	case *fees:
		printFees(*spacing)
	case *backtest:
		if err := runBacktest(*data, *pair, fee, *capital, *spacing, *rng, *drawdown); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
	default:
		flag.Usage()
		fmt.Fprintln(os.Stderr, "\nLive and paper trading are in the Windows GUI. From here you can run -backtest and -fees.")
		os.Exit(2)
	}
}

func pickFee(name string, maker, taker float64) nt.FeeSchedule {
	f := nt.ExampleFees[0]
	for _, e := range nt.ExampleFees {
		if strings.EqualFold(e.Name, name) {
			f = e
		}
	}
	if maker >= 0 {
		f.Name, f.MakerPct = "Custom", maker
	}
	if taker >= 0 {
		f.Name, f.TakerPct = "Custom", taker
	}
	return f
}

func printFees(spacing float64) {
	if spacing <= 0 {
		spacing = 1.0
	}
	fmt.Println("Example entry-level spot fees (check your own account's current schedule!)")
	fmt.Printf("%-34s %8s %8s  %-22s %s\n", "venue", "maker %", "taker %", "break-even spacing %", fmt.Sprintf("net per cycle at %.2f%%", spacing))
	for _, f := range nt.ExampleFees {
		fmt.Printf("%-34s %8.3f %8.3f  %-22.3f %+.3f%%\n", f.Name, f.MakerPct, f.TakerPct, f.MinSpacingPct(0.20), f.NetPerCyclePct(spacing))
	}
}

var cliPair = nt.PairInfo{Symbol: "XBTUSD", Base: "XBT", Quote: "USD", PriceDec: 2, VolDec: 8, MinVol: 0.00005, MinNotional: 5}

func runBacktest(spec, pair string, fee nt.FeeSchedule, capital, spacing, rng, maxLoss float64) error {
	candles, label, err := loadCandles(spec, pair)
	if err != nil {
		return err
	}
	if spacing <= 0 || rng <= 0 {
		s, r := nt.Suggest(candles, fee, 0.20)
		if spacing <= 0 {
			spacing = s
		}
		if rng <= 0 {
			rng = r
		}
	}
	cfg := nt.DefaultConfig(fee, capital)
	cfg.SpacingPct, cfg.RangePct = spacing, rng
	cfg.Risk.MaxDrawdownPct = maxLoss
	fmt.Printf("Backtest on %s with %s\nspacing %.2f%%, range %.1f%% (%d levels), capital %.2f, stop at -%.1f%%\n",
		label, fee, spacing, rng, cfg.Levels(), capital, maxLoss)
	res, err := nt.Backtest(candles, cfg, cliPair, nil)
	if err != nil {
		return err
	}
	fmt.Println(res)
	fmt.Println("Past or synthetic results do not predict future profit.")
	return nil
}

func loadCandles(spec, pair string) ([]nt.Candle, string, error) {
	kind, arg, _ := strings.Cut(spec, ":")
	switch kind {
	case "synthetic":
		if arg == "" {
			arg = "range"
		}
		return nt.Synthetic(arg, 700, 100, 15*time.Minute, 42), "SYNTHETIC " + arg + " market (not real prices)", nil
	case "csv":
		f, err := os.Open(arg)
		if err != nil {
			return nil, "", err
		}
		defer f.Close()
		c, err := nt.ParseCSV(f)
		return c, "CSV " + arg, err
	case "kraken":
		p, mins, _ := strings.Cut(arg, ":")
		if p == "" {
			p = pair
		}
		iv := 15
		fmt.Sscanf(mins, "%d", &iv)
		k := nt.NewKraken("", "")
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		c, err := k.Candles(ctx, p, iv)
		return c, fmt.Sprintf("Kraken %s %dm candles (%d bars)", p, iv, len(c)), err
	}
	return nil, "", fmt.Errorf("unknown data source %q", spec)
}
