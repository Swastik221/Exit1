package httpapi

import (
	"sync"
	"time"

	"github.com/Swastik221/Exit/backend/internal/jupiter"
)

type cachedQuote struct {
	wallet      string
	quote       jupiter.Quote
	expiresAt   time.Time
	requiresAck bool // assessment raised warnings the user must acknowledge
}

// builtTx is an unsigned transaction EXIT built for a quote. /sell/submit only
// accepts a signed transaction whose message is byte-identical to this.
type builtTx struct {
	wallet    string
	quote     jupiter.Quote
	tx        []byte
	expiresAt time.Time
}

// quoteCache keeps Jupiter quotes and built transactions server-side for a
// short TTL so the app refers to them by ID and cannot substitute a route.
type quoteCache struct {
	mu       sync.Mutex
	ttl      time.Duration
	buildTTL time.Duration
	now      func() time.Time
	quotes   map[string]cachedQuote
	built    map[string]builtTx
}

func newQuoteCache(ttl time.Duration, now func() time.Time) *quoteCache {
	return &quoteCache{
		ttl: ttl, buildTTL: 2 * time.Minute, now: now,
		quotes: map[string]cachedQuote{}, built: map[string]builtTx{},
	}
}

func (c *quoteCache) gc(now time.Time) {
	for k, v := range c.quotes {
		if now.After(v.expiresAt) {
			delete(c.quotes, k)
		}
	}
	for k, v := range c.built {
		if now.After(v.expiresAt) {
			delete(c.built, k)
		}
	}
}

func (c *quoteCache) put(wallet string, q jupiter.Quote, requiresAck bool) (id string, expiresAt time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.gc(now)
	id = newID(16)
	expiresAt = now.Add(c.ttl)
	c.quotes[id] = cachedQuote{wallet: wallet, quote: q, expiresAt: expiresAt, requiresAck: requiresAck}
	return id, expiresAt
}

// needsAck reports whether a live quote requires acknowledgement (without consuming it).
func (c *quoteCache) needsAck(id, wallet string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	q, ok := c.quotes[id]
	return ok && q.wallet == wallet && q.requiresAck
}

// take returns and removes the quote; a quote can build at most one transaction.
func (c *quoteCache) take(id, wallet string) (cachedQuote, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	q, ok := c.quotes[id]
	if !ok || q.wallet != wallet {
		return cachedQuote{}, false // a wrong wallet does not consume the quote
	}
	delete(c.quotes, id)
	if c.now().After(q.expiresAt) {
		return cachedQuote{}, false
	}
	return q, true
}

func (c *quoteCache) putBuilt(id string, b builtTx) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b.expiresAt = c.now().Add(c.buildTTL)
	c.built[id] = b
}

// takeBuilt returns and removes the built transaction; each can be submitted once.
func (c *quoteCache) takeBuilt(id, wallet string) (builtTx, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, ok := c.built[id]
	if !ok || b.wallet != wallet {
		return builtTx{}, false
	}
	delete(c.built, id)
	if c.now().After(b.expiresAt) {
		return builtTx{}, false
	}
	return b, true
}
