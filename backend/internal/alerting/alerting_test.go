package alerting

import (
	"context"
	"errors"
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
	if res.Delivered != 1 || res.Pruned != 1 || len(n.sent) != 1 || res.Duplicates != 0 {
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

func TestLedgerPreventsDuplicatePushesAndRecordsStatus(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.AddWatch(ctx, wallet, mint)
	dev, _ := st.UpsertDevice(ctx, wallet, "live", domain.PlatformAndroid)
	n := &recordingNotifier{}
	svc := Service{Store: st, Notifier: n, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	res, _ := svc.Raise(ctx, mint, domain.RiskHigh, "x")

	// A retry / crash-restart re-processes the SAME alert: no second push.
	claimed, err := st.ClaimDelivery(ctx, res.Alert.ID, dev.ID)
	if err != nil || claimed {
		t.Fatalf("delivered pair re-claimed: %v %v", claimed, err)
	}
	if status, _ := st.DeliveryStatus(ctx, res.Alert.ID, dev.ID); status != "delivered" {
		t.Fatalf("status = %q", status)
	}
	if len(n.sent) != 1 {
		t.Fatalf("pushes = %d", len(n.sent))
	}
}

type failingNotifier struct{ mode string }

func (f failingNotifier) Mode() string { return f.mode }
func (f failingNotifier) Send(context.Context, string, push.Message) error {
	if f.mode == "simulated" {
		return nil
	}
	return errors.New("fcm send: HTTP 500 INTERNAL")
}

func TestSimulatedAndFailedDeliveriesAreRecorded(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct{ mode, want string }{{"simulated", "simulated"}, {"fcm", "failed"}} {
		st, _ := store.Open(ctx, ":memory:")
		st.AddWatch(ctx, wallet, mint)
		dev, _ := st.UpsertDevice(ctx, wallet, "tok", domain.PlatformAndroid)
		svc := Service{Store: st, Notifier: failingNotifier{mode: c.mode}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		res, err := svc.Raise(ctx, mint, domain.RiskHigh, "x")
		if err != nil {
			t.Fatal(err)
		}
		if status, _ := st.DeliveryStatus(ctx, res.Alert.ID, dev.ID); status != c.want {
			t.Fatalf("%s: status = %q", c.mode, status)
		}
		if c.mode == "simulated" && (res.Simulated != 1 || res.Delivered != 0) {
			t.Fatalf("simulated pushes must not count as delivered: %+v", res)
		}
		st.Close()
	}
}
