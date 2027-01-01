package delivery

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-msgauth/dkim"
	gosmtp "github.com/emersion/go-smtp"

	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/store"
)

func init() { store.PasswordCost = 4 }

type fakeResolver struct {
	mx  map[string][]*net.MX
	ips map[string][]net.IPAddr
	txt map[string][]string
}

func notFound(name string) error {
	return &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func (r *fakeResolver) LookupMX(_ context.Context, name string) ([]*net.MX, error) {
	if v, ok := r.mx[strings.TrimSuffix(name, ".")]; ok {
		return v, nil
	}
	return nil, notFound(name)
}

func (r *fakeResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if v, ok := r.ips[strings.TrimSuffix(host, ".")]; ok {
		return v, nil
	}
	return nil, notFound(host)
}

func (r *fakeResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	if v, ok := r.txt[strings.TrimSuffix(name, ".")]; ok {
		return v, nil
	}
	return nil, notFound(name)
}

func (r *fakeResolver) LookupAddr(context.Context, string) ([]string, error) {
	return nil, notFound("addr")
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "mail.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func newUser(t *testing.T, st *store.Store, addr string) *store.User {
	t.Helper()
	ctx := context.Background()
	if d := email.DomainOf(addr); !st.IsLocalDomain(ctx, d) {
		if _, err := st.CreateDomain(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	u, err := st.CreateUser(ctx, store.NewUser{Email: addr, Password: "correct horse", DisplayName: strings.Split(addr, "@")[0]})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func msg(from, to, subject, extra, body string) []byte {
	return []byte(fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: <%d@test>\r\nDate: Mon, 02 Jan 2006 15:04:05 +0000\r\n%s"+
		"Content-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n", from, to, subject, time.Now().UnixNano(), extra, body))
}

type recordingVirusScanner struct {
	scans  [][]byte
	detect string
	err    error
	errOn  int
}

func (s *recordingVirusScanner) Scan(_ context.Context, raw []byte) (string, error) {
	s.scans = append(s.scans, bytes.Clone(raw))
	if s.err != nil && (s.errOn == 0 || s.errOn == len(s.scans)) {
		return "", s.err
	}
	if s.detect != "" && bytes.Contains(raw, []byte(s.detect)) {
		return "test malware", nil
	}
	return "", nil
}

func mailboxOf(t *testing.T, st *store.Store, u *store.User, m *store.Message) string {
	t.Helper()
	mb, err := st.GetMailbox(context.Background(), u.ID, m.MailboxID)
	if err != nil {
		t.Fatal(err)
	}
	return mb.SpecialUse
}

func TestDeliverLocalRules(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	d := New(st, Options{Hostname: "mx.example.test"})
	u := newUser(t, st, "alice@example.test")

	label, err := st.CreateLabel(ctx, u.ID, "News", "#336699")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveFilter(ctx, u.ID, &store.Filter{Name: "news", Enabled: true,
		Criteria: store.FilterCriteria{From: "news@"},
		Actions:  store.FilterActions{SkipInbox: true, MarkRead: true, LabelID: label.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSenderPref(ctx, u.ID, "spammer@bad.test", store.SenderBlocked); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSenderPref(ctx, u.ID, "@friends.test", store.SenderTrusted); err != nil {
		t.Fatal(err)
	}

	deliver := func(from string, spam bool) *store.Message {
		t.Helper()
		m, err := d.DeliverLocal(ctx, u, &Inbound{Raw: msg(from, "alice@example.test", "hi", "", "hello"), MailFrom: from, Spam: spam})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	if m := deliver("bob@other.test", false); mailboxOf(t, st, u, m) != store.SpecialInbox || m.Seen {
		t.Errorf("plain message: mailbox %q seen %v", mailboxOf(t, st, u, m), m.Seen)
	}
	m := deliver("news@shop.test", false)
	if mailboxOf(t, st, u, m) != store.SpecialArchive || !m.Seen || len(m.Labels) != 1 || m.Labels[0] != label.ID {
		t.Errorf("filtered message: mailbox %q seen %v labels %v", mailboxOf(t, st, u, m), m.Seen, m.Labels)
	}
	if m := deliver("spammer@bad.test", false); mailboxOf(t, st, u, m) != store.SpecialJunk {
		t.Errorf("blocked sender delivered to %q", mailboxOf(t, st, u, m))
	}
	if m := deliver("x@unknown.test", true); mailboxOf(t, st, u, m) != store.SpecialJunk {
		t.Errorf("spam delivered to %q", mailboxOf(t, st, u, m))
	}
	if m := deliver("pal@friends.test", true); mailboxOf(t, st, u, m) != store.SpecialInbox {
		t.Errorf("trusted sender's message delivered to %q", mailboxOf(t, st, u, m))
	}

	quota := int64(1)
	if err := st.UpdateUser(ctx, u.ID, store.UserUpdate{QuotaBytes: &quota}); err != nil {
		t.Fatal(err)
	}
	u, _ = st.GetUser(ctx, u.ID)
	if _, err := d.DeliverLocal(ctx, u, &Inbound{Raw: msg("bob@other.test", "alice@example.test", "big", "", "x")}); !errors.Is(err, store.ErrQuotaExceeded) {
		t.Errorf("over-quota delivery: got %v", err)
	}
}

func TestVacationReply(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	d := New(st, Options{Hostname: "mx.example.test"})
	u := newUser(t, st, "alice@example.test")
	settings := u.Settings
	settings.Vacation = store.Vacation{Enabled: true, Subject: "Away", Body: "Back next week."}
	if _, err := st.UpdateSettings(ctx, u.ID, settings); err != nil {
		t.Fatal(err)
	}
	u, _ = st.GetUser(ctx, u.ID)

	deliver := func(from, to, extra string) {
		t.Helper()
		if _, err := d.DeliverLocal(ctx, u, &Inbound{Raw: msg(from, to, "Question", extra, "hi"), MailFrom: from, SenderVerified: true}); err != nil {
			t.Fatal(err)
		}
	}
	// Senders that failed SPF and DKIM may be forged.
	if _, err := d.DeliverLocal(ctx, u, &Inbound{Raw: msg("eve@other.test", "alice@example.test", "Cheap pills", "", "hi"), MailFrom: "eve@other.test"}); err != nil {
		t.Fatal(err)
	}
	deliver("bob@other.test", "alice@example.test", "")
	deliver("bob@other.test", "alice@example.test", "")                             // already answered
	deliver("list@other.test", "alice@example.test", "List-Id: <x.other.test>\r\n") // mailing list
	deliver("carol@other.test", "someone@else.test", "")                            // not addressed directly
	deliver("noreply@other.test", "alice@example.test", "")                         // automated sender

	q, err := st.ListQueue(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(q) != 1 {
		t.Fatalf("expected exactly one auto-reply, got %d", len(q))
	}
	e, _ := st.GetQueueEntry(ctx, q[0].ID)
	if e.MailFrom != "" || len(e.Rcpts) != 1 || e.Rcpts[0].Rcpt != "bob@other.test" {
		t.Errorf("auto-reply envelope: from %q rcpts %+v", e.MailFrom, e.Rcpts)
	}
	p := email.Parse(e.Data)
	if p.Subject != "Away" || p.Header.Get("Auto-Submitted") != "auto-replied" || len(p.InReplyTo) != 1 {
		t.Errorf("auto-reply: subject %q auto-submitted %q in-reply-to %v", p.Subject, p.Header.Get("Auto-Submitted"), p.InReplyTo)
	}
}

func TestAutoReplyVirusScan(t *testing.T) {
	for _, kind := range []string{"vacation", "out of office"} {
		for _, tc := range []struct {
			name      string
			detect    string
			scanErr   error
			failOpen  bool
			wantError bool
			wantQueue int
		}{
			{"clean", "", nil, false, false, 1},
			{"malware", "malware-marker", nil, false, true, 0},
			{"scanner unavailable", "", errors.New("scanner unavailable"), false, true, 0},
			{"fail open", "", errors.New("scanner unavailable"), true, false, 1},
		} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				ctx := context.Background()
				st := newStore(t)
				u := newUser(t, st, "alice@example.test")
				scanner := &recordingVirusScanner{detect: tc.detect, err: tc.scanErr}
				d := New(st, Options{VirusScanner: scanner, VirusFailOpen: tc.failOpen})
				if kind == "vacation" {
					settings := u.Settings
					settings.Vacation = store.Vacation{Enabled: true, Body: "malware-marker"}
					if _, err := st.UpdateSettings(ctx, u.ID, settings); err != nil {
						t.Fatal(err)
					}
					u, _ = st.GetUser(ctx, u.ID)
				} else {
					calID, err := st.DefaultCalendarID(ctx, u.ID)
					if err != nil {
						t.Fatal(err)
					}
					now := time.Now()
					oof := &store.CalendarEvent{CalendarID: calID, Kind: store.KindOutOfOffice, Title: "Away",
						Start: now.Add(-time.Hour), End: now.Add(time.Hour), OOFReply: true, OOFMessage: "malware-marker"}
					if err := st.CreateCalendarEvent(ctx, oof); err != nil {
						t.Fatal(err)
					}
				}
				in := email.Parse(msg("bob@other.test", u.Email, "Question", "", "hello"))
				err := d.maybeVacationReply(ctx, u, in, "bob@other.test")
				if (err != nil) != tc.wantError {
					t.Fatalf("reply error: %v", err)
				}
				q := queued(t, st, u)
				if len(q) != tc.wantQueue || len(scanner.scans) != 1 {
					t.Fatalf("queue=%d scans=%d", len(q), len(scanner.scans))
				}
				if len(q) == 1 && !bytes.Equal(q[0].Data, scanner.scans[0]) {
					t.Fatal("queued message differs from scanned message")
				}
				if tc.wantError {
					scanner.detect, scanner.err = "", nil
					if err := d.maybeVacationReply(ctx, u, in, "bob@other.test"); err != nil {
						t.Fatal(err)
					}
					if q := queued(t, st, u); len(q) != 1 {
						t.Fatalf("failed scan claimed reply interval: %d queued", len(q))
					}
				}
			})
		}
	}
}

// fakeMX is an SMTP server that records received messages.
type fakeMX struct {
	mu       sync.Mutex
	received []fakeDelivery
}

type fakeDelivery struct {
	from  string
	rcpts []string
	data  []byte
	tls   bool
	helo  string
}

type fakeSession struct {
	mx    *fakeMX
	conn  *gosmtp.Conn
	from  string
	rcpts []string
}

func (s *fakeSession) Reset()        { s.from, s.rcpts = "", nil }
func (s *fakeSession) Logout() error { return nil }
func (s *fakeSession) Mail(from string, _ *gosmtp.MailOptions) error {
	s.from = from
	return nil
}

func (s *fakeSession) Rcpt(to string, _ *gosmtp.RcptOptions) error {
	switch {
	case strings.HasPrefix(to, "dave@"):
		return &gosmtp.SMTPError{Code: 550, EnhancedCode: gosmtp.EnhancedCode{5, 1, 1}, Message: "No such user"}
	case strings.HasSuffix(to, "@temp.test"):
		return &gosmtp.SMTPError{Code: 451, EnhancedCode: gosmtp.EnhancedCode{4, 3, 0}, Message: "Try again later"}
	}
	s.rcpts = append(s.rcpts, to)
	return nil
}

func (s *fakeSession) Data(r io.Reader) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	_, isTLS := s.conn.TLSConnectionState()
	s.mx.mu.Lock()
	s.mx.received = append(s.mx.received, fakeDelivery{from: s.from, rcpts: s.rcpts, data: b, tls: isTLS, helo: s.conn.Hostname()})
	s.mx.mu.Unlock()
	return nil
}

func selfSignedTLS(t *testing.T) *tls.Config {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "mx.remote.test"},
		DNSNames: []string{"mx.remote.test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
}

func startFakeMX(t *testing.T) (*fakeMX, int) {
	t.Helper()
	return startFakeMXWithTLS(t, selfSignedTLS(t))
}

// startFakeMXWithTLS starts a fake MX that offers STARTTLS with cfg, or
// doesn't offer it if cfg is nil.
func startFakeMXWithTLS(t *testing.T, cfg *tls.Config) (*fakeMX, int) {
	t.Helper()
	mx := &fakeMX{}
	srv := gosmtp.NewServer(gosmtp.BackendFunc(func(c *gosmtp.Conn) (gosmtp.Session, error) {
		return &fakeSession{mx: mx, conn: c}, nil
	}))
	srv.Domain = "mx.remote.test"
	srv.TLSConfig = cfg
	srv.ErrorLog = log.New(io.Discard, "", 0)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return mx, ln.Addr().(*net.TCPAddr).Port
}

func TestSendScansSecurePlaintextAndWireBeforePersistence(t *testing.T) {
	for _, detect := range []string{"private plaintext marker", "notification wire marker"} {
		t.Run(detect, func(t *testing.T) {
			ctx := context.Background()
			st := newStore(t)
			alice := newUser(t, st, "alice@example.test")
			scanner := &recordingVirusScanner{detect: detect}
			d := New(st, Options{VirusScanner: scanner})
			plain := &email.Outgoing{From: alice.Address(), To: []email.Address{{Address: "bob@example.test"}},
				Subject: "Secure", Text: "private plaintext marker"}
			wire := &email.Outgoing{From: alice.Address(), To: []email.Address{{Address: "bob@example.test"}},
				Subject: "Secure", Text: "notification wire marker"}

			_, err := d.Send(ctx, SendRequest{User: alice, Message: plain, Wire: wire, Secure: true,
				SecureMessage: &store.SecureMessage{ID: "secure-test", UserID: alice.ID, ExpiresAt: time.Now().Add(time.Hour)}})
			var virusErr *VirusError
			if !errors.As(err, &virusErr) {
				t.Fatalf("Send() error = %v, want VirusError", err)
			}
			if detect == "private plaintext marker" && len(scanner.scans) != 1 {
				t.Fatalf("scanned %d messages after plaintext was rejected, want 1", len(scanner.scans))
			}
			if detect == "notification wire marker" && (len(scanner.scans) != 2 || !bytes.Contains(scanner.scans[1], []byte(detect))) {
				t.Fatalf("wire notification was not scanned after the plaintext: %q", scanner.scans)
			}
			sent, err := st.MailboxBySpecial(ctx, alice.ID, store.SpecialSent)
			if err != nil {
				t.Fatal(err)
			}
			messages, err := st.AllMessagesInMailbox(ctx, sent.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(messages) != 0 {
				t.Fatalf("rejected secure send stored %d Sent copies", len(messages))
			}
			if q, err := st.ListQueue(ctx, alice.ID); err != nil || len(q) != 0 {
				t.Fatalf("rejected secure send queued entries %v, error %v", q, err)
			}
			if _, err := st.GetSecureMessage(ctx, "secure-test"); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("rejected secure send stored secure payload: %v", err)
			}
		})
	}
}

func TestSendScansExactNormalWireAndPropagatesWireScanError(t *testing.T) {
	for _, failOnWire := range []bool{false, true} {
		name := "clean"
		scanErr := error(nil)
		if failOnWire {
			name = "scanner unavailable"
			scanErr = errors.New("scanner unavailable")
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st := newStore(t)
			alice := newUser(t, st, "alice@example.test")
			scanner := &recordingVirusScanner{err: scanErr}
			if failOnWire {
				scanner.errOn = 2
			}
			d := New(st, Options{VirusScanner: scanner})
			out := &email.Outgoing{From: alice.Address(), To: []email.Address{{Address: "bob@example.test"}},
				Subject: "Normal send", Text: "wire payload marker"}

			result, err := d.Send(ctx, SendRequest{User: alice, Message: out})
			if failOnWire {
				if !errors.Is(err, ErrVirusScan) {
					t.Fatalf("Send() error = %v, want ErrVirusScan", err)
				}
				if len(scanner.scans) != 2 || !bytes.Contains(scanner.scans[1], []byte("wire payload marker")) {
					t.Fatalf("normal wire payload was not scanned: %q", scanner.scans)
				}
				sent, err := st.MailboxBySpecial(ctx, alice.ID, store.SpecialSent)
				if err != nil {
					t.Fatal(err)
				}
				messages, err := st.AllMessagesInMailbox(ctx, sent.ID)
				if err != nil {
					t.Fatal(err)
				}
				if len(messages) != 0 {
					t.Fatalf("failed wire scan stored %d Sent copies", len(messages))
				}
				if q, err := st.ListQueue(ctx, alice.ID); err != nil || len(q) != 0 {
					t.Fatalf("failed wire scan queued entries %v, error %v", q, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(scanner.scans) != 2 {
				t.Fatalf("scanned %d messages, want Sent and wire messages", len(scanner.scans))
			}
			queued, err := st.GetQueueEntry(ctx, result.QueueID)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(scanner.scans[1], queued.Data) {
				t.Fatal("second scan did not receive the exact queued wire bytes")
			}
		})
	}
}

func TestSendLocalRemoteBounceAndRetry(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	alice := newUser(t, st, "alice@example.test")
	bob := newUser(t, st, "bob@example.test")
	mx, port := startFakeMX(t)
	dom, err := st.DomainByName(ctx, "example.test")
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := dom.DKIMPublicKey()
	loopback := []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}
	res := &fakeResolver{
		mx: map[string][]*net.MX{
			"remote.test": {{Host: "mx.remote.test.", Pref: 10}},
			"temp.test":   {{Host: "mx.remote.test.", Pref: 10}},
			"nullmx.test": {{Host: ".", Pref: 0}},
		},
		ips: map[string][]net.IPAddr{"mx.remote.test": loopback},
		txt: map[string][]string{"titomail._domainkey.example.test": {"v=DKIM1; k=rsa; p=" + pub}},
	}
	d := New(st, Options{Hostname: "mail.example.test", Resolver: res, OutboundPort: port, AllowPrivateMX: true})

	out := &email.Outgoing{
		From:    alice.Address(),
		To:      []email.Address{{Name: "Bob", Address: "bob@example.test"}, {Address: "carol@remote.test"}},
		Cc:      []email.Address{{Address: "dave@remote.test"}, {Address: "erin@temp.test"}},
		Bcc:     []email.Address{{Address: "frank@nullmx.test"}},
		Subject: "Quarterly report",
		HTML:    "<p>Numbers attached.</p>",
	}
	r, err := d.Send(ctx, SendRequest{User: alice, Message: out})
	if err != nil {
		t.Fatal(err)
	}
	d.ProcessQueue(ctx)

	// Local recipient.
	inbox, _ := st.MailboxBySpecial(ctx, bob.ID, store.SpecialInbox)
	msgs, _ := st.AllMessagesInMailbox(ctx, inbox.ID)
	if len(msgs) != 1 || msgs[0].Subject != "Quarterly report" {
		t.Fatalf("bob's inbox: %+v", msgs)
	}
	if len(msgs[0].Bcc) != 0 {
		t.Errorf("Bcc header leaked to recipient: %v", msgs[0].Bcc)
	}

	// Remote recipient: delivered over STARTTLS, DKIM-signed.
	mx.mu.Lock()
	received := append([]fakeDelivery(nil), mx.received...)
	mx.mu.Unlock()
	if len(received) != 1 {
		t.Fatalf("fake MX received %d messages", len(received))
	}
	got := received[0]
	if got.from != "alice@example.test" || strings.Join(got.rcpts, ",") != "carol@remote.test" {
		t.Errorf("envelope from %q rcpts %v", got.from, got.rcpts)
	}
	if !got.tls || got.helo != "mail.example.test" {
		t.Errorf("tls %v helo %q", got.tls, got.helo)
	}
	verifs, err := dkim.VerifyWithOptions(bytes.NewReader(got.data), &dkim.VerifyOptions{LookupTXT: func(name string) ([]string, error) {
		return res.LookupTXT(ctx, name)
	}})
	if err != nil || len(verifs) != 1 || verifs[0].Err != nil || verifs[0].Domain != "example.test" {
		t.Errorf("DKIM verification: %v %+v", err, verifs)
	}
	if bytes.Contains(got.data, []byte("frank@nullmx.test")) {
		t.Error("Bcc recipient visible in transmitted message")
	}

	// erin@temp.test was deferred; dave and frank failed permanently.
	q, _ := st.GetQueueEntry(ctx, r.QueueID)
	if q == nil {
		t.Fatal("queue entry removed although a recipient is pending")
	}
	states := map[string]*store.QueueRcpt{}
	for _, rc := range q.Rcpts {
		states[rc.Rcpt] = rc
	}
	if e := states["erin@temp.test"]; e.Status != store.RcptPending || e.Attempts != 1 || !strings.Contains(e.LastError, "451") {
		t.Errorf("erin: %+v", e)
	}
	if e := states["dave@remote.test"]; e.Status != store.RcptFailed || !strings.Contains(e.LastError, "550") {
		t.Errorf("dave: %+v", e)
	}
	if e := states["frank@nullmx.test"]; e.Status != store.RcptFailed || !strings.Contains(e.LastError, "null MX") {
		t.Errorf("frank: %+v", e)
	}

	// Give up on erin: the entry completes and a single bounce lists both
	// failures, threaded with the sent message.
	d.opts.QueueMaxAge = time.Second
	d.now = func() time.Time { return time.Now().Add(time.Hour) }
	d.ProcessQueue(ctx)
	if _, err := st.GetQueueEntry(ctx, r.QueueID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("queue entry not removed after completion: %v", err)
	}
	aliceInbox, _ := st.MailboxBySpecial(ctx, alice.ID, store.SpecialInbox)
	bounces, _ := st.AllMessagesInMailbox(ctx, aliceInbox.ID)
	if len(bounces) != 1 {
		t.Fatalf("expected one bounce, got %d", len(bounces))
	}
	raw, _, _ := st.MessageRaw(ctx, alice.ID, bounces[0].ID)
	for _, want := range []string{"dave@remote.test", "erin@temp.test", "frank@nullmx.test", "Status: 5.1.1", "Status: 4.4.7", "multipart/report"} {
		if !bytes.Contains(raw, []byte(want)) {
			t.Errorf("bounce lacks %q", want)
		}
	}
	if bytes.Contains(raw, []byte("carol@remote.test\r\n    ")) {
		t.Error("bounce lists a delivered recipient")
	}
	if bounces[0].ThreadID != r.Sent.ThreadID {
		t.Errorf("bounce thread %d, sent thread %d", bounces[0].ThreadID, r.Sent.ThreadID)
	}
}

// sendOne queues a message from a new user to rcpt and runs the queue once.
// It returns the queue entry, or nil once nothing is left to deliver.
func sendOne(t *testing.T, opts Options, rcpt string) *store.QueueEntry {
	t.Helper()
	ctx := context.Background()
	st := newStore(t)
	alice := newUser(t, st, "alice@example.test")
	opts.Hostname = "mail.example.test"
	d := New(st, opts)
	r, err := d.Send(ctx, SendRequest{User: alice, Message: &email.Outgoing{From: alice.Address(),
		To: []email.Address{{Address: rcpt}}, Subject: "hi", Text: "hello"}})
	if err != nil {
		t.Fatal(err)
	}
	d.ProcessQueue(ctx)
	q, err := st.GetQueueEntry(ctx, r.QueueID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	} else if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestRemoteDeliveryRefusesNonPublicAddresses(t *testing.T) {
	ips := func(addrs ...string) []net.IPAddr {
		var out []net.IPAddr
		for _, a := range addrs {
			out = append(out, net.IPAddr{IP: net.ParseIP(a)})
		}
		return out
	}
	res := &fakeResolver{
		mx: map[string][]*net.MX{
			"internal.test": {{Host: "mx1.internal.test.", Pref: 10}, {Host: "mx2.internal.test.", Pref: 20}},
			"mixed.test":    {{Host: "mx.mixed.test.", Pref: 10}},
		},
		ips: map[string][]net.IPAddr{
			"mx1.internal.test": ips("127.0.0.1", "::1", "10.1.2.3", "::ffff:192.168.1.1", "0.1.2.3"),
			"mx2.internal.test": ips("169.254.169.254", "100.64.0.1", "fd00::1", "fe80::1", "224.0.0.1"),
			"mx.mixed.test":     ips("172.16.0.1", "10.0.0.1", "198.51.100.7"),
			"nomx.test":         ips("192.168.0.1"),
		},
	}
	var mu sync.Mutex
	var dialed []string
	opts := Options{Resolver: res, Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
		mu.Lock()
		defer mu.Unlock()
		dialed = append(dialed, addr)
		return nil, errors.New("unreachable")
	}}

	for _, rcpt := range []string{"bob@internal.test", "bob@nomx.test"} {
		q := sendOne(t, opts, rcpt)
		if q == nil || q.Rcpts[0].Status != store.RcptPending || !strings.Contains(q.Rcpts[0].LastError, "no public address") {
			t.Errorf("%s: queue entry %+v", rcpt, q)
		}
	}
	// Private addresses don't use up the addresses tried per MX host.
	sendOne(t, opts, "carol@mixed.test")
	if strings.Join(dialed, ",") != "198.51.100.7:25" {
		t.Errorf("dialed %v, want only the public address", dialed)
	}

	dialed = nil
	opts.AllowPrivateMX = true
	sendOne(t, opts, "bob@internal.test")
	if len(dialed) == 0 || dialed[0] != "127.0.0.1:25" {
		t.Errorf("with private addresses allowed, dialed %v", dialed)
	}
}

func TestOutboundTLSPolicy(t *testing.T) {
	serverTLS := selfSignedTLS(t)
	leaf, err := x509.ParseCertificate(serverTLS.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)

	for _, tc := range []struct {
		name      string
		serverTLS *tls.Config
		opts      Options
		delivered bool
		tls       bool
		err       string
	}{
		{name: "opportunistic without STARTTLS", opts: Options{OutboundTLS: TLSOpportunistic}, delivered: true},
		{name: "opportunistic with an unverifiable certificate", serverTLS: serverTLS, opts: Options{OutboundTLS: TLSOpportunistic}, delivered: true, tls: true},
		{name: "require without STARTTLS", opts: Options{OutboundTLS: TLSRequire}, err: "does not offer STARTTLS"},
		{name: "require with an unverifiable certificate", serverTLS: serverTLS, opts: Options{OutboundTLS: TLSRequire}, delivered: true, tls: true},
		{name: "verify with an unverifiable certificate", serverTLS: serverTLS, opts: Options{OutboundTLS: TLSVerify}, err: "certificate"},
		{name: "verify with a trusted certificate", serverTLS: serverTLS,
			opts: Options{OutboundTLS: TLSVerify, MXTLSConfig: &tls.Config{RootCAs: roots}}, delivered: true, tls: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mx, port := startFakeMXWithTLS(t, tc.serverTLS)
			tc.opts.OutboundPort = port
			tc.opts.AllowPrivateMX = true
			tc.opts.Resolver = &fakeResolver{
				mx:  map[string][]*net.MX{"remote.test": {{Host: "mx.remote.test.", Pref: 10}}},
				ips: map[string][]net.IPAddr{"mx.remote.test": {{IP: net.ParseIP("127.0.0.1")}}},
			}
			q := sendOne(t, tc.opts, "carol@remote.test")
			mx.mu.Lock()
			received := append([]fakeDelivery(nil), mx.received...)
			mx.mu.Unlock()
			if tc.delivered {
				if q != nil || len(received) != 1 || received[0].tls != tc.tls {
					t.Fatalf("queue entry %+v, received %d messages (tls %v)", q, len(received), len(received) > 0 && received[0].tls)
				}
				return
			}
			if len(received) != 0 || q == nil || q.Rcpts[0].Status != store.RcptPending || !strings.Contains(q.Rcpts[0].LastError, tc.err) {
				t.Fatalf("received %d messages, queue entry %+v", len(received), q)
			}
		})
	}
}

func TestUndoSend(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	alice := newUser(t, st, "alice@example.test")
	newUser(t, st, "bob@example.test")
	d := New(st, Options{Hostname: "mail.example.test", DisableOutbound: true})
	r, err := d.Send(ctx, SendRequest{User: alice, Delay: time.Minute, Message: &email.Outgoing{
		From: alice.Address(), To: []email.Address{{Address: "bob@example.test"}}, Subject: "oops", Text: "draft",
	}})
	if err != nil {
		t.Fatal(err)
	}
	d.ProcessQueue(ctx) // not due yet
	if _, err := st.CancelQueued(ctx, alice.ID, r.QueueID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := st.GetMessage(ctx, alice.ID, r.Sent.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("sent copy still exists after undo: %v", err)
	}

	// Once delivery started, undo is no longer possible.
	r, err = d.Send(ctx, SendRequest{User: alice, Message: &email.Outgoing{
		From: alice.Address(), To: []email.Address{{Address: "bob@example.test"}}, Subject: "sent", Text: "x",
	}})
	if err != nil {
		t.Fatal(err)
	}
	d.ProcessQueue(ctx)
	if _, err := st.CancelQueued(ctx, alice.ID, r.QueueID); err == nil {
		t.Error("cancelled an already delivered message")
	}
}

func TestSendChecksCurrentQuota(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	alice := newUser(t, st, "alice@example.test")
	quota := int64(1)
	if err := st.UpdateUser(ctx, alice.ID, store.UserUpdate{QuotaBytes: &quota}); err != nil {
		t.Fatal(err)
	}
	d := New(st, Options{})
	if _, err := d.Send(ctx, SendRequest{User: alice, Message: &email.Outgoing{
		From: alice.Address(), To: []email.Address{{Address: "bob@example.test"}}, Subject: "over quota", Text: "body",
	}}); !errors.Is(err, store.ErrQuotaExceeded) {
		t.Fatalf("Send() error = %v, want ErrQuotaExceeded", err)
	}
	sent, err := st.MailboxBySpecial(ctx, alice.ID, store.SpecialSent)
	if err != nil {
		t.Fatal(err)
	}
	messages, err := st.AllMessagesInMailbox(ctx, sent.ID)
	if err != nil {
		t.Fatal(err)
	}
	queue, err := st.ListQueue(ctx, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 0 || len(queue) != 0 {
		t.Errorf("over-quota send left %d sent messages and %d queue entries", len(messages), len(queue))
	}
}
