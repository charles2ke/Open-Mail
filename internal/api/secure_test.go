package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/charles2ke/TitoMail/internal/auth"
	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/store"
)

var secureLink = regexp.MustCompile(`https://mail\.example\.test/secure/([A-Za-z0-9_-]{43})`)

// sendSecure sends a secure message from c to bob@example.test and returns
// the link token from the notification bob receives, and the Sent copy.
func sendSecure(t *testing.T, e *env, c *client, bob *client, opts map[string]any, attachments ...map[string]any) (string, int64) {
	t.Helper()
	msg := map[string]any{
		"to":      []email.Address{{Name: "Bob", Address: "bob@example.test"}},
		"subject": "Contract",
		"html":    `<p>The secret code is <b>tangerine-42</b></p>`,
		"secure":  opts,
	}
	if len(attachments) > 0 {
		msg["attachments"] = attachments
	}
	var sent struct {
		MessageID int64 `json:"message_id"`
	}
	c.must("POST", "/api/send", msg, &sent)
	e.d.ProcessQueue(context.Background())
	res := bob.list(fmt.Sprintf("view=mailbox&mailbox=%d", bob.mailbox(store.SpecialInbox).ID))
	var thread struct {
		Messages []*store.Message `json:"messages"`
	}
	bob.must("GET", fmt.Sprintf("/api/threads/%d", res.Conversations[0].ThreadID), nil, &thread)
	raw := bob.request("GET", fmt.Sprintf("/api/messages/%d/raw", thread.Messages[len(thread.Messages)-1].ID), nil, "")
	data, err := io.ReadAll(raw.Body)
	raw.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	p := email.Parse(data)
	if strings.Contains(string(data), "tangerine") || strings.Contains(string(data), "notes.txt") || len(p.Attachments) != 0 {
		t.Fatalf("notification leaks the message:\n%s", data)
	}
	if p.Subject != "Contract" || !strings.Contains(p.Text, "Password hint: our pet") {
		t.Fatalf("notification: %q %q", p.Subject, p.Text)
	}
	m := secureLink.FindStringSubmatch(p.Text)
	if m == nil {
		t.Fatalf("no link in notification: %q", p.Text)
	}
	return m[1], sent.MessageID
}

type secureView struct {
	From         email.Address   `json:"from"`
	Subject      string          `json:"subject"`
	Hint         string          `json:"hint"`
	ExpiresAt    time.Time       `json:"expires_at"`
	AttemptsLeft int             `json:"attempts_left"`
	To           []email.Address `json:"to"`
	Body         email.Rendered  `json:"body"`
	Attachments  []struct {
		Filename string `json:"filename"`
		Data     []byte `json:"data"`
	} `json:"attachments"`
}

