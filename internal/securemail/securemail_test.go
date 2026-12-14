package securemail

import (
	"bytes"
	"errors"
	"testing"
)

func TestSealOpen(t *testing.T) {
	token := NewToken()
	if !ValidToken(token) || ValidToken(token[1:]) || ValidToken("not a token!") {
		t.Fatalf("ValidToken(%q)", token)
	}
	if ID(token) == ID(NewToken()) || len(ID(token)) != 64 {
		t.Fatalf("ID: %q", ID(token))
	}
	msg := []byte("Subject: hi\r\n\r\nThe secret is 42.\r\n")
	s, err := Seal(token, "correct horse", msg)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(s.Data, []byte("secret")) || len(s.Salt) != saltLen {
		t.Fatalf("sealed: %+v", s)
	}
	got, err := Open(token, "correct horse", s)
	if err != nil || !bytes.Equal(got, msg) {
		t.Fatalf("open: %q %v", got, err)
	}
	if _, err := Open(token, "wrong horse", s); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	// The password alone is not enough: the key also depends on the token.
	if _, err := Open(NewToken(), "correct horse", s); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("wrong token: %v", err)
	}
	// Sealing the same message twice gives different results.
	s2, err := Seal(token, "correct horse", msg)
	if err != nil || bytes.Equal(s.Data, s2.Data) || bytes.Equal(s.Salt, s2.Salt) {
		t.Fatalf("second seal: %v", err)
	}
	tampered := *s
	tampered.Data = append([]byte{}, s.Data...)
	tampered.Data[0] ^= 1
	if _, err := Open(token, "correct horse", &tampered); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("tampered: %v", err)
	}
	if _, err := Open(token, "correct horse", &Sealed{Salt: s.Salt, Nonce: s.Nonce, Data: s.Data}); err == nil {
		t.Fatal("missing parameters accepted")
	}
}
