package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// Audit sources: the interface through which an audited action was taken.
const (
	SourceWeb  = "web"
	SourceIMAP = "imap"
	SourceSMTP = "smtp"
	SourceDAV  = "dav"
	SourceCLI  = "cli"
	// SourceSystem marks actions the server takes by itself, such as
	// creating the administrator named in its configuration.
	SourceSystem = "system"
)

// AuditEntry records a security-relevant event, such as a sign-in, a
// password change or an administrative change.
type AuditEntry struct {
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	// Actor is the address of the user who acted. For a failed sign-in it
	// is the account that was tried.
	Actor  string `json:"actor"`
	Action string `json:"action"`
	// Target is what the action affected, such as an address or a domain.
	Target string `json:"target"`
	Remote string `json:"remote"`
	Source string `json:"source"`
	Detail string `json:"detail"`
}

// AddAudit records an event. The event is recorded even if ctx has been
// canceled, so that a client disconnecting early cannot suppress it.
func (s *Store) AddAudit(ctx context.Context, e AuditEntry) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		return addAuditTx(ctx, tx, e)
	})
}

func addAuditTx(ctx context.Context, tx *sql.Tx, e AuditEntry) error {
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now()
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_log(created_at, actor, action, target, remote, source, detail) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		e.CreatedAt.Unix(), truncate(e.Actor, 320), truncate(e.Action, 64), truncate(e.Target, 320),
		truncate(e.Remote, 64), truncate(e.Source, 16), truncate(e.Detail, 1000))
	return err
}

// AuditQuery selects audit log entries.
type AuditQuery struct {
	// Before continues a listing: only entries older than the entry with
	// this ID are returned. Zero starts with the newest entry.
	Before int64
	// Limit is the maximum number of entries to return (at most 500).
	Limit int
	// Search matches the actor, action, target, remote address and detail,
	// ignoring ASCII case.
	Search string
}

// ListAudit returns audit log entries, newest first, and whether more
// entries match.
func (s *Store) ListAudit(ctx context.Context, q AuditQuery) ([]AuditEntry, bool, error) {
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 100
	}
	where, args := []string{"1 = 1"}, []any{}
	if q.Before > 0 {
		where = append(where, "id < ?")
		args = append(args, q.Before)
	}
	if t := strings.TrimSpace(q.Search); t != "" {
		like := "%" + escapeLike(t) + "%"
		where = append(where, `(actor LIKE ? ESCAPE '\' OR action LIKE ? ESCAPE '\' OR target LIKE ? ESCAPE '\'
			OR remote LIKE ? ESCAPE '\' OR detail LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like, like, like)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, created_at, actor, action, target, remote, source, detail FROM audit_log
		WHERE `+strings.Join(where, " AND ")+` ORDER BY id DESC LIMIT ?`, append(args, q.Limit+1)...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		var created int64
		if err := rows.Scan(&e.ID, &created, &e.Actor, &e.Action, &e.Target, &e.Remote, &e.Source, &e.Detail); err != nil {
			return nil, false, err
		}
		e.CreatedAt = fromUnix(created)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) > q.Limit {
		return out[:q.Limit], true, nil
	}
	return out, false, nil
}

// PruneAudit deletes audit log entries recorded before the given time and
// returns how many it deleted.
func (s *Store) PruneAudit(ctx context.Context, before time.Time) (int64, error) {
	var n int64
	err := s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM audit_log WHERE created_at < ?`, before.Unix())
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}
