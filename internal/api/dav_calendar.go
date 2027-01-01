package api

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charles2ke/TitoMail/internal/delivery"
	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/ical"
	"github.com/charles2ke/TitoMail/internal/store"
)

const (
	// maxDAVEvent is the size of the largest event.
	maxDAVEvent = 1 << 20
	// maxDAVRows is the most changed instances an event can have.
	maxDAVRows = 1000
	// maxDAVExtra bounds what is kept beyond the event itself.
	maxDAVExtra = 64 << 10

	extraRow      = "X-TITOMAIL-ROW"
	extraLocation = "X-TITOMAIL-LOCATION"
)

// storedProps are the properties events have columns for, or that only make
// sense together with those.
var storedProps = map[string]bool{
	"UID": true, "DTSTAMP": true, "SEQUENCE": true, "DTSTART": true, "DTEND": true, "DURATION": true,
	"RECURRENCE-ID": true, "RRULE": true, "EXRULE": true, "EXDATE": true, "SUMMARY": true, "LOCATION": true,
	"DESCRIPTION": true, "X-ALT-DESC": true, "STATUS": true, "TRANSP": true, "X-MICROSOFT-CDO-BUSYSTATUS": true,
	"ORGANIZER": true, "ATTENDEE": true, "REQUEST-STATUS": true, "LAST-MODIFIED": true,
	extraRow: true, extraLocation: true,
}

func rowKey(t time.Time) string {
	if t.IsZero() {
		return "0"
	}
	return strconv.FormatInt(t.Unix(), 10)
}

// parseExtra returns what apps stored beyond the rows of an event, by row.
func parseExtra(data []byte) map[string]*ical.Component {
	out := map[string]*ical.Component{}
	if len(data) == 0 {
		return out
	}
	root, err := ical.Parse(data)
	if err != nil {
		return out
	}
	for _, c := range root.Children {
		out[c.Text(extraRow)] = c
	}
	return out
}

// extraOf returns what to keep of the events beyond their rows. Alarms of
// apps of users the calendar is shared with are left out: they would ring
// for the owner. The owner's stay instead.
func extraOf(evs []*ical.Event, old map[string]*ical.Component, owner bool) ([]byte, bool) {
	root := &ical.Component{Name: "VCALENDAR"}
	for _, ev := range evs {
		if ev.Source == nil {
			continue
		}
		key := rowKey(ev.RecurrenceID)
		x := &ical.Component{Name: "VEVENT"}
		x.Add(extraRow, key)
		x.AddText(extraLocation, ev.Location)
		for _, p := range ev.Source.Props {
			if !storedProps[p.Name] {
				x.Props = append(x.Props, p)
			}
		}
		from := ev.Source
		if !owner {
			from = old[key]
		}
		if from != nil {
			for _, c := range from.Children {
				if c.Name == "VALARM" {
					x.Children = append(x.Children, c)
				}
			}
		}
		if len(x.Props) > 2 || len(x.Children) > 0 {
			root.Children = append(root.Children, x)
		}
	}
	if len(root.Children) == 0 {
		return nil, true
	}
	data := root.Encode()
	return data, len(data) <= maxDAVExtra
}

// eventData returns the iCalendar object of the rows of an event.
func eventData(rows []*store.CalendarEvent, extra []byte, owner bool) []byte {
	extras := parseExtra(extra)
	cal := &ical.Calendar{}
	for _, row := range rows {
		ev := delivery.ToICal(row)
		x := extras[rowKey(row.RecurrenceID)]
		if x == nil && !row.RecurrenceID.IsZero() && extras["0"] != nil {
			// Instances changed elsewhere keep the alarms of the series.
			x = &ical.Component{Children: extras["0"].Children}
		}
		if x != nil {
			moved := x.Text(extraLocation) != row.Location && x.Get(extraLocation) != nil
			add := &ical.Component{}
			for _, p := range x.Props {
				if p.Name == extraRow || p.Name == extraLocation || (moved && (p.Name == "GEO" || strings.Contains(p.Name, "LOCATION"))) {
					continue
				}
				add.Props = append(add.Props, p)
			}
			if owner {
				add.Children = x.Children
			}
			ev.Extra = add
		}
		cal.Events = append(cal.Events, ev)
	}
	return cal.Encode()
}

