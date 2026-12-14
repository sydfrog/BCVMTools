# NightTrader

An overnight **grid trading bot** for Kraken spot markets, with a Windows GUI, a **paper mode** (simulated
money on live prices), a **backtester**, and fee accounting on every buy and sell.

> **Read this first.** No bot can make you money "every night". Grid trading earns small amounts when the
> price bounces around inside a range, and **loses** when the market trends down. Fees (often 0.1-0.4% *per
> trade*) swallow most small edges. Most retail trading bots lose money over time. Only use money you can
> afford to lose entirely, run paper mode for weeks first, and treat everything here as unproven. This is not
> financial advice.

## How it works

1. At the start of the night it takes the current price and places **limit buy orders** at fixed steps below
   it (the *grid*). It starts with cash only: it never buys at market.
2. When a buy fills, it places a **limit sell one step higher**. When that sells, it buys again one step
   lower. Each completed buy->sell cycle earns the spacing minus both fees.
3. All entries and exits are **post-only maker orders** (the cheaper fee tier). Only an emergency or an
   end-of-night "sell leftovers" uses a market order and pays the taker fee.
4. Hard limits protect you: a **loss limit** (% of your money), a **range-break stop** (price falls below
   the grid), a **jump guard** (bad data / flash crash), an **API-error stop**, and a **Stop** button that
   cancels everything. It never commits more than the capital you set.

### The fee maths (why spacing matters)

A cycle buys at `p` and sells at `p x (1 + spacing)`. Profit is `spacing - 2 x maker fee`. So with a 0.25%
maker fee the grid must be wider than 0.50% just to break even, and NightTrader refuses any spacing below
`2 x maker + minimum profit` (default 0.20%). On cheaper venues the same trade earns more, which is why the
app lets you compare fee schedules (`NightTrader -fees`). **The built-in fee numbers are only examples of
typical entry-level rates: exchanges change them and discount by volume. Edit them to your real fees.**

## Quick start (Windows)

1. Run `NightTrader.exe`. It opens in **Paper** mode: no money, but live Kraken prices.
2. Pick the market (Kraken code such as `XBTUSD`, `ETHAUD`), the money to deploy and your fee schedule.
3. Press **Suggest from recent prices**, then **Backtest** on real recent prices *and* on the synthetic
   "falling market". If it loses in the falling market (it will), that is the risk you are accepting.
4. Set the overnight window (default 22:00-06:00 local time) and the safety limits.
5. Press **Start** and leave your PC on and online. Check the log and `trades-paper.csv` in the morning.
6. Only after weeks of sensible paper results should you consider real mode:
   * Create a Kraken **API key with only**: *Query funds*, *Create & modify orders*, *Cancel orders*.
     **Never enable withdrawals.** Restrict it to your IP address if Kraken offers that.
   * Enter the key, press **Test connection** (it validates an order without placing it), choose
     *Kraken - REAL money*, tick the acknowledgement and press **Start** (you will be asked to confirm).

Keys are stored only if you tick *Remember keys*, encrypted with Windows DPAPI so only your Windows login on
this PC can read them (`%AppData%\NightTrader\keys.dat`). Real-money mode is never remembered between runs.

## Command line

```
NightTrader.exe -fees -spacing 1.0                       # compare venues and break-even spacing
NightTrader.exe -backtest -data synthetic:range          # also synthetic:down | up | random
NightTrader.exe -backtest -data kraken:XBTUSD:15         # real recent prices (needs internet)
NightTrader.exe -backtest -data csv:prices.csv -capital 500 -maker 0.1 -taker 0.1
```

## Honest limitations

* **Not tested against the live exchange.** The Kraken client matches Kraken's documented request signing
  (verified against their published example) and is tested against a mock server, but it has never traded
  real money. Paper mode and *Test connection* exist so you can find problems without risk.
* **One market, one strategy** (grid). No shorting, no leverage, no cross-exchange arbitrage.
* **Paper and backtests are optimistic**: no queue position, no outages, instant order handling. Synthetic
  data is only for illustration; the "ranging market" is a best case.
* **If the PC sleeps or loses internet, the bot stops** but its open orders stay on the exchange. NightTrader
  asks Windows not to sleep while trading; it cannot protect against a power cut or a lost connection.
* **Tax and records.** Every sell is a disposal that may be taxable (for example capital gains tax in many
  countries). All fills are written to `trades-paper.csv` / `trades-live.csv` with fees; keep them and ask an
  accountant. Check your exchange's terms and your local rules for automated trading.

## Code map

`internal/nt` is the engine (grid, ledger, paper exchange, backtester, Kraken client; fully unit tested,
including a randomised check that the ledger matches the exchange to the cent). `cmd/nighttrader` is the GUI
and command line.
