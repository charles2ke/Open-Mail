package delivery

import (
	"context"
	"fmt"
	"html"
	"slices"
	"strings"
	"time"

	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/ical"
	"github.com/charles2ke/TitoMail/internal/store"
)

// iTIP methods (RFC 5546) of calendar messages.
const (
	MethodPublish = "PUBLISH"
	MethodRequest = "REQUEST"
	MethodReply   = "REPLY"
	MethodCancel  = "CANCEL"
)

// ToICal converts a stored event to an iCalendar event.
func ToICal(e *store.CalendarEvent) *ical.Event {
	ev := &ical.Event{
		UID: e.UID, Sequence: e.Sequence, Summary: e.Title, Description: e.Description, Location: e.Location,
		AllDay: e.AllDay, RRule: e.RRule, Status: strings.ToUpper(e.Status), Transparent: !e.Busy,
		OutOfOffice: e.Kind == store.KindOutOfOffice, Stamp: e.UpdatedAt,
		Start: e.Start, End: e.End, ExDates: slices.Clone(e.ExDates), RecurrenceID: e.RecurrenceID,
	}
	if !e.AllDay {
		loc := e.Zone()
		ev.Zone = loc.String()
		ev.Start, ev.End = e.Start.In(loc), e.End.In(loc)
		for i := range ev.ExDates {
			ev.ExDates[i] = ev.ExDates[i].In(loc)
		}
		if !e.RecurrenceID.IsZero() {
			ev.RecurrenceID = e.RecurrenceID.In(loc)
		}
	}
	if e.Organizer != "" {
		ev.Organizer = &ical.Attendee{Email: e.Organizer, Name: e.OrganizerName, ScheduleAgent: e.OrganizerScheduleAgent}
		for _, g := range e.Guests {
			role := "REQ-PARTICIPANT"
			if g.Optional {
				role = "OPT-PARTICIPANT"
			}
			ev.Attendees = append(ev.Attendees, ical.Attendee{Email: g.Email, Name: g.Name, PartStat: strings.ToUpper(g.Status),
				Role: role, ScheduleAgent: g.ScheduleAgent, RSVP: !strings.EqualFold(g.Email, e.Organizer)})
		}
	}
	return ev
}

// storeStatus converts an iCalendar participation status, "" if unknown.
func storeStatus(partStat string) string {
	switch strings.ToUpper(partStat) {
	case ical.Accepted:
		return store.PartAccepted
	case ical.Declined:
		return store.PartDeclined
	case ical.Tentative:
		return store.PartTentative
	case ical.NeedsAction, "":
		return store.PartNeedsAction
	}
	return ""
}

// FromICal converts an iCalendar event to an event that can be stored.
// Attendees with invalid addresses are left out.
func FromICal(ev *ical.Event) *store.CalendarEvent {
	e := &store.CalendarEvent{
		UID: ev.UID, Kind: store.KindEvent, Title: ev.Summary, Description: ev.Description, Location: ev.Location,
		Start: ev.Start, End: ev.End, AllDay: ev.AllDay, TimeZone: ev.Zone, RRule: ev.RRule,
		ExDates: slices.Clone(ev.ExDates), RecurrenceID: ev.RecurrenceID, Busy: !ev.Transparent,
		Sequence: ev.Sequence, Status: store.EventConfirmed,
	}
	switch ev.Status {
	case "TENTATIVE":
		e.Status = store.EventTentative
	case "CANCELLED":
		e.Status = store.EventCancelled
	}
	if ev.Organizer != nil {
		e.Organizer, e.OrganizerName = email.NormalizeAddress(ev.Organizer.Email), ev.Organizer.Name
		e.OrganizerScheduleAgent = ev.Organizer.ScheduleAgent
	}
	for _, a := range ev.Attendees {
		addr := email.NormalizeAddress(a.Email)
		if !email.ValidAddress(addr) {
			continue
		}
		status := storeStatus(a.PartStat)
		if status == "" {
			status = store.PartNeedsAction
		}
		e.Guests = append(e.Guests, store.EventGuest{Email: addr, Name: a.Name, Status: status,
			Optional: a.Role == "OPT-PARTICIPANT" || a.Role == "NON-PARTICIPANT", ScheduleAgent: a.ScheduleAgent})
	}
	return e
}