func (d *davReq) loadEvents(ctx context.Context, list []*davRes) error {
	cal := list[0].cal
	var byUID map[string][]*store.CalendarEvent
	if len(list) > 50 {
		rows, err := d.st.CalendarEventRows(ctx, cal.ID)
		if err != nil {
			return err
		}
		byUID = map[string][]*store.CalendarEvent{}
		for _, r := range rows {
			byUID[r.UID] = append(byUID[r.UID], r)
		}
	}
	for _, r := range list {
		rows := byUID[r.obj.UID]
		if byUID == nil {
			var err error
			if rows, err = d.st.EventSeries(ctx, cal.ID, r.obj.UID); err != nil {
				return err
			}
		}
		if len(rows) > 0 {
			r.data = eventData(rows, r.obj.Data, cal.Role == store.RoleOwner)
		}
	}
	return nil
}

// --- Changes ---

func badCalendarData(format string, args ...any) error {
	return davFail(http.StatusForbidden, "<C:valid-calendar-data/>", format, args...)
}

// readEvent parses the event in the request body.
func (d *davReq) readEvent() ([]*ical.Event, error) {
	data, err := io.ReadAll(http.MaxBytesReader(d.w, d.r.Body, maxDAVEvent))
	if err != nil {
		return nil, err
	}
	root, err := ical.Parse(data)
	if err != nil {
		return nil, badCalendarData("this is not an iCalendar object")
	}
	for _, component := range root.Children {
		if component.Name != "VEVENT" && component.Name != "VTIMEZONE" {
			return nil, davFail(http.StatusForbidden, "<C:supported-calendar-component/>", "calendars hold only events")
		}
	}
	cal, err := ical.ParseCalendar(data, d.u.Settings.Calendar.Location())
	if err != nil {
		return nil, badCalendarData("this is not an iCalendar object")
	}
	if len(cal.Events) == 0 {
		return nil, davFail(http.StatusForbidden, "<C:supported-calendar-component/>", "calendars hold only events")
	}
	if len(cal.Events) > maxDAVRows {
		return nil, badCalendarData("the event has too many changed instances")
	}
	seen := map[string]bool{}
	for _, ev := range cal.Events {
		if ev.UID == "" || ev.UID != cal.Events[0].UID || seen[rowKey(ev.RecurrenceID)] || cal.Method != "" {
			return nil, davFail(http.StatusForbidden, "<C:valid-calendar-object-resource/>", "an object must hold one event with a UID")
		}
		if p := ev.Source.Get("RECURRENCE-ID"); p != nil && len(p.Params["RANGE"]) > 0 {
			return nil, badCalendarData("recurrence ranges are not supported")
		}
		if ev.Source.Get("RDATE") != nil || ev.Source.Get("EXRULE") != nil {
			return nil, badCalendarData("RDATE and EXRULE are not supported")
		}
		seen[rowKey(ev.RecurrenceID)] = true
		if ev.Start.IsZero() {
			return nil, badCalendarData("the event needs a start")
		}
		if ev.RRule == "" && ev.Source.Get("RRULE") != nil && ev.RecurrenceID.IsZero() {
			return nil, badCalendarData("unsupported repeat rule")
		}
		if !ev.AllDay && !ical.ValidZone(ev.Zone) {
			ev.Zone = "UTC"
		}
	}
	// The series comes first, as in the store.
	slices.SortStableFunc(cal.Events, func(a, b *ical.Event) int { return a.RecurrenceID.Compare(b.RecurrenceID) })
	return cal.Events, nil
}

