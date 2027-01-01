package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charles2ke/TitoMail/internal/store"
	"github.com/charles2ke/TitoMail/internal/totp"
)

const testPassword = "correct horse"

// code returns the user's code offset steps from now.
func code(t *testing.T, secret string, offset int64) string {
	t.Helper()
	c, err := totp.Code(secret, totp.Step(time.Now())+offset)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// enable2FA turns two-factor authentication on, using the code of the
// previous step so that the current and next ones remain usable.
func enable2FA(t *testing.T, c *client) (secret string, recovery []string) {
	t.Helper()
	var setup struct{ Secret, URI, QR string }
	c.must("POST", "/api/account/2fa/setup", map[string]string{"password": testPassword}, &setup)
	if !strings.HasPrefix(setup.QR, "data:image/png;base64,") || !strings.Contains(setup.URI, "secret="+setup.Secret) {
		t.Fatalf("setup = %+v", setup)
	}
	var out struct {
		Codes []string `json:"recovery_codes"`
	}
	c.must("POST", "/api/account/2fa/enable", map[string]string{"code": code(t, setup.Secret, -1)}, &out)
	if len(out.Codes) != 10 {
		t.Fatalf("got %d recovery codes", len(out.Codes))
	}
	return setup.Secret, out.Codes
}

func (e *env) tryLogin(addr, password, code string) (int, map[string]any) {
	e.t.Helper()
	body, _ := json.Marshal(map[string]string{"email": addr, "password": password, "code": code})
	resp := e.client().request("POST", "/api/login", bytes.NewReader(body), "application/json")
	defer resp.Body.Close()
	out := map[string]any{}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		e.t.Fatal(err)
	}
	return resp.StatusCode, out
}

func TestTwoFactorLogin(t *testing.T) {
	e := newEnv(t, Options{})
	e.user("alice@example.test", false)
	c, other := e.login("alice@example.test"), e.login("alice@example.test")

	if got := c.do("POST", "/api/account/2fa/setup", map[string]string{"password": "wrong"}, nil); got != 403 {
		t.Fatalf("setup with a wrong password: %d", got)
	}
	var setup struct{ Secret string }
	c.must("POST", "/api/account/2fa/setup", map[string]string{"password": testPassword}, &setup)
	if got := c.do("POST", "/api/account/2fa/enable", map[string]string{"code": "000000x"}, nil); got != 400 {
		t.Fatalf("enable with a wrong code: %d", got)
	}
	if got := other.do("POST", "/api/account/2fa/enable", map[string]string{"code": code(t, setup.Secret, -1)}, nil); got != 400 {
		t.Fatalf("another session enabled a pending setup: %d", got)
	}
	// An unconfirmed setup must not lock the user out.
	e.login("alice@example.test")

	secret, recovery := enable2FA(t, c)
	if got := other.do("GET", "/api/settings", nil, nil); got != 401 {
		t.Fatalf("the other session survived: %d", got)
	}
	c.must("GET", "/api/settings", nil, nil)

	status, out := e.tryLogin("alice@example.test", testPassword, "")
	if status != 401 || out["two_factor_required"] != true {
		t.Fatalf("login without a code = %d %v", status, out)
	}
	if status, out := e.tryLogin("alice@example.test", "wrong", code(t, secret, 0)); status != 401 || out["two_factor_required"] != nil {
		t.Fatalf("login with a wrong password = %d %v", status, out)
	}
	if status, _ := e.tryLogin("alice@example.test", testPassword, code(t, secret, 5)); status != 401 {
		t.Fatalf("login with a wrong code = %d", status)
	}
	now := code(t, secret, 0)
	if status, out := e.tryLogin("alice@example.test", testPassword, now[:3]+" "+now[3:]); status != 200 {
		t.Fatalf("login with the code = %d %v", status, out)
	}
	if status, _ := e.tryLogin("alice@example.test", testPassword, now); status != 401 {
		t.Fatalf("the code was accepted twice: %d", status)
	}
	if status, _ := e.tryLogin("alice@example.test", testPassword, strings.ToUpper(recovery[0])); status != 200 {
		t.Fatalf("login with a recovery code = %d", status)
	}
	if status, _ := e.tryLogin("alice@example.test", testPassword, recovery[0]); status != 401 {
		t.Fatalf("the recovery code was accepted twice: %d", status)
	}
	var st store.TwoFactorStatus
	c.must("GET", "/api/account/2fa", nil, &st)
	if !st.Enabled || st.RecoveryCodes != 9 {
		t.Fatalf("status = %+v", st)
	}

	// Turning it off takes the password and a code.
	if got := c.do("POST", "/api/account/2fa/disable", map[string]string{"password": testPassword}, nil); got != 403 {
		t.Fatalf("disable without a code: %d", got)
	}
	var fresh struct {
		Codes []string `json:"recovery_codes"`
	}
	c.must("POST", "/api/account/2fa/recovery-codes", map[string]string{"password": testPassword, "code": recovery[1]}, &fresh)
	if status, _ := e.tryLogin("alice@example.test", testPassword, recovery[2]); status != 401 {
		t.Fatalf("a replaced recovery code was accepted: %d", status)
	}
	c.must("POST", "/api/account/2fa/disable", map[string]string{"password": testPassword, "code": fresh.Codes[0]}, nil)
	e.login("alice@example.test")
}

