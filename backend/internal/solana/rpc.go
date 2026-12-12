package solana

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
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

// TokenBalance is one token account balance from a transaction's meta.
type TokenBalance struct {
	Mint     string
	Owner    string
	Amount   string // raw base units
	Decimals int
}

// TxDetails is what EXIT needs from a landed transaction.
type TxDetails struct {
	Found        bool
	Slot         uint64
	FeePayer     string
	Err          string // non-empty if it failed on-chain
	Fee          uint64
	PreLamports  uint64 // fee payer
	PostLamports uint64 // fee payer
	Pre, Post    []TokenBalance
}

// Transaction reads a confirmed transaction (nil result = not found yet).
func (c *RPC) Transaction(ctx context.Context, signature string) (TxDetails, error) {
	type tokBal struct {
		AccountIndex  int    `json:"accountIndex"`
		Mint          string `json:"mint"`
		Owner         string `json:"owner"`
		UITokenAmount struct {
			Amount   string `json:"amount"`
			Decimals int    `json:"decimals"`
		} `json:"uiTokenAmount"`
	}
	var res *struct {
		Slot uint64 `json:"slot"`
		Meta *struct {
			Err               json.RawMessage `json:"err"`
			Fee               uint64          `json:"fee"`
			PreBalances       []uint64        `json:"preBalances"`
			PostBalances      []uint64        `json:"postBalances"`
			PreTokenBalances  []tokBal        `json:"preTokenBalances"`
			PostTokenBalances []tokBal        `json:"postTokenBalances"`
		} `json:"meta"`
		Transaction struct {
			Message struct {
				AccountKeys []string `json:"accountKeys"`
			} `json:"message"`
		} `json:"transaction"`
	}
	err := c.call(ctx, "getTransaction", []any{signature, map[string]any{
		"encoding": "json", "commitment": "confirmed", "maxSupportedTransactionVersion": 0,
	}}, &res)
	if err != nil {
		return TxDetails{}, err
	}
	if res == nil || res.Meta == nil {
		return TxDetails{}, nil
	}
	d := TxDetails{Found: true, Slot: res.Slot, Fee: res.Meta.Fee}
	if keys := res.Transaction.Message.AccountKeys; len(keys) > 0 {
		d.FeePayer = keys[0]
	}
	if len(res.Meta.Err) > 0 && string(res.Meta.Err) != "null" {
		d.Err = string(res.Meta.Err)
	}
	if len(res.Meta.PreBalances) > 0 && len(res.Meta.PostBalances) > 0 {
		d.PreLamports, d.PostLamports = res.Meta.PreBalances[0], res.Meta.PostBalances[0]
	}
	conv := func(in []tokBal) []TokenBalance {
		out := make([]TokenBalance, 0, len(in))
		for _, b := range in {
			out = append(out, TokenBalance{Mint: b.Mint, Owner: b.Owner, Amount: b.UITokenAmount.Amount, Decimals: b.UITokenAmount.Decimals})
		}
		return out
	}
	d.Pre, d.Post = conv(res.Meta.PreTokenBalances), conv(res.Meta.PostTokenBalances)
	return d, nil
}

// OwnerDelta is the change in owner's balance of mint across the transaction,
// in UI units (post - pre). ok=false when the owner had no account for mint.
func (d TxDetails) OwnerDelta(owner, mint string) (delta float64, ok bool) {
	sum := func(bals []TokenBalance) (float64, bool) {
		total, seen := 0.0, false
		for _, b := range bals {
			if b.Owner != owner || b.Mint != mint {
				continue
			}
			v, err := strconv.ParseFloat(b.Amount, 64)
			if err != nil {
				continue
			}
			total += v / math.Pow10(b.Decimals)
			seen = true
		}
		return total, seen
	}
	pre, okPre := sum(d.Pre)
	post, okPost := sum(d.Post)
	return post - pre, okPre || okPost
}
