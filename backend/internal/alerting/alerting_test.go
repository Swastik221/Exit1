package alerting

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/push"
	"github.com/Swastik221/Exit/backend/internal/store"
)

const (
	wallet = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM"
	mint   = "7ygzu2CAH73wKQPNhibwxcqps4uhkNjX559Tqn8MfU9x"
)

type recordingNotifier struct {
	sent []push.Message
	dead map[string]bool
}

func (r *recordingNotifier) Mode() string { return "test" }
func (r *recordingNotifier) Send(_ context.Context, token string, m push.Message) error {
	if r.dead[token] {
		return push.ErrUnregistered
	}
	r.sent = append(r.sent, m)
	return nil
}

func TestRaiseNotifiesWatchersAndPrunesDeadTokens(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.AddWatch(ctx, wallet, mint)
	st.UpsertToken(ctx, domain.TokenMeta{Mint: mint, Symbol: "DEMO"})
	st.UpsertDevice(ctx, wallet, "live", domain.PlatformAndroid)
	st.UpsertDevice(ctx, wallet, "dead", domain.PlatformAndroid)

	n := &recordingNotifier{dead: map[string]bool{"dead": true}}
	svc := Service{Store: st, Notifier: n, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	res, err := svc.Raise(ctx, mint, domain.RiskHigh, "Liquidity fell 60%")
	if err != nil {
		t.Fatal(err)
	}
	if res.Delivered != 1 || res.Pruned != 1 || len(n.sent) != 1 {
		t.Fatalf("result = %+v", res)
	}
	m := n.sent[0]
	if m.Mint != mint || m.AlertID != res.Alert.ID || m.Type != "risk_alert" || m.Title != "High risk: DEMO" {
		t.Fatalf("message = %+v", m)
	}
	if devs, _ := st.DevicesForMint(ctx, mint); len(devs) != 1 || devs[0].PushToken != "live" {
		t.Fatalf("dead token not pruned: %+v", devs)
	}
}
