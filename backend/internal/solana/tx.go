package solana

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"
)

// Wire format of a legacy/v0 Solana transaction:
//
//	shortvec(numSignatures) || numSignatures * 64-byte signature || message
//
// The message starts with the fee payer as the first static account key.

var (
	ErrMalformedTransaction = errors.New("malformed transaction")
	ErrMessageMismatch      = errors.New("signed transaction does not match the transaction EXIT built")
	ErrBadSignature         = errors.New("transaction is not validly signed by the wallet")
)

// SplitTransaction returns the signature slots and the message bytes.
func SplitTransaction(tx []byte) (sigs [][]byte, message []byte, err error) {
	n, off, err := readShortVec(tx)
	if err != nil || n == 0 || n > 64 {
		return nil, nil, ErrMalformedTransaction
	}
	end := off + n*64
	if end >= len(tx) {
		return nil, nil, ErrMalformedTransaction
	}
	for i := 0; i < n; i++ {
		sigs = append(sigs, tx[off+i*64:off+(i+1)*64])
	}
	return sigs, tx[end:], nil
}

// FeePayer returns the first static account key of a legacy or v0 message.
func FeePayer(message []byte) ([]byte, error) {
	off := 0
	if len(message) == 0 {
		return nil, ErrMalformedTransaction
	}
	if message[0]&0x80 != 0 { // versioned message prefix
		if message[0]&0x7f != 0 {
			return nil, fmt.Errorf("%w: unsupported message version %d", ErrMalformedTransaction, message[0]&0x7f)
		}
		off = 1
	}
	off += 3 // header: numRequiredSignatures, numReadonlySigned, numReadonlyUnsigned
	if off > len(message) {
		return nil, ErrMalformedTransaction
	}
	n, l, err := readShortVec(message[off:])
	if err != nil || n == 0 {
		return nil, ErrMalformedTransaction
	}
	off += l
	if off+32 > len(message) {
		return nil, ErrMalformedTransaction
	}
	return message[off : off+32], nil
}

// VerifySignedMatchesBuilt checks that signed is exactly the transaction the
// backend built (identical message bytes, same signature count) and that the
// wallet - the fee payer and only signer in EXIT's sell flow - signed it.
// It returns the transaction signature (base58 of the first signature).
func VerifySignedMatchesBuilt(built, signed []byte, wallet string) (string, error) {
	bSigs, bMsg, err := SplitTransaction(built)
	if err != nil {
		return "", err
	}
	sSigs, sMsg, err := SplitTransaction(signed)
	if err != nil {
		return "", err
	}
	if len(bSigs) != len(sSigs) || !bytes.Equal(bMsg, sMsg) {
		return "", ErrMessageMismatch
	}
	if len(sSigs) != 1 {
		return "", fmt.Errorf("%w: expected exactly one signer", ErrMessageMismatch)
	}
	pub, err := DecodePublicKey(wallet)
	if err != nil {
		return "", err
	}
	payer, err := FeePayer(sMsg)
	if err != nil {
		return "", err
	}
	if !bytes.Equal(payer, pub) {
		return "", fmt.Errorf("%w: fee payer is not the wallet", ErrMessageMismatch)
	}
	if !ed25519.Verify(ed25519.PublicKey(pub), sMsg, sSigs[0]) {
		return "", ErrBadSignature
	}
	return EncodeBase58(sSigs[0]), nil
}

func readShortVec(b []byte) (value, length int, err error) {
	for i := 0; i < 3; i++ {
		if i >= len(b) {
			return 0, 0, ErrMalformedTransaction
		}
		value |= int(b[i]&0x7f) << (7 * i)
		if b[i]&0x80 == 0 {
			return value, i + 1, nil
		}
	}
	return 0, 0, ErrMalformedTransaction
}
