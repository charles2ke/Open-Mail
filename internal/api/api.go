// Package api implements the JSON API used by the TitoMail web client, the
// mail client auto-configuration endpoints and the embedded web UI.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charles2ke/TitoMail/internal/auth"
	"github.com/charles2ke/TitoMail/internal/delivery"
	"github.com/charles2ke/TitoMail/internal/events"
	"github.com/charles2ke/TitoMail/internal/store"
	"golang.org/x/net/publicsuffix"
)

const (
	sessionCookie = "tm_session"
	csrfHeader    = "X-CSRF-Token"
	maxJSONBytes  = 1 << 20
)

// Options configures the API.
type Options struct {
	Hostname  string
	PublicURL string
	Version   string
	// SecureCookies marks the session cookie Secure (HTTPS only).
	SecureCookies bool
	// TrustProxy uses X-Forwarded-For to determine the client address.
	TrustProxy bool
	// SessionLifetime is how long a web sign-in lasts at most (default 30
	// days). SessionIdleTimeout ends sessions unused for this long; zero
	// means SessionLifetime.
	SessionLifetime, SessionIdleTimeout time.Duration
	MaxUploadBytes                      int64
	MaxMessageBytes                     int64
	// AllowInsecureAuth lets calendar and contacts apps sign in without
	// HTTPS.
	AllowInsecureAuth bool
	// SetupToken enables first-run setup when no users exist yet.
	SetupToken string
	// TLS reports whether the mail ports offer TLS.
	TLS bool
	// Ports advertised to mail clients (0 = not offered).
	IMAPPort, IMAPSPort, SubmissionPort, SubmissionsPort, SMTPPort int
	// Static is the built web UI. Nil serves a placeholder page.
	Static fs.FS
	// Resolver is used for the DNS checks on the admin pages.
	Resolver delivery.Resolver
	Logger   *slog.Logger
}

// API serves HTTP requests.
type API struct {
	st   *store.Store
	d    *delivery.Deliverer
	auth *auth.Authenticator
	hub  *events.Hub
	opts Options
	log  *slog.Logger
	mux  *http.ServeMux
	now  func() time.Time
	// sessions limits how long web sessions last.
	sessions store.SessionPolicy
	// secureLimits throttles password attempts on secure messages.
	secureLimits secureLimits

	// streams counts open event streams per user, up to maxStreams each.
	streamsMu  sync.Mutex
	streams    map[int64]int
	maxStreams int

	done      chan struct{}
	closeOnce sync.Once
}

// New returns an API.
func New(st *store.Store, d *delivery.Deliverer, a *auth.Authenticator, hub *events.Hub, opts Options) *API {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opts.MaxUploadBytes <= 0 {
		opts.MaxUploadBytes = 25 << 20
	}
	if opts.MaxMessageBytes <= 0 {
		opts.MaxMessageBytes = 50 << 20
	}
	if opts.Resolver == nil {
		opts.Resolver = d.Resolver()
	}
	if opts.SessionLifetime <= 0 {
		opts.SessionLifetime = 30 * 24 * time.Hour
	}
	a2 := &API{st: st, d: d, auth: a, hub: hub, opts: opts, log: opts.Logger, mux: http.NewServeMux(), now: time.Now,
		sessions:     store.SessionPolicy{Lifetime: opts.SessionLifetime, IdleTimeout: opts.SessionIdleTimeout},
		streams:      map[int64]int{},
		maxStreams:   maxStreamsPerUser,
		secureLimits: newSecureLimits(),
		done:         make(chan struct{})}
	a2.routes()
	return a2
}

// Shutdown ends long-lived requests (event streams) so that the HTTP server
// can shut down gracefully. Register it with http.Server.RegisterOnShutdown.
func (a *API) Shutdown() { a.closeOnce.Do(func() { close(a.done) }) }

// ServeHTTP implements http.Handler.
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if v := recover(); v != nil {
			if v == http.ErrAbortHandler {
				panic(v)
			}
			a.log.Error("panic serving request", "path", r.URL.Path, "panic", v, "stack", string(debug.Stack()))
			writeError(w, http.StatusInternalServerError, "internal error")
		}
	}()
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), interest-cohort=()")
	h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; "+
		"img-src 'self' data: blob: https:; font-src 'self' data: https:; connect-src 'self'; "+
		"frame-src 'self' about: data: blob:; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	if a.isHTTPS(r) {
		h.Set("Strict-Transport-Security", hsts(r.Host))
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		h.Set("Cache-Control", "no-store")
	}
	a.mux.ServeHTTP(w, r)
}

