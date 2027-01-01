package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/holidays"
	"github.com/charles2ke/TitoMail/internal/ical"
)

// Roles a user can have on a calendar, from most to least access.
const (
	RoleOwner = "owner"
	// RoleWrite may add, change and delete events.
	RoleWrite = "write"
	// RoleRead sees all event details.
	RoleRead = "read"
	// RoleFreeBusy only sees when the owner is busy.
	RoleFreeBusy = "freebusy"
)

// Kinds of calendar events.
const (
	KindEvent       = "event"
	KindOutOfOffice = "out_of_office"
)

// Participation statuses of guests.
const (
	PartNeedsAction = "needs-action"
	PartAccepted    = "accepted"
	PartDeclined    = "declined"
	PartTentative   = "tentative"
)

// Statuses of events.
const (
	EventConfirmed = "confirmed"
	EventTentative = "tentative"
	EventCancelled = "cancelled"
)

// Out-of-office events can decline invitations automatically.
const (
	DeclineNone = ""
	// DeclineNew declines invitations that arrive during the event.
	DeclineNew = "new"
	// DeclineAll also declines invitations accepted before.
	DeclineAll = "all"
)

// Limits of calendars and events.
const (
	MaxCalendars      = 50
	MaxCalendarShares = 100
	MaxEventGuests    = 100
	MaxEventExDates   = 1000
	maxEventDuration  = 10 * 366 * 24 * time.Hour
)

// endless is the until_at of series that repeat forever.
const endless int64 = 253402300799

// allDaySlack is how far the days of an all-day event in a time zone can
// be from the same days in UTC.
const allDaySlack = 14 * time.Hour

const holidayCalendarColor = "#0b8043"

var calendarPalette = []string{"#1a73e8", "#d50000", "#f4511e", "#f6bf26", "#33b679", "#039be5", "#7986cb", "#8e24aa", "#e67c73", "#616161"}

// Calendar is a calendar as seen by a user: one they own or one shared
// with them.
type Calendar struct {
	ID         int64  `json:"id"`
	OwnerID    int64  `json:"-"`
	OwnerEmail string `json:"owner_email"`
	OwnerName  string `json:"owner_name"`
	Name       string `json:"name"`
	// Color is the owner's color, or the color the user picked for a
	// calendar shared with them.
	Color       string `json:"color"`
	Description string `json:"description"`
	// IsDefault marks the owner's default calendar, which cannot be
	// deleted. Users it is shared with see it too, to name it after the
	// owner.
	IsDefault bool `json:"is_default"`
	// HolidayRegion is set for holiday calendars, which show the public
	// holidays of a country and hold no events.
	HolidayRegion string `json:"holiday_region"`
	Role          string `json:"role"`
	// FeedToken is the secret of the calendar's iCalendar feed. Only set
	// for the owner, and empty when the feed is off.
	FeedToken string    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
}

// CanEdit reports whether the user may add and change events.
func (c *Calendar) CanEdit() bool {
	return c.HolidayRegion == "" && (c.Role == RoleOwner || c.Role == RoleWrite)
}

// CanSeeDetails reports whether the user may see the details of events,
// not only when they are.
func (c *Calendar) CanSeeDetails() bool { return c.Role != RoleFreeBusy }

// calendarQuery selects the calendars visible to the user ?1.
const calendarQuery = `SELECT c.id, c.user_id, o.email, o.display_name, c.name,
	CASE WHEN c.user_id != ?1 AND s.color != '' THEN s.color ELSE c.color END,
	c.description, c.is_default, c.holiday_region,
	CASE WHEN c.user_id = ?1 THEN 'owner' ELSE s.role END,
	CASE WHEN c.user_id = ?1 THEN COALESCE(c.feed_token, '') ELSE '' END, c.created_at
	FROM calendars c JOIN users o ON o.id = c.user_id
	LEFT JOIN calendar_shares s ON s.calendar_id = c.id AND s.user_id = ?1
	WHERE (c.user_id = ?1 OR s.user_id IS NOT NULL)`

func scanCalendar(row interface{ Scan(...any) error }) (*Calendar, error) {
	var c Calendar
	var created int64
	if err := row.Scan(&c.ID, &c.OwnerID, &c.OwnerEmail, &c.OwnerName, &c.Name, &c.Color, &c.Description,
		&c.IsDefault, &c.HolidayRegion, &c.Role, &c.FeedToken, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	c.CreatedAt = fromUnix(created)
	return &c, nil
}

func getCalendar(ctx context.Context, q queryer, userID, id int64) (*Calendar, error) {
	return scanCalendar(q.QueryRowContext(ctx, calendarQuery+` AND c.id = ?2`, userID, id))
}

// compareCalendars orders the default calendar first, then the user's
// other calendars, their holiday calendars and calendars shared with them.
func compareCalendars(a, b *Calendar) int {
	rank := func(c *Calendar) int {
		switch {
		case c.Role != RoleOwner:
			return 3
		case c.IsDefault:
			return 0
		case c.HolidayRegion != "":
			return 2
		}
		return 1
	}
	if r := cmp.Compare(rank(a), rank(b)); r != 0 {
		return r
	}
	if r := cmp.Compare(a.OwnerEmail, b.OwnerEmail); r != 0 {
		return r
	}
	if r := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); r != 0 {
		return r
	}
	return cmp.Compare(a.ID, b.ID)
}

func ensureDefaultCalendar(ctx context.Context, tx *sql.Tx, userID int64) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM calendars WHERE user_id = ? AND is_default = 1`, userID).Scan(&id)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO calendars(user_id, name, color, is_default, created_at) VALUES (?, 'Calendar', ?, 1, ?)`,
		userID, calendarPalette[0], nowUnix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// DefaultCalendarID returns the ID of the user's default calendar, which
