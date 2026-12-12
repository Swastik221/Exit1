// Package alerting records risk alerts and pushes them to every device whose
// wallet watches the token. Used by the demo flow now and the risk engine later.
package alerting

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/push"
)

type Store interface {
	InsertAlertRecord(ctx context.Context, in domain.AlertInput) (domain.Alert, error)
	DevicesForMint(ctx context.Context, mint string) ([]domain.Device, error)
	DevicesForWallet(ctx context.Context, wallet string) ([]domain.Device, error)
	DeleteDeviceByToken(ctx context.Context, pushToken string) error
	ClaimDelivery(ctx context.Context, alertID, deviceID int64) (bool, error)
	FinishDelivery(ctx context.Context, alertID, deviceID int64, status string, attempts int, errMsg string) error
	Token(ctx context.Context, mint string) (domain.TokenMeta, error)
	MarkAlertDelivered(ctx context.Context, alertID int64, at time.Time) error
}

type Service struct {
	Store    Store
	Notifier push.Notifier
	Log      *slog.Logger
}

type Result struct {
	Alert      domain.Alert
	Delivered  int
	Simulated  int
	Failed     int
	Pruned     int
	Duplicates int // already delivered to that device (retry/restart) - skipped
}

// Raise stores a plain engine alert and notifies watchers.
func (s *Service) Raise(ctx context.Context, mint string, level domain.RiskLevel, reason string) (Result, error) {
	return s.RaiseWith(ctx, domain.AlertInput{Mint: mint, Level: level, Reason: reason, Source: "engine"})
}

// RaiseWith stores the alert (with measurements), then notifies watchers.
// Delivery failures are logged and counted, not returned: the alert itself
// is already persisted.
func (s *Service) RaiseWith(ctx context.Context, in domain.AlertInput) (Result, error) {
	mint, level, reason := in.Mint, in.Level, in.Reason
	alert, err := s.Store.InsertAlertRecord(ctx, in)
	if err != nil {
		return Result{}, err
	}
	res := Result{Alert: alert}

	var devices []domain.Device
	if in.Wallet != "" {
		devices, err = s.Store.DevicesForWallet(ctx, in.Wallet)
	} else {
		devices, err = s.Store.DevicesForMint(ctx, mint)
	}
	if err != nil {
		return res, fmt.Errorf("alert %d stored but device lookup failed: %w", alert.ID, err)
	}
	tok, _ := s.Store.Token(ctx, mint)
	name := tok.Symbol
	if name == "" {
		name = mint[:4] + "..." + mint[len(mint)-4:]
	}
	t := in.Title
	if t == "" {
		t = title(in.Source, level, name)
	}
	msg := push.Message{
		Extra:   in.PushData,
		Title:   t,
		Body:    reason,
		Type:    "risk_alert",
		Mint:    mint,
		AlertID: alert.ID,
		Level:   string(level),
	}
	simulated := s.Notifier.Mode() == "simulated"
	for _, d := range devices {
		claimed, err := s.Store.ClaimDelivery(ctx, alert.ID, d.ID)
		if err != nil {
			s.Log.Warn("push ledger", "device_id", d.ID, "err", err)
			continue
		}
		if !claimed {
			res.Duplicates++
			continue
		}
		status, errMsg := "delivered", ""
		switch err := s.Notifier.Send(ctx, d.PushToken, msg); {
		case err == nil && simulated:
			status = "simulated"
			res.Simulated++
		case err == nil:
			res.Delivered++
			if res.Delivered == 1 {
				if err := s.Store.MarkAlertDelivered(ctx, alert.ID, time.Now()); err != nil {
					s.Log.Warn("mark delivered", "alert_id", alert.ID, "err", err)
				}
			}
		case errors.Is(err, push.ErrUnregistered):
			status = "pruned"
			res.Pruned++
			if derr := s.Store.DeleteDeviceByToken(ctx, d.PushToken); derr != nil {
				s.Log.Warn("prune device", "device_id", d.ID, "err", derr)
			}
		default:
			status, errMsg = "failed", err.Error() // FCM errors never include tokens or payloads
			res.Failed++
			s.Log.Warn("push failed", "device_id", d.ID, "alert_id", alert.ID, "transient", push.IsTransient(err), "err", errMsg)
		}
		if err := s.Store.FinishDelivery(ctx, alert.ID, d.ID, status, 1, errMsg); err != nil {
			s.Log.Warn("push ledger", "device_id", d.ID, "err", err)
		}
	}
	s.Log.Info("alert raised", "alert_id", alert.ID, "mint", mint, "level", level,
		"push_mode", s.Notifier.Mode(), "delivered", res.Delivered, "simulated", res.Simulated, "failed", res.Failed,
		"pruned", res.Pruned, "duplicates", res.Duplicates)
	return res, nil
}

func title(source string, level domain.RiskLevel, name string) string {
	t := fmt.Sprintf("%s risk: %s", titleCase(string(level)), name)
	if source == "demo" {
		t = "[Demo] " + t
	}
	return t
}

func titleCase(s string) string {
	if s == "" {
		return s
	}
	return string(s[0]-32) + s[1:]
}
