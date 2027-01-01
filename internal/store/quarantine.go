package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const schemaV10 = `
-- Incoming messages in which the virus scanner found malware. Administrators
-- release or delete them.
CREATE TABLE quarantine (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	created_at INTEGER NOT NULL,
	virus TEXT NOT NULL,
	remote TEXT NOT NULL,
	mail_from TEXT NOT NULL,
	from_addr TEXT NOT NULL,
	rcpts_json TEXT NOT NULL,
	subject TEXT NOT NULL,
	message_id TEXT NOT NULL,
	spam INTEGER NOT NULL,
	sender_verified INTEGER NOT NULL,
	from_verified INTEGER NOT NULL,
	size INTEGER NOT NULL,
	data BLOB NOT NULL
);
CREATE INDEX quarantine_created ON quarantine(created_at);
`

const (
	// QuarantineRetention is how long quarantined messages are kept.
	QuarantineRetention = 30 * 24 * time.Hour
	// maxQuarantineBytes keeps infected mail from filling the disk.
	maxQuarantineBytes = 1 << 30
)

// ErrQuarantineFull is returned when the quarantine has no more space.
var ErrQuarantineFull = errors.New("the quarantine is full")

// Quarantined is an incoming message that was withheld from its recipients.
type Quarantined struct {
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Virus     string    `json:"virus"`
	// Remote is the address of the server that sent the message.
	Remote     string   `json:"remote"`
	MailFrom   string   `json:"mail_from"`
	From       string   `json:"from"`
	Recipients []string `json:"recipients"`
	Subject    string   `json:"subject"`
	Size       int64    `json:"size"`

	MessageID      string `json:"-"`
	Spam           bool   `json:"-"`
	SenderVerified bool   `json:"-"`
	FromVerified   bool   `json:"-"`
	Data           []byte `json:"-"`
}

// AddQuarantined stores a message in the quarantine.
func (s *Store) AddQuarantined(ctx context.Context, q *Quarantined) error {
	return s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		var used int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(size), 0) FROM quarantine`).Scan(&used); err != nil {
			return err
		}
		if used+int64(len(q.Data)) > maxQuarantineBytes {
			return ErrQuarantineFull
		}
		q.CreatedAt, q.Size = time.Now().UTC().Truncate(time.Second), int64(len(q.Data))
		res, err := tx.ExecContext(ctx, `INSERT INTO quarantine(created_at, virus, remote, mail_from, from_addr, rcpts_json, subject, message_id,
			spam, sender_verified, from_verified, size, data) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			q.CreatedAt.Unix(), q.Virus, q.Remote, q.MailFrom, q.From, jsonString(q.Recipients), q.Subject, q.MessageID,
			boolInt(q.Spam), boolInt(q.SenderVerified), boolInt(q.FromVerified), q.Size, q.Data)
		if err != nil {
			return err
		}
		q.ID, _ = res.LastInsertId()
		return nil
	})
}

// ListQuarantine returns the newest quarantined messages without their data.
func (s *Store) ListQuarantine(ctx context.Context, limit int) ([]*Quarantined, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, created_at, virus, remote, mail_from, from_addr, rcpts_json, subject, size
		FROM quarantine ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Quarantined{}
	for rows.Next() {
		var q Quarantined
		var created int64
		var rcpts string
		if err := rows.Scan(&q.ID, &created, &q.Virus, &q.Remote, &q.MailFrom, &q.From, &rcpts, &q.Subject, &q.Size); err != nil {
			return nil, err
		}
		q.CreatedAt = fromUnix(created)
		if err := json.Unmarshal([]byte(rcpts), &q.Recipients); err != nil {
			return nil, err
		}
		out = append(out, &q)
	}
	return out, rows.Err()
}

// ReleaseQuarantined queues a quarantined message for its recipients.
func (s *Store) ReleaseQuarantined(ctx context.Context, id int64) (*Quarantined, error) {
	q := &Quarantined{ID: id}
	err := s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		var rcpts string
		err := tx.QueryRowContext(ctx, `DELETE FROM quarantine WHERE id = ? RETURNING virus, mail_from, rcpts_json, subject, message_id,
			spam, sender_verified, from_verified, data`, id).Scan(&q.Virus, &q.MailFrom, &rcpts, &q.Subject, &q.MessageID,
			&q.Spam, &q.SenderVerified, &q.FromVerified, &q.Data)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(rcpts), &q.Recipients); err != nil {
			return err
		}
		return enqueueTx(ctx, tx, &QueueEntry{MailFrom: q.MailFrom, MessageID: q.MessageID, Subject: q.Subject, Data: q.Data,
			Spam: q.Spam, SenderVerified: q.SenderVerified, FromVerified: q.FromVerified}, q.Recipients, time.Now())
	})
	return q, err
}

// DeleteQuarantined deletes a quarantined message for good.
func (s *Store) DeleteQuarantined(ctx context.Context, id int64) (*Quarantined, error) {
	q := &Quarantined{ID: id}
	err := s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		var rcpts string
		err := tx.QueryRowContext(ctx, `DELETE FROM quarantine WHERE id = ? RETURNING virus, rcpts_json`, id).Scan(&q.Virus, &rcpts)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		return json.Unmarshal([]byte(rcpts), &q.Recipients)
	})
	return q, err
}
