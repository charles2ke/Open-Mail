package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charles2ke/TitoMail/internal/delivery"
	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/holidays"
	"github.com/charles2ke/TitoMail/internal/ical"
	"github.com/charles2ke/TitoMail/internal/store"
)

func (a *API) calendarRoutes() {
	a.handle("GET /api/calendars", a.listCalendars)
	a.handle("POST /api/calendars", a.createCalendar)
	a.handle("PATCH /api/calendars/{id}", a.updateCalendar)
	a.handle("DELETE /api/calendars/{id}", a.deleteCalendar)
	a.handle("GET /api/calendars/{id}/sharing", a.getSharing)
	a.handle("PUT /api/calendars/{id}/shares", a.shareCalendar)
	a.handle("DELETE /api/calendars/{id}/shares/{email}", a.unshareCalendar)
	a.handle("POST /api/calendars/{id}/feed", a.setCalendarFeed)
	a.handle("GET /api/calendars/{id}/export", a.exportCalendar)
	a.handle("POST /api/calendars/{id}/import", a.importCalendar)
	a.handle("GET /api/holidays/regions", a.holidayRegions)

	a.handle("GET /api/calendar/events", a.listEvents)
	a.handle("POST /api/calendar/events", a.createEvent)
	a.handle("GET /api/calendar/events/{id}", a.getEvent)
	a.handle("PUT /api/calendar/events/{id}", a.updateEvent)
	a.handle("DELETE /api/calendar/events/{id}", a.deleteEvent)
	a.handle("POST /api/calendar/events/{id}/rsvp", a.rsvpEvent)
	a.handle("POST /api/messages/{id}/invite", a.answerInvite)

	// The secret feed is read by other calendar apps, without a session.
	a.handlePublic("GET /ical/{token}/basic.ics", a.calendarFeed)
}

// --- Calendars ---

// calendarView is a calendar as the user sees it.
type calendarView struct {
	*store.Calendar
	CanEdit bool `json:"can_edit"`
	HasFeed bool `json:"has_feed"`
}

func viewCalendar(cal *store.Calendar) calendarView {
	return calendarView{Calendar: cal, CanEdit: cal.CanEdit(), HasFeed: cal.FeedToken != ""}
}

func (a *API) listCalendars(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	cals, err := a.st.ListCalendars(r.Context(), c.user.ID)
	if err != nil {
		return err
	}
	out := make([]calendarView, 0, len(cals))
	for _, cal := range cals {
		out = append(out, viewCalendar(cal))
	}
	return ok(w, out)
}

// calendarReq creates or changes a calendar; changes leave out the fields
// that stay.
type calendarReq struct {
	Name          *string `json:"name"`
	Color         *string `json:"color"`
	Description   *string `json:"description"`
	HolidayRegion string  `json:"holiday_region"`
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (a *API) createCalendar(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	var req calendarReq
	if err := decode(w, r, &req, 0); err != nil {
		return err
	}
	cal, err := a.st.CreateCalendar(r.Context(), c.user.ID, store.CalendarInput{Name: deref(req.Name),
		Color: deref(req.Color), Description: deref(req.Description), HolidayRegion: req.HolidayRegion})
	if errors.Is(err, store.ErrConflict) {
		return errStatus(http.StatusConflict, "you already have this holiday calendar")
	}
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, viewCalendar(cal))
}

func (a *API) updateCalendar(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	var req calendarReq
	if err := decode(w, r, &req, 0); err != nil {
		return err
	}
	ctx := r.Context()
	cal, err := a.st.GetCalendar(ctx, c.user.ID, id)
	if err != nil {
		return err
	}
	// Users the calendar is shared with only pick its color.
	if cal.Role == store.RoleOwner || req.Color != nil {
		in := store.CalendarInput{Name: cal.Name, Color: cal.Color, Description: cal.Description}
		if req.Name != nil {
			in.Name = *req.Name
		}
		if req.Color != nil {
			in.Color = *req.Color
		}
		if req.Description != nil {
			in.Description = *req.Description
		}
		if err := a.st.UpdateCalendar(ctx, c.user.ID, id, in); err != nil {
			return err
		}
		if cal, err = a.st.GetCalendar(ctx, c.user.ID, id); err != nil {
			return err
		}
	}
	return ok(w, viewCalendar(cal))
}

func (a *API) deleteCalendar(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	if err := a.st.DeleteCalendar(r.Context(), c.user.ID, id); err != nil {
		return err
	}
	return ok(w, map[string]bool{"ok": true})
}

// --- Sharing ---

type sharingView struct {
	Shares []store.CalendarShare `json:"shares"`
	// FeedURL is the secret address of the calendar in iCalendar format,
	// empty if the feed is off. It is relative if no public URL is set.
	FeedURL string `json:"feed_url"`
}

// ownCalendar returns the calendar in the path if the user owns it.
func (a *API) ownCalendar(r *http.Request, c *reqCtx) (*store.Calendar, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, err
	}
	cal, err := a.st.GetCalendar(r.Context(), c.user.ID, id)
	if err != nil {
		return nil, err
	}
	if cal.Role != store.RoleOwner {
		return nil, errStatus(http.StatusForbidden, "only the owner of the calendar can do this")
	}
	return cal, nil
}

func (a *API) writeSharing(ctx context.Context, w http.ResponseWriter, cal *store.Calendar) error {
	shares, err := a.st.CalendarShares(ctx, cal.ID)
	if err != nil {
		return err
	}
	v := sharingView{Shares: nonNil(shares)}
	if cal.FeedToken != "" {
		v.FeedURL = strings.TrimSuffix(a.opts.PublicURL, "/") + "/ical/" + cal.FeedToken + "/basic.ics"
	}
	return ok(w, v)
}

func (a *API) getSharing(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	cal, err := a.ownCalendar(r, c)
	if err != nil {
		return err
	}
	return a.writeSharing(r.Context(), w, cal)
}

type shareReq struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

func (a *API) shareCalendar(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	cal, err := a.ownCalendar(r, c)
	if err != nil {
		return err
	}
	var req shareReq
	if err := decode(w, r, &req, 0); err != nil {
		return err
	}
	ctx := r.Context()
	u, _, err := a.st.ShareCalendar(ctx, c.user.ID, cal.ID, req.Email, req.Role)
	if err != nil {
		return err
	}
	a.audit(r, c.user.Email, "calendar.share", u.Email, cal.Name+" ("+req.Role+")")
	return a.writeSharing(ctx, w, cal)
}

func (a *API) unshareCalendar(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	cal, err := a.ownCalendar(r, c)
	if err != nil {
		return err
	}
	ctx := r.Context()
	addr := email.NormalizeAddress(r.PathValue("email"))
	if err := a.st.UnshareCalendar(ctx, c.user.ID, cal.ID, addr); err != nil {
		return err
	}
	a.audit(r, c.user.Email, "calendar.unshare", addr, cal.Name)
	return a.writeSharing(ctx, w, cal)
}

