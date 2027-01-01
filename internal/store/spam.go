package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/spam"
)

const schemaV9 = `
-- The trainable spam filter of each user. Tokens are hashes of words.
CREATE TABLE spam_tokens (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	token INTEGER NOT NULL,
	spam INTEGER NOT NULL DEFAULT 0,
	ham INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (user_id, token)
) WITHOUT ROWID;
CREATE TABLE spam_totals (
	user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	spam INTEGER NOT NULL DEFAULT 0,
	ham INTEGER NOT NULL DEFAULT 0
);
-- What was learned from each message (1 spam, 0 good, -1 nothing yet) and
-- what should be learned from it, so that changing one's mind unlearns.
CREATE TABLE spam_training (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	blob_id INTEGER NOT NULL REFERENCES blobs(id) ON DELETE CASCADE,
	want INTEGER NOT NULL,
	learned INTEGER NOT NULL DEFAULT -1,
	PRIMARY KEY (user_id, blob_id)
) WITHOUT ROWID;
CREATE INDEX spam_training_blob ON spam_training(blob_id);
CREATE INDEX spam_training_pending ON spam_training(user_id) WHERE want <> learned;
`

const (
	spamSettingsKey = "spam_settings"
	// maxSpamTokens limits a user's word list; words seen once go first.
	maxSpamTokens = 200_000
	// maxTrainExisting limits how many messages of each kind TrainExisting
	// queues.
	maxTrainExisting = 1000
)

// SpamSettings configures content-based spam scoring for the server.
type SpamSettings struct {
	Enabled bool `json:"enabled"`
	// Threshold is the score from which mail goes to Junk.
	Threshold float64 `json:"threshold"`
}

// GetSpamSettings returns the server's spam settings.
func (s *Store) GetSpamSettings(ctx context.Context) (SpamSettings, error) {
	set := SpamSettings{Enabled: true, Threshold: spam.DefaultThreshold}
	v, err := s.GetMeta(ctx, spamSettingsKey)
	if errors.Is(err, ErrNotFound) {
		return set, nil
	} else if err != nil {
		return set, err
	}
	return set, json.Unmarshal([]byte(v), &set)
}

// SetSpamSettings changes the server's spam settings.
func (s *Store) SetSpamSettings(ctx context.Context, set SpamSettings) error {
	if !(set.Threshold >= 1 && set.Threshold <= 20) {
		return invalid("the Junk threshold must be between 1 and 20")
	}
	return s.SetMeta(ctx, spamSettingsKey, jsonString(set))
}

// noteJunkMoveTx queues training when the user moves or copies messages into
// or out of Junk. Deleting spam says nothing about it.
func noteJunkMoveTx(ctx context.Context, tx *sql.Tx, userID int64, msgs []*Message, dstID int64) error {
	var junk, trash int64
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(CASE WHEN special_use = ? THEN id END), 0),
		COALESCE(MAX(CASE WHEN special_use = ? THEN id END), 0) FROM mailboxes WHERE user_id = ?`,
		SpecialJunk, SpecialTrash, userID).Scan(&junk, &trash)
	if err != nil {
		return err
	}
	for _, m := range msgs {
		switch {
		case dstID == junk:
			err = queueTrainingTx(ctx, tx, userID, m.BlobID, true)
		case m.MailboxID == junk && dstID != trash:
			err = queueTrainingTx(ctx, tx, userID, m.BlobID, false)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func queueTrainingTx(ctx context.Context, tx *sql.Tx, userID, blobID int64, isSpam bool) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO spam_training(user_id, blob_id, want) VALUES (?, ?, ?)
		ON CONFLICT(user_id, blob_id) DO UPDATE SET want = excluded.want`, userID, blobID, boolInt(isSpam))
	return err
}

// LearnHam queues a message as an example of good mail, unless something was
// learned from it already.
func (s *Store) LearnHam(ctx context.Context, userID, blobID int64) error {
	return s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO spam_training(user_id, blob_id, want)
			SELECT ?, id, 0 FROM blobs WHERE id = ?`, userID, blobID)
		return err
	})
}

// TrainExisting queues the newest messages in Junk as spam, and those the
// user has read in the inbox, the archive and their own folders as good mail.
// It returns the number of messages that are new to the filter.
func (s *Store) TrainExisting(ctx context.Context, userID int64) (int64, error) {
	var n int64
	err := s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		for _, q := range []struct{ want, cond string }{
			{"1", `b.special_use = '` + SpecialJunk + `'`},
			{"0", `b.special_use IN ('', '` + SpecialInbox + `', '` + SpecialArchive + `') AND m.seen = 1`},
		} {
			res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO spam_training(user_id, blob_id, want)
				SELECT m.user_id, m.blob_id, `+q.want+` FROM messages m JOIN mailboxes b ON b.id = m.mailbox_id
				WHERE m.user_id = ? AND m.deleted = 0 AND `+q.cond+` ORDER BY m.received_at DESC LIMIT ?`, userID, maxTrainExisting)
			if err != nil {
				return err
			}
			c, _ := res.RowsAffected()
			n += c
		}
		return nil
	})
	return n, err
}

