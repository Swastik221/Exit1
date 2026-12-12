// Package market turns raw CoinGecko pool data into per-token pool
// observations: it resolves which side of each pool is the watched token,
// rejects contradictory or incomplete data with an explicit reason, and
// computes the constant-product liquidity invariant used to separate
// price moves from liquidity removal.
package market

import (
	"context"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/Swastik221/Exit/backend/internal/coingecko"
)

// Observation is one pool's state for one token at one time.
type Observation struct {
	Mint        string
	PoolAddress string
	DEX         string
	BaseMint    string
	QuoteMint   string
	TokenIsBase bool

	TokenPriceUSD   float64 // watched token
	CounterPriceUSD float64 // the other asset in the pool (SOL, USDC, ...)
	ReserveUSD      float64 // total pool value

	// Estimated under a value-balanced (50/50) pool assumption.
	TokenReserve   float64 // units of the watched token
	CounterReserve float64 // units of the counter asset

	// LiquidityUnits = ReserveUSD / (2·√(p_token·p_counter)) = √(x·y) for a
	// constant-product pool. Swaps move price but not this value (up to fees);
	// only liquidity added/removed changes it.
	LiquidityUnits float64

	FeeBps       int
	VolumeUSD24h float64 // NaN if unknown
	Buys1h       int     // trades BUYING the watched token
	Sells1h      int     // trades SELLING the watched token
	Buys5m       int
	Sells5m      int
	TxnsKnown    bool
	ObservedAt   time.Time
	Source       string
}

// Excluded is a pool left out of aggregates, with the reason.
type Excluded struct {
	PoolAddress string `json:"poolAddress"`
	Reason      string `json:"reason"`
}

const (
	ReasonDuplicate     = "duplicate_pool"
	ReasonTokenMissing  = "token_not_in_pool"
	ReasonMissingData   = "missing_reserve_or_price"
	ReasonInvalidData   = "invalid_reserve_or_price"
	ReasonPriceOutlier  = "price_outlier"
	minReserveForMedian = 1_000.0 // USD; dust pools do not vote on the reference price
	outlierTolerance    = 0.5     // ±50% from the liquidity-weighted median price
)

// Normalize converts raw pools for mint into observations. It never turns
// missing data into zero liquidity: such pools are excluded with a reason.
// A pool that explicitly reports a zero reserve with valid prices IS kept -
// that is a real observation of a drained pool.
func Normalize(mint string, pools []coingecko.Pool, observedAt time.Time, source string) ([]Observation, []Excluded) {
	var included []Observation
	excluded := []Excluded{}
	seen := map[string]bool{}

	for _, p := range pools {
		if seen[p.Address] {
			excluded = append(excluded, Excluded{p.Address, ReasonDuplicate})
			continue
		}
		seen[p.Address] = true

		var o Observation
		switch mint {
		case p.BaseMint:
			o.TokenIsBase, o.TokenPriceUSD, o.CounterPriceUSD = true, p.BasePriceUSD, p.QuotePriceUSD
		case p.QuoteMint:
			o.TokenPriceUSD, o.CounterPriceUSD = p.QuotePriceUSD, p.BasePriceUSD
		default:
			excluded = append(excluded, Excluded{p.Address, ReasonTokenMissing})
			continue
		}
		if math.IsNaN(p.ReserveUSD) || math.IsNaN(o.TokenPriceUSD) || math.IsNaN(o.CounterPriceUSD) {
			excluded = append(excluded, Excluded{p.Address, ReasonMissingData})
			continue
		}
		if p.ReserveUSD < 0 || math.IsInf(p.ReserveUSD, 0) || o.TokenPriceUSD <= 0 || o.CounterPriceUSD <= 0 {
			excluded = append(excluded, Excluded{p.Address, ReasonInvalidData})
			continue
		}

		o.Mint, o.PoolAddress, o.DEX, o.BaseMint, o.QuoteMint = mint, p.Address, p.DEX, p.BaseMint, p.QuoteMint
		o.ReserveUSD = p.ReserveUSD
		o.TokenReserve = p.ReserveUSD / (2 * o.TokenPriceUSD)
		o.CounterReserve = p.ReserveUSD / (2 * o.CounterPriceUSD)
		o.LiquidityUnits = p.ReserveUSD / (2 * math.Sqrt(o.TokenPriceUSD*o.CounterPriceUSD))
		o.FeeBps = p.FeeBps
		o.VolumeUSD24h = p.VolumeUSD24h
		if h1, ok := p.Txns["h1"]; ok {
			o.TxnsKnown = true
			o.Buys1h, o.Sells1h = h1.Buys, h1.Sells
			m5 := p.Txns["m5"]
			o.Buys5m, o.Sells5m = m5.Buys, m5.Sells
			if !o.TokenIsBase { // counts are for the base token: buying base = selling our quote token
				o.Buys1h, o.Sells1h = o.Sells1h, o.Buys1h
				o.Buys5m, o.Sells5m = o.Sells5m, o.Buys5m
			}
		}
		o.ObservedAt, o.Source = observedAt.UTC(), source
		included = append(included, o)
	}

	// Contradictory prices: drop pools far from the liquidity-weighted median.
	if ref, ok := referencePrice(included); ok {
		kept := included[:0]
		for _, o := range included {
			if dev := math.Abs(o.TokenPriceUSD/ref - 1); dev > outlierTolerance {
				excluded = append(excluded, Excluded{o.PoolAddress, ReasonPriceOutlier})
				continue
			}
			kept = append(kept, o)
		}
		included = kept
	}
	return included, excluded
}

