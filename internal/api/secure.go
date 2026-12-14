package api

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charles2ke/TitoMail/internal/auth"
	"github.com/charles2ke/TitoMail/internal/delivery"
	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/securemail"
	"github.com/charles2ke/TitoMail/internal/store"
)

// Secure messages are encrypted with a password chosen by the sender.
// Recipients get a notification with a link to /secure/<token> and read the
// message there after entering the password, which the sender shares with
// them some other way. The server keeps only the ciphertext, and the key
// depends on both the password and the token, which is never stored.
const (
	minSecurePassword  = 8
	maxSecurePassword  = 200
	maxSecureHint      = 200
	defaultSecureDays  = 7
	maxSecureDays      = 30
	maxSecureAttempts  = 10
	secureLimitWindow  = 15 * time.Minute
	secureLimitPerIP   = 10
	secureLimitPerLink = 5
)

// secureOptions asks for a message to be sent encrypted. It is only used
// when sending; drafts never keep the password.
type secureOptions struct {
	Password    string `json:"password"`
	Hint        string `json:"hint"`
	ExpiresDays int    `json:"expires_days"`
}

func (o *secureOptions) validate() error {
	n := utf8.RuneCountInString(o.Password)
	switch {
	case n < minSecurePassword:
		return badRequest("the password must have at least %d characters", minSecurePassword)
	case n > maxSecurePassword:
		return badRequest("the password must have at most %d characters", maxSecurePassword)
	}
	o.Hint = strings.TrimSpace(o.Hint)
	switch {
	case utf8.RuneCountInString(o.Hint) > maxSecureHint:
		return badRequest("the password hint must have at most %d characters", maxSecureHint)
	case o.Hint != "" && strings.Contains(strings.ToLower(o.Hint), strings.ToLower(o.Password)):
		return badRequest("the password hint must not contain the password")
	}
	if o.ExpiresDays == 0 {
		o.ExpiresDays = defaultSecureDays
	}
	if o.ExpiresDays < 1 || o.ExpiresDays > maxSecureDays {
		return badRequest("secure messages expire after 1 to %d days", maxSecureDays)
	}
	return nil
}

// secureLimits throttles password attempts on secure messages.
type secureLimits struct {
	byIP   *auth.Limiter
	byLink *auth.Limiter
}

func newSecureLimits() secureLimits {
	return secureLimits{byIP: auth.NewLimiter(secureLimitPerIP, secureLimitWindow),
		byLink: auth.NewLimiter(secureLimitPerLink, secureLimitWindow)}
}

func (a *API) secureRoutes() {
	a.handlePublic("GET /api/secure/{token}", a.secureInfo)
	a.handlePublic("POST /api/secure/{token}/open", a.secureOpen)
	a.handle("POST /api/messages/{id}/secure/revoke", a.secureRevoke)
}

