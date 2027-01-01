package spam

import (
	"context"
	"errors"
	"net"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/charles2ke/TitoMail/internal/email"
)

func raw(subject, body, extra string) *email.Message {
	return email.Parse([]byte("From: Someone <someone@sender.test>\r\nTo: me@example.test\r\nSubject: " + subject +
		"\r\nDate: Mon, 02 Jan 2026 15:04:05 +0000\r\nMessage-ID: <1@sender.test>\r\n" + extra + "\r\n" + body + "\r\n"))
}

func samples(t *testing.T, name string) []*email.Message {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var out []*email.Message
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		subject, body, _ := strings.Cut(line, "|")
		out = append(out, raw(subject, body, ""))
	}
	return out
}

// Each sample is judged by a filter trained with all the others.
func TestProbabilityOnSamples(t *testing.T) {
	ham, junk := samples(t, "ham.txt"), samples(t, "spam.txt")
	score := func(left *email.Message) float64 {
		all := map[int64]Counts{}
		var total Counts
		for _, m := range ham {
			if m != left {
				total.Ham++
				for _, tok := range Tokens(m) {
					c := all[tok]
					c.Ham++
					all[tok] = c
				}
			}
		}
		for _, m := range junk {
			if m != left {
				total.Spam++
				for _, tok := range Tokens(m) {
					c := all[tok]
					c.Spam++
					all[tok] = c
				}
			}
		}
		found := map[int64]Counts{}
		for _, tok := range Tokens(left) {
			if c, ok := all[tok]; ok {
				found[tok] = c
			}
		}
		if !total.Ready() {
			t.Fatal("not enough samples")
		}
		return Probability(found, total)
	}
	for _, m := range ham {
		if p := score(m); BayesPoints(p) > 0 {
			t.Errorf("good mail %q: probability %.3f", m.Subject, p)
		}
		if n := Sum(Rules(m)); n > 0 {
			t.Errorf("good mail %q matches rules: %v", m.Subject, Rules(m))
		}
	}
	caught := 0
	for _, m := range junk {
		if p := score(m); BayesPoints(p) >= DefaultThreshold {
			caught++
		} else {
			t.Logf("missed %q: %.3f", m.Subject, p)
		}
	}
	if caught < len(junk)-1 {
		t.Errorf("caught %d of %d spam samples", caught, len(junk))
	}
}

func TestProbabilityWithoutKnowledge(t *testing.T) {
	if p := Probability(nil, Counts{}); p != 0.5 {
		t.Errorf("untrained = %v", p)
	}
	if p := Probability(map[int64]Counts{1: {}}, Counts{Spam: 10, Ham: 10}); p != 0.5 {
		t.Errorf("unknown words = %v", p)
	}
	// Very many clues must not overflow.
	many := map[int64]Counts{}
	for i := range int64(2000) {
		many[i] = Counts{Spam: 1000}
	}
	if p := Probability(many, Counts{Spam: 1000, Ham: 1000}); p < 0.99 || p > 1 {
		t.Errorf("many clues = %v", p)
	}
}

func TestRules(t *testing.T) {
	has := func(m *email.Message, name string) bool {
		return slices.ContainsFunc(Rules(m), func(h Hit) bool { return h.Name == name })
	}
	html := "Content-Type: text/html\r\n"
	for _, tc := range []struct {
		name string
		m    *email.Message
		want bool
	}{
		{"SUBJECT_ALL_CAPS", raw("CLAIM YOUR MONEY", "x", ""), true},
		{"SUBJECT_ALL_CAPS", raw("RE: FAQ", "x", ""), false},
		{"SPAM_PHRASES", raw("Hello", "You   have\r\nwon the inheritance fund", ""), true},
		{"LINK_TO_IP", raw("Hello", "see http://user@203.0.113.9:8080/x", ""), true},
		{"LINK_TO_IP", raw("Hello", "see https://example.com/203.0.113.9", ""), false},
		{"LINK_TEXT_OTHER_SITE", raw("Hello", `<a href="https://evil.test/login"><b>www.mybank.com</b></a>`, html), true},
		{"LINK_TEXT_OTHER_SITE", raw("Hello", `<a href="https://login.mybank.com/x">https://www.mybank.com/</a> <a href="https://evil.test">click</a>`, html), false},
		{"LINK_TEXT_OTHER_SITE", raw("Hello", `<a href="https://files.example.com/report">report.pdf</a> <a href="https://files.example.com/budget">budget.xlsx</a>`, html), false},
		{"LINK_TEXT_OTHER_SITE", raw("Hello", `<a href="https://evil.test/">mybank.CO.UK</a>`, html), true},
		{"LINK_TEXT_OTHER_SITE", raw("Hello", `<a href="https://evil.test/">unknown.notarealtld</a>`, html), false},
		{"ATTACHMENT_DISGUISED_PROGRAM", raw("Hello", "x", "Content-Type: application/octet-stream; name=\"invoice.pdf.exe\"\r\nContent-Disposition: attachment; filename=\"invoice.pdf.exe\"\r\n"), true},
		{"REPLY_TO_FREEMAIL", raw("Hello", "x", "Reply-To: boss@gmail.com\r\n"), true},
		{"FROM_NAME_OTHER_ADDRESS", email.Parse([]byte("From: \"service@bank.com\" <a@evil.test>\r\n\r\nx")), true},
	} {
		if has(tc.m, tc.name) != tc.want {
			t.Errorf("%s = %v, want %v (hits %v)", tc.name, !tc.want, tc.want, Rules(tc.m))
		}
	}
	m := email.Parse([]byte("From: a@b.test\r\n" + HeaderName + ": " + strings.Join(HeaderParts([]Hit{{"A", 1.5}, {"B", 2}}), "\r\n\t") + "\r\n\r\nx"))
	if n, ok := HeaderScore(m); !ok || n != 3.5 {
		t.Errorf("HeaderScore = %v, %v", n, ok)
	}
	if _, ok := HeaderScore(raw("x", "y", "")); ok {
		t.Error("score without a header")
	}
}

type fakeDNS map[string]string

func (f fakeDNS) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if a, ok := f[host]; ok {
		return []net.IPAddr{{IP: net.ParseIP(a)}}, nil
	}
	return nil, errors.New("not found")
}

func TestBlocklists(t *testing.T) {
	res := fakeDNS{
		"9.113.0.203.a.test": "127.0.0.2",
		"9.113.0.203.b.test": "127.255.255.254",
		"9.113.0.203.d.test": "93.184.216.34",
		"1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.a.test": "127.0.0.4",
	}
	zones := []string{"a.test", "b.test", "c.test", "d.test"}
	for ip, want := range map[string]float64{"203.0.113.9": 3, "2001:db8::1": 3, "203.0.113.10": 0, "10.0.0.1": 0, "127.0.0.1": 0} {
		if got := Sum(Blocklists(context.Background(), res, net.ParseIP(ip), zones)); got != want {
			t.Errorf("%s = %v, want %v", ip, got, want)
		}
	}
}
