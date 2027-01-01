// Package auth verifies user credentials with brute-force protection that is
// shared by the web client, SMTP submission and IMAP.
package auth

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/store"
)

// ErrThrottled is returned when too many failed attempts were made recently.
var ErrThrottled = errors.New("too many failed login attempts, try again later")

// ErrTwoFactorRequired is returned for a correct password of a user with
// two-factor authentication when no code was given.
var ErrTwoFactorRequired = errors.New("enter the code from your authenticator app")

// ErrWrongCode is returned for a wrong or used two-factor code.
var ErrWrongCode = errors.New("that code is not correct or was already used")

// Limiter blocks a key after max failures within window. The block lasts
// until the window that started with the first failure ends. Attempts that
// have begun but not ended count as failures, so that concurrent attempts
// cannot exceed the limit either.
type Limiter struct {
	max    int
	window time.Duration
	now    func() time.Time

	mu      sync.Mutex
	entries map[string]*entry
	sweep   time.Time
}

type entry struct {
	failures int
	start    time.Time // of the window, set by its first failure
	pending  int       // attempts begun but not ended
	changed  chan struct{}
}

// NewLimiter returns a Limiter that allows max failures per window.
func NewLimiter(max int, window time.Duration) *Limiter {
	return &Limiter{max: max, window: window, now: time.Now, entries: map[string]*entry{}}
}

// current returns the failures of e in the window that is open at now.
func (l *Limiter) current(e *entry, now time.Time) int {
	if now.Sub(e.start) >= l.window {
		return 0
	}
	return e.failures
}

// Begin starts an attempt for each key. It returns false, starting none, if
// any key is blocked. Each successful Begin must be followed by End.
func (l *Limiter) Begin(keys ...string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for _, k := range keys {
		if e := l.entries[k]; e != nil && l.current(e, now)+e.pending >= l.max {
			return false
		}
	}
	for _, k := range keys {
		e := l.entries[k]
		if e == nil {
			e = &entry{}
			l.entries[k] = e
		}
		e.pending++
	}
	return true
}

func (e *entry) notify() {
	if e.changed != nil {
		close(e.changed)
		e.changed = nil
	}
}

// End finishes attempts started with Begin, recording a failure for each key
// if failed is set.
func (l *Limiter) End(failed bool, keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.sweep) > l.window {
		for k, e := range l.entries {
			if e.pending == 0 && l.current(e, now) == 0 {
				delete(l.entries, k)
			}
		}
		l.sweep = now
	}
	for _, k := range keys {
		e := l.entries[k]
		if e == nil {
			continue
		}
		e.pending--
		if failed {
			if l.current(e, now) == 0 {
				e.failures, e.start = 0, now
			}
			e.failures++
		}
		e.notify()
		if e.pending == 0 && l.current(e, now) == 0 {
			delete(l.entries, k)
		}
	}
}

// Reset forgets the failures recorded for the keys.
func (l *Limiter) Reset(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		if e := l.entries[k]; e != nil {
			e.failures = 0
			e.notify()
			if e.pending == 0 {
				delete(l.entries, k)
			}
		}
	}
}

// Authenticator checks passwords, throttling by client network and by
// account so that neither a single client nor a distributed attack can try
// unlimited passwords.
type Authenticator struct {
	st      *store.Store
	byIP    *Limiter
	byLogin *Limiter
	// byCode limits wrong two-factor codes per account.
	byCode *Limiter
	// notices limits audit entries for apps that keep using the account
	// password after two-factor authentication was turned on.
	notices *Limiter
	// checks limits concurrent password checks, which are CPU-bound by
	// design, so that bursts of logins queue instead of starving the server.
	checks chan struct{}
}