// ProcessTraining learns from up to limit queued messages; a userID of zero
// means those of all users. It returns how many it handled.
func (s *Store) ProcessTraining(ctx context.Context, userID int64, limit int) (int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, blob_id, want FROM spam_training
		WHERE want <> learned AND (? = 0 OR user_id = ?) LIMIT ?`, userID, userID, limit)
	if err != nil {
		return 0, err
	}
	type job struct{ user, blob, want int64 }
	var jobs []job
	for rows.Next() {
		var j job
		if err := rows.Scan(&j.user, &j.blob, &j.want); err != nil {
			rows.Close()
			return 0, err
		}
		jobs = append(jobs, j)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for i, j := range jobs {
		raw, err := s.ReadBlob(ctx, j.blob)
		if errors.Is(err, ErrNotFound) {
			continue // deleted in the meantime
		} else if err != nil {
			return i, err
		}
		tokens := spam.Tokens(email.Parse(raw))
		err = s.write(ctx, func(tx *sql.Tx, _ emitFunc) error { return learnTx(ctx, tx, j.user, j.blob, j.want, tokens) })
		if err != nil {
			return i, err
		}
	}
	return len(jobs), nil
}

func learnTx(ctx context.Context, tx *sql.Tx, userID, blobID, want int64, tokens []int64) error {
	var learned int64
	err := tx.QueryRowContext(ctx, `SELECT learned FROM spam_training WHERE user_id = ? AND blob_id = ? AND want = ? AND want <> learned`,
		userID, blobID, want).Scan(&learned)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // handled or changed by someone else
	} else if err != nil {
		return err
	}
	var dSpam, dHam int64
	if want == 1 {
		dSpam = 1
	} else {
		dHam = 1
	}
	switch learned {
	case 1:
		dSpam--
	case 0:
		dHam--
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO spam_totals(user_id, spam, ham) VALUES (?1, MAX(?2, 0), MAX(?3, 0))
		ON CONFLICT(user_id) DO UPDATE SET spam = MAX(spam + ?2, 0), ham = MAX(ham + ?3, 0)`, userID, dSpam, dHam); err != nil {
		return err
	}
	st, err := tx.PrepareContext(ctx, `INSERT INTO spam_tokens(user_id, token, spam, ham) VALUES (?1, ?2, MAX(?3, 0), MAX(?4, 0))
		ON CONFLICT(user_id, token) DO UPDATE SET spam = MAX(spam + ?3, 0), ham = MAX(ham + ?4, 0)`)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, t := range tokens {
		if _, err := st.ExecContext(ctx, userID, t, dSpam, dHam); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE spam_training SET learned = want WHERE user_id = ? AND blob_id = ?`, userID, blobID)
	return err
}

// SpamTotals returns how many messages the user's filter has learned.
func (s *Store) SpamTotals(ctx context.Context, userID int64) (spam.Counts, error) {
	var c spam.Counts
	err := s.db.QueryRowContext(ctx, `SELECT spam, ham FROM spam_totals WHERE user_id = ?`, userID).Scan(&c.Spam, &c.Ham)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return c, err
}

// SpamProbability asks the user's filter about a message. ok is false until
// the filter has learned enough.
func (s *Store) SpamProbability(ctx context.Context, userID int64, m *email.Message) (p float64, ok bool, err error) {
	total, err := s.SpamTotals(ctx, userID)
	if err != nil || !total.Ready() {
		return 0.5, false, err
	}
	counts := map[int64]spam.Counts{}
	for _, part := range chunk(spam.Tokens(m), 500) {
		rows, err := s.db.QueryContext(ctx, `SELECT token, spam, ham FROM spam_tokens WHERE user_id = ? AND token IN (`+
			placeholders(len(part))+`)`, append([]any{userID}, int64Args(part)...)...)
		if err != nil {
			return 0.5, false, err
		}
		for rows.Next() {
			var t int64
			var c spam.Counts
			if err := rows.Scan(&t, &c.Spam, &c.Ham); err != nil {
				rows.Close()
				return 0.5, false, err
			}
			counts[t] = c
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0.5, false, err
		}
	}
	return spam.Probability(counts, total), true, nil
}

// ResetSpamFilter makes the user's filter forget everything.
func (s *Store) ResetSpamFilter(ctx context.Context, userID int64) error {
	return s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		for _, table := range []string{"spam_tokens", "spam_totals", "spam_training"} {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE user_id = ?`, userID); err != nil {
				return err
			}
		}
		return nil
	})
}

// pruneSpamTokensTx drops rare words of users with very long word lists.
func pruneSpamTokensTx(ctx context.Context, tx *sql.Tx, limit int) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM spam_tokens WHERE spam + ham <= 1 AND user_id IN
		(SELECT user_id FROM spam_tokens GROUP BY user_id HAVING COUNT(*) > ?)`, limit)
	return err
}
