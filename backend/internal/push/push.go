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
	"strconv"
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
	// Extra data keys (watchId, thicknessBefore, thicknessAfter, dropPct, demo).
	Extra map[string]string
}

func (m Message) data() map[string]string {
	d := map[string]string{}
	for k, v := range m.Extra {
		d[k] = v
	}
	d["type"], d["mint"], d["alertId"], d["level"] = m.Type, m.Mint, fmt.Sprint(m.AlertID), m.Level
	return d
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
	n.Log.Info("push SIMULATED (FCM not configured)", "token_suffix", suffix(token), "title", m.Title, "body", m.Body, "mint", m.Mint, "level", m.Level, "data", m.data())
	return nil
}

// ---- FCM HTTP v1 ---------------------------------------------------------------

const (
	fcmScope    = "https://www.googleapis.com/auth/firebase.messaging"
	fcmEndpoint = "https://fcm.googleapis.com/v1/projects/%s/messages:send"
	ChannelID   = "exit-risk-alerts" // must match the Android channel created by the app
)

type FCM struct {
	projectID   string
	endpoint    string
	client      *http.Client
	maxAttempts int
	sleep       func(ctx context.Context, d time.Duration) error
}

// NewFCMFromFile builds an FCM notifier from a Firebase service-account JSON
// file. The file is read once; its contents are never logged.
func NewFCMFromFile(ctx context.Context, path string) (*FCM, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read FCM credentials file: %w", err)
	}
	var meta struct {
		ProjectID string `json:"project_id"`
		Type      string `json:"type"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil || meta.ProjectID == "" {
		return nil, errors.New("FCM credentials: not a service-account JSON (missing project_id)")
	}
	if meta.Type != "service_account" {
		return nil, errors.New("FCM credentials: expected type \"service_account\" (do not use google-services.json here)")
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
	return &FCM{projectID: projectID, endpoint: endpoint, client: client, maxAttempts: 3, sleep: sleepCtx}
}

// WithRetry overrides attempts and the sleeper (tests).
func (f *FCM) WithRetry(attempts int, sleep func(context.Context, time.Duration) error) *FCM {
	f.maxAttempts, f.sleep = attempts, sleep
	return f
}

func (f *FCM) Mode() string { return "fcm" }

// Send delivers one message, retrying transient failures (network, 429, 5xx)
// with exponential backoff that honours Retry-After. Invalid or unregistered
// tokens return ErrUnregistered (the caller prunes them); other client errors
// are permanent.
func (f *FCM) Send(ctx context.Context, token string, m Message) error {
	var last error
	for attempt := 1; attempt <= f.maxAttempts; attempt++ {
		retryAfter, err := f.sendOnce(ctx, token, m)
		if err == nil {
			return nil
		}
		last = err
		var te *transientError
		if !errors.As(err, &te) || attempt == f.maxAttempts {
			break
		}
		wait := time.Duration(1<<(attempt-1)) * time.Second
		if retryAfter > wait {
			wait = retryAfter
		}
		if err := f.sleep(ctx, wait); err != nil {
			return err
		}
	}
	return last
}

type transientError struct{ err error }

func (e *transientError) Error() string { return e.err.Error() }
func (e *transientError) Unwrap() error { return e.err }

// IsTransient reports whether err was a retryable FCM failure.
func IsTransient(err error) bool {
	var te *transientError
	return errors.As(err, &te)
}

func (f *FCM) sendOnce(ctx context.Context, token string, m Message) (time.Duration, error) {
	payload := map[string]any{
		"message": map[string]any{
			"token":        token,
			"notification": map[string]string{"title": m.Title, "body": m.Body},
			"data":         m.data(),
			"android": map[string]any{
				"priority":     "HIGH",
				"collapse_key": m.Mint, // newer alerts for a token replace older undelivered ones
				// tag: a newer alert for the same token replaces the one in the tray.
				"notification": map[string]string{"channel_id": ChannelID, "tag": m.Mint},
			},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, &transientError{fmt.Errorf("fcm send: request failed")} // no URL/token in the message
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return 0, nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	status := fcmStatus(raw)
	switch {
	case resp.StatusCode == http.StatusNotFound || status == "UNREGISTERED",
		status == "SENDER_ID_MISMATCH",
		resp.StatusCode == http.StatusBadRequest && bytes.Contains(raw, []byte("registration token")):
		return 0, ErrUnregistered
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 || status == "UNAVAILABLE" || status == "INTERNAL" || status == "QUOTA_EXCEEDED":
		after, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return time.Duration(after) * time.Second, &transientError{fmt.Errorf("fcm send: HTTP %d %s", resp.StatusCode, status)}
	}
	return 0, fmt.Errorf("fcm send: HTTP %d %s", resp.StatusCode, status) // permanent; payload not echoed
}

// fcmStatus extracts the FCM error code (details[].errorCode, else error.status).
func fcmStatus(raw []byte) string {
	var e struct {
		Error struct {
			Status  string `json:"status"`
			Details []struct {
				ErrorCode string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return ""
	}
	for _, d := range e.Error.Details {
		if d.ErrorCode != "" {
			return d.ErrorCode
		}
	}
	return e.Error.Status
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func suffix(token string) string {
	if len(token) <= 6 {
		return "***"
	}
	return "..." + token[len(token)-6:]
}
