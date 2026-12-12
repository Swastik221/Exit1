// Command pushlatency measures the push latency budget from the build spec:
// time from the backend deciding to fire to the notification appearing on a
// locked screen. It sends N high-priority FCM messages through the same
// sender exitd uses, one every -every, and prints when FCM accepted each.
// Lock the phone, start a stopwatch at each "sent" line, stop it when the
// notification lights the screen, then write down the median and the worst.
//
//	go run ./cmd/pushlatency -wallet <pubkey>          # token from the exitd database
//	go run ./cmd/pushlatency -token <fcm-device-token> # or pass it directly
//
// FCM_CREDENTIALS_FILE (service-account JSON) comes from the environment or backend/.env.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/Swastik221/Exit/backend/internal/config"
	"github.com/Swastik221/Exit/backend/internal/push"
	"github.com/Swastik221/Exit/backend/internal/store"
)

func main() {
	token := flag.String("token", "", "FCM device token")
	wallet := flag.String("wallet", "", "wallet pubkey: use the device token(s) it registered with exitd")
	n := flag.Int("n", 10, "messages to send")
	every := flag.Duration("every", 20*time.Second, "time between messages (time to reset the stopwatch and relock)")
	mint := flag.String("mint", "7ygzu2CAH73wKQPNhibwxcqps4uhkNjX559Tqn8MfU9x", "mint the notification opens (default: the demo token)")
	flag.Parse()
	if err := run(*token, *wallet, *mint, *n, *every); err != nil {
		fmt.Fprintln(os.Stderr, "pushlatency:", err)
		os.Exit(1)
	}
}

func run(token, wallet, mint string, n int, every time.Duration) error {
	cfg, err := config.Load(".env")
	if err != nil {
		return err
	}
	if cfg.FCMCredentialsFile == "" {
		return fmt.Errorf("FCM_CREDENTIALS_FILE is not set")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	tokens := []string{}
	if token != "" {
		tokens = append(tokens, token)
	}
	if wallet != "" {
		st, err := store.Open(ctx, cfg.DBPath)
		if err != nil {
			return err
		}
		devs, err := st.DevicesForWallet(ctx, wallet)
		st.Close()
		if err != nil {
			return err
		}
		for _, d := range devs {
			tokens = append(tokens, d.PushToken)
		}
	}
	if len(tokens) == 0 {
		return fmt.Errorf("no device token: pass -token, or -wallet after connecting that wallet in the app")
	}
	fcm, err := push.NewFCMFromFile(ctx, cfg.FCMCredentialsFile)
	if err != nil {
		return err
	}
	fmt.Printf("Sending %d high-priority messages to %d device(s), one every %s. Lock the phone now.\n", n, len(tokens), every)
	for i := 1; i <= n; i++ {
		msg := push.Message{
			Title: "The ice is cracking under $TEST", Body: fmt.Sprintf("Latency test %d of %d.", i, n),
			Type: "risk_alert", Mint: mint, Level: "high",
			Extra: map[string]string{"latencyTest": "1"},
		}
		for _, t := range tokens {
			start := time.Now()
			err := fcm.Send(ctx, t, msg)
			accepted := time.Since(start).Round(time.Millisecond)
			if err != nil {
				fmt.Printf("#%d  %s  FCM error: %v\n", i, start.Format("15:04:05.000"), err)
				continue
			}
			fmt.Printf("#%d  sent %s  FCM accepted in %s  -> start the stopwatch\n", i, start.Format("15:04:05.000"), accepted)
		}
		if i == n {
			break
		}
		select {
		case <-time.After(every):
		case <-ctx.Done():
			return nil
		}
	}
	fmt.Println("Done. Record the median and the worst in the README (Known limitations).")
	return nil
}
