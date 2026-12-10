package push

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestFCMSendPayloadAndAuth(t *testing.T) {
	var got struct {
		Message struct {
			Token        string            `json:"token"`
			Notification map[string]string `json:"notification"`
			Data         map[string]string `json:"data"`
			Android      struct {
				Notification map[string]string `json:"notification"`
			} `json:"android"`
		} `json:"message"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("auth header = %q", r.Header.Get("Authorization"))
		}
		json.NewDecoder(r.Body).Decode(&got)
		if got.Message.Token == "dead" {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"error":{"status":"NOT_FOUND","details":[{"errorCode":"UNREGISTERED"}]}}`)
			return
		}
		io.WriteString(w, `{"name":"projects/p/messages/1"}`)
	}))
	defer srv.Close()

	f := NewFCM("p", oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "test-token"}), srv.URL)
	m := Message{Title: "t", Body: "b", Type: "risk_alert", Mint: "MINT", AlertID: 42, Level: "high"}
	if err := f.Send(context.Background(), "device-token", m); err != nil {
		t.Fatal(err)
	}
	if got.Message.Data["mint"] != "MINT" || got.Message.Data["alertId"] != "42" || got.Message.Data["type"] != "risk_alert" {
		t.Fatalf("data = %v", got.Message.Data)
	}
	if got.Message.Android.Notification["channel_id"] != ChannelID {
		t.Fatalf("channel = %v", got.Message.Android.Notification)
	}
	if err := f.Send(context.Background(), "dead", m); !errors.Is(err, ErrUnregistered) {
		t.Fatalf("expected ErrUnregistered, got %v", err)
	}
}

func TestLogNotifierIsSimulated(t *testing.T) {
	n := LogNotifier{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if n.Mode() != "simulated" || n.Send(context.Background(), "tok", Message{}) != nil {
		t.Fatal("log notifier should succeed and report simulated mode")
	}
}

func TestFCMRetriesTransientFailuresThenSucceeds(t *testing.T) {
	var calls int
	var slept []time.Duration
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch calls {
		case 1:
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":{"status":"RESOURCE_EXHAUSTED","details":[{"errorCode":"QUOTA_EXCEEDED"}]}}`)
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"error":{"status":"UNAVAILABLE"}}`)
		default:
			io.WriteString(w, `{"name":"ok"}`)
		}
	}))
	defer srv.Close()
	f := NewFCM("p", oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "t"}), srv.URL).
		WithRetry(3, func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil })
	if err := f.Send(context.Background(), "tok", Message{Mint: "M"}); err != nil {
		t.Fatal(err)
	}
	if calls != 3 || len(slept) != 2 || slept[0] < 5*time.Second {
		t.Fatalf("calls=%d slept=%v", calls, slept)
	}
}

func TestFCMClassifiesPermanentAndInvalidTokenErrors(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   string // "unregistered" | "permanent" | "transient"
	}{
		{404, `{"error":{"status":"NOT_FOUND","details":[{"errorCode":"UNREGISTERED"}]}}`, "unregistered"},
		{400, `{"error":{"status":"INVALID_ARGUMENT","message":"The registration token is not a valid FCM registration token"}}`, "unregistered"},
		{403, `{"error":{"status":"PERMISSION_DENIED","details":[{"errorCode":"SENDER_ID_MISMATCH"}]}}`, "unregistered"},
		{400, `{"error":{"status":"INVALID_ARGUMENT","message":"bad payload"}}`, "permanent"},
		{401, `{"error":{"status":"UNAUTHENTICATED"}}`, "permanent"},
		{500, `{"error":{"status":"INTERNAL"}}`, "transient"},
	}
	for _, c := range cases {
		var calls int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(c.status)
			io.WriteString(w, c.body)
		}))
		f := NewFCM("p", oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "t"}), srv.URL).
			WithRetry(3, func(context.Context, time.Duration) error { return nil })
		err := f.Send(context.Background(), "secret-device-token", Message{})
		srv.Close()
		switch c.want {
		case "unregistered":
			if !errors.Is(err, ErrUnregistered) || calls != 1 {
				t.Errorf("%d %s: err=%v calls=%d", c.status, c.body, err, calls)
			}
		case "permanent":
			if err == nil || errors.Is(err, ErrUnregistered) || IsTransient(err) || calls != 1 {
				t.Errorf("%d: permanent err=%v calls=%d", c.status, err, calls)
			}
		case "transient":
			if !IsTransient(err) || calls != 3 {
				t.Errorf("%d: transient err=%v calls=%d", c.status, err, calls)
			}
		}
		if err != nil && strings.Contains(err.Error(), "secret-device-token") {
			t.Errorf("error leaks the device token: %v", err)
		}
	}
}

func TestFCMPayloadCollapsesPerToken(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	NewFCM("p", oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "t"}), srv.URL).Send(context.Background(), "tok", Message{Mint: "MINT1"})
	android := got["message"].(map[string]any)["android"].(map[string]any)
	if android["collapse_key"] != "MINT1" || android["notification"].(map[string]any)["tag"] != "MINT1" {
		t.Fatalf("android = %v", android)
	}
}

func TestNewFCMFromFileRejectsWrongCredentialFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := dir + "/" + name
		os.WriteFile(p, []byte(body), 0o600)
		return p
	}
	if _, err := NewFCMFromFile(context.Background(), write("gs.json", `{"project_info":{"project_id":"x"}}`)); err == nil {
		t.Fatal("google-services.json (client config) must be rejected")
	}
	if _, err := NewFCMFromFile(context.Background(), write("user.json", `{"project_id":"x","type":"authorized_user"}`)); err == nil {
		t.Fatal("non service-account credentials must be rejected")
	}
	if _, err := NewFCMFromFile(context.Background(), dir+"/missing.json"); err == nil {
		t.Fatal("missing file must error")
	}
}