func TestSecureMessages(t *testing.T) {
	e := newEnv(t, Options{PublicURL: "https://mail.example.test/"})
	e.user("alice@example.test", false)
	e.user("bob@example.test", false)
	alice, bob := e.login("alice@example.test"), e.login("bob@example.test")
	alice.setUndo(0)
	anon := e.client()

	for _, bad := range []map[string]any{
		{"password": "short"},
		{"password": "long enough", "hint": "it is long enough"},
		{"password": "long enough", "expires_days": 31},
	} {
		code := alice.do("POST", "/api/send", map[string]any{"to": []email.Address{{Address: "bob@example.test"}}, "secure": bad}, nil)
		if code != http.StatusBadRequest {
			t.Fatalf("secure options %v: %d", bad, code)
		}
	}

	up := alice.upload("notes.txt", "text/plain", []byte("attached notes"))
	token, sentID := sendSecure(t, e, alice, bob, map[string]any{"password": "blue whale 77", "hint": "our pet", "expires_days": 3},
		map[string]any{"upload_id": up.ID})

	// The sender sees the status of the secure message.
	var mv struct {
		Body   email.Rendered      `json:"body"`
		Secure *store.SecureStatus `json:"secure"`
	}
	alice.must("GET", fmt.Sprintf("/api/messages/%d", sentID), nil, &mv)
	if mv.Secure == nil || mv.Secure.OpenedAt != nil || !strings.Contains(mv.Body.Document, "tangerine-42") ||
		time.Until(mv.Secure.ExpiresAt) < 71*time.Hour || time.Until(mv.Secure.ExpiresAt) > 73*time.Hour {
		t.Fatalf("sent copy: %+v", mv)
	}

	// Anyone with the link sees who sent it, but not the message.
	var info secureView
	anon.must("GET", "/api/secure/"+token, nil, &info)
	if info.From.Address != "alice@example.test" || info.Subject != "Contract" || info.Hint != "our pet" ||
		info.AttemptsLeft != maxSecureAttempts || info.Body.Document != "" {
		t.Fatalf("info: %+v", info)
	}
	for _, bad := range []string{"nope", strings.Repeat("A", 43)} {
		if code := anon.do("GET", "/api/secure/"+bad, nil, nil); code != http.StatusNotFound {
			t.Fatalf("GET %s: %d", bad, code)
		}
		if code := anon.do("POST", "/api/secure/"+bad+"/open", map[string]string{"password": "blue whale 77"}, nil); code != http.StatusNotFound {
			t.Fatalf("open %s: %d", bad, code)
		}
	}

	// A form post (possibly cross-site) is refused.
	resp := anon.request("POST", "/api/secure/"+token+"/open", strings.NewReader("******"), "application/x-www-form-urlencoded")
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("form post: %d", resp.StatusCode)
	}

	// Wrong passwords count down.
	if code := anon.do("POST", "/api/secure/"+token+"/open", map[string]string{"password": "blue whale 78"}, nil); code != http.StatusForbidden {
		t.Fatalf("wrong password: %d", code)
	}
	anon.must("GET", "/api/secure/"+token, nil, &info)
	if info.AttemptsLeft != maxSecureAttempts-1 {
		t.Fatalf("attempts left: %+v", info)
	}

	var open secureView
	anon.must("POST", "/api/secure/"+token+"/open", map[string]string{"password": "blue whale 77"}, &open)
	if !strings.Contains(open.Body.Document, "tangerine-42") || len(open.To) != 1 || open.To[0].Address != "bob@example.test" ||
		len(open.Attachments) != 1 || open.Attachments[0].Filename != "notes.txt" || string(open.Attachments[0].Data) != "attached notes" {
		t.Fatalf("opened: %+v", open)
	}
	alice.must("GET", fmt.Sprintf("/api/messages/%d", sentID), nil, &mv)
	if mv.Secure == nil || mv.Secure.OpenedAt == nil || mv.Secure.FailedAttempts != 1 {
		t.Fatalf("status after opening: %+v", mv.Secure)
	}

	// Revoking stops the link from working; only the sender can revoke.
	if code := bob.do("POST", fmt.Sprintf("/api/messages/%d/secure/revoke", sentID), nil, nil); code != http.StatusNotFound {
		t.Fatalf("revoke by someone else: %d", code)
	}
	alice.must("POST", fmt.Sprintf("/api/messages/%d/secure/revoke", sentID), nil, nil)
	if code := anon.do("POST", "/api/secure/"+token+"/open", map[string]string{"password": "blue whale 77"}, nil); code != http.StatusNotFound {
		t.Fatalf("open after revoking: %d", code)
	}
	mv.Secure = nil
	alice.must("GET", fmt.Sprintf("/api/messages/%d", sentID), nil, &mv)
	if mv.Secure != nil {
		t.Fatalf("status after revoking: %+v", mv.Secure)
	}
}