// serverSchedules reports whether the server is to tell the other people
// of a meeting about the change, rather than the app itself.
func (d *davReq) serverSchedules(evs []*ical.Event) bool {
	if strings.EqualFold(d.r.Header.Get("Schedule-Reply"), "F") {
		return false
	}
	for _, ev := range evs {
		for _, p := range slices.Concat(ev.Source.GetAll("ORGANIZER"), ev.Source.GetAll("ATTENDEE")) {
			if v := p.Param("SCHEDULE-AGENT"); v != "" && !strings.EqualFold(v, "SERVER") {
				return false
			}
		}
	}
	return true
}

// putSchedules reports whether this PUT should trigger the server's
// scheduling action. Invitation replies use the organizer agent, while
// messages sent to guests use each attendee's agent.
func (d *davReq) putSchedules(before, after []*store.CalendarEvent) bool {
	invitation := slices.ContainsFunc(before, (*store.CalendarEvent).Invitation) ||
		slices.ContainsFunc(after, (*store.CalendarEvent).Invitation)
	if invitation {
		return !strings.EqualFold(d.r.Header.Get("Schedule-Reply"), "F")
	}
	return true
}

func (d *davReq) serverReplyRows(rows []*store.CalendarEvent) []*store.CalendarEvent {
	if strings.EqualFold(d.r.Header.Get("Schedule-Reply"), "F") {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(rows), func(row *store.CalendarEvent) bool {
		// Keep the attendee-agent gate for existing CalDAV deletion behavior,
		// and also honor the organizer agent persisted on invitation copies.
		if g := row.Guest(row.InvitedAs); g != nil && g.ScheduleAgent != "" && !strings.EqualFold(g.ScheduleAgent, "SERVER") {
			return true
		}
		agent := row.OrganizerScheduleAgent
		return agent != "" && !strings.EqualFold(agent, "SERVER")
	})
}

func masterOf(rows []*store.CalendarEvent) *store.CalendarEvent {
	if len(rows) > 0 && rows[0].RecurrenceID.IsZero() {
		return rows[0]
	}
	return nil
}

func (d *davReq) putEvent(ctx context.Context, res *davRes) error {
	if err := checkDAVName(res.name); err != nil {
		return err
	}
	if !res.cal.CanEdit() {
		return davFail(http.StatusForbidden, "<D:need-privileges/>", "you cannot change the events of this calendar")
	}
	evs, err := d.readEvent()
	if err != nil {
		return err
	}
	isOwn, err := d.d.OwnAddresses(ctx, d.u)
	if err != nil {
		return err
	}
	owner := res.cal.Role == store.RoleOwner
	var rev int64
	var before []*store.CalendarEvent
	var oldExtra map[string]*ical.Component
	if res.obj != nil {
		if res.obj.UID != evs[0].UID {
			return store.ErrUIDConflict
		}
		rev, oldExtra = res.obj.Rev, parseExtra(res.obj.Data)
		if before, err = d.st.EventSeries(ctx, res.cal.ID, res.obj.UID); err != nil {
			return err
		}
	}
	var rows []*store.CalendarEvent
	var replies []*store.CalendarEvent
	if slices.ContainsFunc(before, (*store.CalendarEvent).Invitation) {
		rows, replies, err = answerRows(before, evs, isOwn)
	} else {
		rows, err = d.eventRows(before, evs, isOwn)
	}
	if err != nil {
		return err
	}
	if !owner && (slices.ContainsFunc(before, ownerOnlyEvent) || slices.ContainsFunc(rows, ownerOnlyEvent)) {
		return davFail(http.StatusForbidden, "<D:need-privileges/>", "only the owner of the calendar can change meetings and out-of-office events")
	}
	extra, ok := extraOf(evs, oldExtra, owner)
	if !ok {
		return davFail(http.StatusRequestEntityTooLarge, "<C:max-resource-size/>", "event properties are too large to preserve")
	}
	if err := d.st.PutDAVEvent(ctx, res.cal.ID, res.name, rev, rows, extra); err != nil {
		return err
	}
	after, err := d.st.EventSeries(ctx, res.cal.ID, rows[0].UID)
	if err != nil {
		return err
	}
	if d.putSchedules(before, after) {
		if len(before) == 0 {
			for _, r := range after {
				if r.Invitation() && r.MyStatus() != store.PartNeedsAction {
					replies = append(replies, r)
				}
			}
		}
		replies = d.serverReplyRows(replies)
		for _, status := range []string{store.PartAccepted, store.PartTentative, store.PartDeclined} {
			group := slices.DeleteFunc(slices.Clone(replies), func(r *store.CalendarEvent) bool { return r.MyStatus() != status })
			d.sendReplies(ctx, d.u, group, status, "")
		}
		if !sameMeeting(before, after) {
			d.notifyGuests(ctx, d.u, before, after, time.Time{})
		}
	}
	for _, r := range after {
		d.declineForOOF(ctx, d.u, r)
	}
	return d.saved(res)
}

