package auth

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/charles2ke/TitoMail/internal/store"
	"github.com/charles2ke/TitoMail/internal/totp"
)

// newTestAuth returns an Authenticator for a store with the user
// alice@example.test, whose password hash has the given bcrypt cost.
func newTestAuth(t *testing.T, cost int) *Authenticator {
	t.Helper()
	old := store.PasswordCost
	store.PasswordCost = cost
	t.Cleanup(func() { store.PasswordCost = old })
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	if _, err := st.CreateDomain(ctx, "example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUser(ctx, store.NewUser{Email: "alice@example.test", Password: "correct horse"}); err != nil {
		t.Fatal(err)
	}
	return New(st)
}

func TestUsernameSpellingsShareAccountLimit(t *testing.T) {
	a := newTestAuth(t, 4)
	ctx := context.Background()
	spellings := []string{"alice@example.test", "<alice@example.test>", "ALICE@Example.test", " <<alice@example.test", "< <alice@example.test>>"}
	for _, s := range spellings {
		if _, err := a.Login(ctx, store.SourceWeb, "192.0.2.1:1234", s, "correct horse"); err != nil {
			t.Fatalf("login as %q: %v", s, err)
		}
	}
	// Each attempt comes from another network, so only the account limit applies.
	for i := range 20 {
		_, err := a.Login(ctx, store.SourceIMAP, fmt.Sprintf("198.51.100.%d:1234", i+1), spellings[i%len(spellings)], "guess")
		if !errors.Is(err, store.ErrInvalidCredentials) {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	if _, err := a.Login(ctx, store.SourceWeb, "203.0.113.1:1234", "alice@example.test", "correct horse"); !errors.Is(err, ErrThrottled) {
		t.Fatalf("login after 20 failures = %v, want ErrThrottled", err)
	}
}

func TestConcurrentAttemptsCannotExceedLimit(t *testing.T) {
	a := newTestAuth(t, 8)
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		failed int
	)
	for range 30 {
		wg.Go(func() {
			_, err := a.Login(context.Background(), store.SourceSMTP, "192.0.2.7:1234", "alice@example.test", "guess")
			if errors.Is(err, store.ErrInvalidCredentials) {
				mu.Lock()
				failed++
				mu.Unlock()
			} else if !errors.Is(err, ErrThrottled) {
				t.Errorf("login: %v", err)
			}
		})
	}
	wg.Wait()
	if failed != 10 {
		t.Fatalf("%d passwords were checked, want 10", failed)
	}
}

func TestFailedLoginsOnAccountsAreAudited(t *testing.T) {
	a := newTestAuth(t, 4)
	ctx := context.Background()
	for _, user := range []string{"ALICE@example.test", "nobody@example.test"} {
		if _, err := a.Login(ctx, store.SourceIMAP, "192.0.2.9:4321", user, "guess"); !errors.Is(err, store.ErrInvalidCredentials) {
			t.Fatalf("login as %s: %v", user, err)
		}
	}
	if _, err := a.Login(ctx, store.SourceWeb, "192.0.2.9", "alice@example.test", "correct horse"); err != nil {
		t.Fatal(err)
	}
	entries, _, err := a.st.ListAudit(ctx, store.AuditQuery{})
	if err != nil {
		t.Fatal(err)
	}
	want := store.AuditEntry{ID: entries[0].ID, CreatedAt: entries[0].CreatedAt, Actor: "alice@example.test",
		Action: "login.failed", Remote: "192.0.2.9", Source: store.SourceIMAP, Detail: "wrong password"}
	if len(entries) != 1 || entries[0] != want {
		t.Fatalf("audit log = %+v, want only %+v", entries, want)
	}
}

func TestLoginSessionAndEnrollmentRace(t *testing.T) {
	a := newTestAuth(t, 4)
	ctx := context.Background()
	u, err := a.st.UserByEmail(ctx, "alice@example.test")
	if err != nil {
		t.Fatal(err)
	}
	policy := store.SessionPolicy{Lifetime: time.Hour}
	setupToken, _, err := a.st.CreateSession(ctx, u.ID, policy, "192.0.2.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	secret, err := a.st.BeginTwoFactor(ctx, u.ID, setupToken, u.PasswordHash, policy)
	if err != nil {
		t.Fatal(err)
	}
	code, err := totp.Code(secret, totp.Step(time.Now()))
	if err != nil {
		t.Fatal(err)
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	var loginToken string
	var loginErr error
	var enableErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, _, loginToken, _, loginErr = a.st.LoginWebSession(ctx, u.Email, "correct horse", "",
			"192.0.2.10", "race-test", store.SessionPolicy{Lifetime: time.Hour})
	}()
	go func() {
		defer wg.Done()
		<-start
		_, enableErr = a.st.EnableTwoFactor(ctx, u.ID, code, setupToken, policy)
	}()
	close(start)
	wg.Wait()
	if enableErr != nil {
		t.Fatalf("enable: %v", enableErr)
	}
	if loginErr != nil && !errors.Is(loginErr, store.ErrTwoFactorRequired) {
		t.Fatalf("login: %v", loginErr)
	}
	if loginToken != "" {
		_, err := a.st.SessionByToken(ctx, loginToken, store.SessionPolicy{Lifetime: time.Hour})
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("login session survived concurrent enrollment: token=%q err=%v", loginToken, err)
		}
	}
}

func TestEnrollmentConfirmationRateLimitedPerAccount(t *testing.T) {
	a := newTestAuth(t, 4)
	ctx := context.Background()
	u, err := a.st.UserByEmail(ctx, "alice@example.test")
	if err != nil {
		t.Fatal(err)
	}
	policy := store.SessionPolicy{Lifetime: time.Hour}
	setupToken, _, err := a.st.CreateSession(ctx, u.ID, policy, "192.0.2.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	secret, err := a.st.BeginTwoFactor(ctx, u.ID, setupToken, u.PasswordHash, policy)
	if err != nil {
		t.Fatal(err)
	}
	code, err := totp.Code(secret, totp.Step(time.Now()))
	if err != nil {
		t.Fatal(err)
	}

	for i := range 10 {
		_, err := a.EnableTwoFactor(ctx, u.ID, u.Email, "000000x", setupToken, policy)
		if i < 9 && !errors.Is(err, ErrWrongCode) {
			t.Fatalf("wrong attempt %d: %v", i+1, err)
		}
		if i == 9 && !errors.Is(err, ErrWrongCode) {
			t.Fatalf("tenth wrong attempt: %v", err)
		}
	}
	if _, err := a.EnableTwoFactor(ctx, u.ID, u.Email, code, setupToken, policy); !errors.Is(err, ErrThrottled) {
		t.Fatalf("valid code after account limit: %v", err)
	}
}
