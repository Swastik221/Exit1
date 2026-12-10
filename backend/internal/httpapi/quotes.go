package httpapi

import (
	"sync"
	"time"

	"github.com/Swastik221/Exit/backend/internal/jupiter"
)

type cachedQuote struct {
	wallet    string
	quote     jupiter.Quote
	expiresAt time.Time
}

// quoteCache keeps Jupiter quotes server-side for a short TTL so the app
// refers to them by ID and cannot submit a modified route to /swap.
type quoteCache struct {
	mu    sync.Mutex
	ttl   time.Duration
	now   func() time.Time
	items map[string]cachedQuote
}

func newQuoteCache(ttl time.Duration, now func() time.Time) *quoteCache {
	return &quoteCache{ttl: ttl, now: now, items: map[string]cachedQuote{}}
}

func (c *quoteCache) put(wallet string, q jupiter.Quote) (id string, expiresAt time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for k, v := range c.items { // opportunistic cleanup; the map stays small
		if now.After(v.expiresAt) {
			delete(c.items, k)
		}
	}
	id = newID(16)
	expiresAt = now.Add(c.ttl)
	c.items[id] = cachedQuote{wallet: wallet, quote: q, expiresAt: expiresAt}
	return id, expiresAt
}

// take returns and removes the quote; a quote can build at most one transaction.
func (c *quoteCache) take(id string) (cachedQuote, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	q, ok := c.items[id]
	delete(c.items, id)
	if !ok || c.now().After(q.expiresAt) {
		return cachedQuote{}, false
	}
	return q, true
}