// New returns an Authenticator allowing 10 failures per client network and
// 20 per account in 15 minutes.
func New(st *store.Store) *Authenticator {
	return &Authenticator{
		st:      st,
		byIP:    NewLimiter(10, 15*time.Minute),
		byLogin: NewLimiter(20, 15*time.Minute),
		byCode:  NewLimiter(10, time.Hour),
		notices: NewLimiter(1, time.Hour),
		checks:  make(chan struct{}, runtime.GOMAXPROCS(0)),
	}
}

// ClientKey identifies the client network of a remote address: the IPv4
// address, or the /64 prefix of an IPv6 address.
func ClientKey(remote string) string {
	host := remote
	if h, _, err := net.SplitHostPort(remote); err == nil {
		host = h
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	ip = ip.Unmap()
	if ip.Is6() {
		p, _ := ip.Prefix(64)
		return p.String()
	}
	return ip.String()
}

// RemoteIP returns the address of a remote "ip:port" or bare IP.
func RemoteIP(remote string) string {
	if h, _, err := net.SplitHostPort(remote); err == nil {
		return h
	}
	return remote
}

// Login verifies the credentials an app sent from remote (an "ip:port" or
// bare IP) through source, one of the store.Source constants. App passwords
// are accepted and, unless two-factor authentication is on, the account
// password. It returns store.ErrInvalidCredentials or ErrThrottled on
// failure. Failed attempts on existing accounts are recorded in the audit
// log.
func (a *Authenticator) Login(ctx context.Context, source, remote, username, password string) (*store.User, error) {
	return a.attempt(ctx, source, remote, username, func(login string) (*store.User, error) {
		u, err := a.check(ctx, func() (*store.User, error) { return a.st.AuthenticateApp(ctx, login, password) })
		if errors.Is(err, store.ErrAppPasswordRequired) && a.notices.Begin(login) {
			a.auditFailure(ctx, source, remote, login, err.Error())
			a.notices.End(true, login)
		}
		return u, err
	})
}

// LoginWeb verifies credentials for the web interface: the account password
// and, if two-factor authentication is on, a code from the authenticator app
// or a recovery code. Without a code it returns ErrTwoFactorRequired for a
// correct password. recovery reports whether a recovery code was used.
func (a *Authenticator) LoginWeb(ctx context.Context, remote, username, password, code string) (u *store.User, recovery bool, err error) {
	u, err = a.attempt(ctx, store.SourceWeb, remote, username, func(login string) (*store.User, error) {
		if strings.TrimSpace(code) != "" && !a.byCode.Begin(login) {
			return nil, ErrThrottled
		}
		u, err := a.check(ctx, func() (*store.User, error) {
			var err error
			u, recovery, err = a.st.AuthenticateWeb(ctx, login, password, code)
			return u, err
		})
		if strings.TrimSpace(code) != "" {
			a.byCode.End(errors.Is(err, store.ErrWrongCode), login)
		}
		switch {
		case errors.Is(err, store.ErrTwoFactorRequired):
			return nil, ErrTwoFactorRequired
		case errors.Is(err, store.ErrWrongCode):
			return nil, ErrWrongCode
		default:
			return u, err
		}
	})
	return u, recovery, err
}

// LoginWebSession verifies credentials and creates the session atomically with
// 2FA state consumption and enrollment revocation.
func (a *Authenticator) LoginWebSession(ctx context.Context, remote, username, password, code, userAgent string,
	policy store.SessionPolicy) (u *store.User, recovery bool, token, csrf string, err error) {
	u, recovery, token, csrf, err = a.attemptSession(ctx, remote, username, func(login string) (*store.User, bool, string, string, error) {
		if strings.TrimSpace(code) != "" && !a.byCode.Begin(login) {
			return nil, false, "", "", ErrThrottled
		}
		u, recovery, token, csrf, err := a.checkSession(ctx, func() (*store.User, bool, string, string, error) {
			return a.st.LoginWebSession(ctx, login, password, code,
				RemoteIP(remote), userAgent, policy)
		})
		if strings.TrimSpace(code) != "" {
			a.byCode.End(errors.Is(err, store.ErrWrongCode), login)
		}
		switch {
		case errors.Is(err, store.ErrTwoFactorRequired):
			return nil, false, "", "", ErrTwoFactorRequired
		case errors.Is(err, store.ErrWrongCode):
			return nil, false, "", "", ErrWrongCode
		default:
			return u, recovery, token, csrf, err
		}
	})
	return u, recovery, token, csrf, err
}

func (a *Authenticator) attemptSession(ctx context.Context, remote, username string,
	verify func(login string) (*store.User, bool, string, string, error)) (*store.User, bool, string, string, error) {
	ipKey := ClientKey(remote)
	login := email.NormalizeAddress(username)
	if !a.byIP.Begin(ipKey) {
		return nil, false, "", "", ErrThrottled
	}
	if !a.byLogin.Begin(login) {
		a.byIP.End(false, ipKey)
		return nil, false, "", "", ErrThrottled
	}
	failed := false
	defer func() {
		a.byIP.End(failed, ipKey)
		a.byLogin.End(failed, login)
	}()
	u, recovery, token, csrf, err := verify(login)
	switch {
	case err == nil:
		a.byLogin.Reset(login)
		return u, recovery, token, csrf, nil
	case errors.Is(err, store.ErrInvalidCredentials):
		failed = true
		a.auditFailure(ctx, store.SourceWeb, remote, login, "wrong password")
	case errors.Is(err, ErrWrongCode):
		failed = true
		a.auditFailure(ctx, store.SourceWeb, remote, login, "wrong two-factor code")
	case errors.Is(err, store.ErrAppPasswordRequired):
		return nil, false, "", "", store.ErrInvalidCredentials
	}
	return nil, false, "", "", err
}

// VerifyPassword checks the account password of a user who is signed in to
// the web interface already.
func (a *Authenticator) VerifyPassword(ctx context.Context, remote, username, password string) error {
	_, err := a.attempt(ctx, store.SourceWeb, remote, username, func(login string) (*store.User, error) {
		return a.check(ctx, func() (*store.User, error) { return a.st.Authenticate(ctx, login, password) })
	})
	return err
}

// BeginTwoFactor confirms the password and starts an enrollment bound to the
// current session and password hash.
func (a *Authenticator) BeginTwoFactor(ctx context.Context, remote string, userID int64, username, password, sessionToken string,
	policy store.SessionPolicy) (string, error) {
	u, err := a.attempt(ctx, store.SourceWeb, remote, username, func(login string) (*store.User, error) {
		return a.check(ctx, func() (*store.User, error) {
			return a.st.Authenticate(ctx, login, password)
		})
	})
	if err != nil {
		return "", err
	}
	if u.ID != userID {
		return "", store.ErrInvalidCredentials
	}
	secret, err := a.st.BeginTwoFactor(ctx, userID, sessionToken, u.PasswordHash, policy)
	if err != nil {
		return "", err
	}
	return secret, nil
}

// EnableTwoFactor verifies an enrollment code under the per-account code
// limiter before atomically enabling 2FA.
func (a *Authenticator) EnableTwoFactor(ctx context.Context, userID int64, username, code, keepToken string, policy store.SessionPolicy) ([]string, error) {
	login := email.NormalizeAddress(username)
	if !a.byCode.Begin(login) {
		return nil, ErrThrottled
	}
	codes, err := a.st.EnableTwoFactor(ctx, userID, code, keepToken, policy)
	wrong := errors.Is(err, store.ErrWrongCode)
	a.byCode.End(wrong, login)
	if wrong {
		return nil, ErrWrongCode
	}
	return codes, err
}

// DisableTwoFactor requires the current password and second factor to
// authorize the disable in one store transaction.
func (a *Authenticator) DisableTwoFactor(ctx context.Context, remote, username, password, code, sessionToken string, policy store.SessionPolicy) error {
	login := email.NormalizeAddress(username)
	checkCode := strings.TrimSpace(code) != ""
	if checkCode && !a.byCode.Begin(login) {
		return ErrThrottled
	}
	var operationErr error
	_, err := a.attempt(ctx, store.SourceWeb, remote, login, func(login string) (*store.User, error) {
		u, err := a.check(ctx, func() (*store.User, error) {
			return a.st.Authenticate(ctx, login, password)
		})
		if err != nil {
			return nil, err
		}
		operationErr = a.st.DisableTwoFactorConfirmed(ctx, u.ID, u.PasswordHash, code, sessionToken, policy)
		switch {
		case errors.Is(operationErr, store.ErrWrongCode):
			return nil, ErrWrongCode
		case errors.Is(operationErr, store.ErrTwoFactorRequired):
			return nil, ErrTwoFactorRequired
		default:
			return u, nil
		}
	})
	if checkCode {
		a.byCode.End(errors.Is(err, ErrWrongCode), login)
	}
	if err != nil {
		return err
	}
	return operationErr
}

// ResetRecoveryCodes requires the current password and second factor to
// authorize the replacement in one store transaction.
func (a *Authenticator) ResetRecoveryCodes(ctx context.Context, remote, username, password, code, sessionToken string,
	policy store.SessionPolicy) ([]string, error) {
	login := email.NormalizeAddress(username)
	checkCode := strings.TrimSpace(code) != ""
	if checkCode && !a.byCode.Begin(login) {
		return nil, ErrThrottled
	}
	var recovery []string
	var operationErr error
	_, err := a.attempt(ctx, store.SourceWeb, remote, login, func(login string) (*store.User, error) {
		u, err := a.check(ctx, func() (*store.User, error) {
			return a.st.Authenticate(ctx, login, password)
		})
		if err != nil {
			return nil, err
		}
		recovery, operationErr = a.st.ResetRecoveryCodesConfirmed(ctx, u.ID, u.PasswordHash, code, sessionToken, policy)
		switch {
		case errors.Is(operationErr, store.ErrWrongCode):
			return nil, ErrWrongCode
		case errors.Is(operationErr, store.ErrTwoFactorRequired):
			return nil, ErrTwoFactorRequired
		default:
			return u, nil
		}
	})
	if checkCode {
		a.byCode.End(errors.Is(err, ErrWrongCode), login)
	}
	if err != nil {
		return nil, err
	}
	return recovery, operationErr
}

// CreateAppPassword verifies the password under the normal account/IP
// throttles, then creates the password only if that verified password hash is
// still current in the insertion transaction.
func (a *Authenticator) CreateAppPassword(ctx context.Context, remote, username, password, name, sessionToken string, policy store.SessionPolicy) (*store.AppPassword, string, error) {
	u, err := a.attempt(ctx, store.SourceWeb, remote, username, func(login string) (*store.User, error) {
		return a.check(ctx, func() (*store.User, error) {
			return a.st.Authenticate(ctx, login, password)
		})
	})
	if err != nil {
		return nil, "", err
	}
	ap, secret, err := a.st.CreateAppPassword(ctx, u.ID, name, u.PasswordHash, sessionToken, policy)
	if err != nil {
		return nil, "", err
	}
	return ap, secret, nil
}

// attempt runs verify within the limits on failures. verify gets the
// normalized username.
func (a *Authenticator) attempt(ctx context.Context, source, remote, username string, verify func(login string) (*store.User, error)) (*store.User, error) {
	ipKey := ClientKey(remote)
	// The account limit is keyed on the address the store looks up, so that
	// every spelling of a username that reaches an account shares it.
	login := email.NormalizeAddress(username)
	if source == store.SourceDAV {
		if err := a.beginDAV(ctx, ipKey, login); err != nil {
			return nil, err
		}
	} else {
		if !a.byIP.Begin(ipKey) {
			return nil, ErrThrottled
		}
		if !a.byLogin.Begin(login) {
			a.byIP.End(false, ipKey)
			return nil, ErrThrottled
		}
	}
	failed := false
	defer func() {
		a.byIP.End(failed, ipKey)
		a.byLogin.End(failed, login)
	}()
	u, err := verify(login)
	switch {
	case err == nil:
		a.byLogin.Reset(login)
		return u, nil
	case errors.Is(err, store.ErrAppPasswordRequired):
		// The password was right, so this is no guess: a phone that still
		// has it must not lock its owner out. The app learns nothing more.
		return nil, store.ErrInvalidCredentials
	case errors.Is(err, store.ErrInvalidCredentials):
		failed = true
		a.auditFailure(ctx, source, remote, login, "wrong password")
	case errors.Is(err, ErrWrongCode):
		failed = true
		a.auditFailure(ctx, source, remote, login, "wrong two-factor code")
	}
	return nil, err
}

// beginDAV reserves both limits together, waiting only when pending checks
// occupy the slots. Waiting on an account never holds a network slot.
func (a *Authenticator) beginDAV(ctx context.Context, ip, login string) error {
	limits := [2]*Limiter{a.byIP, a.byLogin}
	keys := [2]string{ip, login}
	for {
		limits[0].mu.Lock()
		limits[1].mu.Lock()
		if err := ctx.Err(); err != nil {
			limits[1].mu.Unlock()
			limits[0].mu.Unlock()
			return err
		}
		var changes [2]<-chan struct{}
		var delay time.Duration
		blocked, throttled := false, false
		for i, l := range limits {
			e := l.entries[keys[i]]
			if e == nil {
				continue
			}
			now := l.now()
			failures := l.current(e, now)
			if failures >= l.max {
				throttled = true
				break
			}
			if failures+e.pending >= l.max {
				blocked = true
				if e.changed == nil {
					e.changed = make(chan struct{})
				}
				changes[i] = e.changed
				if failures > 0 {
					d := e.start.Add(l.window).Sub(now)
					if delay == 0 || d < delay {
						delay = d
					}
				}
			}
		}
		if !blocked && !throttled {
			for i, l := range limits {
				e := l.entries[keys[i]]
				if e == nil {
					e = &entry{}
					l.entries[keys[i]] = e
				}
				e.pending++
			}
		}
		limits[1].mu.Unlock()
		limits[0].mu.Unlock()
		if throttled {
			return ErrThrottled
		}
		if !blocked {
			return nil
		}
		var timer *time.Timer
		var expiry <-chan time.Time
		if delay > 0 {
			timer = time.NewTimer(delay)
			expiry = timer.C
		}
		select {
		case <-ctx.Done():
		case <-changes[0]:
		case <-changes[1]:
		case <-expiry:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

// auditFailure records a failed attempt on an existing account. Attempts on
// addresses without an account are only logged by the caller, so that
// guessing addresses cannot fill the audit log.
func (a *Authenticator) auditFailure(ctx context.Context, source, remote, login, detail string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	u, err := a.st.UserByEmail(ctx, login)
	if err != nil {
		return
	}
	if u.Disabled {
		detail = "account disabled"
	}
	if err := a.st.AddAudit(ctx, store.AuditEntry{Actor: u.Email, Action: "login.failed",
		Remote: RemoteIP(remote), Source: source, Detail: detail}); err != nil {
		slog.Error("audit: recording failed login", "user", u.Email, "err", err)
	}
}

// check verifies a password, waiting while too many checks are running.
func (a *Authenticator) check(ctx context.Context, verify func() (*store.User, error)) (*store.User, error) {
	select {
	case a.checks <- struct{}{}:
		defer func() { <-a.checks }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return verify()
}

func (a *Authenticator) checkSession(ctx context.Context,
	verify func() (*store.User, bool, string, string, error)) (*store.User, bool, string, string, error) {
	select {
	case a.checks <- struct{}{}:
		defer func() { <-a.checks }()
	case <-ctx.Done():
		return nil, false, "", "", ctx.Err()
	}
	return verify()
}