// sameMeeting reports whether guests would see no difference.
func sameMeeting(before, after []*store.CalendarEvent) bool {
	strip := func(rows []*store.CalendarEvent) []store.CalendarEvent {
		out := make([]store.CalendarEvent, len(rows))
		for i, r := range rows {
			c := *cloneEvent(r)
			c.ID, c.Sequence, c.Busy = 0, 0, false
			c.CreatedAt, c.UpdatedAt = time.Time{}, time.Time{}
			c.OrganizerScheduleAgent = ""
			for j := range c.Guests {
				c.Guests[j].Status = ""
			}
			out[i] = c
		}
		return out
	}
	return reflect.DeepEqual(strip(before), strip(after))
}

// eventRows converts the events of an app to rows. What iCalendar cannot
// carry is taken from the rows before the change. Guests' replies are the
// server's to know, not the app's.
func (d *davReq) eventRows(before []*store.CalendarEvent, evs []*ical.Event, isOwn func(string) bool) ([]*store.CalendarEvent, error) {
	rows := make([]*store.CalendarEvent, 0, len(evs))
	for _, ev := range evs {
		r := delivery.FromICal(ev)
		old, exact := overrideOf(before, ev.RecurrenceID), true
		if ev.RecurrenceID.IsZero() {
			old = masterOf(before)
		}
		if old == nil {
			old, exact = masterOf(before), false
		}
		if old != nil {
			r.Kind, r.OOFDecline, r.OOFMessage, r.OOFReply = old.Kind, old.OOFDecline, old.OOFMessage, old.OOFReply
			if ev.Source.Get("ORGANIZER") == nil {
				r.OrganizerScheduleAgent = old.OrganizerScheduleAgent
			}
			if r.AllDay && old.AllDay {
				r.TimeZone = old.TimeZone
			}
		} else if ev.OutOfOffice {
			r.Kind = store.KindOutOfOffice
		}
		if err := d.people(r, old, isOwn); err != nil {
			return nil, err
		}
		if err := r.Normalize(); err != nil {
			return nil, err
		}
		if r.Organizer != "" && r.InvitedAs == "" {
			moved := false
			switch {
			case old == nil:
			case exact:
				moved = !r.TimingEqual(old)
			default:
				moved = !r.Start.Equal(r.RecurrenceID) || r.End.Sub(r.Start) != old.End.Sub(old.Start)
			}
			if old != nil {
				r.Sequence = max(r.Sequence, old.Sequence)
				if moved && r.Sequence == old.Sequence {
					r.Sequence++
				}
			}
			for i := range r.Guests {
				g := &r.Guests[i]
				g.Status = store.PartNeedsAction
				if old != nil && !moved {
					if og := old.Guest(g.Email); og != nil {
						g.Status = og.Status
					}
				}
			}
		}
		rows = append(rows, r)
	}
	return rows, nil
}