// referencePrice is the reserve-weighted median token price over non-dust
// pools. It needs at least two voters, otherwise there is nothing to compare.
func referencePrice(obs []Observation) (float64, bool) {
	type vote struct{ price, weight float64 }
	var votes []vote
	var total float64
	for _, o := range obs {
		if o.ReserveUSD >= minReserveForMedian {
			votes = append(votes, vote{o.TokenPriceUSD, o.ReserveUSD})
			total += o.ReserveUSD
		}
	}
	if len(votes) < 2 {
		return 0, false
	}
	sort.Slice(votes, func(i, j int) bool { return votes[i].price < votes[j].price })
	var acc float64
	for _, v := range votes {
		acc += v.weight
		if acc >= total/2 {
			return v.price, true
		}
	}
	return votes[len(votes)-1].price, true
}

// ---- ingestion with cache and request coalescing -------------------------------

// PoolSource is the external API (coingecko.Client or a fake).
type PoolSource interface {
	TokenPools(ctx context.Context, mint string) ([]coingecko.Pool, error)
	Mode() coingecko.Mode
}

// Fetch is the normalized result of one fetch.
type Fetch struct {
	Mint         string
	Observations []Observation
	Excluded     []Excluded
	FetchedAt    time.Time
	Source       string
	PoolsSeen    int
}

// Ingestor fetches and normalizes pool data, caching results for TTL and
// coalescing concurrent requests for the same mint into one API call.
type Ingestor struct {
	src PoolSource
	ttl time.Duration
	now func() time.Time

	mu       sync.Mutex
	cache    map[string]Fetch
	inflight map[string]*call
}

type call struct {
	done chan struct{}
	res  Fetch
	err  error
}

func NewIngestor(src PoolSource, ttl time.Duration, now func() time.Time) *Ingestor {
	if now == nil {
		now = time.Now
	}
	return &Ingestor{src: src, ttl: ttl, now: now, cache: map[string]Fetch{}, inflight: map[string]*call{}}
}

func (in *Ingestor) Source() string { return string(in.src.Mode()) }

func (in *Ingestor) Fetch(ctx context.Context, mint string) (Fetch, error) {
	in.mu.Lock()
	if f, ok := in.cache[mint]; ok && in.now().Sub(f.FetchedAt) < in.ttl {
		in.mu.Unlock()
		return f, nil
	}
	if c, ok := in.inflight[mint]; ok {
		in.mu.Unlock()
		select {
		case <-c.done:
			return c.res, c.err
		case <-ctx.Done():
			return Fetch{}, ctx.Err()
		}
	}
	c := &call{done: make(chan struct{})}
	in.inflight[mint] = c
	in.mu.Unlock()

	pools, err := in.src.TokenPools(ctx, mint)
	if err == nil {
		now := in.now()
		obs, excl := Normalize(mint, pools, now, string(in.src.Mode()))
		c.res = Fetch{Mint: mint, Observations: obs, Excluded: excl, FetchedAt: now, Source: string(in.src.Mode()), PoolsSeen: len(pools)}
	}
	c.err = err

	in.mu.Lock()
	delete(in.inflight, mint)
	if err == nil {
		in.cache[mint] = c.res
	}
	in.mu.Unlock()
	close(c.done)
	return c.res, c.err
}
