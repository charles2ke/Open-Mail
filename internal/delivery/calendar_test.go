package delivery

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/ical"
	"github.com/charles2ke/TitoMail/internal/store"
)

// meeting stores a meeting the organizer invites the guests to and
// returns its rows.
func meeting(t *testing.T, st *store.Store, org *store.User, title string, start time.Time, guests ...string) []*store.CalendarEvent {
	t.Helper()
	ctx := context.Background()
	calID, err := st.DefaultCalendarID(ctx, org.ID)
	if err != nil {
		t.Fatal(err)
	}
	e := &store.CalendarEvent{CalendarID: calID, Title: title, Start: start, End: start.Add(30 * time.Minute),
		TimeZone: "America/New_York", Busy: true, Organizer: org.Email, OrganizerName: org.DisplayName}
	for _, g := range guests {
		e.Guests = append(e.Guests, store.EventGuest{Email: g})
	}
	if err := st.CreateCalendarEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	return series(t, st, calID, e.UID)
}

func series(t *testing.T, st *store.Store, calID int64, uid string) []*store.CalendarEvent {
	t.Helper()
	rows, err := st.EventSeries(context.Background(), calID, uid)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// invitation returns the user's copy of an event they are invited to, or
// nil.
func invitation(t *testing.T, st *store.Store, u *store.User, uid string) []*store.CalendarEvent {
	t.Helper()
	calID, err := st.FindEventCalendar(context.Background(), u.ID, uid, true)
	if err != nil {
		t.Fatal(err)
	}
	if calID == 0 {
		return nil
	}
	return series(t, st, calID, uid)
}

func inboxOf(t *testing.T, st *store.Store, u *store.User) []*store.Message {
	t.Helper()
	ctx := context.Background()
	inbox, err := st.MailboxBySpecial(ctx, u.ID, store.SpecialInbox)
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := st.AllMessagesInMailbox(ctx, inbox.ID)
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

func queued(t *testing.T, st *store.Store, u *store.User) []*store.QueueEntry {
	t.Helper()
	q, err := st.ListQueue(context.Background(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]*store.QueueEntry, 0, len(q))
	for _, e := range q {
		full, err := st.GetQueueEntry(context.Background(), e.ID)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, full)
	}
	return out
}

func subjects[T any](items []T, subject func(T) string) []string {
	var out []string
	for _, it := range items {
		out = append(out, subject(it))
	}
	slices.Sort(out)
	return out
}

func queueSubject(e *store.QueueEntry) string { return e.Subject }

func messageSubject(m *store.Message) string { return m.Subject }

func setCalendarSettings(t *testing.T, st *store.Store, u *store.User, change func(*store.CalendarSettings)) *store.User {
	t.Helper()
	ctx := context.Background()
	settings := u.Settings
	change(&settings.Calendar)
	if _, err := st.UpdateSettings(ctx, u.ID, settings); err != nil {
		t.Fatal(err)
	}
	u, err := st.GetUser(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestMeetingInvitationRoundTrip(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	d := New(st, Options{Hostname: "mail.example.test"})
	alice := newUser(t, st, "alice@example.test")
	bob := newUser(t, st, "bob@example.test")
	carol := newUser(t, st, "carol@example.test")

	start := time.Date(2030, 3, 11, 14, 0, 0, 0, time.UTC) // 10am in New York
	rows := meeting(t, st, alice, "Planning", start, "bob@example.test", "carol@example.test")
	uid, calID := rows[0].UID, rows[0].CalendarID
	if err := d.NotifyGuests(ctx, alice, nil, rows, time.Time{}); err != nil {
		t.Fatal(err)
	}
	q := queued(t, st, alice)
	const when = " @ Mon Mar 11, 2030 10am – 10:30am (America/New_York)"
	if got := subjects(q, queueSubject); !slices.Equal(got, []string{"Invitation: Planning" + when, "Invitation: Planning" + when}) {
		t.Fatalf("queued invitations: %q", got)
	}
	if !bytes.Contains(q[0].Data, []byte("method=REQUEST")) || !bytes.Contains(q[0].Data, []byte("METHOD:REQUEST")) ||
		q[0].MailFrom != "alice@example.test" || email.Parse(q[0].Data).PrimaryFrom().Address != "alice@example.test" {
		t.Errorf("invitation message from %q:\n%s", q[0].MailFrom, q[0].Data)
	}
	d.ProcessQueue(ctx)

	inv := invitation(t, st, bob, uid)
	if len(inv) != 1 || inv[0].Organizer != "alice@example.test" || inv[0].InvitedAs != "bob@example.test" ||
		!inv[0].Start.Equal(start) || inv[0].TimeZone != "America/New_York" || inv[0].MyStatus() != store.PartNeedsAction {
		t.Fatalf("bob's invitation: %+v", inv)
	}
	if msgs := inboxOf(t, st, bob); len(msgs) != 1 || msgs[0].Subject != "Invitation: Planning"+when {
		t.Errorf("bob's inbox: %+v", msgs)
	}

	// Bob accepts; Alice's copy shows his answer.
	if _, err := st.SetGuestStatus(ctx, inv[0].ID, "bob@example.test", store.PartAccepted); err != nil {
		t.Fatal(err)
	}
	inv = invitation(t, st, bob, uid)
	if err := d.SendReply(ctx, bob, inv[0], store.PartAccepted, "See you there", false); err != nil {
		t.Fatal(err)
	}
	d.ProcessQueue(ctx)
	rows = series(t, st, calID, uid)
	if g := rows[0].Guest("bob@example.test"); g == nil || g.Status != store.PartAccepted {
		t.Errorf("bob's status in alice's copy: %+v", g)
	}
	if msgs := inboxOf(t, st, alice); len(msgs) != 1 || msgs[0].Subject != "Accepted: Planning"+when {
		t.Errorf("alice's inbox: %+v", msgs)
	}

	// Carol answered without telling Alice. Renaming the meeting keeps the
	// answers of both.
	cinv := invitation(t, st, carol, uid)
	if _, err := st.SetGuestStatus(ctx, cinv[0].ID, "carol@example.test", store.PartTentative); err != nil {
		t.Fatal(err)
	}
	before := rows
	upd := *rows[0]
	upd.Title, upd.Guests = "Planning (room 4)", slices.Clone(rows[0].Guests)
	if err := st.UpdateCalendarEvent(ctx, &upd); err != nil {
		t.Fatal(err)
	}
	after := series(t, st, calID, uid)
	if err := d.NotifyGuests(ctx, alice, before, after, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if got := subjects(queued(t, st, alice), queueSubject); len(got) != 2 || got[0] != "Updated invitation: Planning (room 4)"+when {
		t.Errorf("updates: %q", got)
	}
	d.ProcessQueue(ctx)
	if c := invitation(t, st, carol, uid); c[0].Title != "Planning (room 4)" || c[0].MyStatus() != store.PartTentative {
		t.Errorf("carol's copy after rename: %q %s", c[0].Title, c[0].MyStatus())
	}
	if b := invitation(t, st, bob, uid); b[0].MyStatus() != store.PartAccepted {
		t.Errorf("bob's status after rename: %s", b[0].MyStatus())
	}

	// Moving the meeting asks again; Carol, removed, gets a cancellation.
	before = after
	upd = *after[0]
	upd.Start, upd.End, upd.Sequence = start.Add(time.Hour), start.Add(90*time.Minute), upd.Sequence+1
	upd.Guests = []store.EventGuest{{Email: "bob@example.test", Name: "bob"}}
	if err := st.UpdateCalendarEvent(ctx, &upd); err != nil {
		t.Fatal(err)
	}
	after = series(t, st, calID, uid)
	if err := d.NotifyGuests(ctx, alice, before, after, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if got := subjects(queued(t, st, alice), queueSubject); len(got) != 2 || !strings.HasPrefix(got[0], "Canceled event: ") ||
		!strings.HasPrefix(got[1], "Updated invitation: ") {
		t.Errorf("messages after moving: %q", got)
	}
	d.ProcessQueue(ctx)
	if b := invitation(t, st, bob, uid); !b[0].Start.Equal(start.Add(time.Hour)) || b[0].MyStatus() != store.PartNeedsAction || b[0].Sequence != 1 {
		t.Errorf("bob's copy after moving: %s %s seq %d", b[0].Start, b[0].MyStatus(), b[0].Sequence)
	}
	if c := invitation(t, st, carol, uid); c[0].Status != store.EventCancelled {
		t.Errorf("carol's copy after removal: %s", c[0].Status)
	}

	// Deleting the meeting cancels it.
	if err := st.DeleteCalendarEvent(ctx, after[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := d.NotifyGuests(ctx, alice, after, nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	d.ProcessQueue(ctx)
	if b := invitation(t, st, bob, uid); b[0].Status != store.EventCancelled || b[0].Sequence != 2 {
		t.Errorf("bob's copy after deletion: %s seq %d", b[0].Status, b[0].Sequence)
	}
}

func icalEvent(uid, organizer string, seq int, start time.Time, attendees ...string) *ical.Event {
	ev := &ical.Event{UID: uid, Sequence: seq, Summary: "Sync", Start: start, End: start.Add(time.Hour), Zone: "UTC",
		Status: "CONFIRMED", Organizer: &ical.Attendee{Email: organizer}}
	for _, a := range attendees {
		ev.Attendees = append(ev.Attendees, ical.Attendee{Email: a, PartStat: ical.NeedsAction, RSVP: true})
	}
	return ev
}

// imip builds a calendar message.
func imip(t *testing.T, from, to, method string, evs ...*ical.Event) []byte {
	t.Helper()
	out := &email.Outgoing{From: email.Address{Address: from}, To: []email.Address{{Address: to}}, Subject: method,
		Text: "calendar", Calendar: (&ical.Calendar{Method: method, Events: evs}).Encode(), CalendarMethod: method}
	raw, err := out.Build(false)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestCalendarMessageTrust(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	d := New(st, Options{Hostname: "mail.example.test"})
	bob := newUser(t, st, "bob@example.test")
	deliver := func(raw []byte, fromVerified, spam bool) {
		t.Helper()
		if _, err := d.DeliverLocal(ctx, bob, &Inbound{Raw: raw, MailFrom: "bounce@other.test", SenderVerified: true,
			FromVerified: fromVerified, Spam: spam}); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Date(2030, 5, 6, 15, 0, 0, 0, time.UTC)
	request := func(from, uid, organizer string, seq int) []byte {
		return imip(t, from, "bob@example.test", MethodRequest, icalEvent(uid, organizer, seq, start, "bob@example.test"))
	}

	deliver(request("dave@other.test", "u1", "dave@other.test", 0), true, false)
	if inv := invitation(t, st, bob, "u1"); len(inv) != 1 || inv[0].Title != "Sync" {
		t.Fatalf("genuine invitation: %+v", inv)
	}
	deliver(request("mallory@evil.test", "u2", "dave@other.test", 0), true, false) // not from the organizer
	deliver(request("dave@other.test", "u3", "dave@other.test", 0), false, false)  // From not authenticated
	deliver(request("dave@other.test", "u4", "dave@other.test", 0), true, true)    // spam
	deliver(request("bob+x@example.test", "u5", "bob+x@example.test", 0), true, false)
	for _, uid := range []string{"u2", "u3", "u4", "u5"} {
		if inv := invitation(t, st, bob, uid); inv != nil {
			t.Errorf("invitation %s stored: %+v", uid, inv[0])
		}
	}

	// Mallory cannot take over Dave's event by reusing its UID, nor cancel
	// it.
	hijack := icalEvent("u1", "mallory@evil.test", 5, start.Add(time.Hour), "bob@example.test")
	hijack.Summary = "Hijacked"
	deliver(imip(t, "mallory@evil.test", "bob@example.test", MethodRequest, hijack), true, false)
	deliver(imip(t, "mallory@evil.test", "bob@example.test", MethodCancel, icalEvent("u1", "mallory@evil.test", 5, start)), true, false)
	deliver(imip(t, "mallory@evil.test", "bob@example.test", MethodCancel, icalEvent("u1", "dave@other.test", 5, start)), true, false)
	// Updates apply in order.
	moved := icalEvent("u1", "dave@other.test", 2, start.Add(time.Hour), "bob@example.test")
	deliver(imip(t, "dave@other.test", "bob@example.test", MethodRequest, moved), true, false)
	stale := icalEvent("u1", "dave@other.test", 1, start, "bob@example.test")
	stale.Summary = "Stale"
	deliver(imip(t, "dave@other.test", "bob@example.test", MethodRequest, stale), true, false)
	inv := invitation(t, st, bob, "u1")
	if len(inv) != 1 || inv[0].Title != "Sync" || inv[0].Status != store.EventConfirmed || !inv[0].Start.Equal(start.Add(time.Hour)) || inv[0].Sequence != 2 {
		t.Fatalf("invitation after hijack attempts and updates: %+v", inv[0])
	}
	deliver(imip(t, "dave@other.test", "bob@example.test", MethodCancel, icalEvent("u1", "dave@other.test", 3, start)), true, false)
	if inv := invitation(t, st, bob, "u1"); inv[0].Status != store.EventCancelled || inv[0].Sequence != 3 {
		t.Errorf("cancelled invitation: %s seq %d", inv[0].Status, inv[0].Sequence)
	}

	// Only a guest can reply for themselves.
	rows := meeting(t, st, bob, "Review", start, "carol@other.test")
	reply := func(from, partStat string) []byte {
		ev := icalEvent(rows[0].UID, "bob@example.test", 0, start)
		ev.Attendees = []ical.Attendee{{Email: "carol@other.test", PartStat: partStat}}
		return imip(t, from, "bob@example.test", MethodReply, ev)
	}
	deliver(reply("mallory@evil.test", ical.Declined), true, false)
	deliver(reply("carol@other.test", ical.Declined), false, false)
	if g := series(t, st, rows[0].CalendarID, rows[0].UID)[0].Guest("carol@other.test"); g.Status != store.PartNeedsAction {
		t.Errorf("forged reply applied: %s", g.Status)
	}
	deliver(reply("carol@other.test", ical.Accepted), true, false)
	if g := series(t, st, rows[0].CalendarID, rows[0].UID)[0].Guest("carol@other.test"); g.Status != store.PartAccepted {
		t.Errorf("carol's reply not applied: %s", g.Status)
	}
}

func TestGeneratedIMIPRequiresSuccessfulVirusScan(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	alice := newUser(t, st, "alice@example.test")
	scanner := &recordingVirusScanner{err: errors.New("scanner unavailable")}
	d := New(st, Options{VirusScanner: scanner})
	start := time.Date(2030, 3, 11, 14, 0, 0, 0, time.UTC)
	rows := meeting(t, st, alice, "Planning", start, "bob@example.test")

	err := d.NotifyGuests(ctx, alice, nil, rows, time.Time{})
	if !errors.Is(err, ErrVirusScan) {
		t.Fatalf("NotifyGuests() error = %v, want ErrVirusScan", err)
	}
	if len(scanner.scans) != 1 || !bytes.Contains(scanner.scans[0], []byte("METHOD:REQUEST")) {
		t.Fatalf("generated invitation was not scanned: %q", scanner.scans)
	}
	if q, err := st.ListQueue(ctx, alice.ID); err != nil || len(q) != 0 {
		t.Fatalf("unscanned invitation queued entries %v, error %v", q, err)
	}
}

func TestGeneratedIMIPStripsScheduleAgent(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	alice := newUser(t, st, "alice@example.test")
	d := New(st, Options{})
	at := time.Date(2030, 3, 11, 14, 0, 0, 0, time.UTC)
	ev := &ical.Event{UID: "agent-test", Summary: "Planning", Start: at, End: at.Add(time.Hour),
		Organizer: &ical.Attendee{Email: alice.Email, ScheduleAgent: "CLIENT"},
		Attendees: []ical.Attendee{{Email: "bob@example.test", PartStat: ical.NeedsAction, ScheduleAgent: "NONE"}}}
	if err := d.sendIMIP(ctx, alice, email.Address{Address: alice.Email}, imipMessage{
		to: store.EventGuest{Email: "bob@example.test"}, method: MethodRequest, events: []*ical.Event{ev},
		subject: "Invitation: Planning", intro: "You are invited.",
	}); err != nil {
		t.Fatal(err)
	}
	q := queued(t, st, alice)
	if len(q) != 1 || bytes.Contains(q[0].Data, []byte("SCHEDULE-AGENT")) {
		t.Fatalf("outgoing iMIP retained SCHEDULE-AGENT: %+v", q)
	}
}

func TestNotifyGuestsUsesAttendeeScheduleAgent(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	alice := newUser(t, st, "alice@example.test")
	d := New(st, Options{})
	at := time.Date(2030, 3, 11, 14, 0, 0, 0, time.UTC)
	rows := meeting(t, st, alice, "Planning", at, "bob@example.test")
	rows[0].Guests[0].ScheduleAgent = "CLIENT"
	if err := st.UpdateCalendarEvent(ctx, rows[0]); err != nil {
		t.Fatal(err)
	}
	rows = series(t, st, rows[0].CalendarID, rows[0].UID)
	if err := d.NotifyGuests(ctx, alice, nil, rows, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if q, err := st.ListQueue(ctx, alice.ID); err != nil || len(q) != 0 {
		t.Fatalf("server sent invitation to client-scheduled attendee: %+v, %v", q, err)
	}
}

func TestInvitationCopiesExcludeClientManagedOverrides(t *testing.T) {
	start := time.Date(2030, 3, 11, 14, 0, 0, 0, time.UTC)
	clientRID, noneRID, serverRID := start.AddDate(0, 0, 7), start.AddDate(0, 0, 14), start.AddDate(0, 0, 21)
	master := &store.CalendarEvent{Start: start, End: start.Add(time.Hour), RRule: "FREQ=WEEKLY",
		ExDates: []time.Time{clientRID}, Guests: []store.EventGuest{{Email: "bob@example.test"}}}
	override := func(rid time.Time, agent string) *store.CalendarEvent {
		return &store.CalendarEvent{Start: rid, End: rid.Add(time.Hour), RecurrenceID: rid,
			Guests: []store.EventGuest{{Email: "bob@example.test", ScheduleAgent: agent}}}
	}
	rows := []*store.CalendarEvent{master, override(clientRID, "CLIENT"), override(noneRID, "NONE"), override(serverRID, "server")}
	evs := invitationCopies(rows, "bob@example.test")
	if len(evs) != 2 || !evs[1].RecurrenceID.Equal(serverRID) {
		t.Fatalf("server-managed events: %+v", evs)
	}
	if len(evs[0].ExDates) != 2 || !slices.ContainsFunc(evs[0].ExDates, clientRID.Equal) ||
		!slices.ContainsFunc(evs[0].ExDates, noneRID.Equal) || len(master.ExDates) != 1 {
		t.Fatalf("recipient exclusions: %v; stored exclusions: %v", evs[0].ExDates, master.ExDates)
	}
	master.Guests[0].ScheduleAgent = "CLIENT"
	evs = invitationCopies(rows, "bob@example.test")
	if len(evs) != 1 || !evs[0].RecurrenceID.Equal(serverRID) {
		t.Fatalf("client-managed master: %+v", evs)
	}
}

func TestNotifyGuestsCancelInstanceUsesOverrideAgents(t *testing.T) {
	for _, tc := range []struct {
		name        string
		override    bool
		recipients  []string
		wantSummary string
	}{
		{"master", false, []string{"carol@example.test", "dave@example.test"}, "Master"},
		{"override", true, []string{"bob@example.test"}, "Moved"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st := newStore(t)
			alice := newUser(t, st, "alice@example.test")
			d := New(st, Options{})
			start := time.Date(2030, 3, 11, 14, 0, 0, 0, time.UTC)
			rid := start.AddDate(0, 0, 7)
			master := &store.CalendarEvent{UID: "mixed", Title: "Master", Start: start, End: start.Add(time.Hour),
				RRule: "FREQ=WEEKLY", Organizer: alice.Email, Sequence: 2,
				Guests: []store.EventGuest{{Email: "bob@example.test", ScheduleAgent: "CLIENT"},
					{Email: "carol@example.test", ScheduleAgent: "SERVER"}, {Email: "dave@example.test"}}}
			before := []*store.CalendarEvent{master}
			if tc.override {
				moved := *master
				moved.RecurrenceID, moved.RRule, moved.Title = rid, "", "Moved"
				moved.Start, moved.End = rid.Add(time.Hour), rid.Add(2*time.Hour)
				moved.Guests = []store.EventGuest{{Email: "bob@example.test", ScheduleAgent: "SERVER"},
					{Email: "carol@example.test", ScheduleAgent: "NONE"}}
				before = append(before, &moved)
			}
			if err := d.NotifyGuests(ctx, alice, before, []*store.CalendarEvent{master}, rid); err != nil {
				t.Fatal(err)
			}
			q := queued(t, st, alice)
			var recipients []string
			for _, entry := range q {
				recipients = append(recipients, entry.Rcpts[0].Rcpt)
				data := CalendarPart(entry.Data, email.Parse(entry.Data))
				cal, err := ical.ParseCalendar(data, time.UTC)
				if err != nil || len(cal.Events) != 1 {
					t.Fatalf("calendar: %+v, %v", cal, err)
				}
				ev := cal.Events[0]
				if ev.Summary != tc.wantSummary || !ev.RecurrenceID.Equal(rid) || ev.Status != "CANCELLED" {
					t.Errorf("cancellation event: %+v", ev)
				}
			}
			slices.Sort(recipients)
			if !slices.Equal(recipients, tc.recipients) {
				t.Fatalf("recipients: %v, want %v", recipients, tc.recipients)
			}
		})
	}
}

func TestNotifyGuestsKeepsRecipientSpecificTransitions(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	alice := newUser(t, st, "alice@example.test")
	d := New(st, Options{})
	at := time.Date(2030, 3, 11, 14, 0, 0, 0, time.UTC)
	before := meeting(t, st, alice, "Planning", at, "bob@example.test")
	before[0].OrganizerScheduleAgent = "CLIENT"
	if err := st.UpdateCalendarEvent(ctx, before[0]); err != nil {
		t.Fatal(err)
	}
	after := series(t, st, before[0].CalendarID, before[0].UID)
	if err := d.NotifyGuests(ctx, alice, nil, after, time.Time{}); err != nil {
		t.Fatal(err)
	}
	updated := *after[0]
	updated.Title = "Planning revised"
	if err := st.UpdateCalendarEvent(ctx, &updated); err != nil {
		t.Fatal(err)
	}
	next := series(t, st, after[0].CalendarID, after[0].UID)
	if err := d.NotifyGuests(ctx, alice, after, next, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteCalendarEvent(ctx, next[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := d.NotifyGuests(ctx, alice, next, nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	got := subjects(queued(t, st, alice), queueSubject)
	if len(got) != 3 || !strings.HasPrefix(got[0], "Canceled event: Planning revised @ ") ||
		!strings.HasPrefix(got[1], "Invitation: Planning @ ") || !strings.HasPrefix(got[2], "Updated invitation: Planning revised @ ") {
		t.Fatalf("recipient-specific scheduling transitions: %q", got)
	}
}

func TestSendReplyHonorsOrganizerScheduleAgent(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	bob := newUser(t, st, "bob@example.test")
	d := New(st, Options{})
	calID, _ := st.DefaultCalendarID(ctx, bob.ID)
	at := time.Date(2030, 3, 11, 14, 0, 0, 0, time.UTC)
	inv := &store.CalendarEvent{CalendarID: calID, UID: "client-reply", Title: "Planning", Start: at, End: at.Add(time.Hour),
		Organizer: "alice@example.test", OrganizerScheduleAgent: "CLIENT", InvitedAs: bob.Email,
		Guests: []store.EventGuest{{Email: bob.Email, Status: store.PartAccepted}}}
	if err := st.CreateCalendarEvent(ctx, inv); err != nil {
		t.Fatal(err)
	}
	if err := d.SendReply(ctx, bob, inv, store.PartAccepted, "", false); err != nil {
		t.Fatal(err)
	}
	if q, err := st.ListQueue(ctx, bob.ID); err != nil || len(q) != 0 {
		t.Fatalf("server replied despite organizer CLIENT agent: %+v, %v", q, err)
	}
	inv.OrganizerScheduleAgent = "SERVER"
	inv.Guest(bob.Email).ScheduleAgent = "CLIENT"
	if err := d.SendReply(ctx, bob, inv, store.PartAccepted, "", false); err != nil {
		t.Fatal(err)
	}
	if q, err := st.ListQueue(ctx, bob.ID); err != nil || len(q) != 1 {
		t.Fatalf("organizer SERVER reply was suppressed by attendee agent: %+v, %v", q, err)
	}
}

func TestApplyRequestIgnoresRemoteSchedulingAgents(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	bob := newUser(t, st, "bob@example.test")
	d := New(st, Options{})
	start := time.Date(2030, 3, 11, 14, 0, 0, 0, time.UTC)
	ev := icalEvent("remote-agents", "alice@example.test", 0, start, bob.Email)
	ev.Organizer.ScheduleAgent = "CLIENT"
	ev.Attendees[0].ScheduleAgent = "NONE"
	cal := &ical.Calendar{Method: MethodRequest, Events: []*ical.Event{ev}}
	row, err := d.ApplyRequest(ctx, bob, "alice@example.test", cal, false)
	if err != nil || row == nil {
		t.Fatalf("new invitation: %+v, %v", row, err)
	}
	if row.OrganizerScheduleAgent != "" || (row.Guest(bob.Email).ScheduleAgent != "" && row.Guest(bob.Email).ScheduleAgent != "SERVER") {
		t.Fatalf("remote policy persisted: %+v", row)
	}
	if err := d.SendReply(ctx, bob, row, store.PartAccepted, "", false); err != nil {
		t.Fatal(err)
	}
	if q := queued(t, st, bob); len(q) != 1 {
		t.Fatalf("reply suppressed: %+v", q)
	}
	row.OrganizerScheduleAgent = "NONE"
	row.Guest(bob.Email).ScheduleAgent = "CLIENT"
	if err := st.UpdateCalendarEvent(ctx, row); err != nil {
		t.Fatal(err)
	}
	ev.Sequence++
	ev.Organizer.ScheduleAgent = "SERVER"
	ev.Attendees[0].ScheduleAgent = "SERVER"
	row, err = d.ApplyRequest(ctx, bob, "alice@example.test", cal, false)
	if err != nil || row == nil || row.OrganizerScheduleAgent != "NONE" || row.Guest(bob.Email).ScheduleAgent != "CLIENT" {
		t.Fatalf("local policy not preserved: %+v, %v", row, err)
	}
	ev.RRule = "FREQ=WEEKLY"
	override := *ev
	override.RecurrenceID = start.AddDate(0, 0, 7)
	override.Start, override.End = override.RecurrenceID, override.RecurrenceID.Add(time.Hour)
	override.RRule = ""
	cal.Events = append(cal.Events, &override)
	if _, err := d.ApplyRequest(ctx, bob, "alice@example.test", cal, false); err != nil {
		t.Fatal(err)
	}
	rows := series(t, st, row.CalendarID, row.UID)
	if len(rows) != 2 || rows[1].OrganizerScheduleAgent != "NONE" || rows[1].Guest(bob.Email).ScheduleAgent != "CLIENT" {
		t.Fatalf("new override did not inherit local policy: %+v", rows)
	}
	rows[1].OrganizerScheduleAgent = "CLIENT"
	rows[1].Guest(bob.Email).ScheduleAgent = "NONE"
	if err := st.UpdateCalendarEvent(ctx, rows[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ApplyRequest(ctx, bob, "alice@example.test", cal, false); err != nil {
		t.Fatal(err)
	}
	rows = series(t, st, row.CalendarID, row.UID)
	if len(rows) != 2 || rows[1].OrganizerScheduleAgent != "CLIENT" || rows[1].Guest(bob.Email).ScheduleAgent != "NONE" {
		t.Fatalf("override policy not preserved: %+v", rows)
	}
}

func TestInvitationAutoAddPolicy(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	d := New(st, Options{Hostname: "mail.example.test"})
	newUser(t, st, "alice@example.test")
	bob := newUser(t, st, "bob@example.test")
	bob = setCalendarSettings(t, st, bob, func(c *store.CalendarSettings) { c.AutoAddInvites = "none" })
	start := time.Date(2030, 6, 3, 9, 0, 0, 0, time.UTC)
	req := func(uid, organizer string, seq int, attendees ...string) *ical.Calendar {
		return &ical.Calendar{Method: MethodRequest, Events: []*ical.Event{icalEvent(uid, organizer, seq, start, attendees...)}}
	}
	apply := func(from string, cal *ical.Calendar, force bool) *store.CalendarEvent {
		t.Helper()
		row, err := d.ApplyRequest(ctx, bob, from, cal, force)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}

	if row := apply("dave@other.test", req("p1", "dave@other.test", 0, "bob@example.test"), false); row != nil {
		t.Errorf("invitation added despite policy none: %+v", row)
	}
	if row := apply("dave@other.test", req("p1", "dave@other.test", 0, "bob@example.test"), true); row == nil || row.MyStatus() != store.PartNeedsAction {
		t.Fatalf("invitation added by hand: %+v", row)
	}

	bob = setCalendarSettings(t, st, bob, func(c *store.CalendarSettings) { c.AutoAddInvites = "known" })
	// Invitations already in the calendar stay up to date.
	if row := apply("dave@other.test", req("p1", "dave@other.test", 1, "bob@example.test"), false); row == nil || row.Sequence != 1 {
		t.Errorf("update of added invitation: %+v", row)
	}
	if row := apply("dave@other.test", req("p2", "dave@other.test", 0, "bob@example.test"), false); row != nil {
		t.Errorf("invitation from stranger added: %+v", row)
	}
	if row := apply("alice@example.test", req("p3", "alice@example.test", 0, "bob@example.test"), false); row == nil {
		t.Error("invitation from local user not added")
	}
	if _, err := st.SaveContact(ctx, bob.ID, &store.Contact{Email: "dave@other.test"}); err != nil {
		t.Fatal(err)
	}
	if row := apply("dave@other.test", req("p4", "dave@other.test", 0, "bob@example.test"), false); row == nil {
		t.Error("invitation from contact not added")
	}

	// An invitation forwarded by another guest only gets added by hand.
	fwd := req("p5", "dave@other.test", 0, "erin@other.test")
	if row := apply("erin@other.test", fwd, false); row != nil {
		t.Errorf("forwarded invitation added: %+v", row)
	}
	row := apply("erin@other.test", fwd, true)
	if row == nil || row.InvitedAs != "bob@example.test" || row.Guest("bob@example.test") == nil || row.Organizer != "dave@other.test" {
		t.Errorf("forwarded invitation added by hand: %+v", row)
	}
}

func TestRecurringInvitation(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	d := New(st, Options{Hostname: "mail.example.test"})
	alice := newUser(t, st, "alice@example.test")
	bob := newUser(t, st, "bob@example.test")
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2030, 1, 7, 10, 0, 0, 0, ny)
	calID, _ := st.DefaultCalendarID(ctx, alice.ID)
	master := &store.CalendarEvent{CalendarID: calID, Title: "1:1", Start: start, End: start.Add(30 * time.Minute),
		TimeZone: "America/New_York", RRule: "FREQ=WEEKLY;COUNT=10", Busy: true, Organizer: alice.Email,
		Guests: []store.EventGuest{{Email: "bob@example.test"}}}
	if err := st.CreateCalendarEvent(ctx, master); err != nil {
		t.Fatal(err)
	}
	rows := series(t, st, calID, master.UID)
	if err := d.NotifyGuests(ctx, alice, nil, rows, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if got := subjects(queued(t, st, alice), queueSubject); len(got) != 1 ||
		!strings.Contains(string(queued(t, st, alice)[0].Data), "Repeats: Weekly on Monday, 10 times") {
		t.Errorf("series invitation: %q", got)
	}
	d.ProcessQueue(ctx)

	// Alice moves the second meeting an hour later.
	second := start.AddDate(0, 0, 7)
	moved := *rows[0]
	moved.ID, moved.RRule, moved.RecurrenceID = 0, "", second
	moved.Start, moved.End = second.Add(time.Hour), second.Add(90*time.Minute)
	if err := st.CreateCalendarEvent(ctx, &moved); err != nil {
		t.Fatal(err)
	}
	after := series(t, st, calID, master.UID)
	if err := d.NotifyGuests(ctx, alice, rows, after, time.Time{}); err != nil {
		t.Fatal(err)
	}
	d.ProcessQueue(ctx)
	inv := invitation(t, st, bob, master.UID)
	if len(inv) != 2 || inv[0].RRule == "" || !inv[1].RecurrenceID.Equal(second) || !inv[1].Start.Equal(second.Add(time.Hour)) {
		t.Fatalf("bob's series: %+v", inv)
	}

	// Alice cancels the third meeting, and then the moved one.
	for _, instance := range []time.Time{start.AddDate(0, 0, 14), second} {
		before := series(t, st, calID, master.UID)
		if _, err := st.CancelInstance(ctx, before[0].ID, instance); err != nil {
			t.Fatal(err)
		}
		if err := d.NotifyGuests(ctx, alice, before, series(t, st, calID, master.UID), instance); err != nil {
			t.Fatal(err)
		}
		d.ProcessQueue(ctx)
	}
	inv = invitation(t, st, bob, master.UID)
	if len(inv) != 1 || len(inv[0].ExDates) != 2 || inv[0].Sequence != 2 {
		t.Fatalf("bob's series after cancellations: %+v", inv)
	}
	occ, _, err := st.CalendarOccurrences(ctx, []int64{inv[0].CalendarID}, start, start.AddDate(0, 3, 0), 100)
	if err != nil || len(occ) != 8 {
		t.Errorf("bob's meetings: %d, %v", len(occ), err)
	}
	if got := subjects(inboxOf(t, st, bob), messageSubject); len(got) != 4 || !strings.HasPrefix(got[0], "Canceled event: 1:1 @ Mon Jan 14, 2030 11am") {
		t.Errorf("bob's inbox: %q", got)
	}
}

func TestOutOfOffice(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	d := New(st, Options{Hostname: "mail.example.test"})
	alice := newUser(t, st, "alice@example.test")
	bob := newUser(t, st, "bob@example.test")
	now := time.Now().UTC().Truncate(time.Hour)

	// A meeting Bob accepted before planning his leave.
	early := meeting(t, st, alice, "Budget", now.Add(72*time.Hour), "bob@example.test")
	if err := d.NotifyGuests(ctx, alice, nil, early, time.Time{}); err != nil {
		t.Fatal(err)
	}
	d.ProcessQueue(ctx)
	if _, err := st.SetGuestStatus(ctx, invitation(t, st, bob, early[0].UID)[0].ID, "bob@example.test", store.PartAccepted); err != nil {
		t.Fatal(err)
	}

	calID, _ := st.DefaultCalendarID(ctx, bob.ID)
	oof := &store.CalendarEvent{CalendarID: calID, Kind: store.KindOutOfOffice, Title: "Out of office", Start: now.Add(-time.Hour),
		End: now.Add(7 * 24 * time.Hour), TimeZone: "UTC", OOFDecline: store.DeclineAll, OOFMessage: "On leave until next week.", OOFReply: true}
	if err := st.CreateCalendarEvent(ctx, oof); err != nil {
		t.Fatal(err)
	}
	if n, err := d.DeclineDuringOutOfOffice(ctx, bob, oof); err != nil || n != 1 {
		t.Fatalf("declined %d, %v", n, err)
	}
	q := queued(t, st, bob)
	if len(q) != 1 {
		t.Fatalf("queued declines: %d", len(q))
	}
	p := email.Parse(q[0].Data)
	if !strings.HasPrefix(p.Subject, "Declined: Budget @ ") || p.Header.Get("Auto-Submitted") != "auto-replied" ||
		!strings.Contains(p.Text, "bob is out of office") || !strings.Contains(p.Text, "On leave until next week.") {
		t.Errorf("decline: %q %q\n%s", p.Subject, p.Header.Get("Auto-Submitted"), p.Text)
	}

	// New invitations during the leave are declined on arrival, without
	// another automatic reply.
	later := meeting(t, st, alice, "Retro", now.Add(96*time.Hour), "bob@example.test")
	if err := d.NotifyGuests(ctx, alice, nil, later, time.Time{}); err != nil {
		t.Fatal(err)
	}
	d.ProcessQueue(ctx)
	d.ProcessQueue(ctx)
	if inv := invitation(t, st, bob, later[0].UID); inv[0].MyStatus() != store.PartDeclined {
		t.Errorf("new invitation: %s", inv[0].MyStatus())
	}
	for _, rows := range [][]*store.CalendarEvent{early, later} {
		if g := series(t, st, rows[0].CalendarID, rows[0].UID)[0].Guest("bob@example.test"); g.Status != store.PartDeclined {
			t.Errorf("bob's status for %s in alice's copy: %s", rows[0].Title, g.Status)
		}
	}
	if got := subjects(inboxOf(t, st, alice), messageSubject); len(got) != 2 || !strings.HasPrefix(got[0], "Declined: Budget") ||
		!strings.HasPrefix(got[1], "Declined: Retro") {
		t.Errorf("alice's inbox: %q", got)
	}
	if q := queued(t, st, bob); len(q) != 0 {
		t.Errorf("bob's queue: %q", subjects(q, queueSubject))
	}

	// Other mail gets the out-of-office message.
	if _, err := d.DeliverLocal(ctx, bob, &Inbound{Raw: msg("dave@other.test", "bob@example.test", "Question", "", "hi"),
		MailFrom: "dave@other.test", SenderVerified: true}); err != nil {
		t.Fatal(err)
	}
	q = queued(t, st, bob)
	if len(q) != 1 || q[0].Subject != "Automatic reply: Question" || !strings.Contains(email.Parse(q[0].Data).Text, "On leave until next week.") {
		t.Errorf("out-of-office reply: %q", subjects(q, queueSubject))
	}
}
