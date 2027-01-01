package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/charles2ke/TitoMail/internal/store"
	"github.com/charles2ke/TitoMail/internal/virus"
	"github.com/charles2ke/TitoMail/internal/virus/virustest"
)

func TestQuarantineAPI(t *testing.T) {
	ctx := context.Background()
	scanner, err := virus.NewClamd(virustest.Start(t, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	e := newEnvScanner(t, Options{}, scanner)
	e.user("admin@example.com", true)
	me := e.user("me@example.com", false)
	c, a := e.login("me@example.com"), e.login("admin@example.com")

	for _, extra := range []map[string]any{{}, {"secure": map[string]any{"password": "a long secret", "expires_days": 7}}} {
		req := map[string]any{"to": []map[string]string{{"address": "admin@example.com"}}, "subject": "x", "html": virustest.EICAR()}
		for k, v := range extra {
			req[k] = v
		}
		var resp struct{ Error string }
		if code := c.do("POST", "/api/send", req, &resp); code != 422 {
			t.Errorf("sending malware (%v): status %d %q, want 422", extra, code, resp.Error)
		}
	}
	if queue, _ := e.st.ListQueue(ctx, 0); len(queue) != 0 {
		t.Errorf("%d queued messages", len(queue))
	}

	for range 2 {
		err := e.st.AddQuarantined(ctx, &store.Quarantined{Virus: "Eicar", MailFrom: "x@y.test", Recipients: []string{"me@example.com"},
			Subject: "Bad", Data: []byte("From: x@y.test\r\nSubject: Bad\r\n\r\nx\r\n")})
		if err != nil {
			t.Fatal(err)
		}
	}
	if code := c.do("GET", "/api/admin/quarantine", nil, nil); code != 403 {
		t.Errorf("status %d, want 403", code)
	}
	var list struct {
		Scanner  bool
		Messages []store.Quarantined
	}
	a.must("GET", "/api/admin/quarantine", nil, &list)
	if !list.Scanner || len(list.Messages) != 2 {
		b, _ := json.Marshal(list)
		t.Fatalf("list: %s", b)
	}
	a.must("POST", "/api/admin/quarantine/1/release", nil, nil)
	a.must("DELETE", "/api/admin/quarantine/2", nil, nil)
	if code := a.do("DELETE", "/api/admin/quarantine/2", nil, nil); code != 404 {
		t.Errorf("status %d, want 404", code)
	}
	e.d.ProcessQueue(ctx)
	inbox, _ := e.st.MailboxBySpecial(ctx, me.ID, store.SpecialInbox)
	if msgs, _ := e.st.AllMessagesInMailbox(ctx, inbox.ID); len(msgs) != 1 {
		t.Errorf("%d messages delivered, want the released one", len(msgs))
	}
}
