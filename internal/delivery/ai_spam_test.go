package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/store"
)

type fixedSpamClassifier struct {
	spam       bool
	confidence float64
	err        error
	calls      int
}

func (c *fixedSpamClassifier) Classify(_ context.Context, _ *email.Message) (bool, float64, error) {
	c.calls++
	return c.spam, c.confidence, c.err
}

func TestDeliverLocalAISpamRouting(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	u := newUser(t, st, "alice@example.test")
	classifier := &fixedSpamClassifier{spam: true, confidence: 0.97}
	d := New(st, Options{SpamClassifier: classifier})
	deliver := func(subject, from string) *store.Message {
		t.Helper()
		raw := msg(from, u.Email, subject, "", "message body")
		parsed := email.Parse(raw)
		spam := d.ShouldClassifySpam(ctx, u, parsed) && d.ClassifySpam(ctx, parsed)
		m, err := d.DeliverLocal(ctx, u, &Inbound{Raw: raw, Parsed: parsed, Spam: spam})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	if got := deliver("likely spam", "sender@outside.test"); mailboxOf(t, st, u, got) != store.SpecialJunk {
		t.Fatalf("high-confidence spam went to %q", mailboxOf(t, st, u, got))
	}
	classifier.confidence = 0.94
	if got := deliver("uncertain", "sender@outside.test"); mailboxOf(t, st, u, got) != store.SpecialInbox {
		t.Fatalf("below-threshold verdict went to %q", mailboxOf(t, st, u, got))
	}
	classifier.confidence = 1
	if err := st.SetSenderPref(ctx, u.ID, "friend@outside.test", store.SenderTrusted); err != nil {
		t.Fatal(err)
	}
	calls := classifier.calls
	if got := deliver("trusted sender", "friend@outside.test"); mailboxOf(t, st, u, got) != store.SpecialInbox {
		t.Fatalf("trusted sender went to %q", mailboxOf(t, st, u, got))
	}
	if classifier.calls != calls {
		t.Fatal("classifier was called for a trusted sender")
	}

	if _, err := st.SaveFilter(ctx, u.ID, &store.Filter{Name: "not junk", Enabled: true,
		Criteria: store.FilterCriteria{Subject: "never spam"}, Actions: store.FilterActions{NeverSpam: true}}); err != nil {
		t.Fatal(err)
	}
	calls = classifier.calls
	if got := deliver("never spam please", "sender@outside.test"); mailboxOf(t, st, u, got) != store.SpecialInbox {
		t.Fatalf("Never Spam filter message went to %q", mailboxOf(t, st, u, got))
	}
	if classifier.calls != calls {
		t.Fatal("classifier was called for a Never Spam filter match")
	}

	classifier.err = errors.New("unavailable")
	if got := deliver("classifier unavailable", "sender@elsewhere.test"); mailboxOf(t, st, u, got) != store.SpecialInbox {
		t.Fatalf("classifier failure routed to %q", mailboxOf(t, st, u, got))
	}
}

func TestOpenAISpamClassifier(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") ||
			strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") == "" {
			t.Errorf("request method/auth: %s %q", r.Method, r.Header.Get("Authorization"))
		}
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if req.Model != "test-model" || len(req.Messages) != 2 || !strings.Contains(req.Messages[1].Content, "offer") {
			t.Errorf("request payload: %+v", req)
		}
		w.Header().Set("Content-Type", "application/json")
		response, err := json.Marshal(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{
				"content": "```json\n{\"spam\":true,\"confidence\":0.98}\n```",
			}}},
		})
		if err != nil {
			t.Error(err)
		}
		_, _ = w.Write(response)
	}))
	defer server.Close()

	classifier := NewOpenAISpamClassifier(server.URL, "test-model", "test-key")
	spam, confidence, err := classifier.Classify(context.Background(), email.Parse([]byte(
		"From: sender@example.test\r\nTo: user@example.test\r\nSubject: Special offer\r\nContent-Type: text/plain\r\n\r\nA limited offer\r\n")))
	if err != nil || !spam || confidence != 0.98 {
		t.Fatalf("Classify() = %v, %v, %v", spam, confidence, err)
	}
}

func TestOpenAISpamClassifierRejectsInvalidResponses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{name: "provider error", status: http.StatusServiceUnavailable, body: `{}`},
		{name: "invalid json", status: http.StatusOK, body: `{"choices":[{"message":{"content":"not json"}}]}`},
		{name: "invalid confidence", status: http.StatusOK, body: `{"choices":[{"message":{"content":"{\"spam\":true,\"confidence\":2}"}}]}`},
		{name: "oversized response", status: http.StatusOK, body: strings.Repeat("x", aiSpamResponseLimit+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			classifier := NewOpenAISpamClassifier(server.URL, "test-model", "")
			if _, _, err := classifier.Classify(context.Background(), email.Parse([]byte("Subject: test\r\n\r\nbody"))); err == nil {
				t.Fatal("Classify() succeeded for invalid provider response")
			}
		})
	}
}
