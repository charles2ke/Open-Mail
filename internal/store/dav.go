package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
)

// ErrPrecondition is returned when an object changed since the client last
// saw it.
var ErrPrecondition = errors.New("the item has changed in the meantime")

// ErrUIDConflict is returned when another object has the UID already.
var ErrUIDConflict = errors.New("another item has this UID")

// maxCards bounds the cards in an address book.
const maxCards = 20000

// DAVObject is an event (with its changed instances) or a contact as
// CalDAV and CardDAV clients see it.
type DAVObject struct {
	Name string
	UID  string
	// Rev changes with every change of the object.
	Rev     int64
	Deleted bool
	// ContactID is the contact a card belongs to, 0 if there is none.
	ContactID int64
	// Data is the vCard a client stored, or for events what the client
	// stored beyond the event. Nil if there is nothing.
	Data []byte
	// MetadataOnly indicates that Data was not fetched.
	MetadataOnly bool
}

const (
	davEventCols = `name, uid, rev, deleted, 0, extra`
	davCardCols  = `name, uid, rev, deleted, COALESCE(contact_id, 0), data`
	davEventByID = `SELECT ` + davEventCols + ` FROM dav_events WHERE calendar_id = ? AND name = ? AND deleted = 0`
	davCardByID  = `SELECT ` + davCardCols + ` FROM dav_cards WHERE user_id = ? AND name = ? AND deleted = 0`
)

func queryDAV(ctx context.Context, q queryer, query string, args ...any) ([]*DAVObject, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*DAVObject
	for rows.Next() {
		var o DAVObject
		if err := rows.Scan(&o.Name, &o.UID, &o.Rev, &o.Deleted, &o.ContactID, &o.Data); err != nil {
			return nil, err
		}
		out = append(out, &o)
	}
	return out, rows.Err()
}

func oneDAV(ctx context.Context, q queryer, query string, args ...any) (*DAVObject, error) {
	list, err := queryDAV(ctx, q, query, args...)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrNotFound
	}
	return list[0], nil
}

// DAVEvents returns the objects of a calendar changed after revision
// since, by revision. Deleted ones are included if since is not zero.
func (s *Store) DAVEvents(ctx context.Context, calID, since int64) ([]*DAVObject, error) {
	return queryDAV(ctx, s.db, `SELECT `+davEventCols+` FROM dav_events WHERE calendar_id = ? AND rev > ?
		AND (deleted = 0 OR ? > 0) ORDER BY rev, name`, calID, since, since)
}

// DAVEventMetadata returns event metadata without fetching stored extras.
// A positive limit bounds the number of rows returned.
func (s *Store) DAVEventMetadata(ctx context.Context, calID, since int64, limit int) ([]*DAVObject, error) {
	query := `SELECT name, uid, rev, deleted, 0, NULL FROM dav_events WHERE calendar_id = ? AND rev > ?
		AND (deleted = 0 OR ? > 0) ORDER BY rev, name`
	args := []any{calID, since, since}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	list, err := queryDAV(ctx, s.db, query, args...)
	for _, o := range list {
		o.MetadataOnly = true
	}
	return list, err
}

// DAVEventMetadataByName returns one event without its stored extras.
func (s *Store) DAVEventMetadataByName(ctx context.Context, calID int64, name string) (*DAVObject, error) {
	o, err := oneDAV(ctx, s.db, `SELECT name, uid, rev, deleted, 0, NULL
		FROM dav_events WHERE calendar_id = ? AND name = ? AND deleted = 0`, calID, name)
	if o != nil {
		o.MetadataOnly = true
	}
	return o, err
}

// DAVEvent returns the object with the name in a calendar.
func (s *Store) DAVEvent(ctx context.Context, calID int64, name string) (*DAVObject, error) {
	return oneDAV(ctx, s.db, davEventByID, calID, name)
}

// DAVCards returns the cards of a user changed after revision since, like
// DAVEvents.
func (s *Store) DAVCards(ctx context.Context, userID, since int64) ([]*DAVObject, error) {
	return queryDAV(ctx, s.db, `SELECT `+davCardCols+` FROM dav_cards WHERE user_id = ? AND rev > ?
		AND (deleted = 0 OR ? > 0) ORDER BY rev, name`, userID, since, since)
}

// DAVCardMetadata returns card metadata without fetching stored vCard bodies.
// A positive limit bounds the number of rows returned.
func (s *Store) DAVCardMetadata(ctx context.Context, userID, since int64, limit int) ([]*DAVObject, error) {
	query := `SELECT name, uid, rev, deleted, COALESCE(contact_id, 0), NULL FROM dav_cards WHERE user_id = ? AND rev > ?
		AND (deleted = 0 OR ? > 0) ORDER BY rev, name`
	args := []any{userID, since, since}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	list, err := queryDAV(ctx, s.db, query, args...)
	for _, o := range list {
		o.MetadataOnly = true
	}
	return list, err
}

