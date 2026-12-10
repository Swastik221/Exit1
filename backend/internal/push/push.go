// Package push delivers risk alerts to devices.
//
// Two implementations:
//   - FCM: real delivery via Firebase Cloud Messaging HTTP v1.
//   - Log: SIMULATED delivery that only logs; used when Firebase credentials
//     are not configured. It never reaches a device.
package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// Message is a risk-alert notification. Data keys are the contract with the
// app's notification router (mobile/src/features/notifications/util).
type Message struct {
	Title   string
	Body    string
	Type    string // "risk_alert"
	Mint    string
	AlertID int64
	Level   string
}

func (m Message) data() map[string]string {
	return map[string]string{
		"type":    m.Type,
		"mint":    m.Mint,
		"alertId": fmt.Sprint(m.AlertID),
		"level":   m.Level,
	}
}

// ErrUnregistered means the device token is no longer valid and should be removed.
var ErrUnregistered = errors.New("push token unregistered")

type Notifier interface {
	// Send delivers one message to one device token.
	Send(ctx context.Context, token string, m Message) error
	// Mode is "fcm" or "simulated".
	Mode() string
}

// ---- simulated ---------------------------------------------------------------

type LogNotifier struct{ Log *slog.Logger }

func (n LogNotifier) Mode() string { return "simulated" }

func (n LogNotifier) Send(_ context.Context, token string, m Message) error {
	n.Log.Info("push SIMULATED (FCM not configured)", "token_suffix", suffix(token), "title", m.Title, "mint", m.Mint, "level", m.Level)
	return nil
}

// ---- FCM HTTP v1 ---------------------------------------------------------------

const (
	fcmScope    = "https://www.googleapis.com/auth/firebase.messaging"
	fcmEndpoint = "https://fcm.googleapis.com/v1/projects/%s/messages:send"
	ChannelID   = "exit-risk-alerts" // must match the Android channel created by the app
)

type FCM struct {
	projectID string
	endpoint  string
	client    *http.Client
}

// NewFCMFromFile builds an FCM notifier from a Firebase service-account JSON file.
func NewFCMFromFile(ctx context.Context, path string) (*FCM, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read FCM credentials: %w", err)
	}
	var meta struct {
		ProjectID string `json:"project_id"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil || meta.ProjectID == "" {
		return nil, errors.New("FCM credentials: missing project_id")
	}
	creds, err := google.CredentialsFromJSON(ctx, raw, fcmScope)
	if err != nil {
		return nil, fmt.Errorf("FCM credentials: %w", err)
	}
	return NewFCM(meta.ProjectID, creds.TokenSource, fmt.Sprintf(fcmEndpoint, meta.ProjectID)), nil
}

// NewFCM is the injectable constructor (tests pass a static token source and a fake endpoint).
func NewFCM(projectID string, ts oauth2.TokenSource, endpoint string) *FCM {
	client := oauth2.NewClient(context.Background(), ts)
	client.Timeout = 10 * time.Second
	return &FCM{projectID: projectID, endpoint: endpoint, client: client}
}

func (f *FCM) Mode() string { return "fcm" }

func (f *FCM) Send(ctx context.Context, token string, m Message) error {
	payload := map[string]any{
		"message": map[string]any{
			"token":        token,
			"notification": map[string]string{"title": m.Title, "body": m.Body},
			"data":         m.data(),
			"android": map[string]any{
				"priority":     "HIGH",
				"notification": map[string]string{"channel_id": ChannelID},
			},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		return fmt.Errorf("fcm send: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusNotFound || bytes.Contains(raw, []byte("UNREGISTERED")) {
		return ErrUnregistered
	}
	return fmt.Errorf("fcm send: HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(raw))
}

func suffix(token string) string {
	if len(token) <= 6 {
		return "***"
	}
	return "…" + token[len(token)-6:]
}