// setCalendarFeed turns the secret feed of a calendar on, with a new
// address, or off.
func (a *API) setCalendarFeed(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	cal, err := a.ownCalendar(r, c)
	if err != nil {
		return err
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(w, r, &req, 0); err != nil {
		return err
	}
	ctx := r.Context()
	if cal.FeedToken, err = a.st.SetCalendarFeed(ctx, c.user.ID, cal.ID, req.Enabled); err != nil {
		return err
	}
	return a.writeSharing(ctx, w, cal)
}

// --- Holidays, export and import ---

func (a *API) holidayRegions(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	return ok(w, holidays.Regions())
}

// holidayDay is a public holiday with a UID that stays the same.
type holidayDay struct {
	uid  string
	date time.Time
	name string
}

// holidaysOf returns the holidays of a region on the dates [from, to).
func holidaysOf(region string, from, to time.Time) []holidayDay {
	hs := holidays.Between(region, from, to)
	out := make([]holidayDay, 0, len(hs))
	seen := map[time.Time]int{}
	for _, h := range hs {
		seen[h.Date]++
		uid := "holiday-" + strings.ToLower(region) + "-" + h.Date.Format("20060102")
		if n := seen[h.Date]; n > 1 {
			uid += "-" + strconv.Itoa(n)
		}
		out = append(out, holidayDay{uid: uid, date: h.Date, name: h.Name})
	}
	return out
}

// calendarICS returns the events of a calendar in iCalendar format. Holiday
// calendars have the holidays of last year to two years ahead.
func (a *API) calendarICS(ctx context.Context, cal *store.Calendar) ([]byte, error) {
	out := &ical.Calendar{Method: delivery.MethodPublish, Name: cal.Name}
	if cal.HolidayRegion != "" {
		y := a.now().UTC().Year()
		from, to := time.Date(y-1, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(y+3, 1, 1, 0, 0, 0, 0, time.UTC)
		for _, h := range holidaysOf(cal.HolidayRegion, from, to) {
			out.Events = append(out.Events, &ical.Event{UID: h.uid, Summary: h.name, Start: h.date,
				End: h.date.AddDate(0, 0, 1), AllDay: true, Transparent: true})
		}
		return out.Encode(), nil
	}
	rows, err := a.st.CalendarEventRows(ctx, cal.ID)
	if err != nil {
		return nil, err
	}
	for _, e := range rows {
		out.Events = append(out.Events, delivery.ToICal(e))
	}
	return out.Encode(), nil
}

func (a *API) exportCalendar(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	cal, err := a.st.GetCalendar(r.Context(), c.user.ID, id)
	if err != nil {
		return err
	}
	if !cal.CanSeeDetails() {
		return errStatus(http.StatusForbidden, "you can only see when the owner of this calendar is busy")
	}
	data, err := a.calendarICS(r.Context(), cal)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "text/calendar; charset=utf-8")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": safeFilename(cal.Name, "calendar") + ".ics"}))
	_, err = w.Write(data)
	return err
}

// calendarFeed serves the secret feed of a calendar to calendar apps.
func (a *API) calendarFeed(w http.ResponseWriter, r *http.Request) error {
	cal, err := a.st.CalendarByFeed(r.Context(), r.PathValue("token"))
	if err != nil {
		return err
	}
	data, err := a.calendarICS(r.Context(), cal)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "text/calendar; charset=utf-8")
	h.Set("Cache-Control", "private, no-cache")
	_, err = w.Write(data)
	return err
}

// maxImportRows is the most events and changed instances one import adds.
const maxImportRows = 10000

// importCalendar adds the events of an iCalendar file to a calendar, and
// replaces the events it has with the same UIDs. Guests are left out, and
// meetings and invitations in the calendar are not changed. Events that
// cannot be stored are skipped.
func (a *API) importCalendar(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	ctx := r.Context()
	cal, err := a.st.GetCalendar(ctx, c.user.ID, id)
	if err != nil {
		return err
	}
	if !cal.CanEdit() {
		return errStatus(http.StatusForbidden, "you cannot add events to this calendar")
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, ical.MaxSize))
	if err != nil {
		return err
	}
	parsed, err := ical.ParseCalendar(data, c.user.Settings.Calendar.Location())
	if err != nil {
		return badRequest("this is not an iCalendar file")
	}
	stored, err := a.st.CalendarEventRows(ctx, cal.ID)
	if err != nil {
		return err
	}
	meetings := map[string]bool{}
	for _, e := range stored {
		if e.Organizer != "" {
			meetings[e.UID] = true
		}
	}
	var uids []string
	byUID := map[string][]*store.CalendarEvent{}
	for _, ev := range parsed.Events {
		e := delivery.FromICal(ev)
		e.Organizer, e.OrganizerName, e.Guests = "", "", nil
		if ev.OutOfOffice {
			e.Kind = store.KindOutOfOffice
		}
		if !e.AllDay && !ical.ValidZone(e.TimeZone) {
			e.TimeZone = "UTC"
		}
		if e.UID == "" {
			sum := sha256.Sum256([]byte(strings.Join([]string{e.Title, e.Start.UTC().Format(time.RFC3339),
				e.End.UTC().Format(time.RFC3339), e.RRule}, "\x00")))
			e.UID = "import-" + hex.EncodeToString(sum[:12])
		}
		if _, seen := byUID[e.UID]; !seen {
			uids = append(uids, e.UID)
		}
		byUID[e.UID] = append(byUID[e.UID], e)
	}
	var rows []*store.CalendarEvent
	skipped := 0
	for _, uid := range uids {
		group := byUID[uid]
		valid := !meetings[uid]
		for _, e := range group {
			e.CalendarID = cal.ID
			if valid && e.Normalize() != nil {
				valid = false
			}
		}
		if !valid {
			skipped += len(group)
			continue
		}
		rows = append(rows, group...)
	}
	if len(rows) > maxImportRows {
		return badRequest("the file has more than %d events", maxImportRows)
	}
	added := 0
	if len(rows) > 0 {
		if added, err = a.st.PutEvents(ctx, cal.ID, rows, true); err != nil {
			return err
		}
	}
	return ok(w, map[string]int{"added": added, "updated": len(rows) - added, "skipped": skipped})
}

// --- Events ---

