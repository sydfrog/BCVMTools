package nt

import (
	"context"
	"time"
)

// PaperLive trades on the paper exchange (no real money) but with REAL market prices from Kraken's
// public ticker, so a paper run shows how the bot would really have behaved overnight.
type PaperLive struct {
	*Paper
	Src *Kraken
}

func (p *PaperLive) Name() string { return "Paper trading on live " + p.Src.Name() + " prices" }

func (p *PaperLive) Price(ctx context.Context) (Quote, error) {
	q, err := p.Src.Price(ctx)
	if err != nil {
		return Quote{}, err
	}
	p.Paper.SetQuote(q, time.Now())
	return q, nil
}