// reqCtx is the authenticated context of an API request.
type reqCtx struct {
	user  *store.User
	sess  *store.Session
	token string
}

type handlerFunc func(w http.ResponseWriter, r *http.Request, c *reqCtx) error

func (a *API) handle(pattern string, h handlerFunc) {
	a.mux.HandleFunc(pattern, a.withUser(h, false))
}

func (a *API) handleAdmin(pattern string, h handlerFunc) {
	a.mux.HandleFunc(pattern, a.withUser(h, true))
}

// handlePublic registers an endpoint that does not require a session.
func (a *API) handlePublic(pattern string, h func(w http.ResponseWriter, r *http.Request) error) {
	a.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			a.fail(w, r, err)
		}
	})
}

func (a *API) withUser(h handlerFunc, admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := a.authenticate(r)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "please sign in")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if tok := r.Header.Get(csrfHeader); tok == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(c.sess.CSRFToken)) != 1 {
				writeError(w, http.StatusForbidden, "invalid CSRF token, please reload the page")
				return
			}
		}
		if admin && !c.user.IsAdmin {
			writeError(w, http.StatusForbidden, "administrator access required")
			return
		}
		if err := h(w, r, c); err != nil {
			a.fail(w, r, err)
		}
	}
}

func (a *API) authenticate(r *http.Request) (*reqCtx, error) {
	ck, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil, err
	}
	sess, err := a.st.SessionByToken(r.Context(), ck.Value, a.sessions)
	if err != nil {
		return nil, err
	}
	u, err := a.st.GetUser(r.Context(), sess.UserID)
	if err != nil {
		return nil, err
	}
	if u.Disabled {
		return nil, store.ErrInvalidCredentials
	}
	return &reqCtx{user: u, sess: sess, token: ck.Value}, nil
}

// clientAddr returns the address of the client, honoring X-Forwarded-For
// (the entry added by the closest proxy) when the proxy is trusted. A client
// can send its own X-Forwarded-For lines, so all lines are joined and the
// last entry, which the proxy appended, is used.
func (a *API) clientAddr(r *http.Request) string {
	if a.opts.TrustProxy {
		if xff := lastHeaderEntry(r, "X-Forwarded-For"); xff != "" {
			if ip := net.ParseIP(xff); ip != nil {
				return ip.String()
			}
		}
	}
	return r.RemoteAddr
}

// lastHeaderEntry returns the last comma-separated entry of all lines of a
// header field.
func lastHeaderEntry(r *http.Request, name string) string {
	v := r.Header.Values(name)
	if len(v) == 0 {
		return ""
	}
	last := v[len(v)-1]
	if i := strings.LastIndexByte(last, ','); i >= 0 {
		last = last[i+1:]
	}
	return strings.TrimSpace(last)
}

// isHTTPS reports whether the browser reached the server over HTTPS, either
// directly or through a trusted proxy that terminates TLS.
func (a *API) isHTTPS(r *http.Request) bool {
	return r.TLS != nil || (a.opts.TrustProxy && strings.EqualFold(lastHeaderEntry(r, "X-Forwarded-Proto"), "https"))
}

// secureCookies reports whether cookies set in reply to r must be Secure.
func (a *API) secureCookies(r *http.Request) bool {
	return a.opts.SecureCookies || a.isHTTPS(r)
}

// hsts returns the Strict-Transport-Security value for a request. Subdomains
// are included only when the web interface has its own host name (such as
// mail.example.com), so that HSTS never extends to unrelated sites under a
// registered domain.
func hsts(host string) string {
	const v = "max-age=31536000"
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if net.ParseIP(host) != nil {
		return v
	}
	if base, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil && base != host {
		return v + "; includeSubDomains"
	}
	return v
}

// audit records an action taken through the web interface in the audit log
// and the server log.
func (a *API) audit(r *http.Request, actor, action, target, detail string) {
	entry := a.auditEntry(r, actor, action, target, detail)
	a.logAudit(entry)
	if err := a.st.AddAudit(r.Context(), entry); err != nil {
		a.log.Error("audit: recording event", "action", action, "err", err)
	}
}

