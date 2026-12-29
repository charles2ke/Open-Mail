// Package totp implements time-based one-time passwords (RFC 6238) with the
// parameters every authenticator app supports: SHA-1, 6 digits, 30 seconds.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Period is how long each code is shown.
const Period = 30 * time.Second

var encoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSecret returns a random 160-bit secret in base32.
func NewSecret() string {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return encoding.EncodeToString(b)
}

// Step returns the number of the time step that contains t.
func Step(t time.Time) int64 { return t.Unix() / int64(Period/time.Second) }

// Code returns the code of a time step.
func Code(secret string, step int64) (string, error) {
	key, err := encoding.DecodeString(strings.ToUpper(strings.ReplaceAll(secret, " ", "")))
	if err != nil {
		return "", fmt.Errorf("totp secret: %w", err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	v := binary.BigEndian.Uint32(sum[sum[len(sum)-1]&0xf:]) & 0x7fffffff
	return fmt.Sprintf("%06d", v%1_000_000), nil
}

// Match returns the time step that code belongs to. The steps before and
// after the current one are accepted too, as clocks differ, but only steps
// later than after, so that a code cannot be used twice.
func Match(secret, code string, now time.Time, after int64) (int64, bool) {
	cur := Step(now)
	match := int64(0)
	for step := cur - 1; step <= cur+1; step++ {
		want, err := Code(secret, step)
		if err != nil {
			return 0, false
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 && step > after && match == 0 {
			match = step
		}
	}
	return match, match != 0
}

// URL returns the otpauth URL that authenticator apps read from a QR code.
func URL(secret, issuer, account string) string {
	q := "secret=" + secret + "&issuer=" + url.PathEscape(issuer)
	return "otpauth://totp/" + url.PathEscape(issuer) + ":" + url.PathEscape(account) + "?" + q
}
