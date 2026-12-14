package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/charles2ke/TitoMail/internal/securemail"
)

// SecureMessage is an encrypted message that its recipients read on this
// server with a password. ID is securemail.ID of the link token.
type SecureMessage struct {
	ID     string
	UserID int64
	// SentMessageID is the sender's copy in their Sent folder.
	SentMessageID  int64
	FromName       string
	FromAddr       string
	Subject        string
	Hint           string
	Sealed         securemail.Sealed
	FailedAttempts int
	OpenedAt       time.Time
	CreatedAt      time.Time
	ExpiresAt      time.Time
}

// SecureStatus describes a secure message to its sender.
type SecureStatus struct {
	ExpiresAt      time.Time  `json:"expires_at"`
	OpenedAt       *time.Time `json:"opened_at,omitempty"`
	FailedAttempts int        `json:"failed_attempts"`
}

// CreateSecureMessage stores a secure message.
func (s *Store) CreateSecureMessage(ctx context.Context, m *SecureMessage) error {
	return s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		return createSecureMessageTx(ctx, tx, m)
	})
}

func createSecureMessageTx(ctx context.Context, tx *sql.Tx, m *SecureMessage) error {
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now().UTC()
	}
	p := m.Sealed.Params
	if err := checkQuotaTx(ctx, tx, m.UserID, int64(len(m.Sealed.Data)+len(m.Sealed.Salt)+len(m.Sealed.Nonce))); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO secure_messages(id, user_id, sent_message_id, from_name, from_addr, subject, hint,
			kdf_time, kdf_memory, kdf_threads, salt, nonce, data, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.UserID, m.SentMessageID, m.FromName, m.FromAddr, m.Subject, m.Hint, p.Time, p.Memory, p.Threads,
		m.Sealed.Salt, m.Sealed.Nonce, m.Sealed.Data, m.CreatedAt.Unix(), m.ExpiresAt.Unix())
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

// EnqueueSecureSend stores the Sent copy, queue entry and secure message together.
func (s *Store) EnqueueSecureSend(ctx context.Context, nm NewMessage, e *QueueEntry, rcpts []string, notBefore time.Time, sm *SecureMessage) (*Message, error) {
	pm := prepare(&nm)
	var sent *Message
	err := s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		if err := checkQuotaTx(ctx, tx, nm.UserID, int64(len(nm.Raw))); err != nil {
			return err
		}
		var err error
		sent, err = insertMessageTx(ctx, tx, pm)
		if err != nil {
			return err
		}
		e.SentCopyID, sm.SentMessageID = sent.ID, sent.ID
		if err := enqueueTx(ctx, tx, e, rcpts, notBefore); err != nil {
			return err
		}
		if err := createSecureMessageTx(ctx, tx, sm); err != nil {
			return err
		}
		emit(Change{Kind: MessagesAdded, UserID: nm.UserID, MailboxID: nm.MailboxID, UIDs: []uint32{sent.UID}, Source: nm.Source})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return sent, nil
}

// SetSecureMessageSent records the sender's Sent copy of a secure message.
func (s *Store) SetSecureMessageSent(ctx context.Context, id string, sentMessageID int64) error {
	return s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		_, err := tx.ExecContext(ctx, `UPDATE secure_messages SET sent_message_id = ? WHERE id = ?`, sentMessageID, id)
		return err
	})
}

// GetSecureMessage returns a secure message that has not expired.
func (s *Store) GetSecureMessage(ctx context.Context, id string) (*SecureMessage, error) {
	var m SecureMessage
	var opened, created, expires int64
	p := &m.Sealed.Params
	err := s.db.QueryRowContext(ctx, `SELECT id, user_id, sent_message_id, from_name, from_addr, subject, hint,
		kdf_time, kdf_memory, kdf_threads, salt, nonce, data, failed_attempts, opened_at, created_at, expires_at
		FROM secure_messages WHERE id = ? AND expires_at > ?`, id, time.Now().Unix()).
		Scan(&m.ID, &m.UserID, &m.SentMessageID, &m.FromName, &m.FromAddr, &m.Subject, &m.Hint,
			&p.Time, &p.Memory, &p.Threads, &m.Sealed.Salt, &m.Sealed.Nonce, &m.Sealed.Data,
			&m.FailedAttempts, &opened, &created, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	m.OpenedAt, m.CreatedAt, m.ExpiresAt = fromUnix(opened), fromUnix(created), fromUnix(expires)
	return &m, nil
}

// GetSecureMessageInfo returns public metadata without loading the ciphertext.
func (s *Store) GetSecureMessageInfo(ctx context.Context, id string) (*SecureMessage, error) {
	var m SecureMessage
	var expires int64
	err := s.db.QueryRowContext(ctx, `SELECT from_name, from_addr, subject, hint, failed_attempts, expires_at
		FROM secure_messages WHERE id = ? AND expires_at > ?`, id, time.Now().Unix()).
		Scan(&m.FromName, &m.FromAddr, &m.Subject, &m.Hint, &m.FailedAttempts, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	m.ExpiresAt = fromUnix(expires)
	return &m, nil
}

// SecureMessageFailed records a wrong password for a secure message and
// returns how many attempts are left. The message is deleted once max wrong
// passwords have been given.
func (s *Store) SecureMessageFailed(ctx context.Context, id string, max int) (left int, err error) {
	err = s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		var n int
		err := tx.QueryRowContext(ctx, `UPDATE secure_messages SET failed_attempts = failed_attempts + 1 WHERE id = ?
			RETURNING failed_attempts`, id).Scan(&n)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if left = max - n; left <= 0 {
			left = 0
			_, err = tx.ExecContext(ctx, `DELETE FROM secure_messages WHERE id = ?`, id)
		}
		return err
	})
	return left, err
}

// SecureMessageOpened records that a secure message was opened, the first
// time it is.
func (s *Store) SecureMessageOpened(ctx context.Context, id string) error {
	return s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		_, err := tx.ExecContext(ctx, `UPDATE secure_messages SET opened_at = ? WHERE id = ? AND opened_at = 0`, time.Now().Unix(), id)
		return err
	})
}

// SecureStatusForSent returns the status of the secure message whose Sent
// copy is sentMessageID, or nil if there is none (or it has expired).
func (s *Store) SecureStatusForSent(ctx context.Context, userID, sentMessageID int64) (*SecureStatus, error) {
	var st SecureStatus
	var opened, expires int64
	err := s.db.QueryRowContext(ctx, `SELECT failed_attempts, opened_at, expires_at FROM secure_messages
		WHERE user_id = ? AND sent_message_id = ? AND expires_at > ? ORDER BY created_at DESC LIMIT 1`,
		userID, sentMessageID, time.Now().Unix()).Scan(&st.FailedAttempts, &opened, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	st.ExpiresAt = fromUnix(expires)
	if opened != 0 {
		t := fromUnix(opened)
		st.OpenedAt = &t
	}
	return &st, nil
}

// DeleteSecureMessage deletes a secure message by ID.
func (s *Store) DeleteSecureMessage(ctx context.Context, id string) error {
	return s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM secure_messages WHERE id = ?`, id)
		return err
	})
}

// RevokeSecureMessages deletes the secure messages whose Sent copy is
// sentMessageID, so that their links stop working, and returns how many
// there were.
func (s *Store) RevokeSecureMessages(ctx context.Context, userID, sentMessageID int64) (int64, error) {
	var n int64
	err := s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM secure_messages WHERE user_id = ? AND sent_message_id = ?`, userID, sentMessageID)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}
