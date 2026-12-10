// Package alerting records risk alerts and pushes them to every device whose
// wallet watches the token. Used by the demo flow now and the risk engine later.
package alerting

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/push"
)

type Store interface {
	InsertAlert(ctx context.Context, mint string, level domain.RiskLevel, reason string) (domain.Alert, error)
	DevicesForMint(ctx context.Context, mint string) ([]domain.Device, error)
	DeleteDeviceByToken(ctx context.Context, pushToken string) error
	Token(ctx context.Context, mint string) (domain.TokenMeta, error)
}

type Service struct {
	Store    Store
	Notifier push.Notifier
	Log      *slog.Logger
}

type Result struct {
	Alert     domain.Alert
	Delivered int
	Failed    int
	Pruned    int
}

// Raise stores the alert, then notifies watchers. Delivery failures are
// logged and counted, not returned: the alert itself is already persisted.
func (s *Service) Raise(ctx context.Context, mint string, level domain.RiskLevel, reason string) (Result, error) {
	alert, err := s.Store.InsertAlert(ctx, mint, level, reason)
	if err != nil {
		return Result{}, err
	}
	res := Result{Alert: alert}

	devices, err := s.Store.DevicesForMint(ctx, mint)
	if err != nil {
		return res, fmt.Errorf("alert %d stored but device lookup failed: %w", alert.ID, err)
	}
	tok, _ := s.Store.Token(ctx, mint)
	name := tok.Symbol
	if name == "" {
		name = mint[:4] + "…" + mint[len(mint)-4:]
	}
	msg := push.Message{
		Title:   fmt.Sprintf("%s risk: %s", titleCase(string(level)), name),
		Body:    reason,
		Type:    "risk_alert",
		Mint:    mint,
		AlertID: alert.ID,
		Level:   string(level),
	}
	for _, d := range devices {
		switch err := s.Notifier.Send(ctx, d.PushToken, msg); {
		case err == nil:
			res.Delivered++
		case errors.Is(err, push.ErrUnregistered):
			res.Pruned++
			if derr := s.Store.DeleteDeviceByToken(ctx, d.PushToken); derr != nil {
				s.Log.Warn("prune device", "device_id", d.ID, "err", derr)
			}
		default:
			res.Failed++
			s.Log.Warn("push failed", "device_id", d.ID, "err", err)
		}
	}
	s.Log.Info("alert raised", "alert_id", alert.ID, "mint", mint, "level", level,
		"push_mode", s.Notifier.Mode(), "delivered", res.Delivered, "failed", res.Failed, "pruned", res.Pruned)
	return res, nil
}

func titleCase(s string) string {
	if s == "" {
		return s
	}
	return string(s[0]-32) + s[1:]
}