func TestTwoFactorCodeGuessesAreLimited(t *testing.T) {
	e := newEnv(t, Options{TrustProxy: true})
	e.user("alice@example.test", false)
	secret, _ := enable2FA(t, e.login("alice@example.test"))
	ctx := context.Background()
	for i := range 10 {
		// Each guess comes from another network.
		_, _, err := e.api.auth.LoginWeb(ctx, "198.51.100."+string(rune('0'+i)), "alice@example.test", testPassword, "wrong")
		if err == nil {
			t.Fatal("a wrong code was accepted")
		}
	}
	if _, _, err := e.api.auth.LoginWeb(ctx, "203.0.113.1", "alice@example.test", testPassword, code(t, secret, 0)); err == nil {
		t.Fatal("guesses are not limited per account")
	}
}

func TestTwoFactorEnrollmentConfirmationGuessesAreLimited(t *testing.T) {
	e := newEnv(t, Options{})
	e.user("alice@example.test", false)
	c := e.login("alice@example.test")
	c.must("POST", "/api/account/2fa/setup", map[string]string{"password": testPassword}, nil)

	for i := range 10 {
		got := c.do("POST", "/api/account/2fa/enable", map[string]string{"code": "000000x"}, nil)
		if got != 400 {
			t.Fatalf("wrong enrollment code %d: status %d", i+1, got)
		}
	}
	if got := c.do("POST", "/api/account/2fa/enable", map[string]string{"code": "000000x"}, nil); got != 429 {
		t.Fatalf("enrollment code account limit: status %d", got)
	}
}

func TestAppPasswords(t *testing.T) {
	e := newEnv(t, Options{})
	u := e.user("alice@example.test", false)
	admin := e.user("root@example.test", true)
	c := e.login("alice@example.test")
	ctx := context.Background()
	imap := func(password string) (*store.User, error) {
		return e.api.auth.Login(ctx, store.SourceIMAP, "192.0.2.1:1", "alice@example.test", password)
	}
	create := func() (id int64, secret string) {
		t.Helper()
		var out struct {
			AppPassword store.AppPassword `json:"app_password"`
			Secret      string
		}
		c.must("POST", "/api/account/app-passwords", map[string]string{"name": "Phone", "password": testPassword}, &out)
		return out.AppPassword.ID, out.Secret
	}

	if got := c.do("POST", "/api/account/app-passwords", map[string]string{"name": "Phone", "password": "wrong"}, nil); got != 403 {
		t.Fatalf("create with a wrong password: %d", got)
	}
	main, err := imap(testPassword)
	if err != nil {
		t.Fatalf("account password without two-factor authentication: %v", err)
	}
	enable2FA(t, c)
	if err := e.st.RecheckUser(ctx, main); !errors.Is(err, store.ErrInvalidCredentials) {
		t.Fatalf("a password-only connection survived enabling two-factor authentication: %v", err)
	}
	// The right account password never counts towards the login limits.
	for range 30 {
		if _, err := imap(testPassword); !errors.Is(err, store.ErrInvalidCredentials) {
			t.Fatalf("account password with two-factor authentication: %v", err)
		}
	}
	id, secret := create()
	conn, err := imap(secret)
	if err != nil {
		t.Fatalf("app password: %v", err)
	}
	if _, err := imap(strings.ToUpper(strings.ReplaceAll(secret, "-", " "))); err != nil {
		t.Fatalf("app password with spaces: %v", err)
	}
	if status, _ := e.tryLogin("alice@example.test", secret, ""); status != 401 {
		t.Fatalf("web login with an app password: %d", status)
	}
	var list []store.AppPassword
	c.must("GET", "/api/account/app-passwords", nil, &list)
	if len(list) != 1 || list[0].Name != "Phone" || list[0].LastUsedAt == nil {
		t.Fatalf("list = %+v", list)
	}

	// Another user can neither see nor revoke it.
	rc := e.login("root@example.test")
	if got := rc.do("DELETE", "/api/account/app-passwords/"+itoa(id), nil, nil); got != 404 {
		t.Fatalf("revoked by another user: %d", got)
	}
	if err := e.st.RecheckUser(ctx, conn); err != nil {
		t.Fatal(err)
	}
	c.must("DELETE", "/api/account/app-passwords/"+itoa(id), nil, nil)
	if err := e.st.RecheckUser(ctx, conn); !errors.Is(err, store.ErrInvalidCredentials) {
		t.Fatalf("recheck after revoking = %v", err)
	}

	revoked := map[string]func(){
		"changing the password": func() {
			c.must("POST", "/api/account/password", map[string]string{"current": testPassword, "new": testPassword}, nil)
		},
		"an administrator resetting it": func() {
			rc.must("PATCH", "/api/admin/users/"+itoa(u.ID), map[string]string{"password": testPassword}, nil)
			if err := e.st.DisableTwoFactor(ctx, u.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
				t.Fatal(err)
			}
			c = e.login("alice@example.test")
			enable2FA(t, c)
		},
		"resetting it on the command line": func() {
			if err := e.st.SetPassword(ctx, u.ID, testPassword); err != nil {
				t.Fatal(err)
			}
		},
		"disabling the account": func() {
			for _, v := range []bool{true, false} {
				rc.must("PATCH", "/api/admin/users/"+itoa(u.ID), map[string]bool{"disabled": v}, nil)
			}
			rc.must("DELETE", "/api/admin/users/"+itoa(u.ID)+"/2fa", nil, nil)
			c = e.login("alice@example.test")
		},
	}
	for name, revoke := range revoked {
		_, secret := create()
		if _, err := imap(secret); err != nil {
			t.Fatal(err)
		}
		revoke()
		if _, err := imap(secret); !errors.Is(err, store.ErrInvalidCredentials) {
			t.Errorf("app password after %s: %v", name, err)
		}
	}
	if got := rc.do("DELETE", "/api/admin/users/"+itoa(admin.ID)+"/2fa", nil, nil); got != 400 {
		t.Errorf("administrator reset their own two-factor authentication: %d", got)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