// people settles who organizes an event and who is invited. Nobody but the
// user can be the organizer of an event that is not an invitation, since
// changes are sent to the guests in the organizer's name.
func (d *davReq) people(r, old *store.CalendarEvent, isOwn func(string) bool) error {
	if r.Kind == store.KindOutOfOffice {
		return nil // Normalize drops the guests.
	}
	var mine string
	others := make([]store.EventGuest, 0, len(r.Guests))
	for _, g := range r.Guests {
		if !isOwn(g.Email) {
			others = append(others, g)
		} else if mine == "" {
			mine = g.Email
		}
	}
	if r.Organizer != "" && !isOwn(r.Organizer) {
		if mine == "" || !email.ValidAddress(r.Organizer) || (old != nil && old.Organizer != "") {
			// Somebody else's meeting, copied without an invitation.
			r.Organizer, r.OrganizerName, r.Guests = "", "", nil
			return nil
		}
		r.InvitedAs = mine
		return nil
	}
	r.Guests = others
	switch {
	case old != nil && old.Organizer != "":
		r.Organizer, r.OrganizerName = old.Organizer, old.OrganizerName
	case len(others) == 0:
		r.Organizer, r.OrganizerName = "", ""
	default:
		if r.Organizer == "" {
			r.Organizer = d.u.Email
		}
		r.OrganizerName = d.u.DisplayName
	}
	return nil
}

// answerRows applies an app's change of an invitation: the user's reply to
// it or to single instances, instances they deleted, and whether it shows
// as busy. The rest is up to the organizer. replies are the rows whose
// reply changed.
func answerRows(before []*store.CalendarEvent, evs []*ical.Event, isOwn func(string) bool) (rows, replies []*store.CalendarEvent, err error) {
	for _, b := range before {
		rows = append(rows, cloneEvent(b))
	}
	master := masterOf(rows)
	instance := func(at time.Time) *store.CalendarEvent {
		o := cloneEvent(master)
		o.ID, o.RRule, o.ExDates, o.RecurrenceID = 0, "", nil, at.UTC()
		o.Start, o.End = at.UTC(), at.UTC().Add(master.End.Sub(master.Start))
		return o
	}
	masterStatus := ""
	if master != nil {
		masterStatus = master.MyStatus()
	}
	updateAgents := func(target *store.CalendarEvent, ev *ical.Event) {
		if ev.Organizer != nil && strings.EqualFold(ev.Organizer.Email, target.Organizer) {
			target.OrganizerScheduleAgent = ev.Organizer.ScheduleAgent
		}
		if g := target.Guest(target.InvitedAs); g != nil {
			for _, a := range ev.Attendees {
				if strings.EqualFold(a.Email, g.Email) {
					g.ScheduleAgent = a.ScheduleAgent
					break
				}
			}
		}
	}
	agentKey := func(agent string) string {
		if agent == "" {
			return "SERVER"
		}
		return strings.ToUpper(agent)
	}
	for _, ev := range evs {
		var target *store.CalendarEvent
		if ev.RecurrenceID.IsZero() {
			target = master
		} else {
			target = overrideOf(rows, ev.RecurrenceID)
		}
		status := ""
		for _, g := range delivery.FromICal(ev).Guests {
			if isOwn(g.Email) {
				status = g.Status
				break
			}
		}
		added := false
		if target == nil {
			if master == nil || master.RRule == "" || ev.RecurrenceID.IsZero() {
				continue
			}
			if slices.ContainsFunc(master.ExDates, ev.RecurrenceID.Equal) || !occursAt(master, ev.RecurrenceID) {
				continue
			}
			target = instance(ev.RecurrenceID)
			updateAgents(target, ev)
			agentChanged := agentKey(target.OrganizerScheduleAgent) != agentKey(master.OrganizerScheduleAgent)
			if g, mg := target.Guest(target.InvitedAs), master.Guest(master.InvitedAs); g != nil && mg != nil {
				agentChanged = agentChanged || agentKey(g.ScheduleAgent) != agentKey(mg.ScheduleAgent)
			}
			if (status == "" || status == masterStatus) && !agentChanged {
				continue
			}
			added = true
		}
		if target.Status != store.EventCancelled {
			target.Busy = !ev.Transparent
		}
		updateAgents(target, ev)
		if g := target.Guest(target.InvitedAs); g != nil && status != "" && status != g.Status {
			g.Status = status
			replies = append(replies, target)
		}
		if added {
			rows = append(rows, target)
		}
		if target != master || master.RRule == "" {
			continue
		}
		for _, t := range ev.ExDates {
			if slices.ContainsFunc(master.ExDates, t.Equal) || len(master.ExDates) >= store.MaxEventExDates || !occursAt(master, t) {
				continue
			}
			gone := overrideOf(rows, t)
			if gone == nil {
				gone = instance(t)
			}
			rows = slices.DeleteFunc(rows, func(x *store.CalendarEvent) bool { return x == gone })
			replies = slices.DeleteFunc(replies, func(x *store.CalendarEvent) bool { return x == gone })
			master.ExDates = append(master.ExDates, t.UTC())
			if g := gone.Guest(gone.InvitedAs); g != nil && g.Status != store.PartDeclined {
				gone = cloneEvent(gone)
				gone.Guest(gone.InvitedAs).Status = store.PartDeclined
				replies = append(replies, gone)
			}
		}
	}
	return rows, replies, nil
}