// eventView is an event, or an instance of a recurring event, as the user
// sees it. All-day events start at midnight UTC of their first day and end
// at midnight UTC after their last day.
type eventView struct {
	ID         int64  `json:"id"`
	CalendarID int64  `json:"calendar_id"`
	UID        string `json:"uid"`
	// Instance is the original start of an instance of a recurring event,
	// which names it when it is changed or deleted.
	Instance    *time.Time `json:"instance,omitempty"`
	Kind        string     `json:"kind"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Location    string     `json:"location"`
	Start       time.Time  `json:"start"`
	End         time.Time  `json:"end"`
	AllDay      bool       `json:"all_day"`
	TimeZone    string     `json:"time_zone"`
	// RRule is the repeat rule of the series the event belongs to, and
	// Repeat describes it.
	RRule         string             `json:"rrule"`
	Recurring     bool               `json:"recurring"`
	Repeat        string             `json:"repeat"`
	Busy          bool               `json:"busy"`
	Status        string             `json:"status"`
	Organizer     string             `json:"organizer"`
	OrganizerName string             `json:"organizer_name"`
	InvitedAs     string             `json:"invited_as"`
	MyStatus      string             `json:"my_status,omitempty"`
	Guests        []store.EventGuest `json:"guests"`
	OOFDecline    string             `json:"oof_decline"`
	OOFMessage    string             `json:"oof_message"`
	OOFReply      bool               `json:"oof_reply"`
	Holiday       bool               `json:"holiday,omitempty"`
	// Private is set for events of calendars whose details the user may
	// not see.
	Private bool `json:"private,omitempty"`
	CanEdit bool `json:"can_edit"`
}

// ownerOnlyEvent reports whether only the owner of the calendar may change
// the event: meetings and invitations send mail as the owner, and
// out-of-office events answer the owner's mail.
func ownerOnlyEvent(e *store.CalendarEvent) bool {
	return e.Invitation() || e.Organizer != "" || len(e.Guests) > 0 || e.Kind == store.KindOutOfOffice
}

// viewEvent returns the view of an occurrence of a stored row, or nil if
// the user may not see it. master is the series the row belongs to, if
// known.
func viewEvent(cal *store.Calendar, e, master *store.CalendarEvent, start, end, instance time.Time) *eventView {
	v := &eventView{ID: e.ID, CalendarID: e.CalendarID, Kind: e.Kind, Start: start, End: end, AllDay: e.AllDay,
		TimeZone: e.TimeZone, Busy: e.Busy, Status: e.Status, Guests: []store.EventGuest{}}
	if !instance.IsZero() {
		v.Instance = &instance
	}
	if !cal.CanSeeDetails() {
		if !e.Busy || e.Status == store.EventCancelled {
			return nil
		}
		v.Title, v.Private = "Busy", true
		if e.Kind == store.KindOutOfOffice {
			v.Title = "Out of office"
		}
		return v
	}
	v.UID, v.Title, v.Description, v.Location = e.UID, e.Title, e.Description, e.Location
	v.Organizer, v.OrganizerName, v.InvitedAs = e.Organizer, e.OrganizerName, e.InvitedAs
	v.Guests = nonNil(e.Guests)
	v.OOFDecline, v.OOFMessage, v.OOFReply = e.OOFDecline, e.OOFMessage, e.OOFReply
	if e.Invitation() {
		v.MyStatus = e.MyStatus()
	}
	if master != nil && master.RRule != "" {
		v.RRule, v.Recurring = master.RRule, true
		v.Repeat = delivery.DescribeRule(master.RRule, master.Start.In(master.Zone()))
	}
	v.CanEdit = cal.CanEdit() && (cal.Role == store.RoleOwner || !ownerOnlyEvent(e))
	return v
}

// civilDate returns midnight UTC of the date of t in its location.
func civilDate(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// civilDays returns the date of t in its location as days since 1970-01-01.
func civilDays(t time.Time) int64 { return civilDate(t).Unix() / 86400 }

func earlier(t, u time.Time) time.Time {
	if u.Before(t) {
		return u
	}
	return t
}

func later(t, u time.Time) time.Time {
	if u.After(t) {
		return u
	}
	return t
}

const (
	// maxEventsSpan is the longest time range events are listed for.
	maxEventsSpan = 400 * 24 * time.Hour
	// maxListedEvents is the most occurrences listed at once.
	maxListedEvents = 3000
)

// listEvents lists the occurrences of events in [from, to) of the user's
// calendars, or of those in the calendars parameter. All-day events are
// listed for the dates of from and to in their time zones.
func (a *API) listEvents(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	q := r.URL.Query()
	from, err1 := time.Parse(time.RFC3339, q.Get("from"))
	to, err2 := time.Parse(time.RFC3339, q.Get("to"))
	if err1 != nil || err2 != nil {
		return badRequest("from and to must be times like 2006-01-02T15:04:05Z")
	}
	if !to.After(from) || to.Sub(from) > maxEventsSpan {
		return badRequest("to must be after from and at most 400 days later")
	}
	ctx := r.Context()
	cals, err := a.st.ListCalendars(ctx, c.user.ID)
	if err != nil {
		return err
	}
	if q.Has("calendars") {
		want := map[int64]bool{}
		for _, s := range strings.Split(q.Get("calendars"), ",") {
			if id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
				want[id] = true
			}
		}
		cals = slices.DeleteFunc(cals, func(cal *store.Calendar) bool { return !want[cal.ID] })
	}
	d1, d2 := civilDate(from), civilDate(to)
	if y, m, d := to.Date(); !to.Equal(time.Date(y, m, d, 0, 0, 0, 0, to.Location())) {
		d2 = d2.AddDate(0, 0, 1)
	}
	byID := map[int64]*store.Calendar{}
	var ids []int64
	out := []*eventView{}
	for _, cal := range cals {
		byID[cal.ID] = cal
		if cal.HolidayRegion == "" {
			ids = append(ids, cal.ID)
			continue
		}
		for _, h := range holidaysOf(cal.HolidayRegion, d1, d2) {
			out = append(out, &eventView{CalendarID: cal.ID, UID: h.uid, Kind: store.KindEvent, Title: h.name,
				Start: h.date, End: h.date.AddDate(0, 0, 1), AllDay: true, Status: store.EventConfirmed,
				Guests: []store.EventGuest{}, Holiday: true})
		}
	}
	occ, more, err := a.st.CalendarOccurrences(ctx, ids, earlier(from, d1), later(to, d2), maxListedEvents)
	if err != nil {
		return err
	}
	type seriesKey struct {
		cal int64
		uid string
	}
	masters := map[seriesKey]*store.CalendarEvent{}
	for _, o := range occ {
		e := o.Event
		if e.AllDay {
			if !o.Start.Before(d2) || !o.End.After(d1) {
				continue
			}
		} else if !o.Start.Before(to) || !(o.End.After(from) || (o.End.Equal(o.Start) && !o.Start.Before(from))) {
			continue
		}
		master := e
		if !e.RecurrenceID.IsZero() {
			k := seriesKey{e.CalendarID, e.UID}
			m, found := masters[k]
			if !found {
				rows, err := a.st.EventSeries(ctx, e.CalendarID, e.UID)
				if err != nil {
					return err
				}
				if len(rows) > 0 && rows[0].RecurrenceID.IsZero() {
					m = rows[0]
				}
				masters[k] = m
			}
			master = m
		}
		if v := viewEvent(byID[e.CalendarID], e, master, o.Start, o.End, o.Instance); v != nil {
			out = append(out, v)
		}
	}
	slices.SortStableFunc(out, func(x, y *eventView) int {
		if r := x.Start.Compare(y.Start); r != 0 {
			return r
		}
		if x.AllDay != y.AllDay {
			if x.AllDay {
				return -1
			}
			return 1
		}
		return y.End.Compare(x.End)
	})
	return ok(w, map[string]any{"events": out, "more": more})
}

// loadEvent returns the stored row in the path and its calendar.
func (a *API) loadEvent(r *http.Request, c *reqCtx) (*store.CalendarEvent, *store.Calendar, error) {
	id, err := pathID(r, "id")
	if err != nil {
		return nil, nil, err
	}
	row, err := a.st.GetCalendarEvent(r.Context(), id)
	if err != nil {
		return nil, nil, err
	}
	cal, err := a.st.GetCalendar(r.Context(), c.user.ID, row.CalendarID)
	if err != nil {
		return nil, nil, err
	}
	return row, cal, nil
}

// instanceOf returns the instance of a recurring event in the instance
// parameter, or zero if there is none.
func instanceOf(r *http.Request, row *store.CalendarEvent) (time.Time, error) {
	s := r.URL.Query().Get("instance")
	if s == "" || row.RRule == "" || !row.RecurrenceID.IsZero() {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, badRequest("instance must be a time like 2006-01-02T15:04:05Z")
	}
	t = t.UTC()
	if !occursAt(row, t) {
		return time.Time{}, errStatus(http.StatusNotFound, "the event does not take place then")
	}
	return t, nil
}

// seriesOf returns the stored rows of the event a row belongs to, and the
// series or single event among them, or nil.
func (a *API) seriesOf(ctx context.Context, row *store.CalendarEvent) ([]*store.CalendarEvent, *store.CalendarEvent, error) {
	rows, err := a.st.EventSeries(ctx, row.CalendarID, row.UID)
	if err != nil {
		return nil, nil, err
	}
	if len(rows) > 0 && rows[0].RecurrenceID.IsZero() {
		return rows, rows[0], nil
	}
	return rows, nil, nil
}

// occursAt reports whether an instance of the series starts at t.
func occursAt(row *store.CalendarEvent, t time.Time) bool {
	return slices.ContainsFunc(row.Instances(t, t.Add(time.Second), 1000), t.Equal)
}

// overrideOf returns the changed instance among rows, or nil.
func overrideOf(rows []*store.CalendarEvent, instance time.Time) *store.CalendarEvent {
	for _, o := range rows {
		if !o.RecurrenceID.IsZero() && o.RecurrenceID.Equal(instance) {
			return o
		}
	}
	return nil
}

// eventInstance returns the view of a stored row, or of an instance of the
// series it is, or nil if the user may not see it.
func (a *API) eventInstance(ctx context.Context, cal *store.Calendar, row *store.CalendarEvent, instance time.Time) (*eventView, error) {
	rows, master, err := a.seriesOf(ctx, row)
	if err != nil {
		return nil, err
	}
	switch {
	case !row.RecurrenceID.IsZero():
		return viewEvent(cal, row, master, row.Start, row.End, row.RecurrenceID), nil
	case instance.IsZero():
		return viewEvent(cal, row, row, row.Start, row.End, time.Time{}), nil
	}
	if o := overrideOf(rows, instance); o != nil {
		return viewEvent(cal, o, row, o.Start, o.End, instance), nil
	}
	return viewEvent(cal, row, row, instance, instance.Add(row.End.Sub(row.Start)), instance), nil
}

func (a *API) getEvent(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	row, cal, err := a.loadEvent(r, c)
	if err != nil {
		return err
	}
	instance, err := instanceOf(r, row)
	if err != nil {
		return err
	}
	v, err := a.eventInstance(r.Context(), cal, row, instance)
	if err != nil {
		return err
	}
	if v == nil {
		return store.ErrNotFound
	}
	return ok(w, v)
}

// --- Changing events ---

type guestReq struct {
	Email    string `json:"email"`
	Name     string `json:"name"`
	Optional bool   `json:"optional"`
}

// eventReq creates or changes an event. All-day events take place on the
// dates of start up to (not including) the date of end.
type eventReq struct {
	CalendarID  int64      `json:"calendar_id"`
	Kind        string     `json:"kind"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Location    string     `json:"location"`
	Start       time.Time  `json:"start"`
	End         time.Time  `json:"end"`
	AllDay      bool       `json:"all_day"`
	TimeZone    string     `json:"time_zone"`
	RRule       string     `json:"rrule"`
	Busy        *bool      `json:"busy"`
	Guests      []guestReq `json:"guests"`
	OOFDecline  string     `json:"oof_decline"`
	OOFMessage  string     `json:"oof_message"`
	OOFReply    bool       `json:"oof_reply"`
	// Notify sends invitations, updates and cancellations to guests. It
	// is on unless set to false.
	Notify *bool `json:"notify"`
}

