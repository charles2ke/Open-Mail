package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
)

const schemaV11 = `
-- Messages imported from other servers, so that imports can be repeated.
CREATE TABLE imported_messages (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	source TEXT NOT NULL,
	folder TEXT NOT NULL,
	uid_validity INTEGER NOT NULL,
	uid INTEGER NOT NULL,
	PRIMARY KEY (user_id, source, folder, uid_validity, uid)
) WITHOUT ROWID;
`

// ImportSource identifies a folder on another server.
type ImportSource struct {
	// Account is the user and host the folder belongs to.
	Account     string
	Folder      string
	UIDValidity uint32
}

// ImportDedup says which existing copies of a message make another one
// unnecessary.
type ImportDedup int

const (
	// DedupNone always adds the message.
	DedupNone ImportDedup = iota
	// DedupMailbox looks for the same content in the target mailbox.
	DedupMailbox
	// DedupAccount looks for the same content in all of the user's mail.
	DedupAccount
)

// ImportedUIDs returns the UIDs that were imported from a folder. renumbered
// reports whether messages were imported before the server renumbered it.
func (s *Store) ImportedUIDs(ctx context.Context, userID int64, src ImportSource) (uids map[uint32]bool, renumbered bool, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT uid FROM imported_messages WHERE user_id = ? AND source = ? AND folder = ? AND uid_validity = ?`,
		userID, src.Account, src.Folder, src.UIDValidity)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	uids = map[uint32]bool{}
	for rows.Next() {
		var uid uint32
		if err := rows.Scan(&uid); err != nil {
			return nil, false, err
		}
		uids[uid] = true
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM imported_messages WHERE user_id = ? AND source = ? AND folder = ? AND uid_validity <> ?)`,
		userID, src.Account, src.Folder, src.UIDValidity).Scan(&renumbered)
	return uids, renumbered, err
}

// ImportMessage adds the message with the UID in src, unless it was
// imported before or dedup finds a copy, and remembers that it did. The
// label, if any, is created as needed and also added to a copy it finds. It
// reports whether a message was added.
func (s *Store) ImportMessage(ctx context.Context, nm NewMessage, src ImportSource, uid uint32, label string, dedup ImportDedup) (bool, error) {
	if label != "" {
		var err error
		if label, _, err = validateLabel(label, ""); err != nil {
			return false, err
		}
	}
	pm := prepare(&nm)
	sum := sha256.Sum256(nm.Raw)
	hash := hex.EncodeToString(sum[:])
	added := false
	err := s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		added = false
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO imported_messages(user_id, source, folder, uid_validity, uid) VALUES (?, ?, ?, ?, ?)`,
			nm.UserID, src.Account, src.Folder, src.UIDValidity, uid)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		var labelID int64
		if label != "" {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO labels(user_id, name, color, created_at) VALUES (?, ?, '', ?)`,
				nm.UserID, label, nowUnix()); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `SELECT id FROM labels WHERE user_id = ? AND name = ?`, nm.UserID, label).Scan(&labelID); err != nil {
				return err
			}
			nm.LabelIDs = []int64{labelID}
		}
		if dedup != DedupNone {
			var id int64
			err := tx.QueryRowContext(ctx, `SELECT m.id FROM messages m JOIN blobs b ON b.id = m.blob_id
				WHERE b.hash = ? AND m.user_id = ? AND (? OR m.mailbox_id = ?) ORDER BY m.id LIMIT 1`,
				hash, nm.UserID, dedup == DedupAccount, nm.MailboxID).Scan(&id)
			if err == nil {
				if labelID > 0 {
					if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO message_labels(message_id, label_id) VALUES (?, ?)`, id, labelID); err != nil {
						return err
					}
					emit(Change{Kind: MessagesUpdated, UserID: nm.UserID})
				}
				return nil
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if err := checkQuotaTx(ctx, tx, nm.UserID, int64(len(nm.Raw))); err != nil {
			return err
		}
		m, err := insertMessageTx(ctx, tx, pm)
		if err != nil {
			return err
		}
		added = true
		emit(Change{Kind: MessagesAdded, UserID: nm.UserID, MailboxID: nm.MailboxID, UIDs: []uint32{m.UID}, Source: nm.Source})
		return nil
	})
	return added && err == nil, err
}
