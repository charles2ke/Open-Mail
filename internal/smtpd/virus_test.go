package smtpd

import (
	"context"
	"errors"
	"testing"

	"github.com/charles2ke/TitoMail/internal/delivery"
	"github.com/charles2ke/TitoMail/internal/store"
	"github.com/charles2ke/TitoMail/internal/virus"
	"github.com/charles2ke/TitoMail/internal/virus/virustest"
	"github.com/emersion/go-sasl"
)

type brokenScanner struct{}

func (brokenScanner) Scan(context.Context, []byte) (string, error) { return "", errors.New("down") }

func infected(from, to string) []byte {
	return append(message(from, to, "Invoice", ""), virustest.EICAR()+"\r\n"...)
}

func TestVirusQuarantine(t *testing.T) {
	ctx := context.Background()
	scanner, err := virus.NewClamd(virustest.Start(t, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	e := setupDelivery(t, true, delivery.Options{VirusScanner: scanner})
	both := []string{"alice@example.test", "bob@example.test"}
	if err := transact(e.mx, nil, "x@sender.test", both, message("x@sender.test", both[0], "Clean", "")); err != nil {
		t.Fatal(err)
	}
	if err := transact(e.mx, nil, "x@sender.test", both, infected("x@sender.test", both[0])); err != nil {
		t.Fatal(err)
	}
	if n := len(e.mailbox(t, e.alice, store.SpecialInbox)); n != 1 {
		t.Fatalf("%d messages in the inbox, want only the clean one", n)
	}
	list, err := e.st.ListQuarantine(ctx, 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("quarantine: %v, %v", list, err)
	}
	q := list[0]
	if q.Virus != "Eicar-Test-Signature" || q.MailFrom != "x@sender.test" || q.Subject != "Invoice" || len(q.Recipients) != 2 || q.Size == 0 {
		t.Errorf("quarantined: %+v", q)
	}

	if _, err := e.st.ReleaseQuarantined(ctx, q.ID); err != nil {
		t.Fatal(err)
	}
	e.d.ProcessQueue(ctx)
	for _, u := range []*store.User{e.alice, e.bob} {
		if n := len(e.mailbox(t, u, store.SpecialInbox)); n != 2 {
			t.Errorf("%s has %d messages after the release, want 2", u.Email, n)
		}
	}
	if _, err := e.st.ReleaseQuarantined(ctx, q.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("second release: %v", err)
	}

	// Users get an error for malware they send.
	auth := sasl.NewPlainClient("", "alice@example.test", "correct horse")
	wantCode(t, transact(e.sub, auth, "alice@example.test", []string{"bob@example.test"}, infected("alice@example.test", "bob@example.test")), 550, "5.7.1")
	if queue, _ := e.st.ListQueue(ctx, 0); len(queue) != 0 {
		t.Errorf("%d queued messages", len(queue))
	}
}

func TestVirusScannerDown(t *testing.T) {
	msg := message("x@sender.test", "alice@example.test", "Hi", "")
	for _, open := range []bool{false, true} {
		e := setupDelivery(t, true, delivery.Options{VirusScanner: brokenScanner{}, VirusFailOpen: open})
		in := transact(e.mx, nil, "x@sender.test", []string{"alice@example.test"}, msg)
		auth := sasl.NewPlainClient("", "alice@example.test", "correct horse")
		out := transact(e.sub, auth, "alice@example.test", []string{"bob@example.test"}, message("alice@example.test", "bob@example.test", "Hi", ""))
		if open {
			if in != nil || out != nil {
				t.Errorf("fail open: %v, %v", in, out)
			}
			continue
		}
		wantCode(t, in, 451, "")
		wantCode(t, out, 451, "")
	}
}