func (req *eventReq) notify() bool { return req.Notify == nil || *req.Notify }

// normalize checks the times of the event and brings them into the form
// they are stored in. The event is in the user's time zone by default.
func (req *eventReq) normalize(u *store.User) error {
	if req.Start.IsZero() {
		return badRequest("the event needs a start")
	}
	req.TimeZone = strings.TrimSpace(req.TimeZone)
	if req.TimeZone == "" {
		req.TimeZone = u.Settings.Calendar.TimeZone
	}
	if req.TimeZone != "" && !ical.ValidZone(req.TimeZone) {
		return badRequest("unknown time zone %q", req.TimeZone)
	}
	if req.AllDay {
		req.Start, req.End = civilDate(req.Start), civilDate(req.End)
		if !req.End.After(req.Start) {
			req.End = req.Start.AddDate(0, 0, 1)
		}
		return nil
	}
	if req.End.IsZero() {
		req.End = req.Start.Add(time.Duration(cmp.Or(u.Settings.Calendar.DefaultDuration, 30)) * time.Minute)
	}
	req.TimeZone = cmp.Or(req.TimeZone, "UTC")
	req.Start, req.End = req.Start.UTC().Truncate(time.Second), req.End.UTC().Truncate(time.Second)
	if req.End.Before(req.Start) {
		return badRequest("the event cannot end before it starts")
	}
	return nil
}

// loc returns the location the event repeats in.
func (req *eventReq) loc() *time.Location {
	if loc := ical.LoadZone(req.TimeZone); loc != nil && !req.AllDay {
		return loc
	}
	return time.UTC
}

// rule returns the normalized repeat rule, "" if the event does not repeat.
func (req *eventReq) rule() (string, error) {
	s := strings.TrimSpace(req.RRule)
	if len(s) >= 6 && strings.EqualFold(s[:6], "RRULE:") {
		s = strings.TrimSpace(s[6:])
	}
	if s == "" {
		return "", nil
	}
	rule, err := ical.ParseRRule(s)
	if err != nil {
		return "", badRequest("unsupported repeat rule")
	}
	rule.Normalize(req.loc(), req.AllDay)
	return rule.String(), nil
}

// applyReq copies the details in the request to the event. Guests keep
// their replies unless reset is set. The user becomes the organizer of
// events with guests.
func applyReq(u *store.User, isOwn func(string) bool, req *eventReq, e *store.CalendarEvent, reset bool) error {
	e.Title, e.Description, e.Location = req.Title, req.Description, req.Location
	e.Busy = !req.AllDay
	if req.Busy != nil {
		e.Busy = *req.Busy
	}
	e.OOFDecline, e.OOFMessage, e.OOFReply = req.OOFDecline, req.OOFMessage, req.OOFReply
	guests := make([]store.EventGuest, 0, len(req.Guests))
	seen := map[string]bool{}
	for _, g := range req.Guests {
		addr := email.NormalizeAddress(g.Email)
		if !email.ValidAddress(addr) {
			return badRequest("%q is not a valid email address", strings.TrimSpace(g.Email))
		}
		if seen[addr] || isOwn(addr) {
			continue
		}
		seen[addr] = true
		ng := store.EventGuest{Email: addr, Name: strings.TrimSpace(g.Name), Optional: g.Optional, Status: store.PartNeedsAction}
		if old := e.Guest(addr); old != nil {
			ng.Name = cmp.Or(ng.Name, old.Name)
			ng.ScheduleAgent = old.ScheduleAgent
			if !reset {
				ng.Status = old.Status
			}
		}
		guests = append(guests, ng)
	}
	if len(guests) > store.MaxEventGuests {
		return badRequest("an event can have at most %d guests", store.MaxEventGuests)
	}
	e.Guests = guests
	if len(guests) > 0 && e.Organizer == "" {
		e.Organizer, e.OrganizerName = u.Email, u.DisplayName
	}
	return nil
}

// editableCalendar returns a calendar the user may change the events of;
// with ownerOnly, one they own.
func (a *API) editableCalendar(ctx context.Context, c *reqCtx, id int64, ownerOnly bool) (*store.Calendar, error) {
	cal, err := a.st.GetCalendar(ctx, c.user.ID, id)
	if err != nil {
		return nil, err
	}
	if !cal.CanEdit() {
		return nil, errStatus(http.StatusForbidden, "you cannot change the events of this calendar")
	}
	if ownerOnly && cal.Role != store.RoleOwner {
		return nil, errStatus(http.StatusForbidden, "only the owner of the calendar can change meetings and out-of-office events")
	}
	return cal, nil
}

func cloneEvent(e *store.CalendarEvent) *store.CalendarEvent {
	c := *e
	c.Guests, c.ExDates = slices.Clone(e.Guests), slices.Clone(e.ExDates)
	return &c
}

// notifyGuests sends the guests of a meeting its change. Failures are
// logged: the change itself is stored.
func (a *API) notifyGuests(ctx context.Context, u *store.User, before, after []*store.CalendarEvent, cancelled time.Time) {
	if err := a.d.NotifyGuests(ctx, u, before, after, cancelled); err != nil {
		a.log.Warn("notifying guests failed", "user", u.Email, "err", err)
	}
}

// declineForOOF declines the invitations during an out-of-office event
// that declines existing invitations.
func (a *API) declineForOOF(ctx context.Context, u *store.User, e *store.CalendarEvent) {
	if e.Kind != store.KindOutOfOffice {
		return
	}
	if _, err := a.d.DeclineDuringOutOfOffice(ctx, u, e); err != nil {
		a.log.Warn("declining invitations failed", "user", u.Email, "err", err)
	}
}

// writeEvent writes the view of the stored row, or of the instance of it.
func (a *API) writeEvent(ctx context.Context, w http.ResponseWriter, status int, cal *store.Calendar, row *store.CalendarEvent, instance time.Time) error {
	fresh, err := a.st.GetCalendarEvent(ctx, row.ID)
	if err != nil {
		return err
	}
	v, err := a.eventInstance(ctx, cal, fresh, instance)
	if err != nil {
		return err
	}
	if v == nil {
		return store.ErrNotFound
	}
	return writeJSON(w, status, v)
}