// secureURL returns the link at which recipients read a secure message.
func (a *API) secureURL(r *http.Request, token string) string {
	base := strings.TrimSuffix(a.opts.PublicURL, "/")
	if base == "" {
		scheme := "http"
		if a.isHTTPS(r) {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	return base + "/secure/" + token
}

// sendSecure seals o and sends recipients a notification in its place. The
// sender's Sent copy keeps the message in plaintext.
func (a *API) sendSecure(ctx context.Context, r *http.Request, user *store.User, o *email.Outgoing, opts *secureOptions,
	req delivery.SendRequest) (*delivery.SendResult, error) {
	// Building assigns the Message-ID and date, which the notification and
	// the Sent copy share with the sealed message.
	payload, err := o.Build(false)
	if err != nil {
		return nil, err
	}
	token := securemail.NewToken()
	sealed, err := securemail.Seal(token, opts.Password, payload)
	if err != nil {
		return nil, err
	}
	expires := a.now().Add(req.Delay + time.Duration(opts.ExpiresDays)*24*time.Hour).UTC()
	sm := &store.SecureMessage{ID: securemail.ID(token), UserID: user.ID, FromName: o.From.Name, FromAddr: o.From.Address,
		Subject: o.Subject, Hint: opts.Hint, Sealed: *sealed, ExpiresAt: expires}
	if err := a.st.CreateSecureMessage(ctx, sm); err != nil {
		return nil, err
	}
	wire := *o
	wire.Text, wire.HTML = secureNotice(o.From, a.secureURL(r, token), opts.Hint, expires)
	wire.Attachments, wire.Calendar, wire.CalendarMethod = nil, nil, ""
	wire.Headers = append([][2]string(nil), o.Headers...)
	req.Message, req.Wire, req.Secure = o, &wire, true
	res, err := a.d.Send(ctx, req)
	if err != nil {
		if err := a.st.DeleteSecureMessage(ctx, sm.ID); err != nil {
			a.log.Warn("deleting unsent secure message failed", "err", err)
		}
		return nil, err
	}
	if err := a.st.SetSecureMessageSent(ctx, sm.ID, res.Sent.ID); err != nil {
		a.log.Warn("recording secure message failed", "err", err)
	}
	return res, nil
}

// secureNotice returns the text and HTML of the notification recipients get
// instead of a secure message.
func secureNotice(from email.Address, link, hint string, expires time.Time) (string, string) {
	sender := from.Address
	if from.Name != "" {
		sender = from.Name + " <" + from.Address + ">"
	}
	when := expires.Format("2 January 2006 15:04 MST")
	var t strings.Builder
	fmt.Fprintf(&t, "%s sent you a secure, encrypted message.\n\nOpen it here:\n%s\n\n", sender, link)
	t.WriteString("You will need the password, which the sender should give you separately (not by email).\n")
	if hint != "" {
		fmt.Fprintf(&t, "Password hint: %s\n", hint)
	}
	fmt.Fprintf(&t, "\nThe message can be read until %s. Replies to this email are not encrypted.\n", when)

	e := html.EscapeString
	var h strings.Builder
	fmt.Fprintf(&h, "<p><strong>%s</strong> sent you a secure, encrypted message.</p>\n", e(sender))
	fmt.Fprintf(&h, `<p><a href="%s" style="display:inline-block;padding:10px 18px;background:#2563eb;color:#ffffff;border-radius:6px;text-decoration:none">Read the secure message</a></p>`+"\n", e(link))
	fmt.Fprintf(&h, "<p>Or open this link: <a href=\"%s\">%s</a></p>\n", e(link), e(link))
	h.WriteString("<p>You will need the password, which the sender should give you separately (not by email).")
	if hint != "" {
		fmt.Fprintf(&h, "<br>Password hint: %s", e(hint))
	}
	fmt.Fprintf(&h, "</p>\n<p>The message can be read until %s. Replies to this email are not encrypted.</p>\n", e(when))
	return t.String(), h.String()
}

// secureMessage looks up the secure message of the link token in r.
func (a *API) secureMessage(r *http.Request) (string, *store.SecureMessage, error) {
	token := r.PathValue("token")
	if !securemail.ValidToken(token) {
		return "", nil, store.ErrNotFound
	}
	m, err := a.st.GetSecureMessage(r.Context(), securemail.ID(token))
	return token, m, err
}

type secureInfoView struct {
	From         email.Address `json:"from"`
	Subject      string        `json:"subject"`
	Hint         string        `json:"hint,omitempty"`
	ExpiresAt    time.Time     `json:"expires_at"`
	AttemptsLeft int           `json:"attempts_left"`
}

func secureInfoOf(m *store.SecureMessage) secureInfoView {
	return secureInfoView{From: email.Address{Name: m.FromName, Address: m.FromAddr}, Subject: m.Subject, Hint: m.Hint,
		ExpiresAt: m.ExpiresAt, AttemptsLeft: max(0, maxSecureAttempts-m.FailedAttempts)}
}

func (a *API) secureInfo(w http.ResponseWriter, r *http.Request) error {
	token := r.PathValue("token")
	if !securemail.ValidToken(token) {
		return store.ErrNotFound
	}
	m, err := a.st.GetSecureMessageInfo(r.Context(), securemail.ID(token))
	if err != nil {
		return err
	}
	return ok(w, secureInfoOf(m))
}

type secureAttachment struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int    `json:"size"`
	Data        []byte `json:"data"`
}

type secureMessageView struct {
	secureInfoView
	To          []email.Address    `json:"to"`
	Cc          []email.Address    `json:"cc"`
	Date        time.Time          `json:"date"`
	Body        email.Rendered     `json:"body"`
	Attachments []secureAttachment `json:"attachments"`
}

func (a *API) secureOpen(w http.ResponseWriter, r *http.Request) error {
	if err := checkOrigin(r); err != nil {
		return err
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decode(w, r, &req, 0); err != nil {
		return err
	}
	token := r.PathValue("token")
	if !securemail.ValidToken(token) {
		return store.ErrNotFound
	}
	ipKey, linkKey := auth.ClientKey(a.clientAddr(r)), securemail.ID(token)
	if !a.secureLimits.byIP.Begin(ipKey) {
		return errStatus(http.StatusTooManyRequests, "too many wrong passwords, try again later")
	}
	if !a.secureLimits.byLink.Begin(linkKey) {
		a.secureLimits.byIP.End(false, ipKey)
		return errStatus(http.StatusTooManyRequests, "too many wrong passwords, try again later")
	}
	failed := true
	defer func() {
		a.secureLimits.byIP.End(failed, ipKey)
		a.secureLimits.byLink.End(failed, linkKey)
	}()

	ctx := r.Context()
	_, m, err := a.secureMessage(r)
	if err != nil {
		return err
	}
	raw, err := securemail.Open(token, req.Password, &m.Sealed)
	if errors.Is(err, securemail.ErrWrongPassword) {
		left, err := a.st.SecureMessageFailed(ctx, m.ID, maxSecureAttempts)
		if err != nil {
			return err
		}
		if left == 0 {
			a.log.Info("secure message deleted after too many wrong passwords", "remote", a.clientAddr(r), "sender", m.FromAddr)
			return errStatus(http.StatusGone, "wrong password; the message was deleted after too many wrong passwords")
		}
		if left == 1 {
			return errStatus(http.StatusForbidden, "wrong password; 1 attempt left")
		}
		return errStatus(http.StatusForbidden, "wrong password; %d attempts left", left)
	}
	if err != nil {
		return err
	}
	failed = false
	if err := a.st.SecureMessageOpened(ctx, m.ID); err != nil {
		a.log.Warn("recording that a secure message was opened failed", "err", err)
	}
	p := email.Parse(raw)
	v := &secureMessageView{secureInfoView: secureInfoOf(m), To: nonNil(p.To), Cc: nonNil(p.Cc), Date: p.Date,
		Attachments: []secureAttachment{}}
	if v.Subject == "" {
		v.Subject = p.Subject
	}
	if p.HTML != "" {
		v.Body = email.RenderHTML(p.HTML, email.SanitizeOptions{CIDURL: inlineImages(raw, p)})
	} else {
		v.Body = email.RenderText(p.Text)
	}
	for _, att := range p.Attachments {
		if att.Inline {
			continue
		}
		_, data, err := email.ExtractPart(raw, att.PartID)
		if err != nil {
			continue
		}
		v.Attachments = append(v.Attachments, secureAttachment{Filename: safeFilename(att.Filename, "attachment"),
			ContentType: att.ContentType, Size: len(data), Data: data})
	}
	return ok(w, v)
}

func (a *API) secureRevoke(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	n, err := a.st.RevokeSecureMessages(r.Context(), c.user.ID, id)
	if err != nil {
		return err
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return ok(w, map[string]bool{"ok": true})
}