func TestSecureMessageAttempts(t *testing.T) {
	e := newEnv(t, Options{PublicURL: "https://mail.example.test"})
	e.user("alice@example.test", false)
	e.user("bob@example.test", false)
	alice, bob := e.login("alice@example.test"), e.login("bob@example.test")
	alice.setUndo(0)
	anon := e.client()
	opts := map[string]any{"password": "blue whale 77", "hint": "our pet"}

	// Attempts on a link are throttled.
	token, _ := sendSecure(t, e, alice, bob, opts)
	for i := range secureLimitPerLink + 1 {
		code := anon.do("POST", "/api/secure/"+token+"/open", map[string]string{"password": "wrong"}, nil)
		if want := http.StatusForbidden; i == secureLimitPerLink {
			want = http.StatusTooManyRequests
			if code != want {
				t.Fatalf("attempt %d: %d, want %d", i, code, want)
			}
		} else if code != want {
			t.Fatalf("attempt %d: %d, want %d", i, code, want)
		}
	}
	// Even the right password is refused while throttled.
	if code := anon.do("POST", "/api/secure/"+token+"/open", map[string]string{"password": "blue whale 77"}, nil); code != http.StatusTooManyRequests {
		t.Fatalf("right password while throttled: %d", code)
	}

	// Without throttling, too many wrong passwords delete the message.
	e.api.secureLimits = secureLimits{byIP: auth.NewLimiter(100, time.Minute), byLink: auth.NewLimiter(100, time.Minute)}
	for i := secureLimitPerLink; i < maxSecureAttempts; i++ {
		code := anon.do("POST", "/api/secure/"+token+"/open", map[string]string{"password": "wrong"}, nil)
		if want := http.StatusForbidden; i == maxSecureAttempts-1 {
			if code != http.StatusGone {
				t.Fatalf("last attempt: %d", code)
			}
		} else if code != want {
			t.Fatalf("attempt %d: %d", i, code)
		}
	}
	if code := anon.do("POST", "/api/secure/"+token+"/open", map[string]string{"password": "blue whale 77"}, nil); code != http.StatusNotFound {
		t.Fatalf("right password after deletion: %d", code)
	}
}

func TestSecureMessageUndo(t *testing.T) {
	e := newEnv(t, Options{PublicURL: "https://mail.example.test"})
	e.user("alice@example.test", false)
	e.user("bob@example.test", false)
	alice := e.login("alice@example.test")
	var res struct {
		QueueID   int64 `json:"queue_id"`
		MessageID int64 `json:"message_id"`
	}
	alice.must("POST", "/api/send", map[string]any{"to": []email.Address{{Address: "bob@example.test"}}, "subject": "Oops",
		"html": "<p>secret</p>", "secure": map[string]any{"password": "blue whale 77"}}, &res)
	ctx := context.Background()
	if st, err := e.st.SecureStatusForSent(ctx, alice.userID(), res.MessageID); err != nil || st == nil {
		t.Fatalf("status before undo: %+v %v", st, err)
	}
	alice.must("POST", fmt.Sprintf("/api/messages/%d/secure/revoke", res.MessageID), nil, nil)
	var cancel struct {
		DraftID int64 `json:"draft_id"`
		Secure  bool  `json:"secure"`
	}
	alice.must("POST", fmt.Sprintf("/api/outbox/%d/cancel", res.QueueID), nil, &cancel)
	if cancel.DraftID == 0 || !cancel.Secure {
		t.Fatalf("cancel = %+v, want a draft marked secure", cancel)
	}
	var draft composeState
	alice.must("GET", fmt.Sprintf("/api/drafts/%d", cancel.DraftID), nil, &draft)
	if !draft.SecureDraft || draft.Secure != nil {
		t.Fatalf("recovered draft: %+v", draft)
	}
	var saved struct {
		DraftID int64 `json:"draft_id"`
	}
	alice.must("POST", "/api/drafts", draft, &saved)
	var reopened composeState
	alice.must("GET", fmt.Sprintf("/api/drafts/%d", saved.DraftID), nil, &reopened)
	if !reopened.SecureDraft || reopened.Secure != nil {
		t.Fatalf("reopened draft: %+v", reopened)
	}
	if st, err := e.st.SecureStatusForSent(ctx, alice.userID(), res.MessageID); err != nil || st != nil {
		t.Fatalf("status after undo: %+v %v", st, err)
	}
}
