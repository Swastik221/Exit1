package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The hot liquidity-engine queries must use indexes, not table scans.
func TestLiquidityQueriesUseIndexes(t *testing.T) {
	s := open(t)
	plans := map[string]string{
		"history":  `SELECT pool_address FROM pool_snapshots WHERE mint = 'm' AND taken_at >= 0 ORDER BY taken_at, id`,
		"baseline": `SELECT SUM(reserve_usd) FROM pool_snapshots WHERE mint = 'm' AND taken_at >= 0 AND taken_at < 1 AND liq_change_5m_pct IS NOT NULL GROUP BY bucket`,
		"prune":    `DELETE FROM pool_snapshots WHERE taken_at < 0`,
	}
	for name, q := range plans {
		rows, err := s.db.Query("EXPLAIN QUERY PLAN " + q)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			rows.Scan(&id, &parent, &notused, &detail)
			plan = append(plan, detail)
		}
		rows.Close()
		joined := strings.Join(plan, " | ")
		if !strings.Contains(joined, "USING INDEX") || strings.Contains(joined, "SCAN pool_snapshots") && !strings.Contains(joined, "USING INDEX") {
			t.Errorf("%s does not use an index: %s", name, joined)
		}
	}
}

// Opt-in load test: EXIT_PERF=1 go test -run Perf -v ./internal/store
// 50 tokens × 20 pools × 24h of 60s polls = 1.44M rows.
func TestPerfSnapshotQueriesAtScale(t *testing.T) {
	if os.Getenv("EXIT_PERF") != "1" {
		t.Skip("set EXIT_PERF=1 to run the load test")
	}
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "perf.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const tokens, pools, polls = 50, 20, 1440
	end := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	start := time.Now()
	for tok := 0; tok < tokens; tok++ {
		var batch []PoolSnapshot
		for poll := 0; poll < polls; poll++ {
			at := end.Add(-time.Duration(polls-poll) * time.Minute)
			for p := 0; p < pools; p++ {
				ch := 0.1
				batch = append(batch, PoolSnapshot{Mint: fmt.Sprintf("MINT%02d", tok), PoolAddress: fmt.Sprintf("POOL%02d", p),
					TakenAt: at, TokenPriceUSD: 1, CounterPriceUSD: 60, ReserveUSD: 10_000, TokenReserve: 5_000,
					CounterReserve: 83, LiquidityUnits: 645, FeeBps: 25, VolumeUSD24h: 1, TxnsKnown: true,
					LiqChange5m: &ch, Source: "perf"})
			}
		}
		if _, err := s.InsertPoolSnapshots(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("inserted %d rows in %v", tokens*pools*polls, time.Since(start).Round(time.Millisecond))

	timeIt := func(name string, f func() int) {
		t0 := time.Now()
		n := f()
		t.Logf("%-28s %6d rows  %v", name, n, time.Since(t0).Round(time.Microsecond))
	}
	timeIt("PoolHistory (75 min)", func() int {
		h, _ := s.PoolHistory(ctx, "MINT25", end.Add(-75*time.Minute))
		return len(h)
	})
	timeIt("Withdrawal5mBaseline (24h)", func() int {
		b, _ := s.Withdrawal5mBaseline(ctx, "MINT25", end.Add(-24*time.Hour), end)
		return len(b)
	})
	var pageCount, pageSize int64
	s.db.QueryRow("PRAGMA page_count").Scan(&pageCount)
	s.db.QueryRow("PRAGMA page_size").Scan(&pageSize)
	t.Logf("database size: %.1f MB (%.0f bytes/row)", float64(pageCount*pageSize)/1e6, float64(pageCount*pageSize)/float64(tokens*pools*polls))
	// Worst single write lock during pruning: time one batch.
	t1 := time.Now()
	s.db.Exec(`DELETE FROM pool_snapshots WHERE id IN (SELECT id FROM pool_snapshots WHERE taken_at < ? LIMIT ?)`, end.Add(-12*time.Hour).Unix(), pruneBatch)
	t.Logf("%-28s %6d rows  %v", "one prune batch (lock hold)", pruneBatch, time.Since(t1).Round(time.Microsecond))
	timeIt("PruneSnapshots (12h)", func() int {
		n, _ := s.PruneSnapshots(ctx, end.Add(-12*time.Hour))
		return int(n)
	})
	_ = sql.ErrNoRows
}