// DAVCardMetadataByName returns one card without its stored vCard body.
func (s *Store) DAVCardMetadataByName(ctx context.Context, userID int64, name string) (*DAVObject, error) {
	o, err := oneDAV(ctx, s.db, `SELECT name, uid, rev, deleted, COALESCE(contact_id, 0), NULL
		FROM dav_cards WHERE user_id = ? AND name = ? AND deleted = 0`, userID, name)
	if o != nil {
		o.MetadataOnly = true
	}
	return o, err
}

// DAVCard returns the card with the name.
func (s *Store) DAVCard(ctx context.Context, userID int64, name string) (*DAVObject, error) {
	return oneDAV(ctx, s.db, davCardByID, userID, name)
}

// DAVCalendarRev returns the latest revision of a calendar's events.
func (s *Store) DAVCalendarRev(ctx context.Context, calID int64) (int64, error) {
	return s.davRev(ctx, `SELECT COALESCE(max(rev), 1) FROM dav_events WHERE calendar_id = ?`, calID)
}

// DAVCardsRev returns the latest revision of a user's cards.
func (s *Store) DAVCardsRev(ctx context.Context, userID int64) (int64, error) {
	return s.davRev(ctx, `SELECT COALESCE(max(rev), 1) FROM dav_cards WHERE user_id = ?`, userID)
}

func (s *Store) davRev(ctx context.Context, query string, id int64) (rev int64, err error) {
	err = s.db.QueryRowContext(ctx, query, id).Scan(&rev)
	return rev, err
}

// checkDAV compares the live object, as oneDAV returned it, with the
// revision a change is based on, 0 for none.
func checkDAV(cur *DAVObject, err error, rev int64) error {
	switch {
	case errors.Is(err, ErrNotFound):
		if rev != 0 {
			return ErrPrecondition
		}
		return nil
	case err != nil:
		return err
	case cur.Rev != rev:
		return ErrPrecondition
	}
	return nil
}

// PutDAVEvent stores the rows of one event as the object with the name,
// replacing all rows it had. rev is the revision of the object the change
// is based on, 0 to create it. extra is kept for later retrieval.
func (s *Store) PutDAVEvent(ctx context.Context, calID int64, name string, rev int64, rows []*CalendarEvent, extra []byte) error {
	if len(rows) == 0 {
		return invalid("there is no event")
	}
	uid := strings.TrimSpace(rows[0].UID)
	for _, e := range rows {
		e.CalendarID = calID
		if err := e.normalize(); err != nil {
			return err
		}
		if e.UID != uid {
			return invalid("all events must have the same UID")
		}
	}
	return s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		cur, err := oneDAV(ctx, tx, davEventByID, calID, name)
		if err := checkDAV(cur, err, rev); err != nil {
			return err
		}
		if cur != nil && cur.UID != uid {
			return ErrUIDConflict
		}
		if cur == nil {
			// The name must exist before the rows, or the trigger picks one.
			if _, err := tx.ExecContext(ctx, `INSERT INTO dav_events(calendar_id, name, uid, rev) VALUES (?, ?, ?, 0)
				ON CONFLICT(calendar_id, name) DO UPDATE SET uid = excluded.uid, deleted = 0`, calID, name, uid); err != nil {
				if isUniqueErr(err) {
					return ErrUIDConflict
				}
				return err
			}
		}
		old, err := queryEvents(ctx, tx, `SELECT `+eventCols+` FROM calendar_events e WHERE e.calendar_id = ? AND e.uid = ?`, calID, uid)
		if err != nil {
			return err
		}
		ids := map[int64]int64{}
		for _, e := range old {
			ids[unixOrZero(e.RecurrenceID)] = e.ID
		}
		for _, e := range rows {
			rid := unixOrZero(e.RecurrenceID)
			if id, ok := ids[rid]; ok {
				e.ID = id
				delete(ids, rid)
				err = updateEventRow(ctx, tx, e)
			} else {
				err = insertEvent(ctx, tx, e)
			}
			if errors.Is(err, ErrConflict) {
				return invalid("the event has the same instance twice")
			}
			if err != nil {
				return err
			}
		}
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `DELETE FROM calendar_events WHERE id = ?`, id); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE dav_events SET extra = ? WHERE calendar_id = ? AND name = ?`, extra, calID, name); err != nil {
			return err
		}
		return emitCalendarChange(ctx, tx, emit, calID)
	})
}

// DeleteDAVEvent deletes an event object only if it still has revision rev.
// The revision check and deletion share a transaction so a stale DAV request
// cannot delete a newer event.
func (s *Store) DeleteDAVEvent(ctx context.Context, calID int64, name string, rev int64) error {
	return s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		cur, err := oneDAV(ctx, tx, davEventByID, calID, name)
		if err != nil {
			return err
		}
		if cur.Rev != rev {
			return ErrPrecondition
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM calendar_events WHERE calendar_id = ? AND uid = ?`, calID, cur.UID); err != nil {
			return err
		}
		return emitCalendarChange(ctx, tx, emit, calID)
	})
}