func (d *davReq) deleteEvent(ctx context.Context, res *davRes) error {
	if !res.cal.CanEdit() {
		return davFail(http.StatusForbidden, "<D:need-privileges/>", "you cannot change the events of this calendar")
	}
	before, err := d.st.EventSeries(ctx, res.cal.ID, res.obj.UID)
	if err != nil {
		return err
	}
	if len(before) == 0 {
		return store.ErrNotFound
	}
	if res.cal.Role != store.RoleOwner && slices.ContainsFunc(before, ownerOnlyEvent) {
		return davFail(http.StatusForbidden, "<D:need-privileges/>", "only the owner of the calendar can change meetings and out-of-office events")
	}
	if err := d.st.DeleteDAVEvent(ctx, res.cal.ID, res.name, res.obj.Rev); err != nil {
		return err
	}
	if before[0].Invitation() {
		open := slices.DeleteFunc(slices.Clone(before), func(x *store.CalendarEvent) bool {
			return x.MyStatus() == store.PartDeclined
		})
		d.sendReplies(ctx, d.u, d.serverReplyRows(open), store.PartDeclined, "")
	} else if d.serverSchedules(nil) {
		d.notifyGuests(ctx, d.u, before, nil, time.Time{})
	}
	d.w.WriteHeader(http.StatusNoContent)
	return nil
}

// freeBusy answers a request for the free and busy times of others. They
// are not available to apps, so it says so for every address.
func (d *davReq) freeBusy() error {
	data, err := io.ReadAll(http.MaxBytesReader(d.w, d.r.Body, maxDAVEvent))
	if err != nil {
		return err
	}
	root, err := ical.Parse(data)
	if err != nil {
		return badCalendarData("this is not an iCalendar object")
	}
	d.w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	var b strings.Builder
	b.WriteString(xmlOpen("C:schedule-response"))
	for _, c := range root.Children {
		for i, p := range c.GetAll("ATTENDEE") {
			if i == store.MaxEventGuests {
				break
			}
			b.WriteString("<C:response><C:recipient>" + davHref(p.Value) +
				"</C:recipient><C:request-status>5.3;No scheduling support for user</C:request-status></C:response>")
		}
	}
	b.WriteString("</C:schedule-response>\n")
	_, _ = io.WriteString(d.w, b.String())
	return nil
}

