// Package domain contains pure webhook signing and destination validation
// rules. It has no infrastructure dependencies.
package domain

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// Signature is the Nexo-Signature header value.
type Signature struct {
	Timestamp int64
	V1        string
}

// Sign computes HMAC-SHA256 over "<timestamp>.<body>".
func Sign(secret []byte, timestamp int64, body []byte) Signature {
	mac := hmac.New(sha256.New, secret)
	_, _ = fmt.Fprintf(mac, "%d.", timestamp)
	_, _ = mac.Write(body)
	return Signature{Timestamp: timestamp, V1: hex.EncodeToString(mac.Sum(nil))}
}

// Verify checks the timestamp tolerance and HMAC in constant time.
func Verify(secret []byte, timestamp int64, body []byte, sig Signature, now time.Time, tolerance time.Duration) error {
	if timestamp != sig.Timestamp {
		return errors.New("webhook signature timestamp mismatch")
	}
	delta := now.Unix() - timestamp
	if delta < 0 {
		delta = -delta
	}
	if time.Duration(delta)*time.Second > tolerance {
		return errors.New("webhook signature timestamp outside tolerance")
	}
	expected := Sign(secret, timestamp, body)
	if !hmac.Equal([]byte(expected.V1), []byte(sig.V1)) {
		return errors.New("webhook signature mismatch")
	}
	return nil
}
