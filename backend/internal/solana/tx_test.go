package solana

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"testing"
)

// buildTx makes a minimal v0 transaction: one signer (payer), one extra account.
func buildTx(t *testing.T, payer ed25519.PublicKey) (tx, msg []byte) {
	t.Helper()
	other := bytes.Repeat([]byte{7}, 32)
	msg = []byte{0x80, 1, 0, 1, 2}
	msg = append(msg, payer...)
	msg = append(msg, other...)
	msg = append(msg, bytes.Repeat([]byte{9}, 32)...) // recent blockhash
	msg = append(msg, 0, 0)                           // 0 instructions, 0 lookups
	tx = append([]byte{1}, make([]byte, 64)...)
	return append(tx, msg...), msg
}

func sign(tx, msg []byte, key ed25519.PrivateKey) []byte {
	out := append([]byte(nil), tx...)
	copy(out[1:65], ed25519.Sign(key, msg))
	return out
}

func TestBase58RoundTrip(t *testing.T) {
	for _, s := range []string{"So11111111111111111111111111111111111111112", "11111111111111111111111111111111", "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"} {
		b, err := DecodePublicKey(s)
		if err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		if got := EncodeBase58(b); got != s {
			t.Fatalf("round trip %s -> %s", s, got)
		}
	}
	if _, err := DecodePublicKey("0OIl"); err == nil {
		t.Fatal("expected invalid")
	}
}

func TestVerifySignedMatchesBuilt(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	wallet := EncodeBase58(pub)
	built, msg := buildTx(t, pub)
	signed := sign(built, msg, priv)

	sig, err := VerifySignedMatchesBuilt(built, signed, wallet)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := DecodeBase58(sig); !bytes.Equal(b, signed[1:65]) {
		t.Fatal("returned signature does not match")
	}

	// Tampered message (e.g. backend or attacker swaps an account).
	tampered := append([]byte(nil), signed...)
	tampered[len(tampered)-40] ^= 0xff
	if _, err := VerifySignedMatchesBuilt(built, tampered, wallet); !errors.Is(err, ErrMessageMismatch) {
		t.Fatalf("tampered: %v", err)
	}

	// Unsigned (zero signature) or signed by someone else.
	if _, err := VerifySignedMatchesBuilt(built, built, wallet); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("unsigned: %v", err)
	}
	_, otherPriv, _ := ed25519.GenerateKey(nil)
	if _, err := VerifySignedMatchesBuilt(built, sign(built, msg, otherPriv), wallet); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("wrong signer: %v", err)
	}

	// Different wallet claims the transaction.
	otherPub, _, _ := ed25519.GenerateKey(nil)
	if _, err := VerifySignedMatchesBuilt(built, signed, EncodeBase58(otherPub)); !errors.Is(err, ErrMessageMismatch) {
		t.Fatalf("wrong wallet: %v", err)
	}

	// Garbage.
	for _, bad := range [][]byte{nil, {0}, {1, 2, 3}, {0xff, 0xff, 0xff, 0xff}} {
		if _, err := VerifySignedMatchesBuilt(built, bad, wallet); !errors.Is(err, ErrMalformedTransaction) {
			t.Fatalf("garbage %v: %v", bad, err)
		}
	}
}
