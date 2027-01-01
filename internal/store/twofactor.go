package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"strings"
	"time"

	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/totp"
	"golang.org/x/crypto/bcrypt"
)

const (
	recoveryCodeCount = 10
	maxAppPasswords   = 50
	appPasswordLength = 20
	setupLifetime     = 15 * time.Minute
)

var codeEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// randomCode returns n random lower-case base32 characters (5 bits each).
func randomCode(n int) string {
	b := make([]byte, (n*5+7)/8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return strings.ToLower(codeEncoding.EncodeToString(b))[:n]
}

// group separates every size characters of s with a dash.
func group(s string, size int) string {
	var parts []string
	for _, p := range chunk([]byte(s), size) {
		parts = append(parts, string(p))
	}
	return strings.Join(parts, "-")
}

// normalizeCode removes the separators people type or copy with a code.
func normalizeCode(s string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\t' || r == '\u00a0' {
			return -1
		}
		return r
	}, s))
}

// TwoFactorStatus describes a user's two-factor authentication.
type TwoFactorStatus struct {
	Enabled bool `json:"enabled"`
	// RecoveryCodes is the number of unused recovery codes.
	RecoveryCodes int `json:"recovery_codes"`
}

// GetTwoFactor returns the state of a user's two-factor authentication.
func (s *Store) GetTwoFactor(ctx context.Context, userID int64) (TwoFactorStatus, error) {
	var st TwoFactorStatus
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM two_factor WHERE user_id = ? AND enabled = 1),
		(SELECT COUNT(*) FROM recovery_codes WHERE user_id = ?)`, userID, userID).Scan(&st.Enabled, &st.RecoveryCodes)
	return st, err
}

// BeginTwoFactor stores a new authenticator secret bound to the currently
// authorized session and confirmed password hash.
func (s *Store) BeginTwoFactor(ctx context.Context, userID int64, keepToken, passwordHash string, policy SessionPolicy) (secret string, err error) {
	secret = totp.NewSecret()
	err = s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		if err := validateAuthorizingSessionTx(ctx, tx, userID, keepToken, policy); err != nil {
			return err
		}
		var currentHash string
		err := tx.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ? AND disabled = 0`, userID).Scan(&currentHash)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrInvalidCredentials
			}
			return err
		}
		if currentHash != passwordHash {
			return ErrInvalidCredentials
		}
		var enabled bool
		var created int64
		var setupToken string
		err = tx.QueryRowContext(ctx, `SELECT enabled, created_at, setup_token FROM two_factor WHERE user_id = ?`, userID).Scan(&enabled, &created, &setupToken)
		if err == nil {
			if enabled {
				return invalid("two-factor authentication is already on")
			}
			if nowUnix()-created < int64(setupLifetime/time.Second) {
				// Empty legacy bindings can be replaced; older token-only
				// bindings still require their original session.
				boundToken, _, hasBinding := strings.Cut(setupToken, ":")
				if (hasBinding && boundToken != hashToken(keepToken)) ||
					(!hasBinding && setupToken != "" && setupToken != hashToken(keepToken)) {
					return invalid("an unfinished setup is already in progress")
				}
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO two_factor(user_id, secret, enabled, last_step, created_at, setup_token)
			VALUES (?, ?, 0, 0, ?, ?)
			ON CONFLICT(user_id) DO UPDATE SET secret = excluded.secret, enabled = 0, last_step = 0,
			created_at = excluded.created_at, setup_token = excluded.setup_token`, userID, secret, nowUnix(), twoFactorSetupBinding(keepToken, passwordHash))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return invalid("two-factor authentication is already on")
		}
		return nil
	})
	return secret, err
}

// EnableTwoFactor turns two-factor authentication on after checking a code
// from the user's app. It returns new recovery codes and ends the user's
// other sessions, which were started with the password alone.
func (s *Store) EnableTwoFactor(ctx context.Context, userID int64, code, keepToken string, policy SessionPolicy) (recovery []string, err error) {
	err = s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		if err := validateAuthorizingSessionTx(ctx, tx, userID, keepToken, policy); err != nil {
			return err
		}
		var currentHash string
		if err := tx.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ? AND disabled = 0`, userID).Scan(&currentHash); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrInvalidCredentials
			}
			return err
		}
		var secret string
		var enabled bool
		var created int64
		var setupToken string
		err := tx.QueryRowContext(ctx, `SELECT secret, enabled, created_at, setup_token FROM two_factor WHERE user_id = ?`, userID).Scan(&secret, &enabled, &created, &setupToken)
		if errors.Is(err, sql.ErrNoRows) {
			return invalid("start the two-factor setup first")
		} else if err != nil {
			return err
		}
		if enabled {
			return invalid("two-factor authentication is already on")
		}
		if nowUnix()-created >= int64(setupLifetime/time.Second) {
			return invalid("the two-factor setup has expired; start it again")
		}
		// Rows created before setup binding cannot prove which password was
		// confirmed when enrollment began.
		boundToken, boundPasswordFingerprint, hasBinding := strings.Cut(setupToken, ":")
		if !hasBinding || boundToken == "" || boundPasswordFingerprint == "" {
			return invalid("the two-factor setup is invalid; start it again")
		}
		if boundToken != hashToken(keepToken) {
			return invalid("the two-factor setup belongs to another session")
		}
		if boundPasswordFingerprint != hashToken(currentHash) {
			return invalid("the password changed; start the two-factor setup again")
		}
		step, ok := totp.Match(secret, normalizeCode(code), time.Now(), 0)
		if !ok {
			return ErrWrongCode
		}
		if _, err := tx.ExecContext(ctx, `UPDATE two_factor SET enabled = 1, last_step = ? WHERE user_id = ?`, step, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND id != ?`, userID, hashToken(keepToken)); err != nil {
			return err
		}
		recovery, err = newRecoveryCodes(ctx, tx, userID)
		emit(Change{Kind: UserChanged, UserID: userID})
		return err
	})
	return recovery, err
}

func twoFactorSetupBinding(token, passwordHash string) string {
	return hashToken(token) + ":" + hashToken(passwordHash)
}

func validateAuthorizingSessionTx(ctx context.Context, tx *sql.Tx, userID int64, token string, policy SessionPolicy) error {
	var owner int64
	var created, seen, expires int64
	var disabled bool
	err := tx.QueryRowContext(ctx, `SELECT s.user_id, s.created_at, s.last_seen_at, s.expires_at, u.disabled
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id = ?`, hashToken(token)).
		Scan(&owner, &created, &seen, &expires, &disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidCredentials
	}
	if err != nil {
		return err
	}
	if owner != userID || disabled || !policy.valid(time.Now(), created, seen, expires) {
		return ErrInvalidCredentials
	}
	return nil
}

// ResetRecoveryCodesConfirmed replaces a user's recovery codes only if the
// password snapshot, session, and second factor are still valid.
func (s *Store) ResetRecoveryCodesConfirmed(ctx context.Context, userID int64, passwordHash, code, sessionToken string,
	policy SessionPolicy) (recovery []string, err error) {
	err = s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		if err := validateAuthorizingSessionTx(ctx, tx, userID, sessionToken, policy); err != nil {
			return err
		}
		var currentHash string
		var disabled bool
		if err := tx.QueryRowContext(ctx, `SELECT password_hash, disabled FROM users WHERE id = ?`, userID).
			Scan(&currentHash, &disabled); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrInvalidCredentials
			}
			return err
		}
		if disabled || currentHash != passwordHash {
			return ErrInvalidCredentials
		}
		if err := useSecondFactorTx(ctx, tx, userID, code); err != nil {
			return err
		}
		recovery, err = newRecoveryCodes(ctx, tx, userID)
		return err
	})
	return recovery, err
}

func useSecondFactorTx(ctx context.Context, tx *sql.Tx, userID int64, code string) error {
	var secret string
	var last int64
	err := tx.QueryRowContext(ctx, `SELECT secret, last_step FROM two_factor WHERE user_id = ? AND enabled = 1`, userID).
		Scan(&secret, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	code = normalizeCode(code)
	if strings.TrimSpace(code) == "" {
		return ErrTwoFactorRequired
	}
	if step, ok := totp.Match(secret, code, time.Now(), last); ok {
		_, err := tx.ExecContext(ctx, `UPDATE two_factor SET last_step = ? WHERE user_id = ?`, step, userID)
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ? AND hash = ?`, userID, hashToken(code))
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrWrongCode
	}
	return nil
}