func (a *API) createEvent(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	var req eventReq
	if err := decode(w, r, &req, 0); err != nil {
		return err
	}
	if err := req.normalize(c.user); err != nil {
		return err
	}
	rule, err := req.rule()
	if err != nil {
		return err
	}
	ctx := r.Context()
	kind := cmp.Or(req.Kind, store.KindEvent)
	calID := req.CalendarID
	if calID == 0 {
		if calID, err = a.st.DefaultCalendarID(ctx, c.user.ID); err != nil {
			return err
		}
	}
	cal, err := a.editableCalendar(ctx, c, calID, len(req.Guests) > 0 || kind == store.KindOutOfOffice)
	if err != nil {
		return err
	}
	isOwn, err := a.d.OwnAddresses(ctx, c.user)
	if err != nil {
		return err
	}
	e := &store.CalendarEvent{CalendarID: cal.ID, Kind: kind, Start: req.Start, End: req.End, AllDay: req.AllDay,
		TimeZone: req.TimeZone, RRule: rule}
	if err := applyReq(c.user, isOwn, &req, e, true); err != nil {
		return err
	}
	if err := a.st.CreateCalendarEvent(ctx, e); err != nil {
		return err
	}
	if req.notify() {
		a.notifyGuests(ctx, c.user, nil, []*store.CalendarEvent{e}, time.Time{})
	}
	a.declineForOOF(ctx, c.user, e)
	return a.writeEvent(ctx, w, http.StatusCreated, cal, e, time.Time{})
}

// eventEdit is a change of an event the user organizes.
type eventEdit struct {
	u     *store.User
	isOwn func(string) bool
	req   *eventReq
	rule  string
	// row is the stored row edited, before and master the rows of its
	// event before the change.
	row    *store.CalendarEvent
	before []*store.CalendarEvent
	master *store.CalendarEvent
	target *store.Calendar
	// instance is the original start of the instance edited; refStart
	// is when it started before the change.
	instance, refStart time.Time
	// moved is set if the times of the instance change, reset if guests
	// have to reply again.
	moved, reset, notify bool
}

// updateEvent changes an event. For recurring events, the scope parameter
// says what changes: "this" instance, this and the "following" ones, or
// "all" of them (the default). Of invitations, only the calendar and
// whether they show as busy change.
func (a *API) updateEvent(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	row, cal, err := a.loadEvent(r, c)
	if err != nil {
		return err
	}
	scope := r.URL.Query().Get("scope")
	switch scope {
	case "", "all", "this", "following":
	default:
		return badRequest("unknown scope %q", scope)
	}
	var req eventReq
	if err := decode(w, r, &req, 0); err != nil {
		return err
	}
	ctx := r.Context()
	instance, err := instanceOf(r, row)
	if err != nil {
		return err
	}
	if row.Invitation() {
		target, err := a.updateInvitation(ctx, c, cal, row, &req)
		if err != nil {
			return err
		}
		return a.writeEvent(ctx, w, http.StatusOK, target, row, instance)
	}
	if err := req.normalize(c.user); err != nil {
		return err
	}
	ed := &eventEdit{u: c.user, req: &req, row: row, instance: instance, notify: req.notify()}
	if ed.rule, err = req.rule(); err != nil {
		return err
	}
	ownerOnly := ownerOnlyEvent(row) || len(req.Guests) > 0
	if _, err := a.editableCalendar(ctx, c, row.CalendarID, ownerOnly); err != nil {
		return err
	}
	if ed.target, err = a.editableCalendar(ctx, c, cmp.Or(req.CalendarID, row.CalendarID), ownerOnly); err != nil {
		return err
	}
	if ed.isOwn, err = a.d.OwnAddresses(ctx, c.user); err != nil {
		return err
	}
	if ed.before, ed.master, err = a.seriesOf(ctx, row); err != nil {
		return err
	}
	m := ed.master
	if !row.RecurrenceID.IsZero() {
		ed.instance = row.RecurrenceID
	}
	series := m != nil && m.RRule != ""
	refEnd := row.End
	ed.refStart = row.Start
	if row.RecurrenceID.IsZero() && !ed.instance.IsZero() {
		ed.refStart, refEnd = ed.instance, ed.instance.Add(row.End.Sub(row.Start))
	}
	ed.moved = !req.Start.Equal(ed.refStart) || !req.End.Equal(refEnd) || req.AllDay != row.AllDay
	ed.reset = ed.moved || (m != nil && ed.rule != m.RRule)
	if scope == "following" && series && ed.instance.IsZero() {
		ed.instance = m.Start
	}
	var res *store.CalendarEvent
	var resInstance time.Time
	switch {
	case !series || scope == "" || scope == "all" || (scope == "following" && !ed.instance.After(m.Start)):
		res, err = a.updateWhole(ctx, ed)
	case scope == "following":
		if res, err = a.updateFollowing(ctx, ed); err == nil && res.RRule != "" {
			resInstance = res.Start
		}
	default:
		res, err = a.updateThis(ctx, ed)
	}
	if err != nil {
		return err
	}
	a.declineForOOF(ctx, c.user, res)
	return a.writeEvent(ctx, w, http.StatusOK, ed.target, res, resInstance)
}

// updateInvitation moves an invitation to another of the owner's
// calendars, or changes whether it shows as busy. It returns the calendar
// it is in.
func (a *API) updateInvitation(ctx context.Context, c *reqCtx, cal *store.Calendar, row *store.CalendarEvent, req *eventReq) (*store.Calendar, error) {
	if cal.Role != store.RoleOwner {
		return nil, errStatus(http.StatusForbidden, "only the owner of the calendar can change invitations")
	}
	target, err := a.st.GetCalendar(ctx, c.user.ID, cmp.Or(req.CalendarID, row.CalendarID))
	if err != nil {
		return nil, err
	}
	if target.Role != store.RoleOwner || !target.CanEdit() {
		return nil, badRequest("invitations can only be in your own calendars")
	}
	rows, master, err := a.seriesOf(ctx, row)
	if err != nil {
		return nil, err
	}
	if target.ID != row.CalendarID && master == nil {
		return nil, badRequest("only whole series can be moved to another calendar")
	}
	busy := row.Busy
	if req.Busy != nil {
		busy = *req.Busy
	}
	for _, x := range rows {
		x.Busy, x.CalendarID = busy, target.ID
		if err := a.st.UpdateCalendarEvent(ctx, x); err != nil {
			return nil, err
		}
	}
	return target, nil
}

// moveAlong returns where t, a time in a series in fromLoc, goes when the
// instance at from moves to to, in toLoc: as many days on as to is from
// from, at the time of day of to.
func moveAlong(t, from, to time.Time, fromLoc, toLoc *time.Location, allDay bool) time.Time {
	days := int(civilDays(to.In(toLoc)) - civilDays(from.In(fromLoc)))
	y, m, d := t.In(fromLoc).Date()
	if allDay {
		return time.Date(y, m, d+days, 0, 0, 0, 0, time.UTC)
	}
	hh, mm, ss := to.In(toLoc).Clock()
	return time.Date(y, m, d+days, hh, mm, ss, 0, toLoc).UTC()
}

// propagate applies the change of a series from old to e to one of its
// changed instances: the details it has as the series had them follow.
// Guests are those of the series and keep their replies to the instance
// unless it moved.
func propagate(old, e, o *store.CalendarEvent, moved bool) {
	if o.Title == old.Title {
		o.Title = e.Title
	}
	if o.Description == old.Description {
		o.Description = e.Description
	}
	if o.Location == old.Location {
		o.Location = e.Location
	}
	if o.Busy == old.Busy {
		o.Busy = e.Busy
	}
	o.Organizer, o.OrganizerName = e.Organizer, e.OrganizerName
	o.OOFDecline, o.OOFMessage, o.OOFReply = e.OOFDecline, e.OOFMessage, e.OOFReply
	guests := make([]store.EventGuest, 0, len(e.Guests))
	for _, g := range e.Guests {
		if og := o.Guest(g.Email); og != nil && !moved {
			g.Status = og.Status
		}
		guests = append(guests, g)
	}
	o.Guests = guests
}