// CalendarPart returns the iCalendar object carried by a message, or nil.
func CalendarPart(raw []byte, p *email.Message) []byte {
	for _, ct := range []string{"text/calendar", "application/ics"} {
		for _, a := range p.Attachments {
			if !strings.EqualFold(a.ContentType, ct) || a.Size > ical.MaxSize {
				continue
			}
			if _, data, err := email.ExtractPart(raw, a.PartID); err == nil && len(data) > 0 {
				return data
			}
		}
	}
	return nil
}

// EventsOfFirstUID returns the events of the calendar with the UID of its
// first event that has a UID and a start: the iMIP message for one event.
func EventsOfFirstUID(cal *ical.Calendar) []*ical.Event {
	uid := ""
	var out []*ical.Event
	for _, ev := range cal.Events {
		if ev.UID == "" || (ev.Start.IsZero() && cal.Method != MethodCancel && cal.Method != MethodReply) {
			continue
		}
		if uid == "" {
			uid = ev.UID
		}
		if ev.UID == uid {
			out = append(out, ev)
		}
	}
	return out
}

// OwnAddresses returns a function that reports whether an address belongs
// to the user, with or without a +tag.
func (d *Deliverer) OwnAddresses(ctx context.Context, u *store.User) (func(string) bool, error) {
	own, err := d.st.SenderAddresses(ctx, u)
	if err != nil {
		return nil, err
	}
	return func(addr string) bool {
		addr = email.NormalizeAddress(addr)
		local, domain := email.LocalPart(addr), email.DomainOf(addr)
		if i := strings.IndexByte(local, '+'); i > 0 {
			addr = local[:i] + "@" + domain
		}
		for _, a := range own {
			if strings.EqualFold(a, addr) {
				return true
			}
		}
		return false
	}, nil
}

// imipMessage is a calendar message to one recipient.
type imipMessage struct {
	to      store.EventGuest
	method  string
	events  []*ical.Event
	subject string
	intro   string
	comment string
	auto    bool
}

// sendIMIP queues a calendar message from the user. Invitations and
// replies are not copied to the Sent folder.
func (d *Deliverer) sendIMIP(ctx context.Context, u *store.User, from email.Address, m imipMessage) error {
	now := d.now()
	for _, ev := range m.events {
		ev.Stamp = now
		// RFC 6638 requires servers to omit SCHEDULE-AGENT from scheduling
		// messages; it controls delivery on a scheduling object resource.
		if ev.Organizer != nil {
			ev.Organizer.ScheduleAgent = ""
		}
		for i := range ev.Attendees {
			ev.Attendees[i].ScheduleAgent = ""
		}
	}
	cal := &ical.Calendar{Method: m.method, Events: m.events}
	text, body := inviteBody(m.intro, m.events[0], m.method, m.comment)
	out := &email.Outgoing{
		From: from, To: []email.Address{{Name: m.to.Name, Address: m.to.Email}}, Subject: m.subject,
		Text: text, HTML: body, Calendar: cal.Encode(), CalendarMethod: m.method,
	}
	if m.auto {
		out.Headers = [][2]string{{"Auto-Submitted", "auto-replied"}}
	}
	raw, err := out.Build(false)
	if err != nil {
		return err
	}
	if err := d.scanOutgoing(ctx, u.Email, raw); err != nil {
		return err
	}
	_, err = d.st.Enqueue(ctx, &store.QueueEntry{UserID: u.ID, MailFrom: email.NormalizeAddress(from.Address),
		MessageID: out.MessageID, Subject: m.subject, Data: raw}, []string{m.to.Email}, now)
	return err
}

// senderFor returns the address the user sends calendar messages as:
// addr if they still may, their primary address otherwise.
func (d *Deliverer) senderFor(ctx context.Context, u *store.User, addr string) email.Address {
	if addr == "" || !d.st.CanSendAs(ctx, u, addr) {
		addr = u.Email
	}
	return email.Address{Name: u.DisplayName, Address: addr}
}

// guestsOf returns the guests of the rows other than the organizer, each
// once, in order.
func guestsOf(rows []*store.CalendarEvent) []store.EventGuest {
	seen := map[string]bool{}
	var out []store.EventGuest
	for _, r := range rows {
		for _, g := range r.Guests {
			if g.ScheduleAgent != "" && !strings.EqualFold(g.ScheduleAgent, "SERVER") {
				continue
			}
			if !seen[g.Email] && !strings.EqualFold(g.Email, r.Organizer) {
				seen[g.Email] = true
				out = append(out, g)
			}
		}
	}
	return out
}