// is created when first needed.
func (s *Store) DefaultCalendarID(ctx context.Context, userID int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM calendars WHERE user_id = ? AND is_default = 1`, userID).Scan(&id)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	err = s.write(ctx, func(tx *sql.Tx, _ emitFunc) error {
		id, err = ensureDefaultCalendar(ctx, tx, userID)
		return err
	})
	return id, err
}

// ListCalendars returns the calendars visible to the user.
func (s *Store) ListCalendars(ctx context.Context, userID int64) ([]*Calendar, error) {
	if _, err := s.DefaultCalendarID(ctx, userID); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, calendarQuery, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Calendar{}
	for rows.Next() {
		c, err := scanCalendar(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	slices.SortFunc(out, compareCalendars)
	return out, rows.Err()
}

// GetCalendar returns a calendar visible to the user.
func (s *Store) GetCalendar(ctx context.Context, userID, id int64) (*Calendar, error) {
	return getCalendar(ctx, s.db, userID, id)
}

// CalendarInput holds the editable properties of a calendar.
type CalendarInput struct {
	Name        string
	Color       string
	Description string
	// HolidayRegion makes a holiday calendar. It cannot be changed later.
	HolidayRegion string
}

func (in *CalendarInput) validate() error {
	in.Name = strings.TrimSpace(in.Name)
	if in.HolidayRegion != "" {
		if !holidays.Valid(in.HolidayRegion) {
			return invalid("unknown holiday calendar %q", in.HolidayRegion)
		}
		if in.Name == "" {
			in.Name = "Holidays in " + holidays.Name(in.HolidayRegion)
		}
	}
	if in.Name == "" || len(in.Name) > 100 {
		return invalid("calendar name must be 1-100 characters")
	}
	if strings.ContainsFunc(in.Name, isControl) {
		return invalid("calendar name contains invalid characters")
	}
	if in.Color != "" && !colorRe.MatchString(in.Color) {
		return invalid("calendar color must be a hex color like #1a73e8")
	}
	in.Color = strings.ToLower(in.Color)
	in.Description = strings.TrimSpace(in.Description)
	if len(in.Description) > 1000 {
		return invalid("calendar description must be at most 1000 characters")
	}
	return nil
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

// CreateCalendar creates a calendar for the user.
func (s *Store) CreateCalendar(ctx context.Context, userID int64, in CalendarInput) (*Calendar, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	var id int64
	err := s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		if _, err := ensureDefaultCalendar(ctx, tx, userID); err != nil {
			return err
		}
		var n, dup int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(holiday_region = ?), 0) FROM calendars WHERE user_id = ?`,
			in.HolidayRegion, userID).Scan(&n, &dup); err != nil {
			return err
		}
		if n >= MaxCalendars {
			return invalid("you can have at most %d calendars", MaxCalendars)
		}
		if in.HolidayRegion != "" && dup > 0 {
			return ErrConflict
		}
		color := in.Color
		if color == "" {
			color = calendarPalette[n%len(calendarPalette)]
			if in.HolidayRegion != "" {
				color = holidayCalendarColor
			}
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO calendars(user_id, name, color, description, holiday_region, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`, userID, in.Name, color, in.Description, in.HolidayRegion, nowUnix())
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		emit(Change{Kind: CalendarChanged, UserID: userID})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetCalendar(ctx, userID, id)
}

// UpdateCalendar changes a calendar. Its owner may change all but the
// holiday region; users it is shared with only pick the color they see it
// in (empty for the owner's color).
func (s *Store) UpdateCalendar(ctx context.Context, userID, id int64, in CalendarInput) error {
	return s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		cal, err := getCalendar(ctx, tx, userID, id)
		if err != nil {
			return err
		}
		if cal.Role != RoleOwner {
			if in.Color != "" && !colorRe.MatchString(in.Color) {
				return invalid("calendar color must be a hex color like #1a73e8")
			}
			if _, err := tx.ExecContext(ctx, `UPDATE calendar_shares SET color = ? WHERE calendar_id = ? AND user_id = ?`,
				strings.ToLower(in.Color), id, userID); err != nil {
				return err
			}
			emit(Change{Kind: CalendarChanged, UserID: userID})
			return nil
		}
		in.HolidayRegion = cal.HolidayRegion
		if err := in.validate(); err != nil {
			return err
		}
		if in.Color == "" {
			in.Color = cal.Color
		}
		if _, err := tx.ExecContext(ctx, `UPDATE calendars SET name = ?, color = ?, description = ? WHERE id = ?`,
			in.Name, in.Color, in.Description, id); err != nil {
			return err
		}
		return emitCalendarChange(ctx, tx, emit, id)
	})
}

// DeleteCalendar deletes a calendar of the user with all its events, or
// removes a calendar shared with them from their list. The default
// calendar cannot be deleted.
func (s *Store) DeleteCalendar(ctx context.Context, userID, id int64) error {
	return s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		cal, err := getCalendar(ctx, tx, userID, id)
		if err != nil {
			return err
		}
		if cal.Role != RoleOwner {
			if _, err := tx.ExecContext(ctx, `DELETE FROM calendar_shares WHERE calendar_id = ? AND user_id = ?`, id, userID); err != nil {
				return err
			}
			emit(Change{Kind: CalendarChanged, UserID: userID})
			emit(Change{Kind: CalendarChanged, UserID: cal.OwnerID})
			return nil
		}
		if cal.IsDefault {
			return invalid("the default calendar cannot be deleted")
		}
		if err := emitCalendarChange(ctx, tx, emit, id); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM calendars WHERE id = ?`, id)
		return err
	})
}

// emitCalendarChange notifies the owners of the calendars and the users
// they are shared with.
func emitCalendarChange(ctx context.Context, tx *sql.Tx, emit emitFunc, calIDs ...int64) error {
	calIDs = dedupeInt64(calIDs)
	ph := placeholders(len(calIDs))
	args := append(int64Args(calIDs), int64Args(calIDs)...)
	users, err := queryInt64s(ctx, tx, `SELECT user_id FROM calendars WHERE id IN (`+ph+`)
		UNION SELECT user_id FROM calendar_shares WHERE calendar_id IN (`+ph+`)`, args...)
	if err != nil {
		return err
	}
	for _, id := range users {
		emit(Change{Kind: CalendarChanged, UserID: id})
	}
	return nil
}

// CalendarShare is a user a calendar is shared with.
type CalendarShare struct {
	Email string `json:"email"`
	Name  string `json:"name"`
	Role  string `json:"role"`
}