// --- Filters ---

func (d *davReq) filterEvents(ctx context.Context, coll *davRes, list []*davRes, filter *xmlNode) ([]*davRes, error) {
	cf := filter.child(nsCal, "comp-filter")
	if cf == nil {
		return list, nil
	}
	if !strings.EqualFold(cf.attr("name"), "VCALENDAR") {
		return nil, nil
	}
	for _, f := range cf.children {
		if f.name.Space != nsCal || f.name.Local != "comp-filter" {
			continue
		}
		absent := f.child(nsCal, "is-not-defined") != nil
		if !strings.EqualFold(f.attr("name"), "VEVENT") {
			if absent {
				continue
			}
			return nil, nil // calendars hold only events
		}
		if absent {
			return nil, nil
		}
		var err error
		if list, err = d.filterVEvent(ctx, coll, list, f); err != nil {
			return nil, err
		}
	}
	return list, nil
}

func (d *davReq) filterVEvent(ctx context.Context, coll *davRes, list []*davRes, f *xmlNode) ([]*davRes, error) {
	unsupported := davFail(http.StatusForbidden, "<C:supported-filter/>", "this filter is not supported")
	if tr := f.child(nsCal, "time-range"); tr != nil {
		from, to := time.Unix(0, 0).UTC().AddDate(-100, 0, 0), time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC)
		for name, t := range map[string]*time.Time{"start": &from, "end": &to} {
			if v := tr.attr(name); v != "" {
				parsed, err := time.Parse("20060102T150405Z", v)
				if err != nil {
					return nil, davFail(http.StatusBadRequest, "<C:valid-filter/>", "invalid time range")
				}
				*t = parsed
			}
		}
		rows, err := d.st.CalendarEventRows(ctx, coll.cal.ID)
		if err != nil {
			return nil, err
		}
		overrides := map[string]map[int64]bool{}
		for _, r := range rows {
			if !r.RecurrenceID.IsZero() {
				if overrides[r.UID] == nil {
					overrides[r.UID] = map[int64]bool{}
				}
				overrides[r.UID][r.RecurrenceID.Unix()] = true
			}
		}
		in := map[string]bool{}
		for _, r := range rows {
			if in[r.UID] {
				continue
			}
			limit := 1
			if r.RecurrenceID.IsZero() && r.RRule != "" {
				limit += len(overrides[r.UID])
			}
			for _, t := range r.Instances(from, to, limit) {
				if r.RecurrenceID.IsZero() && r.RRule != "" && overrides[r.UID][t.Unix()] {
					continue
				}
				in[r.UID] = true
				break
			}
		}
		list = slices.DeleteFunc(list, func(r *davRes) bool { return !in[r.obj.UID] })
	}
	var props []*xmlNode
	for _, c := range f.children {
		if c.name.Space != nsCal {
			continue
		}
		switch c.name.Local {
		case "prop-filter":
			props = append(props, c)
		case "comp-filter":
			return nil, unsupported
		}
	}
	if len(props) == 0 {
		return list, nil
	}
	var out []*davRes
	for _, r := range list {
		if err := d.load(ctx, []*davRes{r}); err != nil {
			return nil, err
		}
		root, err := ical.Parse(r.data)
		r.data = nil
		if err != nil {
			continue
		}
		match := false
		for _, c := range root.Children {
			if c.Name != "VEVENT" || match {
				continue
			}
			match = true
			for _, p := range props {
				var values []string
				for _, v := range c.GetAll(strings.ToUpper(p.attr("name"))) {
					values = append(values, v.Text())
				}
				ok, err := propFilter(p, nsCal, values)
				if err != nil {
					return nil, err
				}
				match = match && ok
			}
		}
		if match {
			out = append(out, r)
		}
	}
	return out, nil
}