func newRecoveryCodes(ctx context.Context, tx *sql.Tx, userID int64) ([]string, error) {
	if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
		return nil, err
	}
	var out []string
	for range recoveryCodeCount {
		code := randomCode(12)
		if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_codes(user_id, hash) VALUES (?, ?)`, userID, hashToken(code)); err != nil {
			return nil, err
		}
		out = append(out, group(code, 4))
	}
	return out, nil
}

// DisableTwoFactor turns two-factor authentication off and deletes the
// secret and the recovery codes. It returns ErrNotFound if it was not on.
func (s *Store) DisableTwoFactor(ctx context.Context, userID int64) error {
	return s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		var enabled bool
		err := tx.QueryRowContext(ctx, `DELETE FROM two_factor WHERE user_id = ? RETURNING enabled`, userID).Scan(&enabled)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && !enabled) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, userID)
		emit(Change{Kind: UserChanged, UserID: userID})
		return err
	})
}

// DisableTwoFactorConfirmed disables two-factor authentication only if the
// password snapshot was verified and the supplied second factor is valid.
// Password hashing is done before the write transaction; the transaction
// rejects a password change between verification and the protected mutation.
func (s *Store) DisableTwoFactorConfirmed(ctx context.Context, userID int64, passwordHash, code, sessionToken string, policy SessionPolicy) error {
	return s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		if err := validateAuthorizingSessionTx(ctx, tx, userID, sessionToken, policy); err != nil {
			return err
		}
		var currentHash string
		var disabled bool
		err := tx.QueryRowContext(ctx, `SELECT password_hash, disabled FROM users WHERE id = ?`, userID).
			Scan(&currentHash, &disabled)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidCredentials
		}
		if err != nil {
			return err
		}
		if disabled || currentHash != passwordHash {
			return ErrInvalidCredentials
		}

		if err := useSecondFactorTx(ctx, tx, userID, code); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM two_factor WHERE user_id = ? AND enabled = 1`, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
			return err
		}
		emit(Change{Kind: UserChanged, UserID: userID})
		return nil
	})
}

