// Package solana holds Solana-specific helpers: base58, wire-format checks
// for transactions, and a minimal JSON-RPC client.
package solana

import (
	"errors"
	"math/big"
)

const base58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

var ErrInvalidBase58 = errors.New("invalid base58")

var base58Index = func() (idx [256]int) {
	for i := range idx {
		idx[i] = -1
	}
	for i, c := range base58Alphabet {
		idx[c] = i
	}
	return
}()

// DecodeBase58 decodes a base58 (Bitcoin alphabet) string.
func DecodeBase58(s string) ([]byte, error) {
	if s == "" {
		return nil, ErrInvalidBase58
	}
	n := new(big.Int)
	radix := big.NewInt(58)
	for i := 0; i < len(s); i++ {
		v := base58Index[s[i]]
		if v < 0 {
			return nil, ErrInvalidBase58
		}
		n.Mul(n, radix)
		n.Add(n, big.NewInt(int64(v)))
	}
	out := n.Bytes()
	zeros := 0
	for zeros < len(s) && s[zeros] == '1' {
		zeros++
	}
	return append(make([]byte, zeros), out...), nil
}

// EncodeBase58 encodes bytes as base58 (Bitcoin alphabet).
func EncodeBase58(b []byte) string {
	n := new(big.Int).SetBytes(b)
	radix := big.NewInt(58)
	mod := new(big.Int)
	var out []byte
	for n.Sign() > 0 {
		n.DivMod(n, radix, mod)
		out = append(out, base58Alphabet[mod.Int64()])
	}
	for i := 0; i < len(b) && b[i] == 0; i++ {
		out = append(out, '1')
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out)
}

// DecodePublicKey decodes a base58 32-byte public key.
func DecodePublicKey(s string) ([]byte, error) {
	if len(s) < 32 || len(s) > 44 {
		return nil, ErrInvalidBase58
	}
	b, err := DecodeBase58(s)
	if err != nil || len(b) != 32 {
		return nil, ErrInvalidBase58
	}
	return b, nil
}
