package solana

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"time"
)

const (
	TokenProgram     = "TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA"
	Token2022Program = "TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb"
)

// RPC is a minimal Solana JSON-RPC client. The URL may embed a provider API
// key, so it is never logged or returned in errors.
type RPC struct {
	url  string
	http *http.Client
	id   atomic.Int64
}

func NewRPC(url string, httpClient *http.Client) *RPC {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &RPC{url: url, http: httpClient}
}

type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("solana rpc error %d: %s", e.Code, e.Message) }

func (c *RPC) call(ctx context.Context, method string, params []any, out any) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.id.Add(1), "method": method, "params": params})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("solana rpc: build request")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("solana rpc %s: request failed", method) // no URL: may contain a key
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("solana rpc %s: read body: %w", method, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("solana rpc %s: HTTP %d", method, resp.StatusCode)
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
		Error  *RPCError       `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("solana rpc %s: decode: %w", method, err)
	}
	if envelope.Error != nil {
		return envelope.Error
	}
	return json.Unmarshal(envelope.Result, out)
}

// TokenHolding is one non-zero SPL / Token-2022 balance.
type TokenHolding struct {
	Mint         string
	Amount       string // base units
	Decimals     int
	UIAmount     string
	TokenProgram string
}

// TokenHoldings returns the owner's non-zero token balances across both token programs.
func (c *RPC) TokenHoldings(ctx context.Context, owner string) ([]TokenHolding, error) {
	var out []TokenHolding
	for _, program := range []string{TokenProgram, Token2022Program} {
		var res struct {
			Value []struct {
				Account struct {
					Data struct {
						Parsed struct {
							Info struct {
								Mint        string `json:"mint"`
								TokenAmount struct {
									Amount         string `json:"amount"`
									Decimals       int    `json:"decimals"`
									UIAmountString string `json:"uiAmountString"`
								} `json:"tokenAmount"`
							} `json:"info"`
						} `json:"parsed"`
					} `json:"data"`
				} `json:"account"`
			} `json:"value"`
		}
		err := c.call(ctx, "getTokenAccountsByOwner", []any{
			owner, map[string]string{"programId": program}, map[string]string{"encoding": "jsonParsed", "commitment": "confirmed"},
		}, &res)
		if err != nil {
			return nil, err
		}
		for _, v := range res.Value {
			info := v.Account.Data.Parsed.Info
			if info.Mint == "" || info.TokenAmount.Amount == "" || info.TokenAmount.Amount == "0" {
				continue
			}
			out = append(out, TokenHolding{
				Mint: info.Mint, Amount: info.TokenAmount.Amount, Decimals: info.TokenAmount.Decimals,
				UIAmount: info.TokenAmount.UIAmountString, TokenProgram: program,
			})
		}
	}
	return out, nil
}

// SendTransaction broadcasts a fully signed, base64-encoded transaction.
// EXIT only relays transactions the user's wallet already signed.
func (c *RPC) SendTransaction(ctx context.Context, txBase64 string) (string, error) {
	var sig string
	err := c.call(ctx, "sendTransaction", []any{txBase64, map[string]any{
		"encoding": "base64", "preflightCommitment": "confirmed", "maxRetries": 5,
	}}, &sig)
	return sig, err
}

// SignatureStatus is the confirmation state of a transaction.
type SignatureStatus struct {
	Found              bool
	ConfirmationStatus string // processed | confirmed | finalized
	Err                string // non-empty if the transaction failed on-chain
}

func (c *RPC) SignatureStatus(ctx context.Context, signature string) (SignatureStatus, error) {
	var res struct {
		Value []*struct {
			ConfirmationStatus string          `json:"confirmationStatus"`
			Err                json.RawMessage `json:"err"`
		} `json:"value"`
	}
	if err := c.call(ctx, "getSignatureStatuses", []any{[]string{signature}, map[string]bool{"searchTransactionHistory": true}}, &res); err != nil {
		return SignatureStatus{}, err
	}
	if len(res.Value) == 0 || res.Value[0] == nil {
		return SignatureStatus{}, nil
	}
	v := res.Value[0]
	st := SignatureStatus{Found: true, ConfirmationStatus: v.ConfirmationStatus}
	if len(v.Err) > 0 && string(v.Err) != "null" {
		st.Err = string(v.Err)
	}
	return st, nil
}