func (a *API) auditEntry(r *http.Request, actor, action, target, detail string) store.AuditEntry {
	return store.AuditEntry{Actor: actor, Action: action, Target: target, Remote: auth.RemoteIP(a.clientAddr(r)),
		Source: store.SourceWeb, Detail: detail}
}

func (a *API) logAudit(entry store.AuditEntry) {
	a.log.Info("audit", "action", entry.Action, "actor", entry.Actor, "target", entry.Target,
		"remote", entry.Remote, "detail", entry.Detail)
}

type httpError struct {
	status int
	msg    string
}

func (e *httpError) Error() string { return e.msg }

func errStatus(status int, format string, args ...any) error {
	return &httpError{status: status, msg: fmt.Sprintf(format, args...)}
}

func badRequest(format string, args ...any) error {
	return errStatus(http.StatusBadRequest, format, args...)
}

func (a *API) fail(w http.ResponseWriter, r *http.Request, err error) {
	var he *httpError
	var ve *store.ValidationError
	var mbe *http.MaxBytesError
	var infected *delivery.VirusError
	switch {
	case errors.As(err, &he):
		writeError(w, he.status, he.msg)
	case errors.As(err, &ve):
		writeError(w, http.StatusBadRequest, ve.Msg)
	case errors.As(err, &mbe):
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("request is too large (limit %d MB)", mbe.Limit>>20))
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "already exists")
	case errors.Is(err, store.ErrQuotaExceeded):
		writeError(w, http.StatusInsufficientStorage, "your mailbox is full; delete some messages and try again")
	case errors.Is(err, store.ErrTooLate):
		writeError(w, http.StatusConflict, "the message has already been sent")
	case errors.Is(err, store.ErrInvalidCredentials):
		writeError(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, auth.ErrThrottled):
		writeError(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, auth.ErrWrongCode), errors.Is(err, store.ErrWrongCode):
		writeError(w, http.StatusBadRequest, "that code is not correct or was already used")
	case errors.Is(err, delivery.ErrVirusScan):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.As(err, &infected):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, delivery.ErrNoRecipients):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		a.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(v)
}

func ok(w http.ResponseWriter, v any) error { return writeJSON(w, http.StatusOK, v) }

func writeError(w http.ResponseWriter, status int, msg string) {
	_ = writeJSON(w, status, map[string]string{"error": msg})
}

// decode reads a JSON request body of at most limit bytes.
func decode(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	if limit <= 0 {
		limit = maxJSONBytes
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if err := dec.Decode(v); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return err
		}
		return badRequest("invalid request body: %v", err)
	}
	return nil
}

func pathID(r *http.Request, name string) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		return 0, store.ErrNotFound
	}
	return id, nil
}

func queryInt(r *http.Request, name string, def int) int {
	if v, err := strconv.Atoi(r.URL.Query().Get(name)); err == nil {
		return v
	}
	return def
}