func guestAddresses(rows []*store.CalendarEvent) map[string]bool {
	out := map[string]bool{}
	for _, r := range rows {
		for _, g := range r.Guests {
			if !strings.EqualFold(g.Email, r.Organizer) {
				out[g.Email] = true
			}
		}
	}
	return out
}

// rowsWith returns the rows the address is a guest of.
func rowsWith(rows []*store.CalendarEvent, addr string) []*store.CalendarEvent {
	var out []*store.CalendarEvent
	for _, r := range rows {
		if r.Guest(addr) != nil {
			out = append(out, r)
		}
	}
	return out
}

func invitationCopies(rows []*store.CalendarEvent, addr string) []*ical.Event {
	var out []*ical.Event
	var master *ical.Event
	for _, r := range rows {
		g := r.Guest(addr)
		if g == nil || (g.ScheduleAgent != "" && !strings.EqualFold(g.ScheduleAgent, "SERVER")) {
			continue
		}
		ev := ToICal(r)
		if r.RecurrenceID.IsZero() {
			master = ev
		}
		out = append(out, ev)
	}
	if master != nil && master.RRule != "" {
		for _, r := range rows {
			g := r.Guest(addr)
			if !r.RecurrenceID.IsZero() && g != nil && g.ScheduleAgent != "" &&
				!strings.EqualFold(g.ScheduleAgent, "SERVER") &&
				!slices.ContainsFunc(master.ExDates, r.RecurrenceID.Equal) {
				master.ExDates = append(master.ExDates, r.RecurrenceID.In(master.Start.Location()))
			}
		}
	}
	return out
}

func cancelledCopies(rows []*store.CalendarEvent, minSeq int) []*ical.Event {
	out := make([]*ical.Event, 0, len(rows))
	for _, r := range rows {
		ev := ToICal(r)
		ev.Status = "CANCELLED"
		ev.Sequence = max(r.Sequence+1, minSeq)
		out = append(out, ev)
	}
	return out
}

// NotifyGuests sends the guests of a meeting the user organizes the
// change of the meeting: invitations to new guests, updates to the
// others, and cancellations to removed guests. before and after are the
// stored rows of the event (see store.EventSeries) before and after the
// change; after is empty if the event was deleted. If cancelled is set,
// the change deleted the instance of the series that originally started
// then.
func (d *Deliverer) NotifyGuests(ctx context.Context, u *store.User, before, after []*store.CalendarEvent, cancelled time.Time) error {
	ref := before
	if len(after) > 0 {
		ref = after
	}
	if len(ref) == 0 || ref[0].Organizer == "" || ref[0].Invitation() {
		return nil
	}
	from := d.senderFor(ctx, u, ref[0].Organizer)
	orgName := u.DisplayName
	if orgName == "" {
		orgName = from.Address
	}
	var msgs []imipMessage
	switch {
	case !cancelled.IsZero():
		if len(after) == 0 || !after[0].RecurrenceID.IsZero() {
			return nil
		}
		master := after[0]
		instance := master
		for _, r := range before {
			if r.RecurrenceID.Equal(cancelled) {
				instance = r
				break
			}
		}
		ev := ToICal(instance)
		ev.RRule, ev.ExDates, ev.Status = "", nil, "CANCELLED"
		ev.RecurrenceID = cancelled.In(ev.Start.Location())
		ev.Sequence = max(ev.Sequence, master.Sequence)
		if instance == master {
			ev.Start, ev.End = ev.RecurrenceID, ev.RecurrenceID.Add(master.End.Sub(master.Start))
		}
		for _, g := range guestsOf([]*store.CalendarEvent{instance}) {
			msgs = append(msgs, imipMessage{to: g, method: MethodCancel, events: []*ical.Event{ev},
				subject: "Canceled event: " + subjectOf(ev), intro: "This event has been canceled."})
		}
	case len(after) == 0:
		for _, g := range guestsOf(before) {
			evs := cancelledCopies(rowsWith(before, g.Email), 0)
			msgs = append(msgs, imipMessage{to: g, method: MethodCancel, events: evs,
				subject: "Canceled event: " + subjectOf(evs[0]), intro: "This event has been canceled."})
		}
	default:
		invited, present := guestAddresses(before), guestAddresses(after)
		for _, g := range guestsOf(after) {
			evs := invitationCopies(after, g.Email)
			m := imipMessage{to: g, method: MethodRequest, events: evs,
				subject: "Invitation: " + subjectOf(evs[0]), intro: orgName + " has invited you to this event."}
			if invited[g.Email] {
				m.subject, m.intro = "Updated invitation: "+subjectOf(evs[0]), "This event has been changed."
			}
			msgs = append(msgs, m)
		}
		for _, g := range guestsOf(before) {
			if present[g.Email] {
				continue
			}
			evs := cancelledCopies(rowsWith(before, g.Email), after[0].Sequence)
			msgs = append(msgs, imipMessage{to: g, method: MethodCancel, events: evs,
				subject: "Canceled event: " + subjectOf(evs[0]), intro: orgName + " has removed you from this event."})
		}
	}
	for _, m := range msgs {
		if err := d.sendIMIP(ctx, u, from, m); err != nil {
			return err
		}
	}
	if len(msgs) > 0 {
		d.Kick()
	}
	return nil
}

