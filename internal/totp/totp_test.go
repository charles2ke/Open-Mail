package totp

import (
	"testing"
	"time"
)

// The SHA-1 test vectors of RFC 6238, appendix B, cut to six digits.
func TestRFC6238Vectors(t *testing.T) {
	secret := encoding.EncodeToString([]byte("12345678901234567890"))
	for unix, want := range map[int64]string{
		59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037", 20000000000: "353130",
	} {
		if got, err := Code(secret, Step(time.Unix(unix, 0))); err != nil || got != want {
			t.Errorf("code at %d = %q, %v; want %q", unix, got, err, want)
		}
	}
}

func TestMatchWindowAndReplay(t *testing.T) {
	secret, now := NewSecret(), time.Unix(1_900_000_000, 0)
	cur := Step(now)
	for d := int64(-3); d <= 3; d++ {
		code, err := Code(secret, cur+d)
		if err != nil {
			t.Fatal(err)
		}
		step, ok := Match(secret, code, now, 0)
		if want := d >= -1 && d <= 1; ok != want || (ok && step != cur+d) {
			t.Errorf("offset %d: step %d, %v", d, step, ok)
		}
		if _, ok := Match(secret, code, now, cur+d); ok {
			t.Errorf("offset %d: a used code was accepted again", d)
		}
	}
}