// UseSecondFactor checks a code from the user's authenticator app or a
// recovery code. Every code is accepted once. It returns
// ErrInvalidCredentials if the code is wrong, and whether a recovery code
// was used.
func (s *Store) UseSecondFactor(ctx context.Context, userID int64, code string) (recovery bool, err error) {
	code = normalizeCode(code)
	err = s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		var secret string
		var last int64
		err := tx.QueryRowContext(ctx, `SELECT secret, last_step FROM two_factor WHERE user_id = ? AND enabled = 1`, userID).Scan(&secret, &last)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidCredentials
		} else if err != nil {
			return err
		}
		if step, ok := totp.Match(secret, code, time.Now(), last); ok {
			_, err := tx.ExecContext(ctx, `UPDATE two_factor SET last_step = ? WHERE user_id = ?`, step, userID)
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ? AND hash = ?`, userID, hashToken(code))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrInvalidCredentials
		}
		recovery = true
		return nil
	})
	return recovery, err
}

// AuthenticateWeb verifies the password and second factor outside the write
// lock. It is used by in-session confirmations, not to create login sessions.
func (s *Store) AuthenticateWeb(ctx context.Context, addr, password, code string) (*User, bool, error) {
	u, err := s.UserByEmail(ctx, email.NormalizeAddress(addr))
	if errors.Is(err, ErrNotFound) {
		_ = bcrypt.CompareHashAndPassword(dummyPasswordHash(), []byte(password))
		return nil, false, ErrInvalidCredentials
	}
	if err != nil {
		return nil, false, err
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) != nil || u.Disabled {
		return nil, false, ErrInvalidCredentials
	}
	if !u.TwoFactor {
		return u, false, nil
	}
	code = normalizeCode(code)
	if strings.TrimSpace(code) == "" {
		return nil, false, ErrTwoFactorRequired
	}
	recovery, err := s.UseSecondFactor(ctx, u.ID, code)
	if errors.Is(err, ErrInvalidCredentials) {
		return nil, false, ErrWrongCode
	}
	return u, recovery, err
}

// LoginWebSession authenticates and inserts the login session in the same
// serialized transaction as second-factor consumption and account-state checks.
// Password hashing happens before that transaction, so bcrypt never holds the
// global write lock.
func (s *Store) LoginWebSession(ctx context.Context, addr, password, code, ip, userAgent string,
	policy SessionPolicy) (u *User, recovery bool, token, csrf string, err error) {
	u, err = s.UserByEmail(ctx, email.NormalizeAddress(addr))
	if errors.Is(err, ErrNotFound) {
		_ = bcrypt.CompareHashAndPassword(dummyPasswordHash(), []byte(password))
		return nil, false, "", "", ErrInvalidCredentials
	}
	if err != nil {
		return nil, false, "", "", err
	}
	passwordHash := u.PasswordHash
	if bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(password)) != nil || u.Disabled {
		return nil, false, "", "", ErrInvalidCredentials
	}

	token, csrf = randomToken(32), randomToken(24)
	now := time.Now()
	err = s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		var enabled bool
		var currentHash string
		var disabled bool
		err := tx.QueryRowContext(ctx, `SELECT password_hash, disabled,
			EXISTS(SELECT 1 FROM two_factor WHERE user_id = users.id AND enabled = 1)
			FROM users WHERE id = ?`, u.ID).Scan(&currentHash, &disabled, &enabled)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidCredentials
		}
		if err != nil {
			return err
		}
		if disabled || currentHash != passwordHash {
			return ErrInvalidCredentials
		}
		u.TwoFactor = enabled
		code = normalizeCode(code)
		if enabled {
			if strings.TrimSpace(code) == "" {
				return ErrTwoFactorRequired
			}
			var secret string
			var last int64
			err := tx.QueryRowContext(ctx, `SELECT secret, last_step FROM two_factor WHERE user_id = ? AND enabled = 1`,
				u.ID).Scan(&secret, &last)
			if err != nil {
				return err
			}
			if step, ok := totp.Match(secret, code, time.Now(), last); ok {
				if _, err := tx.ExecContext(ctx, `UPDATE two_factor SET last_step = ? WHERE user_id = ?`, step, u.ID); err != nil {
					return err
				}
			} else {
				res, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ? AND hash = ?`,
					u.ID, hashToken(code))
				if err != nil {
					return err
				}
				n, err := res.RowsAffected()
				if err != nil {
					return err
				}
				if n == 0 {
					return ErrWrongCode
				}
				recovery = true
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO sessions(id, user_id, csrf_token, created_at, last_seen_at, expires_at, ip, user_agent)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, hashToken(token), u.ID, csrf, now.Unix(), now.Unix(),
			now.Add(policy.idle()).Unix(), ip, truncate(userAgent, 300))
		return err
	})
	if err != nil {
		token, csrf = "", ""
	}
	return u, recovery, token, csrf, err
}