var replyVerbs = map[string][2]string{
	store.PartAccepted:  {"Accepted", "has accepted this invitation."},
	store.PartDeclined:  {"Declined", "has declined this invitation."},
	store.PartTentative: {"Tentative", "has tentatively accepted this invitation."},
}

// SendReply tells the organizer of an invitation (the stored series or a
// changed instance) the user's reply. auto marks automatic replies.
func (d *Deliverer) SendReply(ctx context.Context, u *store.User, row *store.CalendarEvent, status, comment string, auto bool) error {
	verb, ok := replyVerbs[status]
	if !ok || !row.Invitation() || row.Organizer == "" {
		return nil
	}
	if agent := row.OrganizerScheduleAgent; agent != "" && !strings.EqualFold(agent, "SERVER") {
		return nil
	}
	from := d.senderFor(ctx, u, row.InvitedAs)
	ev := ToICal(row)
	ev.RRule, ev.ExDates, ev.Description, ev.Status = "", nil, "", ""
	ev.Attendees = []ical.Attendee{{Email: row.InvitedAs, Name: u.DisplayName, PartStat: strings.ToUpper(status)}}
	ev.Comment = strings.TrimSpace(comment)
	name := u.DisplayName
	if name == "" {
		name = row.InvitedAs
	}
	intro := name + " " + verb[1]
	if auto {
		intro = name + " is out of office and declined this invitation automatically."
	}
	err := d.sendIMIP(ctx, u, from, imipMessage{to: store.EventGuest{Email: row.Organizer, Name: row.OrganizerName},
		method: MethodReply, events: []*ical.Event{ev}, subject: verb[0] + ": " + subjectOf(ev), intro: intro,
		comment: ev.Comment, auto: auto})
	if err == nil {
		d.Kick()
	}
	return err
}

