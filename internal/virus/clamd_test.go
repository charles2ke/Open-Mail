package virus

import (
	"bytes"
	"context"
	"testing"

	"github.com/charles2ke/TitoMail/internal/virus/virustest"
)

func TestScan(t *testing.T) {
	c, err := NewClamd(virustest.Start(t, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	pad := bytes.Repeat([]byte("x"), chunkSize-10)
	for _, tc := range []struct {
		name, data, want string
		fails            bool
	}{
		{"clean", "hello", "", false},
		{"empty", "", "", false},
		{"infected", virustest.EICAR(), "Eicar-Test-Signature", false},
		{"across chunks", string(pad) + virustest.EICAR(), "Eicar-Test-Signature", false},
		{"too large", string(make([]byte, 2<<20)), "", true},
	} {
		got, err := c.Scan(context.Background(), []byte(tc.data))
		if got != tc.want || (err != nil) != tc.fails {
			t.Errorf("%s: %q, %v", tc.name, got, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Scan(ctx, nil); err == nil {
		t.Error("no error with a canceled context")
	}
}

func TestNewClamd(t *testing.T) {
	for addr, ok := range map[string]bool{"unix:/run/clamd.sock": true, "localhost:3310": true, "[::1]:3310": true, "unix:": false, "localhost": false} {
		if _, err := NewClamd(addr); (err == nil) != ok {
			t.Errorf("NewClamd(%q): %v", addr, err)
		}
	}
}