// AppPassword is a password for one mail, calendar or contacts app. It works
// for everything but the web interface.
type AppPassword struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	// LastUsedAt is nil if the password was never used.
	LastUsedAt *time.Time `json:"last_used_at"`
}

// CreateAppPassword creates an app password and returns its secret, which
// is stored only as a hash.
func (s *Store) CreateAppPassword(ctx context.Context, userID int64, name, passwordHash, sessionToken string, policy SessionPolicy) (*AppPassword, string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return nil, "", invalid("enter a name for the app password")
	}
	name = truncate(name, 100)
	secret := randomCode(appPasswordLength)
	ap := &AppPassword{Name: name, CreatedAt: fromUnix(nowUnix())}
	err := s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		if err := validateAuthorizingSessionTx(ctx, tx, userID, sessionToken, policy); err != nil {
			return err
		}
		var currentHash string
		var disabled bool
		err := tx.QueryRowContext(ctx, `SELECT password_hash, disabled FROM users WHERE id = ?`, userID).
			Scan(&currentHash, &disabled)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidCredentials
		}
		if err != nil {
			return err
		}
		if disabled || currentHash != passwordHash {
			return ErrInvalidCredentials
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM app_passwords WHERE user_id = ?`, userID).Scan(&n); err != nil {
			return err
		}
		if n >= maxAppPasswords {
			return invalid("you can have at most %d app passwords", maxAppPasswords)
		}
		// The secret has 100 random bits, so that a fast hash is enough.
		res, err := tx.ExecContext(ctx, `INSERT INTO app_passwords(user_id, name, hash, created_at) VALUES (?, ?, ?, ?)`,
			userID, name, hashToken(secret), ap.CreatedAt.Unix())
		if err != nil {
			return err
		}
		ap.ID, err = res.LastInsertId()
		return err
	})
	if err != nil {
		return nil, "", err
	}
	return ap, group(secret, 4), nil
}

// ListAppPasswords returns a user's app passwords, newest first.
func (s *Store) ListAppPasswords(ctx context.Context, userID int64) ([]AppPassword, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, created_at, last_used_at FROM app_passwords WHERE user_id = ? ORDER BY id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AppPassword{}
	for rows.Next() {
		var ap AppPassword
		var created, used int64
		if err := rows.Scan(&ap.ID, &ap.Name, &created, &used); err != nil {
			return nil, err
		}
		ap.CreatedAt = fromUnix(created)
		if used > 0 {
			t := fromUnix(used)
			ap.LastUsedAt = &t
		}
		out = append(out, ap)
	}
	return out, rows.Err()
}

// DeleteAppPassword revokes an app password and returns its name.
// Connections that logged in with it end.
func (s *Store) DeleteAppPassword(ctx context.Context, userID, id int64) (name string, err error) {
	err = s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		err := tx.QueryRowContext(ctx, `DELETE FROM app_passwords WHERE user_id = ? AND id = ? RETURNING name`, userID, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		emit(Change{Kind: UserChanged, UserID: userID})
		return err
	})
	return name, err
}

// AuthenticateApp verifies the credentials a mail app sent: one of the
// user's app passwords or, unless two-factor authentication is on, the
// account password. If only two-factor authentication prevents the login,
// it returns ErrAppPasswordRequired.
func (s *Store) AuthenticateApp(ctx context.Context, addr, password string) (*User, error) {
	if code := normalizeCode(password); len(code) == appPasswordLength {
		u, err := s.authenticateAppPassword(ctx, addr, code)
		if err == nil || !errors.Is(err, ErrNotFound) {
			return u, err
		}
	}
	u, err := s.Authenticate(ctx, addr, password)
	if err != nil {
		return nil, err
	}
	if u.TwoFactor {
		return nil, ErrAppPasswordRequired
	}
	return u, nil
}

func (s *Store) authenticateAppPassword(ctx context.Context, addr, code string) (*User, error) {
	u, err := s.UserByEmail(ctx, addr)
	if err != nil {
		return nil, err
	}
	var used int64
	err = s.db.QueryRowContext(ctx, `SELECT id, last_used_at FROM app_passwords WHERE user_id = ? AND hash = ?`,
		u.ID, hashToken(code)).Scan(&u.AppPasswordID, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	if u.Disabled {
		return nil, ErrInvalidCredentials
	}
	// Apps may log in for every request, so use is recorded once a minute.
	if now := nowUnix(); now-used > 60 {
		err = s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
			_, err := tx.ExecContext(ctx, `UPDATE app_passwords SET last_used_at = ? WHERE id = ?`, now, u.AppPasswordID)
			return err
		})
	}
	return u, err
}