func (a *API) routes() {
	// Session.
	a.handlePublic("GET /api/session", a.getSession)
	a.handlePublic("POST /api/login", a.login)
	a.handlePublic("POST /api/setup", a.setup)
	a.handle("POST /api/logout", a.logout)

	// Mailboxes and labels.
	a.handle("GET /api/mailboxes", a.listMailboxes)
	a.handle("POST /api/mailboxes", a.createMailbox)
	a.handle("PATCH /api/mailboxes/{id}", a.renameMailbox)
	a.handle("DELETE /api/mailboxes/{id}", a.deleteMailbox)
	a.handle("POST /api/mailboxes/{id}/empty", a.emptyMailbox)
	a.handle("GET /api/labels", a.listLabels)
	a.handle("POST /api/labels", a.createLabel)
	a.handle("PATCH /api/labels/{id}", a.updateLabel)
	a.handle("DELETE /api/labels/{id}", a.deleteLabel)

	// Reading.
	a.handle("GET /api/conversations", a.listConversations)
	a.handle("GET /api/threads/{id}", a.getThread)
	a.handle("GET /api/messages/{id}", a.getMessage)
	a.handle("GET /api/messages/{id}/raw", a.getRaw)
	a.handle("GET /api/messages/{id}/attachments/{part}", a.getAttachment)
	a.handle("GET /api/messages/{id}/compose", a.composeFrom)
	a.handle("POST /api/messages/actions", a.messageActions)
	a.handle("POST /api/threads/actions", a.threadActions)

	// Composing.
	a.handle("POST /api/uploads", a.upload)
	a.handle("GET /api/drafts/{id}", a.getDraft)
	a.handle("POST /api/drafts", a.saveDraft)
	a.handle("POST /api/send", a.send)
	a.handle("GET /api/outbox", a.listOutbox)
	a.handle("POST /api/outbox/{id}/cancel", a.cancelSend)

	// Contacts.
	a.handle("GET /api/contacts", a.listContacts)
	a.handle("POST /api/contacts", a.saveContact)
	a.handle("PUT /api/contacts/{id}", a.saveContact)
	a.handle("DELETE /api/contacts/{id}", a.deleteContact)
	a.handle("GET /api/autocomplete", a.autocomplete)

	// Account and settings.
	a.handle("GET /api/settings", a.getSettings)
	a.handle("PUT /api/settings", a.putSettings)
	a.handle("PATCH /api/account", a.updateAccount)
	a.handle("POST /api/account/password", a.changePassword)
	a.handle("GET /api/account/sessions", a.listSessions)
	a.handle("DELETE /api/account/sessions", a.revokeOtherSessions)
	a.handle("DELETE /api/account/sessions/{id}", a.revokeSession)
	a.handle("GET /api/account/aliases", a.myAliases)
	a.handle("GET /api/filters", a.listFilters)
	a.handle("POST /api/filters", a.saveFilter)
	a.handle("PUT /api/filters/{id}", a.saveFilter)
	a.handle("DELETE /api/filters/{id}", a.deleteFilter)
	a.handle("GET /api/senders", a.listSenders)
	a.handle("POST /api/senders", a.setSender)
	a.handle("DELETE /api/senders", a.deleteSender)

	// Live updates.
	a.handle("GET /api/events", a.events)

	// Administration.
	a.handleAdmin("GET /api/admin/overview", a.adminOverview)
	a.handleAdmin("GET /api/admin/domains", a.adminDomains)
	a.handleAdmin("POST /api/admin/domains", a.adminCreateDomain)
	a.handleAdmin("DELETE /api/admin/domains/{id}", a.adminDeleteDomain)
	a.handleAdmin("GET /api/admin/domains/{id}/dns", a.adminDomainDNS)
	a.handleAdmin("GET /api/admin/users", a.adminUsers)
	a.handleAdmin("POST /api/admin/users", a.adminCreateUser)
	a.handleAdmin("PATCH /api/admin/users/{id}", a.adminUpdateUser)
	a.handleAdmin("DELETE /api/admin/users/{id}", a.adminDeleteUser)
	a.handleAdmin("POST /api/admin/users/{id}/signout", a.adminSignOutUser)
	a.handleAdmin("GET /api/admin/aliases", a.adminAliases)
	a.handleAdmin("POST /api/admin/aliases", a.adminCreateAlias)
	a.handleAdmin("DELETE /api/admin/aliases/{id}", a.adminDeleteAlias)
	a.handleAdmin("GET /api/admin/queue", a.adminQueue)
	a.handleAdmin("POST /api/admin/queue/{id}/retry", a.adminRetryQueue)
	a.handleAdmin("DELETE /api/admin/queue/{id}", a.adminDeleteQueue)
	a.handleAdmin("GET /api/admin/audit", a.adminAudit)

	a.calendarRoutes()
	a.davRoutes()
	a.secureRoutes()
	a.twoFactorRoutes()
	a.spamRoutes()

	a.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such API endpoint")
	})

	// Mail client auto-configuration.
	a.mux.HandleFunc("GET /.well-known/autoconfig/mail/config-v1.1.xml", a.autoconfig)
	a.mux.HandleFunc("GET /mail/config-v1.1.xml", a.autoconfig)
	a.mux.HandleFunc("POST /autodiscover/autodiscover.xml", a.autodiscover)
	a.mux.HandleFunc("POST /Autodiscover/Autodiscover.xml", a.autodiscover)
	a.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "ok\n")
	})
	a.mux.HandleFunc("GET /readyz", a.readyz)

	a.mux.Handle("/", a.static())
}

// readyz reports whether the server can serve requests: it is not shutting
// down and its database answers. /healthz only reports that it is running.
func (a *API) readyz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	select {
	case <-a.done:
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, "shutting down\n")
		return
	default:
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := a.st.Ping(ctx); err != nil {
		a.log.Warn("readiness check failed", "err", err)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, "database unavailable\n")
		return
	}
	_, _ = io.WriteString(w, "ok\n")
}