// PutDAVCard stores a vCard as the object with the name. rev is as for
// PutDAVEvent. The card belongs to the contact with the first of the
// addresses that no other card has, which gets the details of c; without
// one, the card is kept only for address book clients.
func (s *Store) PutDAVCard(ctx context.Context, userID int64, name, uid string, rev int64, data []byte, c Contact, addrs []string) error {
	return s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		cur, err := oneDAV(ctx, tx, davCardByID, userID, name)
		if err := checkDAV(cur, err, rev); err != nil {
			return err
		}
		if cur != nil && cur.UID != uid {
			return ErrUIDConflict
		}
		size, contactID := int64(len(data)), int64(0)
		if cur != nil {
			size, contactID = size-int64(len(cur.Data)), cur.ContactID
		} else {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM dav_cards WHERE user_id = ? AND deleted = 0`, userID).Scan(&n); err != nil {
				return err
			}
			if n >= maxCards {
				return invalid("the address book is full")
			}
		}
		if size > 0 {
			if err := checkQuotaTx(ctx, tx, userID, size); err != nil {
				return err
			}
		}
		addr, holder := "", int64(0)
		for _, a := range addrs {
			var id int64
			var saved bool
			err := tx.QueryRowContext(ctx, `SELECT id, saved FROM contacts WHERE user_id = ? AND email = ?`, userID, a).Scan(&id, &saved)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err != nil || id == contactID || !saved {
				addr, holder = a, id
				break
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE dav_clock SET rev = rev + 1`); err != nil {
			return err
		}
		// This unlinks the card from its contact, so that the triggers
		// leave the card alone until the contact is settled.
		if _, err := tx.ExecContext(ctx, `INSERT INTO dav_cards(user_id, name, uid, rev, data) SELECT ?, ?, ?, rev, ? FROM dav_clock WHERE true
			ON CONFLICT(user_id, name) DO UPDATE SET uid = excluded.uid, rev = excluded.rev, data = excluded.data, deleted = 0, contact_id = NULL`,
			userID, name, uid, data); err != nil {
			if isUniqueErr(err) {
				return ErrUIDConflict
			}
			return err
		}
		if contactID != 0 && (addr == "" || (holder != 0 && holder != contactID)) {
			// The contact has no address left, or gives way to the
			// collected one that has the new address.
			if _, err := tx.ExecContext(ctx, `DELETE FROM contacts WHERE id = ?`, contactID); err != nil {
				return err
			}
			contactID = 0
		}
		if addr == "" {
			return nil
		}
		if contactID == 0 {
			contactID = holder
		}
		if contactID == 0 {
			// Not saved yet, or the trigger would add another card.
			res, err := tx.ExecContext(ctx, `INSERT INTO contacts(user_id, email, saved, created_at) VALUES (?, ?, 0, ?)`, userID, addr, nowUnix())
			if err != nil {
				return err
			}
			if contactID, err = res.LastInsertId(); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE dav_cards SET contact_id = ? WHERE user_id = ? AND name = ?`, contactID, userID, name); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE contacts SET email = ?, name = ?, phone = ?, notes = ?, saved = 1 WHERE id = ?`,
			addr, c.Name, c.Phone, c.Notes, contactID)
		return err
	})
}

// DeleteDAVCard deletes the card with the name, if it still has revision
// rev, and its contact.
func (s *Store) DeleteDAVCard(ctx context.Context, userID int64, name string, rev int64) error {
	return s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		cur, err := oneDAV(ctx, tx, davCardByID, userID, name)
		if err != nil {
			return err
		}
		if cur.Rev != rev {
			return ErrPrecondition
		}
		if cur.ContactID != 0 {
			// The trigger marks the card deleted.
			_, err := tx.ExecContext(ctx, `DELETE FROM contacts WHERE id = ?`, cur.ContactID)
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE dav_clock SET rev = rev + 1`); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE dav_cards SET rev = (SELECT rev FROM dav_clock), deleted = 1, data = NULL
			WHERE user_id = ? AND name = ?`, userID, name)
		return err
	})
}

// ContactsByID returns those of the user's contacts that have the IDs.
func (s *Store) ContactsByID(ctx context.Context, userID int64, ids []int64) (map[int64]*Contact, error) {
	out := make(map[int64]*Contact, len(ids))
	for part := range slices.Chunk(ids, 500) {
		rows, err := s.db.QueryContext(ctx, `SELECT `+contactCols+` FROM contacts WHERE user_id = ? AND id IN (`+placeholders(len(part))+`)`,
			append([]any{userID}, int64Args(part)...)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			c, err := scanContact(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			out[c.ID] = c
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}