// CalendarShares returns the users a calendar is shared with.
func (s *Store) CalendarShares(ctx context.Context, calID int64) ([]CalendarShare, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT u.email, u.display_name, s.role FROM calendar_shares s
		JOIN users u ON u.id = s.user_id WHERE s.calendar_id = ? ORDER BY u.email`, calID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CalendarShare{}
	for rows.Next() {
		var sh CalendarShare
		if err := rows.Scan(&sh.Email, &sh.Name, &sh.Role); err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

// ownedCalendar returns a calendar the user owns, or a validation error if
// it is only shared with them.
func ownedCalendar(ctx context.Context, tx *sql.Tx, userID, id int64) (*Calendar, error) {
	cal, err := getCalendar(ctx, tx, userID, id)
	if err != nil {
		return nil, err
	}
	if cal.Role != RoleOwner {
		return nil, invalid("only the owner of the calendar can do this")
	}
	return cal, nil
}

// LocalUser returns the user whose address or alias is addr. Unlike
// ResolveAddress it ignores plus-addressing and catch-all aliases.
func (s *Store) LocalUser(ctx context.Context, addr string) (*User, error) {
	addr = email.NormalizeAddress(addr)
	if strings.HasPrefix(addr, "@") {
		return nil, ErrNotFound
	}
	u, err := s.UserByEmail(ctx, addr)
	if errors.Is(err, ErrNotFound) {
		u, err = s.userByAlias(ctx, addr)
	}
	return u, err
}

// ShareCalendar gives the local user with the address access to a
// calendar the owner owns, or changes their role. It returns the user and
// whether the calendar was newly shared with them.
func (s *Store) ShareCalendar(ctx context.Context, ownerID, calID int64, addr, role string) (*User, bool, error) {
	if role != RoleWrite && role != RoleRead && role != RoleFreeBusy {
		return nil, false, invalid("unknown role %q", role)
	}
	u, err := s.LocalUser(ctx, addr)
	if errors.Is(err, ErrNotFound) {
		return nil, false, invalid("%s is not a user of this server", strings.TrimSpace(addr))
	} else if err != nil {
		return nil, false, err
	}
	if u.ID == ownerID {
		return nil, false, invalid("you cannot share a calendar with yourself")
	}
	var added bool
	err = s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		cal, err := ownedCalendar(ctx, tx, ownerID, calID)
		if err != nil {
			return err
		}
		if cal.HolidayRegion != "" {
			return invalid("holiday calendars cannot be shared")
		}
		res, err := tx.ExecContext(ctx, `UPDATE calendar_shares SET role = ? WHERE calendar_id = ? AND user_id = ?`, role, calID, u.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			var count int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_shares WHERE calendar_id = ?`, calID).Scan(&count); err != nil {
				return err
			}
			if count >= MaxCalendarShares {
				return invalid("a calendar can be shared with at most %d people", MaxCalendarShares)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO calendar_shares(calendar_id, user_id, role, created_at) VALUES (?, ?, ?, ?)`,
				calID, u.ID, role, nowUnix()); err != nil {
				return err
			}
			added = true
		}
		emit(Change{Kind: CalendarChanged, UserID: ownerID})
		emit(Change{Kind: CalendarChanged, UserID: u.ID})
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return u, added, nil
}

// UnshareCalendar stops sharing a calendar the owner owns with a user.
func (s *Store) UnshareCalendar(ctx context.Context, ownerID, calID int64, addr string) error {
	return s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		if _, err := ownedCalendar(ctx, tx, ownerID, calID); err != nil {
			return err
		}
		var userID int64
		err := tx.QueryRowContext(ctx, `SELECT s.user_id FROM calendar_shares s JOIN users u ON u.id = s.user_id
			WHERE s.calendar_id = ? AND u.email = ?`, calID, email.NormalizeAddress(addr)).Scan(&userID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM calendar_shares WHERE calendar_id = ? AND user_id = ?`, calID, userID); err != nil {
			return err
		}
		emit(Change{Kind: CalendarChanged, UserID: ownerID})
		emit(Change{Kind: CalendarChanged, UserID: userID})
		return nil
	})
}

// SetCalendarFeed turns the secret iCalendar feed of a calendar the owner
// owns on, with a new secret, or off. It returns the new secret.
func (s *Store) SetCalendarFeed(ctx context.Context, ownerID, calID int64, enabled bool) (string, error) {
	var token string
	err := s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		cal, err := ownedCalendar(ctx, tx, ownerID, calID)
		if err != nil {
			return err
		}
		if cal.HolidayRegion != "" {
			return invalid("holiday calendars have no feed")
		}
		var v any
		if enabled {
			token = randomToken(24)
			v = token
		}
		if _, err := tx.ExecContext(ctx, `UPDATE calendars SET feed_token = ? WHERE id = ?`, v, calID); err != nil {
			return err
		}
		emit(Change{Kind: CalendarChanged, UserID: ownerID})
		return nil
	})
	return token, err
}

