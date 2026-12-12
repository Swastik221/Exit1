package httpapi

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Swastik221/Exit/backend/internal/coingecko"
)

// slowMarket answers after release is closed and counts the calls it gets.
type slowMarket struct {
	infoCalls atomic.Int32
	release   chan struct{}
}

func (m *slowMarket) TokenInfo(ctx context.Context, mint string) (coingecko.TokenInfo, error) {
	m.infoCalls.Add(1)
	select {
	case <-m.release:
		return coingecko.TokenInfo{Symbol: "SLOW"}, nil
	case <-ctx.Done():
		return coingecko.TokenInfo{}, ctx.Err()
	}
}

func (m *slowMarket) TokenPools(context.Context, string) ([]coingecko.Pool, error) {
	return []coingecko.Pool{}, nil
}

// A slow first look must be fetched once, however many requests ask for it,
// and must keep filling the cache after the requests stop waiting.
func TestVerdictCacheSharesOneFetchAndFillsAfterCallersGiveUp(t *testing.T) {
	md := &slowMarket{release: make(chan struct{})}
	c := &verdictCache{ttl: time.Minute, m: map[string]verdictEntry{}}
	now := time.Now()

	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			if _, _, err := c.get(ctx, md, "mint", now); err == nil {
				t.Error("callers should give up before the slow fetch finishes")
			}
		}()
	}
	wg.Wait()
	if n := md.infoCalls.Load(); n != 1 {
		t.Fatalf("concurrent callers started %d fetches, want 1", n)
	}

	close(md.release) // the shared fetch completes after everyone stopped waiting
	deadline := time.Now().Add(2 * time.Second)
	for {
		info, _, err := c.get(context.Background(), md, "mint", now)
		if err == nil && info.Symbol == "SLOW" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("cache was not filled by the background fetch (err=%v)", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if n := md.infoCalls.Load(); n != 1 {
		t.Fatalf("a cached verdict was fetched again: %d calls", n)
	}
}
