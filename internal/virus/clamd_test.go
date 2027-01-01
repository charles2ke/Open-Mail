package virus

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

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

func TestScanRequiresCompleteReply(t *testing.T) {
	for _, tc := range []struct {
		name, reply, want string
		hold, fails       bool
	}{
		{"complete clean", "stream: OK\x00", "", false, false},
		{"complete infected", "stream: Eicar-Test-Signature FOUND\x00", "Eicar-Test-Signature", false, false},
		{"truncated clean", "stream: OK", "", false, true},
		{"truncated infected", "stream: Eicar-Test-Signature FOUND", "", false, true},
		{"reply limit", strings.Repeat("x", 4096), "", false, true},
		{"timeout", "stream: OK", "", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			done := make(chan error, 1)
			release := make(chan struct{})
			go func() {
				conn, err := ln.Accept()
				if err != nil {
					done <- err
					return
				}
				defer conn.Close()
				_, err = io.ReadFull(conn, make([]byte, len("zINSTREAM\x00")+4))
				if err == nil {
					_, err = io.WriteString(conn, tc.reply)
				}
				if tc.hold && err == nil {
					<-release
				}
				done <- err
			}()
			c, err := NewClamd(ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			got, scanErr := c.Scan(ctx, nil)
			cancel()
			close(release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if got != tc.want || (scanErr != nil) != tc.fails {
				t.Fatalf("Scan = %q, %v; want %q, error %v", got, scanErr, tc.want, tc.fails)
			}
			if tc.name == "truncated clean" && !errors.Is(scanErr, io.EOF) {
				t.Errorf("truncated reply error = %v, want EOF", scanErr)
			}
		})
	}
}

func TestNewClamd(t *testing.T) {
	for addr, ok := range map[string]bool{"unix:/run/clamd.sock": true, "localhost:3310": true, "[::1]:3310": true, "unix:": false, "localhost": false} {
		if _, err := NewClamd(addr); (err == nil) != ok {
			t.Errorf("NewClamd(%q): %v", addr, err)
		}
	}
}