// CalendarByFeed returns the calendar whose feed has the secret, as seen
// by its owner. Feeds of disabled users are off.
func (s *Store) CalendarByFeed(ctx context.Context, token string) (*Calendar, error) {
	if token == "" {
		return nil, ErrNotFound
	}
	var id, owner int64
	err := s.db.QueryRowContext(ctx, `SELECT c.id, c.user_id FROM calendars c JOIN users u ON u.id = c.user_id
		WHERE c.feed_token = ? AND u.disabled = 0`, token).Scan(&id, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	return s.GetCalendar(ctx, owner, id)
}

// EventGuest is a guest of an event.
type EventGuest struct {
	Email         string `json:"email"`
	Name          string `json:"name"`
	Status        string `json:"status"`
	Optional      bool   `json:"optional"`
	ScheduleAgent string `json:"-"`
}

// CalendarEvent is a stored event: a single event, a recurring series or
// a changed instance of a series, which has the UID of the series and the
// original start of the instance as RecurrenceID.
type CalendarEvent struct {
	ID           int64
	CalendarID   int64
	UID          string
	RecurrenceID time.Time
	Kind         string
	Title        string
	Description  string
	Location     string
	// Start and End are in UTC. All-day events start at midnight UTC of
	// their first day and end at midnight UTC after their last day.
	Start, End time.Time
	AllDay     bool
	// TimeZone is the IANA zone of timed events, in which a series keeps
	// its time of day. All-day events may have one to tell when their days
	// begin, which matters for out-of-office events.
	TimeZone string
	RRule    string
	// ExDates are the original starts of deleted instances of a series.
	ExDates []time.Time
	Busy    bool
	Status  string
	// Organizer is set for meetings with guests. For invitations,
	// InvitedAs is the owner's address the invitation was sent to.
	Organizer              string
	OrganizerName          string
	OrganizerScheduleAgent string
	InvitedAs              string
	Guests                 []EventGuest
	Sequence               int
	// OOFDecline, OOFMessage and OOFReply configure out-of-office events.
	OOFDecline string
	OOFMessage string
	OOFReply   bool
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Zone returns the time zone the event repeats in.
func (e *CalendarEvent) Zone() *time.Location {
	if e.AllDay {
		return time.UTC
	}
	if loc := ical.LoadZone(e.TimeZone); loc != nil {
		return loc
	}
	return time.UTC
}

// Invitation reports whether somebody else invited the owner to the event.
func (e *CalendarEvent) Invitation() bool { return e.InvitedAs != "" }

// Guest returns the guest with the address, or nil.
func (e *CalendarEvent) Guest(addr string) *EventGuest {
	for i := range e.Guests {
		if strings.EqualFold(e.Guests[i].Email, addr) {
			return &e.Guests[i]
		}
	}
	return nil
}

// MyStatus returns the owner's reply to an invitation.
func (e *CalendarEvent) MyStatus() string {
	if g := e.Guest(e.InvitedAs); g != nil {
		return g.Status
	}
	return PartNeedsAction
}

// TimingEqual reports whether two events take place at the same times.
func (e *CalendarEvent) TimingEqual(o *CalendarEvent) bool {
	return e.Start.Equal(o.Start) && e.End.Equal(o.End) && e.AllDay == o.AllDay &&
		(e.AllDay || e.TimeZone == o.TimeZone) && e.RRule == o.RRule
}

func dateOf(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func oneLine(s string, n int) string {
	return truncate(strings.Join(strings.Fields(s), " "), n)
}

// normalize validates the event and brings it into its stored form. Text
// that is too long is cut.
func (e *CalendarEvent) normalize() error {
	e.UID = strings.TrimSpace(e.UID)
	if e.UID == "" || len(e.UID) > 1000 || strings.ContainsFunc(e.UID, isControl) {
		return invalid("invalid event UID")
	}
	if e.Kind == "" {
		e.Kind = KindEvent
	}
	if e.Kind != KindEvent && e.Kind != KindOutOfOffice {
		return invalid("unknown event kind %q", e.Kind)
	}
	e.Title = oneLine(e.Title, 500)
	e.Location = oneLine(e.Location, 500)
	e.Description = truncate(strings.TrimSpace(strings.ReplaceAll(e.Description, "\r\n", "\n")), 20000)
	if e.Start.IsZero() {
		return invalid("the event needs a start")
	}
	if e.End.IsZero() {
		e.End = e.Start
	}
	for _, t := range []time.Time{e.Start, e.End} {
		if y := t.UTC().Year(); y < 1900 || y > 2200 {
			return invalid("events must be between the years 1900 and 2200")
		}
	}
	if e.End.Before(e.Start) {
		return invalid("the event cannot end before it starts")
	}
	if e.End.Sub(e.Start) > maxEventDuration {
		return invalid("events cannot be longer than 10 years")
	}
	if e.AllDay {
		e.Start, e.End = dateOf(e.Start), dateOf(e.End)
		if !e.End.After(e.Start) {
			e.End = e.Start.AddDate(0, 0, 1)
		}
		if e.TimeZone != "" && !ical.ValidZone(e.TimeZone) {
			e.TimeZone = ""
		}
	} else {
		if e.TimeZone == "" {
			e.TimeZone = "UTC"
		}
		if !ical.ValidZone(e.TimeZone) {
			return invalid("unknown time zone %q", e.TimeZone)
		}
		e.Start, e.End = e.Start.UTC().Truncate(time.Second), e.End.UTC().Truncate(time.Second)
	}
	if !e.RecurrenceID.IsZero() {
		e.RRule = ""
		if e.AllDay {
			e.RecurrenceID = dateOf(e.RecurrenceID)
		} else {
			e.RecurrenceID = e.RecurrenceID.UTC().Truncate(time.Second)
		}
	}
	if e.RRule != "" {
		rule, err := ical.ParseRRule(e.RRule)
		if err != nil {
			return invalid("unsupported repeat rule")
		}
		rule.Normalize(e.Zone(), e.AllDay)
		e.RRule = rule.String()
	}
	e.normalizeExDates()
	switch e.Status {
	case "":
		e.Status = EventConfirmed
	case EventConfirmed, EventTentative, EventCancelled:
	default:
		return invalid("unknown event status %q", e.Status)
	}
	if e.Kind == KindOutOfOffice {
		e.Busy = true
		e.Organizer, e.OrganizerName, e.InvitedAs, e.Guests = "", "", "", nil
		if e.OOFDecline != DeclineNone && e.OOFDecline != DeclineNew && e.OOFDecline != DeclineAll {
			return invalid("unknown decline mode %q", e.OOFDecline)
		}
		e.OOFMessage = truncate(strings.TrimSpace(strings.ReplaceAll(e.OOFMessage, "\r\n", "\n")), 2000)
	} else {
		e.OOFDecline, e.OOFMessage, e.OOFReply = DeclineNone, "", false
	}
	return e.normalizePeople()
}

// Normalize validates the event and brings it into its stored form, as
// storing it does.
func (e *CalendarEvent) Normalize() error { return e.normalize() }

func (e *CalendarEvent) normalizeExDates() {
	if e.RRule == "" {
		e.ExDates = nil
		return
	}
	seen := map[int64]bool{}
	out := make([]time.Time, 0, len(e.ExDates))
	for _, t := range e.ExDates {
		if e.AllDay {
			t = dateOf(t)
		} else {
			t = t.UTC().Truncate(time.Second)
		}
		if !t.Before(e.Start) && !seen[t.Unix()] {
			seen[t.Unix()] = true
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b time.Time) int { return a.Compare(b) })
	if len(out) > MaxEventExDates {
		out = out[len(out)-MaxEventExDates:]
	}
	e.ExDates = out
}

func (e *CalendarEvent) normalizePeople() error {
	e.Organizer = email.NormalizeAddress(e.Organizer)
	if e.Organizer != "" && !email.ValidAddress(e.Organizer) {
		return invalid("invalid organizer address %q", e.Organizer)
	}
	e.OrganizerName = oneLine(e.OrganizerName, 200)
	e.OrganizerScheduleAgent = strings.ToUpper(strings.TrimSpace(e.OrganizerScheduleAgent))
	e.InvitedAs = email.NormalizeAddress(e.InvitedAs)
	if len(e.Guests) > MaxEventGuests {
		return invalid("an event can have at most %d guests", MaxEventGuests)
	}
	seen := map[string]bool{}
	guests := make([]EventGuest, 0, len(e.Guests))
	for _, g := range e.Guests {
		g.Email = email.NormalizeAddress(g.Email)
		if !email.ValidAddress(g.Email) {
			return invalid("invalid guest address %q", g.Email)
		}
		if seen[g.Email] {
			continue
		}
		seen[g.Email] = true
		g.Name = oneLine(g.Name, 200)
		g.ScheduleAgent = strings.ToUpper(strings.TrimSpace(g.ScheduleAgent))
		if g.ScheduleAgent == "" {
			g.ScheduleAgent = "SERVER"
		}
		switch g.Status {
		case PartAccepted, PartDeclined, PartTentative:
		default:
			g.Status = PartNeedsAction
		}
		guests = append(guests, g)
	}
	e.Guests = guests
	if e.Organizer == "" && (len(e.Guests) > 0 || e.InvitedAs != "") {
		return invalid("events with guests need an organizer")
	}
	if e.InvitedAs != "" && e.Guest(e.InvitedAs) == nil {
		return invalid("the invitation does not list %s", e.InvitedAs)
	}
	e.Sequence = max(e.Sequence, 0)
	return nil
}

// untilAt returns when the last instance of the event ends.
func (e *CalendarEvent) untilAt() int64 {
	single := max(e.End.Unix(), e.Start.Unix()+1)
	if e.RRule == "" {
		return single
	}
	rule, err := ical.ParseRRule(e.RRule)
	if err != nil {
		return single
	}
	last, ok := rule.LastStart(e.Start.In(e.Zone()))
	if !ok {
		return endless
	}
	return max(last.Add(e.End.Sub(e.Start)).Unix(), single)
}

// Instances returns the original starts (in UTC) of the instances of the
// event that overlap [from, to), without the deleted ones, at most limit.
func (e *CalendarEvent) Instances(from, to time.Time, limit int) []time.Time {
	dur := e.End.Sub(e.Start)
	overlaps := func(t time.Time) bool {
		return t.Before(to) && (t.Add(dur).After(from) || (dur == 0 && !t.Before(from)))
	}
	if e.RRule == "" {
		if overlaps(e.Start) && limit > 0 {
			return []time.Time{e.Start}
		}
		return nil
	}
	rule, err := ical.ParseRRule(e.RRule)
	if err != nil {
		if overlaps(e.Start) && limit > 0 {
			return []time.Time{e.Start}
		}
		return nil
	}
	ex := make(map[int64]bool, len(e.ExDates))
	for _, t := range e.ExDates {
		ex[t.Unix()] = true
	}
	var out []time.Time
	for _, t := range rule.Expand(e.Start.In(e.Zone()), from.Add(-dur), to, limit+len(ex)+1) {
		if !ex[t.Unix()] && overlaps(t) {
			out = append(out, t.UTC())
			if len(out) == limit {
				break
			}
		}
	}
	return out
}

// Span returns when the instance of the event starting at start begins
// and ends. The days of all-day events with a time zone begin at midnight
// in that zone.
func (e *CalendarEvent) Span(start time.Time) (time.Time, time.Time) {
	end := start.Add(e.End.Sub(e.Start))
	loc := ical.LoadZone(e.TimeZone)
	if !e.AllDay || loc == nil {
		return start, end
	}
	inZone := func(t time.Time) time.Time {
		y, m, d := t.UTC().Date()
		return time.Date(y, m, d, 0, 0, 0, 0, loc)
	}
	return inZone(start), inZone(end)
}

const eventCols = `e.id, e.calendar_id, e.uid, e.recurrence_id, e.kind, e.title, e.description, e.location,
	e.start_at, e.end_at, e.all_day, e.time_zone, e.rrule, e.exdates, e.busy, e.status, e.organizer,
	e.organizer_name, e.organizer_schedule_agent, e.invited_as, e.sequence, e.oof_decline, e.oof_message, e.oof_reply,
	e.created_at, e.updated_at`

func scanEvent(row interface{ Scan(...any) error }) (*CalendarEvent, error) {
	var e CalendarEvent
	var rid, start, end, created, updated int64
	var exdates string
	if err := row.Scan(&e.ID, &e.CalendarID, &e.UID, &rid, &e.Kind, &e.Title, &e.Description, &e.Location,
		&start, &end, &e.AllDay, &e.TimeZone, &e.RRule, &exdates, &e.Busy, &e.Status, &e.Organizer,
		&e.OrganizerName, &e.OrganizerScheduleAgent, &e.InvitedAs, &e.Sequence, &e.OOFDecline, &e.OOFMessage,
		&e.OOFReply, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if rid != 0 {
		e.RecurrenceID = time.Unix(rid, 0).UTC()
	}
	e.Start, e.End = time.Unix(start, 0).UTC(), time.Unix(end, 0).UTC()
	for _, v := range strings.Split(exdates, ",") {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			e.ExDates = append(e.ExDates, time.Unix(n, 0).UTC())
		}
	}
	e.CreatedAt, e.UpdatedAt = fromUnix(created), fromUnix(updated)
	return &e, nil
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func formatExDates(ts []time.Time) string {
	parts := make([]string, len(ts))
	for i, t := range ts {
		parts[i] = strconv.FormatInt(t.Unix(), 10)
	}
	return strings.Join(parts, ",")
}

// loadGuests fills in the guests of the events.
func loadGuests(ctx context.Context, q queryer, events []*CalendarEvent) error {
	byID := make(map[int64]*CalendarEvent, len(events))
	ids := make([]int64, 0, len(events))
	for _, e := range events {
		byID[e.ID] = e
		ids = append(ids, e.ID)
	}
	for _, part := range chunk(ids, 500) {
		rows, err := q.QueryContext(ctx, `SELECT event_id, email, name, status, optional, schedule_agent FROM event_attendees
			WHERE event_id IN (`+placeholders(len(part))+`) ORDER BY event_id, pos`, int64Args(part)...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var g EventGuest
			if err := rows.Scan(&id, &g.Email, &g.Name, &g.Status, &g.Optional, &g.ScheduleAgent); err != nil {
				rows.Close()
				return err
			}
			byID[id].Guests = append(byID[id].Guests, g)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

func queryEvents(ctx context.Context, q queryer, query string, args ...any) ([]*CalendarEvent, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var out []*CalendarEvent
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, loadGuests(ctx, q, out)
}

func getEvent(ctx context.Context, q queryer, id int64) (*CalendarEvent, error) {
	events, err := queryEvents(ctx, q, `SELECT `+eventCols+` FROM calendar_events e WHERE e.id = ?`, id)
	if err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return nil, ErrNotFound
	}
	return events[0], nil
}

// GetCalendarEvent returns a stored event with its guests.
func (s *Store) GetCalendarEvent(ctx context.Context, id int64) (*CalendarEvent, error) {
	return getEvent(ctx, s.db, id)
}

// EventSeries returns the stored rows of the event with the UID in a
// calendar: the series (or single event) first, then changed instances by
// their original start.
func (s *Store) EventSeries(ctx context.Context, calID int64, uid string) ([]*CalendarEvent, error) {
	return queryEvents(ctx, s.db, `SELECT `+eventCols+` FROM calendar_events e
		WHERE e.calendar_id = ? AND e.uid = ? ORDER BY e.recurrence_id != 0, e.recurrence_id`, calID, uid)
}

// FindEventCalendar returns the calendar of the user's own that holds the
// event with the UID, or 0. Calendars with invitations to the event are
// preferred if invitation is set, others otherwise.
func (s *Store) FindEventCalendar(ctx context.Context, userID int64, uid string, invitation bool) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT e.calendar_id FROM calendar_events e JOIN calendars c ON c.id = e.calendar_id
		WHERE c.user_id = ? AND e.uid = ? ORDER BY (e.invited_as != '') = ? DESC, e.recurrence_id, e.id LIMIT 1`,
		userID, uid, invitation).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// CalendarEventRows returns all stored rows of a calendar.
func (s *Store) CalendarEventRows(ctx context.Context, calID int64) ([]*CalendarEvent, error) {
	return queryEvents(ctx, s.db, `SELECT `+eventCols+` FROM calendar_events e
		WHERE e.calendar_id = ? ORDER BY e.uid, e.recurrence_id`, calID)
}

func insertEvent(ctx context.Context, tx *sql.Tx, e *CalendarEvent) error {
	now := nowUnix()
	res, err := tx.ExecContext(ctx, `INSERT INTO calendar_events(calendar_id, uid, recurrence_id, kind, title, description,
		location, start_at, end_at, until_at, all_day, time_zone, rrule, exdates, busy, status, organizer, organizer_name,
		organizer_schedule_agent, invited_as, sequence, oof_decline, oof_message, oof_reply, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.CalendarID, e.UID, unixOrZero(e.RecurrenceID), e.Kind, e.Title, e.Description, e.Location,
		e.Start.Unix(), e.End.Unix(), e.untilAt(), boolInt(e.AllDay), e.TimeZone, e.RRule, formatExDates(e.ExDates),
		boolInt(e.Busy), e.Status, e.Organizer, e.OrganizerName, e.OrganizerScheduleAgent, e.InvitedAs, e.Sequence,
		e.OOFDecline, e.OOFMessage, boolInt(e.OOFReply), now, now)
	if err != nil {
		if isUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	e.ID, _ = res.LastInsertId()
	e.CreatedAt, e.UpdatedAt = fromUnix(now), fromUnix(now)
	return insertGuests(ctx, tx, e)
}

func updateEventRow(ctx context.Context, tx *sql.Tx, e *CalendarEvent) error {
	now := nowUnix()
	res, err := tx.ExecContext(ctx, `UPDATE calendar_events SET calendar_id = ?, kind = ?, title = ?, description = ?,
		location = ?, start_at = ?, end_at = ?, until_at = ?, all_day = ?, time_zone = ?, rrule = ?, exdates = ?, busy = ?,
		status = ?, organizer = ?, organizer_name = ?, organizer_schedule_agent = ?, invited_as = ?, sequence = ?,
		oof_decline = ?, oof_message = ?, oof_reply = ?, updated_at = ? WHERE id = ?`,
		e.CalendarID, e.Kind, e.Title, e.Description, e.Location, e.Start.Unix(), e.End.Unix(), e.untilAt(),
		boolInt(e.AllDay), e.TimeZone, e.RRule, formatExDates(e.ExDates), boolInt(e.Busy), e.Status, e.Organizer,
		e.OrganizerName, e.OrganizerScheduleAgent, e.InvitedAs, e.Sequence, e.OOFDecline, e.OOFMessage,
		boolInt(e.OOFReply), now, e.ID)
	if err != nil {
		if isUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	e.UpdatedAt = fromUnix(now)
	if _, err := tx.ExecContext(ctx, `DELETE FROM event_attendees WHERE event_id = ?`, e.ID); err != nil {
		return err
	}
	return insertGuests(ctx, tx, e)
}

func insertGuests(ctx context.Context, tx *sql.Tx, e *CalendarEvent) error {
	for i, g := range e.Guests {
		if _, err := tx.ExecContext(ctx, `INSERT INTO event_attendees(event_id, email, name, status, optional, pos, schedule_agent)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			e.ID, g.Email, g.Name, g.Status, boolInt(g.Optional), i, g.ScheduleAgent); err != nil {
			return err
		}
	}
	return nil
}

// CreateCalendarEvent stores a new event, with a new UID if it has none.
func (s *Store) CreateCalendarEvent(ctx context.Context, e *CalendarEvent) error {
	if e.UID == "" {
		e.UID = randomToken(18)
	}
	if err := e.normalize(); err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		if err := insertEvent(ctx, tx, e); err != nil {
			return err
		}
		return emitCalendarChange(ctx, tx, emit, e.CalendarID)
	})
}

// UpdateCalendarEvent replaces a stored event, including its guests; its
// UID and recurrence ID stay. Moving a series (or single event) to
// another calendar moves its changed instances along. When the times of a
// series change, its deleted and changed instances move along by as many
// days as its start; changed instances that no longer occur are dropped.
func (s *Store) UpdateCalendarEvent(ctx context.Context, e *CalendarEvent) error {
	return s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		old, err := getEvent(ctx, tx, e.ID)
		if err != nil {
			return err
		}
		e.UID, e.RecurrenceID = old.UID, old.RecurrenceID
		if err := e.normalize(); err != nil {
			return err
		}
		if e.CalendarID != old.CalendarID {
			if !old.RecurrenceID.IsZero() {
				return invalid("only whole series can be moved to another calendar")
			}
			if _, err := tx.ExecContext(ctx, `UPDATE calendar_events SET calendar_id = ? WHERE calendar_id = ? AND uid = ?`,
				e.CalendarID, old.CalendarID, old.UID); err != nil {
				if isUniqueErr(err) {
					return ErrConflict
				}
				return err
			}
		}
		if old.RecurrenceID.IsZero() && old.RRule != "" && !old.TimingEqual(e) {
			if err := moveInstances(ctx, tx, old, e); err != nil {
				return err
			}
		}
		if err := updateEventRow(ctx, tx, e); err != nil {
			return err
		}
		return emitCalendarChange(ctx, tx, emit, old.CalendarID, e.CalendarID)
	})
}

// shiftInstance maps the start of an instance of the series old to the
// start of the same instance of the series e: as many days after the
// first one, at the new time of day.
func shiftInstance(old, e *CalendarEvent, t time.Time) time.Time {
	first := dateOf(old.Start.In(old.Zone()))
	days := int(dateOf(t.In(old.Zone())).Sub(first) / (24 * time.Hour))
	ny, nm, nd := e.Start.In(e.Zone()).Date()
	if e.AllDay {
		return time.Date(ny, nm, nd+days, 0, 0, 0, 0, time.UTC)
	}
	h, m, sec := e.Start.In(e.Zone()).Clock()
	return time.Date(ny, nm, nd+days, h, m, sec, 0, e.Zone()).UTC()
}

// moveInstances moves the deleted and changed instances of the series old
// to the times of the series e.
func moveInstances(ctx context.Context, tx *sql.Tx, old, e *CalendarEvent) error {
	if e.RRule == "" {
		e.ExDates = nil
		_, err := tx.ExecContext(ctx, `DELETE FROM calendar_events WHERE calendar_id = ? AND uid = ? AND recurrence_id != 0`, e.CalendarID, e.UID)
		return err
	}
	ex := make([]time.Time, 0, len(old.ExDates))
	for _, t := range old.ExDates {
		ex = append(ex, shiftInstance(old, e, t))
	}
	e.ExDates = ex
	e.normalizeExDates()
	rule, err := ical.ParseRRule(e.RRule)
	if err != nil {
		return err
	}
	changed, err := queryEvents(ctx, tx, `SELECT `+eventCols+` FROM calendar_events e
		WHERE e.calendar_id = ? AND e.uid = ? AND e.recurrence_id != 0 ORDER BY e.recurrence_id`, e.CalendarID, e.UID)
	if err != nil {
		return err
	}
	// Move the instances in the direction they move in, so that none takes
	// the place of another before that one has moved.
	if shiftInstance(old, e, old.Start).After(old.Start) {
		slices.Reverse(changed)
	}
	start := e.Start.In(e.Zone())
	for _, c := range changed {
		rid := shiftInstance(old, e, c.RecurrenceID)
		if occ := rule.Expand(start, rid, rid.Add(time.Second), 1); len(occ) == 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM calendar_events WHERE id = ?`, c.ID); err != nil {
				return err
			}
			continue
		}
		if c.Start.Equal(c.RecurrenceID) && c.End.Sub(c.Start) == old.End.Sub(old.Start) {
			c.Start, c.End = rid, rid.Add(e.End.Sub(e.Start))
			c.AllDay, c.TimeZone = e.AllDay, e.TimeZone
		}
		c.RecurrenceID = rid
		if c.AllDay != e.AllDay {
			c.Start, c.End, c.AllDay, c.TimeZone = rid, rid.Add(e.End.Sub(e.Start)), e.AllDay, e.TimeZone
		}
		if err := c.normalize(); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE calendar_events SET recurrence_id = ? WHERE id = ?`, c.RecurrenceID.Unix(), c.ID); err != nil {
			if isUniqueErr(err) {
				return ErrConflict
			}
			return err
		}
		if err := updateEventRow(ctx, tx, c); err != nil {
			return err
		}
	}
	return nil
}

// DeleteCalendarEvent deletes a stored event. Deleting a series deletes
// its changed instances too; deleting a changed instance brings back the
// instance as the series has it.
func (s *Store) DeleteCalendarEvent(ctx context.Context, id int64) error {
	return s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		old, err := getEvent(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := emitCalendarChange(ctx, tx, emit, old.CalendarID); err != nil {
			return err
		}
		if old.RecurrenceID.IsZero() {
			_, err = tx.ExecContext(ctx, `DELETE FROM calendar_events WHERE calendar_id = ? AND uid = ?`, old.CalendarID, old.UID)
		} else {
			_, err = tx.ExecContext(ctx, `DELETE FROM calendar_events WHERE id = ?`, id)
		}
		return err
	})
}

// CancelInstance deletes an instance of a series, given its original
// start: it becomes an exception of the series and its changes are
// deleted. The sequence of meetings the owner organizes goes up. It
// returns the changed series.
func (s *Store) CancelInstance(ctx context.Context, seriesID int64, instance time.Time) (*CalendarEvent, error) {
	var e *CalendarEvent
	err := s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		var err error
		if e, err = getEvent(ctx, tx, seriesID); err != nil {
			return err
		}
		if e.RRule == "" || !e.RecurrenceID.IsZero() {
			return invalid("the event does not repeat")
		}
		if e.AllDay {
			instance = dateOf(instance)
		} else {
			instance = instance.UTC().Truncate(time.Second)
		}
		if len(e.ExDates) >= MaxEventExDates {
			return invalid("a series can have at most %d deleted events", MaxEventExDates)
		}
		e.ExDates = append(e.ExDates, instance)
		e.normalizeExDates()
		if len(e.Guests) > 0 && !e.Invitation() {
			e.Sequence++
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM calendar_events WHERE calendar_id = ? AND uid = ? AND recurrence_id = ?`,
			e.CalendarID, e.UID, instance.Unix()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE calendar_events SET exdates = ?, sequence = ?, updated_at = ? WHERE id = ?`,
			formatExDates(e.ExDates), e.Sequence, nowUnix(), e.ID); err != nil {
			return err
		}
		return emitCalendarChange(ctx, tx, emit, e.CalendarID)
	})
	return e, err
}

// EndRule returns the rule of a series that starts at start, changed to
// end before the instance starting at instance.
func EndRule(rrule string, start time.Time, allDay bool, instance time.Time) (string, error) {
	rule, err := ical.ParseRRule(rrule)
	if err != nil {
		return "", invalid("unsupported repeat rule")
	}
	rule.Count = 0
	if allDay {
		rule.Until, rule.UntilDate, rule.UntilFloating = dateOf(instance).AddDate(0, 0, -1), true, false
	} else {
		rule.Until, rule.UntilDate, rule.UntilFloating = instance.UTC().Add(-time.Second), false, false
	}
	rule.Normalize(start.Location(), allDay)
	return rule.String(), nil
}

// SplitSeries ends a series before the instance with the original start
// instance, deleting the later instances and their changes, and stores
// next (if not nil) as a new event. If the instance is the first one, the
// series is deleted. It reports whether the series was deleted.
func (s *Store) SplitSeries(ctx context.Context, seriesID int64, instance time.Time, next *CalendarEvent) (bool, error) {
	if next != nil {
		if next.UID == "" {
			next.UID = randomToken(18)
		}
		if err := next.normalize(); err != nil {
			return false, err
		}
	}
	var deleted bool
	err := s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		e, err := getEvent(ctx, tx, seriesID)
		if err != nil {
			return err
		}
		var davExtra []byte
		var hasDAVObject bool
		if next != nil {
			err := tx.QueryRowContext(ctx, `SELECT extra FROM dav_events WHERE calendar_id = ? AND uid = ? AND deleted = 0`,
				e.CalendarID, e.UID).Scan(&davExtra)
			if err == nil {
				hasDAVObject = true
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if e.RRule == "" || !e.RecurrenceID.IsZero() {
			return invalid("the event does not repeat")
		}
		if !instance.After(e.Start) {
			deleted = true
			if _, err := tx.ExecContext(ctx, `DELETE FROM calendar_events WHERE calendar_id = ? AND uid = ?`, e.CalendarID, e.UID); err != nil {
				return err
			}
		} else {
			if e.RRule, err = EndRule(e.RRule, e.Start.In(e.Zone()), e.AllDay, instance); err != nil {
				return err
			}
			e.normalizeExDates()
			e.ExDates = slices.DeleteFunc(e.ExDates, func(t time.Time) bool { return !t.Before(instance) })
			if _, err := tx.ExecContext(ctx, `DELETE FROM calendar_events WHERE calendar_id = ? AND uid = ? AND recurrence_id >= ?`,
				e.CalendarID, e.UID, instance.Unix()); err != nil {
				return err
			}
			e.Sequence++
			if err := updateEventRow(ctx, tx, e); err != nil {
				return err
			}
		}
		calIDs := []int64{e.CalendarID}
		if next != nil {
			if err := insertEvent(ctx, tx, next); err != nil {
				return err
			}
			if hasDAVObject {
				if _, err := tx.ExecContext(ctx, `UPDATE dav_events SET extra = ? WHERE calendar_id = ? AND uid = ? AND deleted = 0`,
					davExtra, next.CalendarID, next.UID); err != nil {
					return err
				}
			}
			calIDs = append(calIDs, next.CalendarID)
		}
		return emitCalendarChange(ctx, tx, emit, calIDs...)
	})
	return deleted, err
}

// SetGuestStatus records the reply of a guest of a stored event. It
// reports whether the event has the guest.
func (s *Store) SetGuestStatus(ctx context.Context, eventID int64, addr, status string) (bool, error) {
	switch status {
	case PartNeedsAction, PartAccepted, PartDeclined, PartTentative:
	default:
		return false, invalid("unknown reply %q", status)
	}
	var found bool
	err := s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		var calID int64
		if err := tx.QueryRowContext(ctx, `SELECT calendar_id FROM calendar_events WHERE id = ?`, eventID).Scan(&calID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE event_attendees SET status = ? WHERE event_id = ? AND email = ?`,
			status, eventID, email.NormalizeAddress(addr))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		found = true
		if _, err := tx.ExecContext(ctx, `UPDATE calendar_events SET updated_at = ? WHERE id = ?`, nowUnix(), eventID); err != nil {
			return err
		}
		return emitCalendarChange(ctx, tx, emit, calID)
	})
	return found, err
}

// PutEvents stores events in a calendar: rows with the UID and recurrence
// ID of a stored event replace it, others are added. With replace, the
// other stored rows with the UIDs of the series in rows are deleted. It
// returns how many rows were added.
func (s *Store) PutEvents(ctx context.Context, calID int64, rows []*CalendarEvent, replace bool) (int, error) {
	for _, e := range rows {
		e.CalendarID = calID
		if err := e.normalize(); err != nil {
			return 0, err
		}
	}
	added := 0
	err := s.write(ctx, func(tx *sql.Tx, emit emitFunc) error {
		added = 0
		for _, e := range rows {
			err := tx.QueryRowContext(ctx, `SELECT id FROM calendar_events WHERE calendar_id = ? AND uid = ? AND recurrence_id = ?`,
				calID, e.UID, unixOrZero(e.RecurrenceID)).Scan(&e.ID)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				if err := insertEvent(ctx, tx, e); err != nil {
					return err
				}
				added++
			case err != nil:
				return err
			default:
				if err := updateEventRow(ctx, tx, e); err != nil {
					return err
				}
			}
		}
		if replace {
			kept := map[string][]any{}
			for _, e := range rows {
				kept[e.UID] = append(kept[e.UID], e.ID)
			}
			for uid, ids := range kept {
				if !slices.ContainsFunc(rows, func(e *CalendarEvent) bool { return e.UID == uid && e.RecurrenceID.IsZero() }) {
					continue
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM calendar_events WHERE calendar_id = ? AND uid = ? AND id NOT IN (`+
					placeholders(len(ids))+`)`, append([]any{calID, uid}, ids...)...); err != nil {
					return err
				}
			}
		}
		return emitCalendarChange(ctx, tx, emit, calID)
	})
	return added, err
}

// Occurrence is an instance of an event in a time range.
type Occurrence struct {
	// Event is the stored row: the single event, the series or the changed
	// instance.
	Event *CalendarEvent
	// Start and End are the times of the occurrence in UTC.
	Start, End time.Time
	// Instance is the original start of an instance of a series; zero for
	// single events.
	Instance time.Time
}

// occurrences returns the occurrences overlapping [from, to) of the
// events in scope that match the filter. Both are conditions on the event
// e and its calendar c; changed instances outside the filter still hide
// the instances of their series.
func (s *Store) occurrences(ctx context.Context, scope string, args []any, filter string, from, to time.Time, limit int) ([]Occurrence, bool, error) {
	if filter == "" {
		filter = "1"
	}
	events, err := queryEvents(ctx, s.db, `SELECT `+eventCols+` FROM calendar_events e JOIN calendars c ON c.id = e.calendar_id
		WHERE `+scope+` AND `+filter+` AND e.start_at < ? AND e.until_at > ?`, append(slices.Clone(args), to.Unix(), from.Unix())...)
	if err != nil {
		return nil, false, err
	}
	type key struct {
		cal int64
		uid string
		rid int64
	}
	changed := map[key]bool{}
	longest, series := time.Duration(0), false
	for _, e := range events {
		if e.RRule != "" {
			longest, series = max(longest, e.End.Sub(e.Start)), true
		}
	}
	if series {
		rows, err := s.db.QueryContext(ctx, `SELECT e.calendar_id, e.uid, e.recurrence_id FROM calendar_events e
			JOIN calendars c ON c.id = e.calendar_id WHERE `+scope+` AND e.recurrence_id != 0 AND e.recurrence_id < ? AND e.recurrence_id >= ?`,
			append(slices.Clone(args), to.Unix(), from.Add(-longest).Unix())...)
		if err != nil {
			return nil, false, err
		}
		for rows.Next() {
			var k key
			if err := rows.Scan(&k.cal, &k.uid, &k.rid); err != nil {
				rows.Close()
				return nil, false, err
			}
			changed[k] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, false, err
		}
	}
	var out []Occurrence
	for _, e := range events {
		dur := e.End.Sub(e.Start)
		for _, t := range e.Instances(from, to, limit+1) {
			o := Occurrence{Event: e, Start: t, End: t.Add(dur)}
			if e.RRule != "" {
				if changed[key{e.CalendarID, e.UID, t.Unix()}] {
					continue
				}
				o.Instance = t
			} else if !e.RecurrenceID.IsZero() {
				o.Instance = e.RecurrenceID
			}
			out = append(out, o)
		}
	}
	slices.SortStableFunc(out, func(a, b Occurrence) int {
		if r := a.Start.Compare(b.Start); r != 0 {
			return r
		}
		if a.Event.AllDay != b.Event.AllDay {
			if a.Event.AllDay {
				return -1
			}
			return 1
		}
		if r := b.End.Compare(a.End); r != 0 {
			return r
		}
		return cmp.Compare(a.Event.ID, b.Event.ID)
	})
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

// CalendarOccurrences returns the occurrences of the events of the
// calendars that overlap [from, to), by start time, at most limit. It
// reports whether there were more.
func (s *Store) CalendarOccurrences(ctx context.Context, calIDs []int64, from, to time.Time, limit int) ([]Occurrence, bool, error) {
	if len(calIDs) == 0 {
		return nil, false, nil
	}
	return s.occurrences(ctx, `e.calendar_id IN (`+placeholders(len(calIDs))+`)`, int64Args(calIDs), "", from, to, limit)
}

// outOfOffice returns the instances of the user's out-of-office events
// matching the condition whose spans overlap [from, to).
func (s *Store) outOfOffice(ctx context.Context, userID int64, filter string, from, to time.Time) ([]Occurrence, error) {
	occ, _, err := s.occurrences(ctx, `c.user_id = ?`, []any{userID},
		`e.kind = 'out_of_office' AND e.status != 'cancelled' AND `+filter, from.Add(-allDaySlack), to.Add(allDaySlack), 100)
	if err != nil {
		return nil, err
	}
	out := occ[:0]
	for _, o := range occ {
		if b, e := o.Event.Span(o.Start); b.Before(to) && e.After(from) {
			out = append(out, o)
		}
	}
	return out, nil
}

// ActiveOutOfOffice returns the user's out-of-office event that is in
// effect at the time and replies to mail, or nil.
func (s *Store) ActiveOutOfOffice(ctx context.Context, userID int64, at time.Time) (*CalendarEvent, error) {
	occ, err := s.outOfOffice(ctx, userID, `e.oof_reply = 1`, at, at.Add(time.Second))
	if err != nil || len(occ) == 0 {
		return nil, err
	}
	return occ[0].Event, nil
}

// DecliningOutOfOffice returns the user's out-of-office event that
// declines new invitations to events in [start, end), or nil.
func (s *Store) DecliningOutOfOffice(ctx context.Context, userID int64, start, end time.Time) (*CalendarEvent, error) {
	if !end.After(start) {
		end = start.Add(time.Second)
	}
	occ, err := s.outOfOffice(ctx, userID, `e.oof_decline != ''`, start, end)
	if err != nil || len(occ) == 0 {
		return nil, err
	}
	return occ[0].Event, nil
}

// OpenInvitations returns the invitations of the user to single events
// overlapping [from, to) that they have not declined.
func (s *Store) OpenInvitations(ctx context.Context, userID int64, from, to time.Time) ([]*CalendarEvent, error) {
	occ, _, err := s.occurrences(ctx, `c.user_id = ?`, []any{userID},
		`e.invited_as != '' AND e.rrule = '' AND e.recurrence_id = 0 AND e.status != 'cancelled'`, from, to, 1000)
	if err != nil {
		return nil, err
	}
	var out []*CalendarEvent
	for _, o := range occ {
		if o.Event.MyStatus() != PartDeclined {
			out = append(out, o.Event)
		}
	}
	return out, nil
}