// updateWhole changes a single event, or a series with its changed
// instances. When an instance of a series moves, the series moves along.
func (a *API) updateWhole(ctx context.Context, ed *eventEdit) (*store.CalendarEvent, error) {
	req, t := ed.req, ed.row
	if ed.master != nil {
		t = ed.master
	}
	old := cloneEvent(t)
	start, end := req.Start, req.End
	if t.RecurrenceID.IsZero() && t.RRule != "" && ed.rule != "" {
		start = moveAlong(t.Start, ed.refStart, req.Start, t.Zone(), req.loc(), req.AllDay)
		end = start.Add(req.End.Sub(req.Start))
	}
	t.CalendarID, t.Start, t.End, t.AllDay, t.TimeZone = ed.target.ID, start, end, req.AllDay, req.TimeZone
	if t.RecurrenceID.IsZero() {
		t.RRule = ed.rule
	}
	if err := applyReq(ed.u, ed.isOwn, req, t, ed.reset); err != nil {
		return nil, err
	}
	if ed.reset && len(t.Guests) > 0 {
		t.Sequence++
	}
	if err := a.st.UpdateCalendarEvent(ctx, t); err != nil {
		return nil, err
	}
	if t.RecurrenceID.IsZero() {
		rows, err := a.st.EventSeries(ctx, t.CalendarID, t.UID)
		if err != nil {
			return nil, err
		}
		prev := map[int64]*store.CalendarEvent{}
		for _, b := range ed.before {
			prev[b.ID] = b
		}
		for _, o := range rows {
			if o.RecurrenceID.IsZero() {
				continue
			}
			if o.ID == ed.row.ID {
				if err := applyReq(ed.u, ed.isOwn, req, o, ed.moved); err != nil {
					return nil, err
				}
				if ed.moved {
					o.Start, o.End, o.TimeZone = req.Start, req.End, req.TimeZone
				}
			} else {
				p := prev[o.ID]
				propagate(old, t, o, p == nil || !p.Start.Equal(o.Start))
			}
			o.Sequence = max(o.Sequence, t.Sequence)
			if err := a.st.UpdateCalendarEvent(ctx, o); err != nil {
				return nil, err
			}
		}
	}
	if ed.notify {
		after, err := a.st.EventSeries(ctx, t.CalendarID, t.UID)
		if err != nil {
			return nil, err
		}
		a.notifyGuests(ctx, ed.u, ed.before, after, time.Time{})
	}
	return t, nil
}

// updateFollowing changes the instances of a series from the edited one
// on: the series ends before it, and a new series takes over.
func (a *API) updateFollowing(ctx context.Context, ed *eventEdit) (*store.CalendarEvent, error) {
	req, m := ed.req, ed.master
	next := cloneEvent(m)
	next.ID, next.UID, next.RecurrenceID, next.Sequence, next.ExDates = 0, "", time.Time{}, 0, nil
	next.CalendarID, next.Start, next.End, next.AllDay, next.TimeZone = ed.target.ID, req.Start, req.End, req.AllDay, req.TimeZone
	next.RRule = ed.rule
	if err := applyReq(ed.u, ed.isOwn, req, next, true); err != nil {
		return nil, err
	}
	for _, t := range m.ExDates {
		if !t.Before(ed.instance) {
			next.ExDates = append(next.ExDates, moveAlong(t, ed.instance, req.Start, m.Zone(), req.loc(), req.AllDay))
		}
	}
	// A series with a number of instances keeps it in all.
	if next.RRule != "" {
		oldRule, err1 := ical.ParseRRule(m.RRule)
		newRule, err2 := ical.ParseRRule(next.RRule)
		if err1 == nil && err2 == nil && oldRule.Count > 0 && oldRule.Count == newRule.Count {
			done := len(oldRule.Expand(m.Start.In(m.Zone()), m.Start, ed.instance, ical.MaxCount))
			newRule.Count = max(1, newRule.Count-done)
			next.RRule = newRule.String()
		}
	}
	if _, err := a.st.SplitSeries(ctx, m.ID, ed.instance, next); err != nil {
		return nil, err
	}
	if ed.notify {
		after, err := a.st.EventSeries(ctx, m.CalendarID, m.UID)
		if err != nil {
			return nil, err
		}
		a.notifyGuests(ctx, ed.u, ed.before, after, time.Time{})
		rows, err := a.st.EventSeries(ctx, next.CalendarID, next.UID)
		if err != nil {
			return nil, err
		}
		a.notifyGuests(ctx, ed.u, nil, rows, time.Time{})
	}
	return next, nil
}

// updateThis changes one instance of a series.
func (a *API) updateThis(ctx context.Context, ed *eventEdit) (*store.CalendarEvent, error) {
	req, m := ed.req, ed.master
	switch {
	case ed.instance.IsZero():
		return nil, badRequest("say which instance of the event to change")
	case ed.target.ID != m.CalendarID:
		return nil, badRequest("only whole series can be moved to another calendar")
	case req.AllDay != m.AllDay:
		return nil, badRequest("one event of a series cannot change between all-day and timed")
	}
	o := overrideOf(ed.before, ed.instance)
	if o == nil {
		o = cloneEvent(m)
		o.ID, o.RecurrenceID, o.RRule, o.ExDates = 0, ed.instance, "", nil
	}
	if err := applyReq(ed.u, ed.isOwn, req, o, ed.moved); err != nil {
		return nil, err
	}
	o.Start, o.End, o.TimeZone = req.Start, req.End, req.TimeZone
	o.Sequence = max(o.Sequence, m.Sequence)
	if ed.moved && len(o.Guests) > 0 {
		o.Sequence++
	}
	var err error
	if o.ID == 0 {
		err = a.st.CreateCalendarEvent(ctx, o)
	} else {
		err = a.st.UpdateCalendarEvent(ctx, o)
	}
	if err != nil {
		return nil, err
	}
	if ed.notify {
		after, err := a.st.EventSeries(ctx, m.CalendarID, m.UID)
		if err != nil {
			return nil, err
		}
		a.notifyGuests(ctx, ed.u, ed.before, after, time.Time{})
	}
	return o, nil
}

// --- Deleting and answering ---

// deleteEvent deletes an event, or the instances of a recurring event the
// scope parameter says (see updateEvent). Guests are told, and deleted
// invitations declined, unless notify=0.
func (a *API) deleteEvent(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	row, cal, err := a.loadEvent(r, c)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	scope := q.Get("scope")
	switch scope {
	case "", "all", "this", "following":
	default:
		return badRequest("unknown scope %q", scope)
	}
	notify := q.Get("notify") != "0" && q.Get("notify") != "false"
	ctx := r.Context()
	instance, err := instanceOf(r, row)
	if err != nil {
		return err
	}
	if !row.RecurrenceID.IsZero() {
		instance = row.RecurrenceID
	}
	before, master, err := a.seriesOf(ctx, row)
	if err != nil {
		return err
	}
	series := master != nil && master.RRule != ""
	if scope == "following" && series && instance.IsZero() {
		instance = master.Start
	}
	if scope == "this" && series && instance.IsZero() {
		return badRequest("say which instance of the event to delete")
	}
	if row.Invitation() {
		if cal.Role != store.RoleOwner {
			return errStatus(http.StatusForbidden, "only the owner of the calendar can delete invitations")
		}
		if scope == "following" && series && instance.After(master.Start) {
			return badRequest("you can delete one event of an invitation, or all of them")
		}
		err = a.deleteInvitation(ctx, c.user, row, before, master, scope == "this" && series, instance, notify)
	} else {
		if _, err := a.editableCalendar(ctx, c, row.CalendarID, ownerOnlyEvent(row)); err != nil {
			return err
		}
		err = a.deleteOwnEvent(ctx, c.user, row, before, master, scope, instance, notify)
	}
	if err != nil {
		return err
	}
	return ok(w, map[string]bool{"ok": true})
}

