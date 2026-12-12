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
	requiresAck bool   // assessment raised warnings the user must acknowledge
	tx          []byte // unsigned transaction built at quote time (nil on the legacy path)
	alertID     *int64 // the alert the user is acting on, if any
	consumed    bool   // the legacy /sell/transaction path built from it already
}

// builtTx is an unsigned transaction EXIT built for a quote. The legacy
// relay path only accepts a signed transaction whose message is
// byte-identical to this.
type builtTx struct {
	wallet    string
	quote     jupiter.Quote
	tx        []byte
	expiresAt time.Time
}

// quoteCache keeps Jupiter quotes (and the transactions built from them)
// server-side so the app refers to them by ID and cannot substitute a route.
// A quote is signable until expiresAt; it stays readable for submitGrace
// longer so /sell/submit can still attribute a signature the wallet sent
// after the user lingered in the wallet.
type quoteCache struct {
	mu          sync.Mutex
	ttl         time.Duration
	buildTTL    time.Duration
	submitGrace time.Duration
	now         func() time.Time
	quotes      map[string]cachedQuote
	built       map[string]builtTx
}

func newQuoteCache(ttl time.Duration, now func() time.Time) *quoteCache {
	return &quoteCache{
		ttl: ttl, buildTTL: 2 * time.Minute, submitGrace: 10 * time.Minute, now: now,
		quotes: map[string]cachedQuote{}, built: map[string]builtTx{},
	}
}

func (c *quoteCache) gc(now time.Time) {
	for k, v := range c.quotes {
		if now.After(v.expiresAt.Add(c.submitGrace)) {
			delete(c.quotes, k)
		}
	}
	for k, v := range c.built {
		if now.After(v.expiresAt) {
			delete(c.built, k)
		}
	}
}

func (c *quoteCache) put(q cachedQuote) (id string, expiresAt time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.gc(now)
	id = newID(16)
	q.expiresAt = now.Add(c.ttl)
	c.quotes[id] = q
	return id, q.expiresAt
}

// needsAck reports whether a live quote requires acknowledgement (without consuming it).
func (c *quoteCache) needsAck(id, wallet string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	q, ok := c.quotes[id]
	return ok && q.wallet == wallet && q.requiresAck && !q.consumed
}

// take marks the quote used by the legacy build path; a quote builds at most
// one transaction there. Expired or foreign quotes are refused.
func (c *quoteCache) take(id, wallet string) (cachedQuote, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	q, ok := c.quotes[id]
	if !ok || q.wallet != wallet || q.consumed {
		return cachedQuote{}, false // a wrong wallet does not consume the quote
	}
	q.consumed = true
	c.quotes[id] = q
	if c.now().After(q.expiresAt) {
		return cachedQuote{}, false
	}
	return q, true
}

// lookup returns a quote issued to wallet, including one past its signing
// window but within the submit grace. It does not consume it.
func (c *quoteCache) lookup(id, wallet string) (cachedQuote, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	q, ok := c.quotes[id]
	if !ok || q.wallet != wallet || c.now().After(q.expiresAt.Add(c.submitGrace)) {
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
