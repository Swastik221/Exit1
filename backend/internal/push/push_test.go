package push

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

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