// DeclineDuringOutOfOffice declines the user's invitations to single
// events during the coming year's instances of an out-of-office event
// that declines existing invitations, with its message. It returns how
// many invitations it declined.
func (d *Deliverer) DeclineDuringOutOfOffice(ctx context.Context, u *store.User, oof *store.CalendarEvent) (int, error) {
	if oof.Kind != store.KindOutOfOffice || oof.OOFDecline != store.DeclineAll || oof.Status == store.EventCancelled {
		return 0, nil
	}
	now := d.now()
	done := map[int64]bool{}
	n := 0
	for _, t := range oof.Instances(now.Add(-48*time.Hour), now.AddDate(1, 0, 0), 100) {
		from, to := oof.Span(t)
		if !to.After(now) {
			continue
		}
		if from.Before(now) {
			from = now
		}
		invs, err := d.st.OpenInvitations(ctx, u.ID, from, to)
		if err != nil {
			return n, err
		}
		for _, inv := range invs {
			if done[inv.ID] {
				continue
			}
			done[inv.ID] = true
			if _, err := d.st.SetGuestStatus(ctx, inv.ID, inv.InvitedAs, store.PartDeclined); err != nil {
				return n, err
			}
			if err := d.SendReply(ctx, u, inv, store.PartDeclined, oof.OOFMessage, true); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

// processCalendar applies the invitation, reply or cancellation in a
// message delivered to the user, whose From address is authenticated. It
// reports whether the message may get an automatic reply: replies and
// cancellations do not, nor do invitations the user declined (perhaps
// automatically, with their out-of-office message).
func (d *Deliverer) processCalendar(ctx context.Context, u *store.User, p *email.Message, raw []byte) (bool, error) {
	data := CalendarPart(raw, p)
	if data == nil {
		return true, nil
	}
	cal, err := ical.ParseCalendar(data, u.Settings.Calendar.Location())
	if err != nil {
		return true, nil
	}
	from := email.NormalizeAddress(p.PrimaryFrom().Address)
	switch cal.Method {
	case MethodRequest:
		row, err := d.ApplyRequest(ctx, u, from, cal, false)
		return row == nil || row.MyStatus() != store.PartDeclined, err
	case MethodCancel:
		return false, d.applyCancel(ctx, u, from, cal)
	case MethodReply:
		return false, d.applyReply(ctx, u, from, cal)
	}
	return true, nil
}

// autoAdd reports whether a new invitation from the organizer is added to
// the user's calendar without them doing so.
func (d *Deliverer) autoAdd(ctx context.Context, u *store.User, organizer string) bool {
	switch u.Settings.Calendar.AutoAddInvites {
	case "none":
		return false
	case "known":
		return d.st.IsContact(ctx, u.ID, organizer) || d.st.IsLocalDomain(ctx, email.DomainOf(organizer))
	}
	return true
}

func ridKey(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// ApplyRequest stores an invitation (a REQUEST) received from the address
// from in the user's calendar: a new invitation or an update of one. New
// invitations are added as the user's settings allow, and invitations to
// single events during an out-of-office event that declines them are
// declined. With force, the user adds the invitation themselves: it is
// added even if somebody other than the organizer forwarded it, or it does
// not list the user. It returns the stored series (or first changed
// instance), or nil if it was not stored.
func (d *Deliverer) ApplyRequest(ctx context.Context, u *store.User, from string, cal *ical.Calendar, force bool) (*store.CalendarEvent, error) {
	evs := EventsOfFirstUID(cal)
	if len(evs) == 0 || evs[0].Organizer == nil {
		return nil, nil
	}
	uid, organizer := evs[0].UID, email.NormalizeAddress(evs[0].Organizer.Email)
	for _, ev := range evs {
		if ev.Organizer == nil || email.NormalizeAddress(ev.Organizer.Email) != organizer {
			return nil, nil
		}
	}
	isOwn, err := d.OwnAddresses(ctx, u)
	if err != nil {
		return nil, err
	}
	if (!force && organizer != email.NormalizeAddress(from)) || isOwn(organizer) || !email.ValidAddress(organizer) {
		return nil, nil
	}
	invitedAs := ""
	for _, ev := range evs {
		for _, a := range ev.Attendees {
			if invitedAs == "" && isOwn(a.Email) && email.ValidAddress(email.NormalizeAddress(a.Email)) {
				invitedAs = email.NormalizeAddress(a.Email)
			}
		}
	}

	calID, err := d.st.FindEventCalendar(ctx, u.ID, uid, true)
	if err != nil {
		return nil, err
	}
	var existing []*store.CalendarEvent
	if calID != 0 {
		if existing, err = d.st.EventSeries(ctx, calID, uid); err != nil {
			return nil, err
		}
		// Somebody else's event with the same UID is not theirs to change.
		if len(existing) > 0 && existing[0].Organizer != organizer {
			return nil, nil
		}
	}
	// Invitations forwarded to the user do not list them.
	forwarded := invitedAs == ""
	if forwarded {
		if !force {
			return nil, nil
		}
		invitedAs = u.Email
		if len(existing) > 0 && existing[0].InvitedAs != "" {
			invitedAs = existing[0].InvitedAs
		}
	}
	if calID == 0 {
		if !force && !d.autoAdd(ctx, u, organizer) {
			return nil, nil
		}
		if calID, err = d.st.DefaultCalendarID(ctx, u.ID); err != nil {
			return nil, err
		}
	}
	old := map[int64]*store.CalendarEvent{}
	for _, r := range existing {
		old[ridKey(r.RecurrenceID)] = r
	}

	var master *store.CalendarEvent
	var rows, skipped []*store.CalendarEvent
	for _, ev := range evs {
		row := FromICal(ev)
		row.InvitedAs = invitedAs
		row.OrganizerScheduleAgent = ""
		for i := range row.Guests {
			row.Guests[i].ScheduleAgent = ""
		}
		policy := old[ridKey(row.RecurrenceID)]
		if policy == nil && !row.RecurrenceID.IsZero() {
			policy = old[0]
		}
		if policy != nil {
			row.OrganizerScheduleAgent = policy.OrganizerScheduleAgent
			for i := range row.Guests {
				if g := policy.Guest(row.Guests[i].Email); g != nil {
					row.Guests[i].ScheduleAgent = g.ScheduleAgent
				}
			}
		}
		if row.Guest(invitedAs) == nil {
			if !forwarded {
				skipped = append(skipped, row)
				continue
			}
			row.Guests = append(row.Guests, store.EventGuest{Email: invitedAs, Name: u.DisplayName, Status: store.PartNeedsAction})
		}
		if len(row.Guests) > store.MaxEventGuests {
			me := *row.Guest(invitedAs)
			row.Guests = slices.DeleteFunc(row.Guests, func(g store.EventGuest) bool { return g.Email == invitedAs })
			row.Guests = append(row.Guests[:store.MaxEventGuests-1], me)
		}
		if prev := old[ridKey(row.RecurrenceID)]; prev != nil {
			if row.Sequence < prev.Sequence {
				// An outdated copy: keep the stored one.
				if row.RecurrenceID.IsZero() {
					return prev, nil
				}
				rows = append(rows, prev)
				continue
			}
			if me := row.Guest(invitedAs); me.Status == store.PartNeedsAction && prev.TimingEqual(row) {
				me.Status = prev.MyStatus()
			}
		}
		if row.RecurrenceID.IsZero() {
			if master != nil {
				continue
			}
			master = row
			rows = append([]*store.CalendarEvent{row}, rows...)
		} else {
			rows = append(rows, row)
		}
	}
	// Changed instances the user is not invited to do not take place for
	// them.
	if master != nil && master.RRule != "" {
		for _, r := range skipped {
			if !r.RecurrenceID.IsZero() {
				master.ExDates = append(master.ExDates, r.RecurrenceID)
			}
		}
	}
	if len(rows) == 0 {
		return nil, nil
	}

	var declineFor *store.CalendarEvent
	if !force && master != nil && master.RRule == "" && len(rows) == 1 && master.Status != store.EventCancelled &&
		master.MyStatus() == store.PartNeedsAction {
		if declineFor, err = d.st.DecliningOutOfOffice(ctx, u.ID, master.Start, master.End); err != nil {
			return nil, err
		}
		if declineFor != nil {
			master.Guest(invitedAs).Status = store.PartDeclined
		}
	}
	if _, err := d.st.PutEvents(ctx, calID, rows, master != nil); err != nil {
		return nil, err
	}
	if declineFor != nil {
		if err := d.SendReply(ctx, u, master, store.PartDeclined, declineFor.OOFMessage, true); err != nil {
			d.log.Warn("declining invitation failed", "user", u.Email, "err", err)
		}
	}
	return rows[0], nil
}

// applyCancel applies a cancellation by the organizer of an invitation.
func (d *Deliverer) applyCancel(ctx context.Context, u *store.User, from string, cal *ical.Calendar) error {
	evs := EventsOfFirstUID(cal)
	if len(evs) == 0 || evs[0].Organizer == nil || email.NormalizeAddress(evs[0].Organizer.Email) != from {
		return nil
	}
	calID, err := d.st.FindEventCalendar(ctx, u.ID, evs[0].UID, true)
	if err != nil || calID == 0 {
		return err
	}
	rows, err := d.st.EventSeries(ctx, calID, evs[0].UID)
	if err != nil || len(rows) == 0 || !rows[0].Invitation() || rows[0].Organizer != from {
		return err
	}
	var master *store.CalendarEvent
	if rows[0].RecurrenceID.IsZero() {
		master = rows[0]
	}
	for _, ev := range evs {
		if !ev.RecurrenceID.IsZero() {
			continue
		}
		if master != nil && ev.Sequence < master.Sequence {
			return nil
		}
		for _, r := range rows {
			r.Status, r.Sequence = store.EventCancelled, max(r.Sequence, ev.Sequence)
		}
		_, err := d.st.PutEvents(ctx, calID, rows, false)
		return err
	}
	changed := false
	for _, ev := range evs {
		rid := ev.RecurrenceID.Unix()
		if master != nil && master.RRule != "" {
			if ev.Sequence < master.Sequence {
				continue
			}
			master.ExDates = append(master.ExDates, ev.RecurrenceID)
			master.Sequence = ev.Sequence
			rows = slices.DeleteFunc(rows, func(r *store.CalendarEvent) bool { return ridKey(r.RecurrenceID) == rid })
			changed = true
			continue
		}
		for _, r := range rows {
			if ridKey(r.RecurrenceID) == rid && ev.Sequence >= r.Sequence {
				r.Status, r.Sequence, changed = store.EventCancelled, ev.Sequence, true
			}
		}
	}
	if !changed {
		return nil
	}
	_, err = d.st.PutEvents(ctx, calID, rows, master != nil)
	return err
}

// applyReply records the reply of a guest of a meeting the user organizes.
// Only the guest who sent the message can reply.
func (d *Deliverer) applyReply(ctx context.Context, u *store.User, from string, cal *ical.Calendar) error {
	evs := EventsOfFirstUID(cal)
	if len(evs) == 0 {
		return nil
	}
	calID, err := d.st.FindEventCalendar(ctx, u.ID, evs[0].UID, false)
	if err != nil || calID == 0 {
		return err
	}
	rows, err := d.st.EventSeries(ctx, calID, evs[0].UID)
	if err != nil || len(rows) == 0 || rows[0].Invitation() || rows[0].Organizer == "" {
		return err
	}
	for _, ev := range evs {
		status := ""
		for _, a := range ev.Attendees {
			if email.NormalizeAddress(a.Email) == from {
				status = storeStatus(a.PartStat)
			}
		}
		if status == "" {
			continue
		}
		for _, r := range rows {
			// A reply to the series applies to its changed instances too.
			if (ev.RecurrenceID.IsZero() || ridKey(r.RecurrenceID) == ev.RecurrenceID.Unix()) && ev.Sequence >= r.Sequence {
				if _, err := d.st.SetGuestStatus(ctx, r.ID, from, status); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// Formatting of calendar messages.

func clock(t time.Time) string {
	if t.Minute() == 0 {
		return t.Format("3pm")
	}
	return t.Format("3:04pm")
}

// FormatWhen describes when an iCalendar event (or instance) takes place,
// in its time zone.
func FormatWhen(ev *ical.Event) string {
	start, end := ev.Start, ev.End
	const day = "Mon Jan 2, 2006"
	if ev.AllDay {
		last := end.AddDate(0, 0, -1)
		switch {
		case !last.After(start):
			return start.Format(day)
		case last.Year() == start.Year():
			return start.Format("Mon Jan 2") + " – " + last.Format(day)
		}
		return start.Format(day) + " – " + last.Format(day)
	}
	zone := ev.Zone
	if zone == "" {
		zone = "UTC"
	}
	switch {
	case !end.After(start):
		return fmt.Sprintf("%s %s (%s)", start.Format(day), clock(start), zone)
	case start.Format("20060102") == end.Format("20060102"):
		return fmt.Sprintf("%s %s – %s (%s)", start.Format(day), clock(start), clock(end), zone)
	}
	return fmt.Sprintf("%s %s – %s %s (%s)", start.Format(day), clock(start), end.Format(day), clock(end), zone)
}

func subjectOf(ev *ical.Event) string {
	title := ev.Summary
	if title == "" {
		title = "(No title)"
	}
	return title + " @ " + FormatWhen(ev)
}

var ordinals = map[int]string{1: "first", 2: "second", 3: "third", 4: "fourth", 5: "fifth", -1: "last"}

// DescribeRule describes a repeat rule of an event starting at start in
// words, such as "Weekly on Monday, 10 times".
func DescribeRule(rrule string, start time.Time) string {
	r, err := ical.ParseRRule(rrule)
	if err != nil {
		return "Repeats"
	}
	units := map[string]string{"DAILY": "day", "WEEKLY": "week", "MONTHLY": "month", "YEARLY": "year"}
	s := map[string]string{"DAILY": "Daily", "WEEKLY": "Weekly", "MONTHLY": "Monthly", "YEARLY": "Annually"}[r.Freq]
	if r.Interval > 1 {
		s = fmt.Sprintf("Every %d %ss", r.Interval, units[r.Freq])
	}
	switch r.Freq {
	case "WEEKLY":
		var days []string
		for _, wd := range r.ByDay {
			days = append(days, wd.Day.String())
		}
		if len(days) == 0 {
			days = []string{start.Weekday().String()}
		}
		if slices.Equal(days, []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday"}) {
			s += " on weekdays"
		} else {
			s += " on " + strings.Join(days, ", ")
		}
	case "MONTHLY":
		switch {
		case len(r.ByDay) == 1 && ordinals[r.ByDay[0].N] != "":
			s += " on the " + ordinals[r.ByDay[0].N] + " " + r.ByDay[0].Day.String()
		case len(r.ByMonthDay) == 1 && r.ByMonthDay[0] == -1:
			s += " on the last day"
		case len(r.ByMonthDay) == 1 && r.ByMonthDay[0] > 0:
			s += fmt.Sprintf(" on day %d", r.ByMonthDay[0])
		case len(r.ByDay) == 0 && len(r.ByMonthDay) == 0:
			s += fmt.Sprintf(" on day %d", start.Day())
		}
	case "YEARLY":
		if len(r.ByDay) == 0 && len(r.ByMonthDay) == 0 && len(r.ByMonth) <= 1 {
			s += " on " + start.Format("January 2")
		}
	}
	switch {
	case r.Count == 1:
		s += ", once"
	case r.Count > 1:
		s += fmt.Sprintf(", %d times", r.Count)
	case !r.Until.IsZero():
		until := r.Until
		if !r.UntilDate && !r.UntilFloating {
			until = until.In(start.Location())
		}
		s += ", until " + until.Format("Jan 2, 2006")
	}
	return s
}

func person(name, addr string) string {
	if name = strings.TrimSpace(name); name == "" || strings.EqualFold(name, addr) {
		return addr
	}
	return name + " <" + addr + ">"
}

// inviteBody returns the text and HTML bodies of a calendar message.
func inviteBody(intro string, ev *ical.Event, method, comment string) (string, string) {
	type field struct{ label, value string }
	fields := []field{{"When", FormatWhen(ev)}}
	if ev.RRule != "" {
		fields = append(fields, field{"Repeats", DescribeRule(ev.RRule, ev.Start)})
	}
	if ev.Location != "" {
		fields = append(fields, field{"Where", ev.Location})
	}
	if o := ev.Organizer; o != nil {
		fields = append(fields, field{"Organizer", person(o.Name, o.Email)})
	}
	if method == MethodRequest && len(ev.Attendees) > 0 {
		var names []string
		for i, a := range ev.Attendees {
			if i == 20 {
				names = append(names, fmt.Sprintf("and %d more", len(ev.Attendees)-20))
				break
			}
			names = append(names, person(a.Name, a.Email))
		}
		fields = append(fields, field{"Guests", strings.Join(names, ", ")})
	}
	title := ev.Summary
	if title == "" {
		title = "(No title)"
	}

	var t strings.Builder
	t.WriteString(intro + "\n\n" + title + "\n")
	for _, f := range fields {
		t.WriteString(f.label + ": " + f.value + "\n")
	}
	if comment != "" {
		t.WriteString("\nNote: " + comment + "\n")
	}
	if method == MethodRequest && ev.Description != "" {
		t.WriteString("\n" + ev.Description + "\n")
	}

	var h strings.Builder
	h.WriteString(`<p>` + html.EscapeString(intro) + `</p>`)
	h.WriteString(`<div style="border:1px solid #dadce0;border-radius:8px;padding:16px;max-width:560px">`)
	h.WriteString(`<div style="font-size:18px;font-weight:600;margin-bottom:12px">` + html.EscapeString(title) + `</div>`)
	h.WriteString(`<table style="border-collapse:collapse;font-size:14px">`)
	for _, f := range fields {
		h.WriteString(`<tr><td style="color:#5f6368;padding:2px 16px 2px 0;vertical-align:top">` + html.EscapeString(f.label) +
			`</td><td style="padding:2px 0">` + html.EscapeString(f.value) + `</td></tr>`)
	}
	h.WriteString(`</table>`)
	if comment != "" {
		h.WriteString(`<p style="white-space:pre-wrap"><b>Note:</b> ` + html.EscapeString(comment) + `</p>`)
	}
	if method == MethodRequest && ev.Description != "" {
		h.WriteString(`<p style="white-space:pre-wrap">` + html.EscapeString(ev.Description) + `</p>`)
	}
	h.WriteString(`</div>`)
	return t.String(), h.String()
}