// deleteRows deletes the series (or single event) master, or else every
// row of an event that has only changed instances.
func (a *API) deleteRows(ctx context.Context, rows []*store.CalendarEvent, master *store.CalendarEvent) error {
	if master != nil {
		return a.st.DeleteCalendarEvent(ctx, master.ID)
	}
	for _, x := range rows {
		if err := a.st.DeleteCalendarEvent(ctx, x.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return nil
}

func (a *API) deleteInvitation(ctx context.Context, u *store.User, row *store.CalendarEvent, before []*store.CalendarEvent,
	master *store.CalendarEvent, one bool, instance time.Time, notify bool) error {
	if one {
		snap := overrideOf(before, instance)
		if snap == nil {
			snap = cloneEvent(master)
			snap.RRule, snap.ExDates, snap.RecurrenceID = "", nil, instance
			snap.Start, snap.End = instance, instance.Add(master.End.Sub(master.Start))
		}
		if _, err := a.st.CancelInstance(ctx, master.ID, instance); err != nil {
			return err
		}
		if notify && snap.MyStatus() != store.PartDeclined && snap.Status != store.EventCancelled {
			a.sendReplies(ctx, u, []*store.CalendarEvent{snap}, store.PartDeclined, "")
		}
		return nil
	}
	if err := a.deleteRows(ctx, before, master); err != nil {
		return err
	}
	if notify {
		open := slices.DeleteFunc(slices.Clone(before), func(x *store.CalendarEvent) bool { return x.MyStatus() == store.PartDeclined })
		a.sendReplies(ctx, u, open, store.PartDeclined, "")
	}
	return nil
}

func (a *API) deleteOwnEvent(ctx context.Context, u *store.User, row *store.CalendarEvent, before []*store.CalendarEvent,
	master *store.CalendarEvent, scope string, instance time.Time, notify bool) error {
	series := master != nil && master.RRule != ""
	var cancelled time.Time
	switch {
	case master == nil && scope == "this":
		if err := a.st.DeleteCalendarEvent(ctx, row.ID); err != nil {
			return err
		}
	case !series || scope == "" || scope == "all" || (scope == "following" && !instance.After(master.Start)):
		if err := a.deleteRows(ctx, before, master); err != nil {
			return err
		}
	case scope == "following":
		if _, err := a.st.SplitSeries(ctx, master.ID, instance, nil); err != nil {
			return err
		}
	default:
		if _, err := a.st.CancelInstance(ctx, master.ID, instance); err != nil {
			return err
		}
		cancelled = instance
	}
	if !notify {
		return nil
	}
	after, err := a.st.EventSeries(ctx, row.CalendarID, row.UID)
	if err != nil {
		return err
	}
	a.notifyGuests(ctx, u, before, after, cancelled)
	return nil
}

// sendReplies tells the organizer of an invitation the user's reply to the
// rows: one reply for a series, and one for each instance changed since.
// Failures are logged.
func (a *API) sendReplies(ctx context.Context, u *store.User, rows []*store.CalendarEvent, status, comment string) {
	var master *store.CalendarEvent
	for _, x := range rows {
		if x.RecurrenceID.IsZero() {
			master = x
		}
	}
	for _, x := range rows {
		if x.Status == store.EventCancelled || (x != master && master != nil && x.Sequence <= master.Sequence) {
			continue
		}
		if err := a.d.SendReply(ctx, u, x, status, comment, false); err != nil {
			a.log.Warn("sending reply failed", "user", u.Email, "err", err)
		}
	}
}

// respond records the user's reply to the rows of an invitation and, with
// notify, tells the organizer.
func (a *API) respond(ctx context.Context, u *store.User, rows []*store.CalendarEvent, status, comment string, notify bool) error {
	for _, x := range rows {
		if _, err := a.st.SetGuestStatus(ctx, x.ID, x.InvitedAs, status); err != nil {
			return err
		}
		if g := x.Guest(x.InvitedAs); g != nil {
			g.Status = status
		}
	}
	if notify {
		a.sendReplies(ctx, u, rows, status, comment)
	}
	return nil
}

type rsvpReq struct {
	Status  string `json:"status"`
	Comment string `json:"comment"`
	Notify  *bool  `json:"notify"`
}

func (req *rsvpReq) check(optional bool) error {
	switch req.Status {
	case store.PartAccepted, store.PartDeclined, store.PartTentative:
		return nil
	case "":
		if optional {
			return nil
		}
	}
	return badRequest("the reply must be accepted, declined or tentative")
}

// rsvpEvent answers an invitation: all of it, or with scope=this the
// instance in the instance parameter. A changed instance is answered alone
// unless scope=all.
func (a *API) rsvpEvent(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	row, cal, err := a.loadEvent(r, c)
	if err != nil {
		return err
	}
	if cal.Role != store.RoleOwner {
		return errStatus(http.StatusForbidden, "only the owner of the calendar can answer invitations")
	}
	if !row.Invitation() {
		return badRequest("this is not an invitation")
	}
	var req rsvpReq
	if err := decode(w, r, &req, 0); err != nil {
		return err
	}
	if err := req.check(false); err != nil {
		return err
	}
	ctx := r.Context()
	instance, err := instanceOf(r, row)
	if err != nil {
		return err
	}
	rows, master, err := a.seriesOf(ctx, row)
	if err != nil {
		return err
	}
	var targets []*store.CalendarEvent
	scope := r.URL.Query().Get("scope")
	switch {
	case !row.RecurrenceID.IsZero() && scope != "all":
		// A changed instance is answered alone unless all are.
		targets = []*store.CalendarEvent{row}
	case scope == "this" && !instance.IsZero() && master != nil && master.RRule != "":
		o := overrideOf(rows, instance)
		if o == nil {
			o = cloneEvent(master)
			o.ID, o.RRule, o.ExDates, o.RecurrenceID = 0, "", nil, instance
			o.Start, o.End = instance, instance.Add(master.End.Sub(master.Start))
			if err := a.st.CreateCalendarEvent(ctx, o); err != nil {
				return err
			}
		}
		targets = []*store.CalendarEvent{o}
	default:
		for _, x := range rows {
			if x.Guest(x.InvitedAs) != nil {
				targets = append(targets, x)
			}
		}
	}
	if err := a.respond(ctx, c.user, targets, req.Status, req.Comment, req.Notify == nil || *req.Notify); err != nil {
		return err
	}
	return a.writeEvent(ctx, w, http.StatusOK, cal, row, instance)
}

// --- Invitations in messages ---

// inviteView describes the event in a message: an invitation, an update or
// cancellation of one, a reply to the user's meeting or a published event.
type inviteView struct {
	Method        string             `json:"method"`
	UID           string             `json:"uid"`
	Title         string             `json:"title"`
	Start         time.Time          `json:"start"`
	End           time.Time          `json:"end"`
	AllDay        bool               `json:"all_day"`
	TimeZone      string             `json:"time_zone"`
	When          string             `json:"when"`
	Repeat        string             `json:"repeat,omitempty"`
	Location      string             `json:"location"`
	Organizer     string             `json:"organizer"`
	OrganizerName string             `json:"organizer_name"`
	Guests        []store.EventGuest `json:"guests"`
	Cancelled     bool               `json:"cancelled"`
	Comment       string             `json:"comment,omitempty"`
	// ReplyFrom and ReplyStatus are the guest who replied and their reply.
	ReplyFrom   string `json:"reply_from,omitempty"`
	ReplyStatus string `json:"reply_status,omitempty"`
	// EventID is the stored event in the user's calendar, 0 if there is
	// none.
	EventID    int64  `json:"event_id"`
	CalendarID int64  `json:"calendar_id"`
	MyStatus   string `json:"my_status,omitempty"`
	// EventCancelled reports that the calendar has the event cancelled, or
	// the instance deleted from its series. Cancellations that are not
	// applied, such as unverified or outdated ones, leave it unset.
	EventCancelled bool `json:"event_cancelled"`
	// Outdated is set if the calendar has a newer version of the event.
	Outdated   bool `json:"outdated"`
	CanRespond bool `json:"can_respond"`
	CanAdd     bool `json:"can_add"`
}

// invitesShown reports whether events in messages in the mailbox are
// shown and can be added: not in spam, sent mail or drafts.
func invitesShown(mb *store.Mailbox) bool {
	switch mb.SpecialUse {
	case store.SpecialJunk, store.SpecialSent, store.SpecialDrafts:
		return false
	}
	return true
}

// messageCalendar returns the calendar object in a message, or nil.
func messageCalendar(u *store.User, raw []byte, p *email.Message) *ical.Calendar {
	data := delivery.CalendarPart(raw, p)
	if data == nil {
		return nil
	}
	cal, err := ical.ParseCalendar(data, u.Settings.Calendar.Location())
	if err != nil {
		return nil
	}
	return cal
}

// inviteFor returns the view of the event in a message, or nil if it has
// none.
func (a *API) inviteFor(ctx context.Context, u *store.User, raw []byte, p *email.Message) (*inviteView, error) {
	cal := messageCalendar(u, raw, p)
	if cal == nil {
		return nil, nil
	}
	evs := delivery.EventsOfFirstUID(cal)
	if len(evs) == 0 {
		return nil, nil
	}
	ev := evs[0]
	for _, x := range evs {
		if x.RecurrenceID.IsZero() {
			ev = x
			break
		}
	}
	e := delivery.FromICal(ev)
	method := strings.ToUpper(cmp.Or(cal.Method, delivery.MethodPublish))
	v := &inviteView{Method: method, UID: ev.UID, Title: ev.Summary, Start: ev.Start, End: ev.End, AllDay: ev.AllDay,
		TimeZone: ev.Zone, Location: ev.Location, Organizer: e.Organizer, OrganizerName: e.OrganizerName,
		Guests: nonNil(e.Guests), Cancelled: method == delivery.MethodCancel || ev.Status == "CANCELLED", Comment: ev.Comment}
	if method == delivery.MethodReply && len(ev.Attendees) > 0 {
		v.ReplyFrom = email.NormalizeAddress(ev.Attendees[0].Email)
		v.ReplyStatus = strings.ToLower(ev.Attendees[0].PartStat)
	}
	isOwn, err := a.d.OwnAddresses(ctx, u)
	if err != nil {
		return nil, err
	}
	isOrganizer := e.Organizer != "" && isOwn(e.Organizer)
	calID, err := a.st.FindEventCalendar(ctx, u.ID, ev.UID, method != delivery.MethodReply && !isOrganizer)
	if err != nil {
		return nil, err
	}
	var occ *store.CalendarEvent
	if calID != 0 {
		rows, err := a.st.EventSeries(ctx, calID, ev.UID)
		if err != nil {
			return nil, err
		}
		if len(rows) > 0 {
			stored := rows[0]
			for _, x := range rows {
				if x.RecurrenceID.Equal(e.RecurrenceID) {
					stored = x
					break
				}
			}
			switch {
			case method == delivery.MethodReply:
				if !stored.Invitation() && stored.Organizer != "" {
					v.EventID, v.CalendarID = stored.ID, calID
					occ, v.EventCancelled = storedOccurrence(stored, e.RecurrenceID)
				}
			case method == delivery.MethodPublish || stored.Organizer == e.Organizer:
				v.EventID, v.CalendarID = stored.ID, calID
				occ, v.EventCancelled = storedOccurrence(stored, e.RecurrenceID)
				if stored.Invitation() {
					v.MyStatus = stored.MyStatus()
				}
				v.Outdated = ev.Sequence < stored.Sequence
				v.Cancelled = v.Cancelled || stored.Status == store.EventCancelled
			}
		}
	}
	// Replies and cancellations may leave out when the event takes place;
	// the calendar has it then.
	timing := ev
	if ev.Start.IsZero() && occ != nil {
		timing = delivery.ToICal(occ)
		v.Start, v.End, v.AllDay, v.TimeZone = timing.Start, timing.End, timing.AllDay, timing.Zone
	}
	if !timing.Start.IsZero() {
		v.When = delivery.FormatWhen(timing)
		if timing.RRule != "" {
			v.Repeat = delivery.DescribeRule(timing.RRule, timing.Start)
		}
	}
	v.CanRespond = method == delivery.MethodRequest && !isOrganizer && !v.Cancelled && !v.Outdated && v.Organizer != ""
	v.CanAdd = (method == delivery.MethodRequest || method == delivery.MethodPublish) && v.EventID == 0 && !isOrganizer
	return v, nil
}

// storedOccurrence returns the occurrence of the stored event row that a
// message about the instance originally starting at rid (zero for the
// event itself) is about, and whether the calendar has it cancelled:
// cancelled, or deleted from the row's series.
func storedOccurrence(row *store.CalendarEvent, rid time.Time) (*store.CalendarEvent, bool) {
	if rid.IsZero() || row.RecurrenceID.Equal(rid) {
		return row, row.Status == store.EventCancelled
	}
	if row.AllDay {
		y, m, d := rid.Date()
		rid = time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	occ := *row
	occ.RecurrenceID, occ.RRule, occ.ExDates = rid, "", nil
	occ.Start, occ.End = rid, rid.Add(row.End.Sub(row.Start))
	series := row.RecurrenceID.IsZero() && row.RRule != ""
	return &occ, series && (row.Status == store.EventCancelled || slices.ContainsFunc(row.ExDates, rid.Equal))
}

// addPublished adds a published event, with its changed instances, to the
// user's calendar, or updates the copy there.
func (a *API) addPublished(ctx context.Context, u *store.User, cal *ical.Calendar) error {
	evs := delivery.EventsOfFirstUID(cal)
	if len(evs) == 0 {
		return badRequest("this message has no event to add")
	}
	uid := evs[0].UID
	calID, err := a.st.FindEventCalendar(ctx, u.ID, uid, false)
	if err != nil {
		return err
	}
	if calID == 0 {
		if calID, err = a.st.DefaultCalendarID(ctx, u.ID); err != nil {
			return err
		}
	} else {
		existing, err := a.st.EventSeries(ctx, calID, uid)
		if err != nil {
			return err
		}
		if len(existing) > 0 && existing[0].Organizer != "" {
			return badRequest("this event is already in your calendar")
		}
	}
	rows := make([]*store.CalendarEvent, 0, len(evs))
	hasMaster := false
	for _, ev := range evs {
		e := delivery.FromICal(ev)
		e.Organizer, e.OrganizerName, e.Guests = "", "", nil
		hasMaster = hasMaster || e.RecurrenceID.IsZero()
		rows = append(rows, e)
	}
	_, err = a.st.PutEvents(ctx, calID, rows, hasMaster)
	return err
}

// answerInvite adds the event in a message to the user's calendar. For
// invitations, a status answers it too.
func (a *API) answerInvite(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	var req rsvpReq
	if err := decode(w, r, &req, 0); err != nil {
		return err
	}
	if err := req.check(true); err != nil {
		return err
	}
	ctx := r.Context()
	raw, m, err := a.st.MessageRaw(ctx, c.user.ID, id)
	if err != nil {
		return err
	}
	mb, err := a.st.GetMailbox(ctx, c.user.ID, m.MailboxID)
	if err != nil {
		return err
	}
	p := email.Parse(raw)
	var cal *ical.Calendar
	if invitesShown(mb) {
		cal = messageCalendar(c.user, raw, p)
	}
	if cal == nil {
		return badRequest("this message has no event")
	}
	switch strings.ToUpper(cmp.Or(cal.Method, delivery.MethodPublish)) {
	case delivery.MethodRequest:
		row, err := a.d.ApplyRequest(ctx, c.user, email.NormalizeAddress(p.PrimaryFrom().Address), cal, true)
		if err != nil {
			return err
		}
		if row == nil {
			return badRequest("this invitation cannot be added to your calendar")
		}
		if req.Status != "" {
			rows, err := a.st.EventSeries(ctx, row.CalendarID, row.UID)
			if err != nil {
				return err
			}
			rows = slices.DeleteFunc(rows, func(x *store.CalendarEvent) bool { return x.Guest(x.InvitedAs) == nil })
			if err := a.respond(ctx, c.user, rows, req.Status, req.Comment, req.Notify == nil || *req.Notify); err != nil {
				return err
			}
		}
	case delivery.MethodPublish:
		if err := a.addPublished(ctx, c.user, cal); err != nil {
			return err
		}
	default:
		return badRequest("this message has no event to add")
	}
	v, err := a.inviteFor(ctx, c.user, raw, p)
	if err != nil {
		return err
	}
	return ok(w, v)
}
