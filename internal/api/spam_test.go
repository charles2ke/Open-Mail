package api

import (
	"context"
	"fmt"
	"testing"

	"github.com/charles2ke/TitoMail/internal/store"
)

func TestSpamFilterAPI(t *testing.T) {
	e := newEnv(t, Options{})
	e.user("admin@example.com", true)
	u := e.user("me@example.com", false)
	ctx := context.Background()
	for _, special := range []string{store.SpecialJunk, store.SpecialInbox} {
		mb, err := e.st.MailboxBySpecial(ctx, u.ID, special)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 12 {
			raw := fmt.Sprintf("From: a@b.test\r\nSubject: %s %d\r\n\r\nbody\r\n", special, i)
			nm := store.NewMessage{UserID: u.ID, MailboxID: mb.ID, Raw: []byte(raw)}
			if i < 11 {
				nm.Flags = []string{store.FlagSeen}
			}
			if _, err := e.st.InsertMessage(ctx, nm); err != nil {
				t.Fatal(err)
			}
		}
	}
	c := e.login("me@example.com")
	var v spamFilterView
	c.must("GET", "/api/spam", nil, &v, 200)
	if v.Spam != 0 || v.Ready || !v.Enabled {
		t.Errorf("untrained: %+v", v)
	}
	// Unread mail in the inbox isn't an example of good mail.
	for range 2 {
		c.must("POST", "/api/spam/train", nil, &v, 200)
		if v.Spam != 12 || v.Ham != 11 || !v.Ready {
			t.Errorf("trained: %+v", v)
		}
	}
	c.must("DELETE", "/api/spam", nil, &v, 200)
	if v.Spam != 0 || v.Ham != 0 || v.Ready {
		t.Errorf("reset: %+v", v)
	}
	c.must("PUT", "/api/admin/spam", store.SpamSettings{Enabled: true, Threshold: 7}, nil, 403)

	a := e.login("admin@example.com")
	var set store.SpamSettings
	a.must("GET", "/api/admin/spam", nil, &set, 200)
	if !set.Enabled || set.Threshold != 5 {
		t.Errorf("defaults: %+v", set)
	}
	a.must("PUT", "/api/admin/spam", store.SpamSettings{Enabled: true, Threshold: 21}, nil, 400)
	a.must("PUT", "/api/admin/spam", store.SpamSettings{Enabled: false, Threshold: 7.5}, nil, 200)
	a.must("GET", "/api/admin/spam", nil, &set, 200)
	if set.Enabled || set.Threshold != 7.5 {
		t.Errorf("saved: %+v", set)
	}
}
