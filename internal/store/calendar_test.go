package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func occStarts(occ []Occurrence, loc *time.Location) []string {
	var out []string
	for _, o := range occ {
		out = append(out, o.Start.In(loc).Format("2006-01-02 15:04")+" "+o.Event.Title)
	}
	return out
}

func TestCalendarsAndSharing(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	alice := newTestUser(t, s, "alice@example.com")
	bob := newTestUser(t, s, "bob@example.com")
	var changes []int64
	defer s.Subscribe(func(c Change) {
		if c.Kind == CalendarChanged {
			changes = append(changes, c.UserID)
		}
	})()

	cals, err := s.ListCalendars(ctx, alice.ID)
	if err != nil || len(cals) != 1 || !cals[0].IsDefault || cals[0].Role != RoleOwner {
		t.Fatalf("default calendar = %+v, %v", cals, err)
	}
	def := cals[0].ID
	work, err := s.CreateCalendar(ctx, alice.ID, CalendarInput{Name: " Work ", Color: "#FF0000"})
	if err != nil || work.Name != "Work" || work.Color != "#ff0000" {
		t.Fatalf("create = %+v, %v", work, err)
	}
	hol, err := s.CreateCalendar(ctx, alice.ID, CalendarInput{HolidayRegion: "KE"})
	if err != nil || hol.Name != "Holidays in Kenya" || hol.Color != holidayCalendarColor {
		t.Fatalf("holidays = %+v, %v", hol, err)
	}
	if _, err := s.CreateCalendar(ctx, alice.ID, CalendarInput{HolidayRegion: "KE"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate holidays: %v", err)
	}
	if _, err := s.CreateCalendar(ctx, alice.ID, CalendarInput{HolidayRegion: "XX"}); err == nil {
		t.Fatal("unknown region accepted")
	}
	if err := s.DeleteCalendar(ctx, alice.ID, def); err == nil {
		t.Fatal("default calendar deleted")
	}

	if _, _, err := s.ShareCalendar(ctx, alice.ID, work.ID, "alice@example.com", RoleRead); err == nil {
		t.Fatal("shared with self")
	}
	if _, _, err := s.ShareCalendar(ctx, alice.ID, work.ID, "nobody@example.com", RoleRead); err == nil {
		t.Fatal("shared with unknown user")
	}
	if _, _, err := s.ShareCalendar(ctx, alice.ID, hol.ID, "bob@example.com", RoleRead); err == nil {
		t.Fatal("holiday calendar shared")
	}
	changes = nil
	u, added, err := s.ShareCalendar(ctx, alice.ID, work.ID, "Bob@Example.com", RoleRead)
	if err != nil || !added || u.ID != bob.ID {
		t.Fatalf("share = %v, %v, %v", u, added, err)
	}
	if !slices.Contains(changes, bob.ID) || !slices.Contains(changes, alice.ID) {
		t.Fatalf("share notified %v", changes)
	}
	if _, added, err := s.ShareCalendar(ctx, alice.ID, work.ID, "bob@example.com", RoleWrite); err != nil || added {
		t.Fatalf("role change = %v, %v", added, err)
	}
	if _, _, err := s.ShareCalendar(ctx, bob.ID, work.ID, "alice@example.com", RoleRead); err == nil {
		t.Fatal("sharee re-shared the calendar")
	}

	bcals, err := s.ListCalendars(ctx, bob.ID)
	if err != nil || len(bcals) != 2 || bcals[1].ID != work.ID || bcals[1].Role != RoleWrite || bcals[1].OwnerEmail != "alice@example.com" || bcals[1].IsDefault {
		t.Fatalf("bob's calendars = %+v, %v", bcals, err)
	}
	// Bob sees that a calendar is Alice's default, and can still remove it
	// from his list.
	if _, _, err := s.ShareCalendar(ctx, alice.ID, def, "bob@example.com", RoleRead); err != nil {
		t.Fatal(err)
	}
	if c, err := s.GetCalendar(ctx, bob.ID, def); err != nil || !c.IsDefault || c.Role != RoleRead {
		t.Fatalf("bob sees alice's default calendar as %+v, %v", c, err)
	}
	if err := s.DeleteCalendar(ctx, bob.ID, def); err != nil {
		t.Fatalf("bob removing alice's default calendar: %v", err)
	}
	if _, err := s.GetCalendar(ctx, bob.ID, def); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob still sees alice's default calendar: %v", err)
	}
	if _, err := s.GetCalendar(ctx, alice.ID, def); err != nil {
		t.Fatalf("alice's default calendar after bob removed it: %v", err)
	}
	// Bob only changes the color he sees the calendar in.
	if err := s.UpdateCalendar(ctx, bob.ID, work.ID, CalendarInput{Name: "Mine", Color: "#00ff00"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.GetCalendar(ctx, bob.ID, work.ID); c.Color != "#00ff00" || c.Name != "Work" {
		t.Fatalf("bob sees %+v", c)
	}
	if c, _ := s.GetCalendar(ctx, alice.ID, work.ID); c.Color != "#ff0000" {
		t.Fatalf("alice sees %+v", c)
	}
	if shares, err := s.CalendarShares(ctx, work.ID); err != nil || len(shares) != 1 || shares[0].Role != RoleWrite {
		t.Fatalf("shares = %+v, %v", shares, err)
	}

	token, err := s.SetCalendarFeed(ctx, alice.ID, work.ID, true)
	if err != nil || token == "" {
		t.Fatal(token, err)
	}
	if c, err := s.CalendarByFeed(ctx, token); err != nil || c.ID != work.ID || c.Role != RoleOwner {
		t.Fatalf("feed = %+v, %v", c, err)
	}
	if _, err := s.SetCalendarFeed(ctx, bob.ID, work.ID, true); err == nil {
		t.Fatal("sharee enabled the feed")
	}
	if _, err := s.SetCalendarFeed(ctx, alice.ID, work.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CalendarByFeed(ctx, token); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled feed: %v", err)
	}

	// Removing it from Bob's list unshares it.
	if err := s.DeleteCalendar(ctx, bob.ID, work.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetCalendar(ctx, bob.ID, work.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob still sees the calendar: %v", err)
	}
	if _, err := s.GetCalendar(ctx, alice.ID, work.ID); err != nil {
		t.Fatal(err)
	}

	// Deleting a user notifies those they shared calendars with.
	if _, _, err := s.ShareCalendar(ctx, alice.ID, work.ID, "bob@example.com", RoleFreeBusy); err != nil {
		t.Fatal(err)
	}
	changes = nil
	if err := s.DeleteUser(ctx, alice.ID); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(changes, bob.ID) {
		t.Fatalf("delete notified %v", changes)
	}
	if bcals, _ := s.ListCalendars(ctx, bob.ID); len(bcals) != 1 {
		t.Fatalf("bob's calendars after delete = %+v", bcals)
	}
}

func TestCalendarEventValidation(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "me@example.com")
	cal, _ := s.DefaultCalendarID(ctx, u.ID)
	at := time.Date(2025, 3, 10, 9, 0, 0, 0, time.UTC)
	for name, e := range map[string]*CalendarEvent{
		"ends before start": {Start: at, End: at.Add(-time.Hour)},
		"unknown zone":      {Start: at, End: at, TimeZone: "Mars/Olympus"},
		"bad rule":          {Start: at, End: at, RRule: "FREQ=HOURLY"},
		"bad guest":         {Start: at, End: at, Organizer: "me@example.com", Guests: []EventGuest{{Email: "nope"}}},
		"no organizer":      {Start: at, End: at, Guests: []EventGuest{{Email: "a@example.org"}}},
		"year":              {Start: time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC)},
	} {
		e.CalendarID = cal
		var verr *ValidationError
		if err := s.CreateCalendarEvent(ctx, e); !errors.As(err, &verr) {
			t.Errorf("%s: %v", name, err)
		}
	}
	e := &CalendarEvent{CalendarID: cal, Title: "  Lunch\n with\tfriends ", Start: at, AllDay: true,
		Kind: KindOutOfOffice, Organizer: "x@example.org", Guests: []EventGuest{{Email: "a@example.org"}}, OOFDecline: DeclineNew}
	if err := s.CreateCalendarEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetCalendarEvent(ctx, e.ID)
	if err != nil || got.Title != "Lunch with friends" || !got.Start.Equal(time.Date(2025, 3, 10, 0, 0, 0, 0, time.UTC)) ||
		!got.End.Equal(got.Start.AddDate(0, 0, 1)) || got.Organizer != "" || len(got.Guests) != 0 || !got.Busy || got.UID == "" {
		t.Fatalf("stored %+v, %v", got, err)
	}
}

func TestCalendarRecurrence(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "me@example.com")
	cal, _ := s.DefaultCalendarID(ctx, u.ID)
	ny := mustZone(t, "America/New_York")

	// Weekly on Mondays at 9:00 New York time across the DST change on
	// March 9, 2025.
	series := &CalendarEvent{CalendarID: cal, Title: "Standup", TimeZone: "America/New_York",
		Start: time.Date(2025, 3, 3, 9, 0, 0, 0, ny), End: time.Date(2025, 3, 3, 9, 30, 0, 0, ny), RRule: "FREQ=WEEKLY;COUNT=5"}
	if err := s.CreateCalendarEvent(ctx, series); err != nil {
		t.Fatal(err)
	}
	single := &CalendarEvent{CalendarID: cal, Title: "Dentist", TimeZone: "UTC",
		Start: time.Date(2025, 3, 12, 15, 0, 0, 0, time.UTC), End: time.Date(2025, 3, 12, 16, 0, 0, 0, time.UTC)}
	if err := s.CreateCalendarEvent(ctx, single); err != nil {
		t.Fatal(err)
	}
	from, to := time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC), time.Date(2025, 5, 1, 0, 0, 0, 0, time.UTC)
	list := func() []string {
		t.Helper()
		occ, more, err := s.CalendarOccurrences(ctx, []int64{cal}, from, to, 100)
		if err != nil || more {
			t.Fatal(err, more)
		}
		return occStarts(occ, ny)
	}
	want := []string{"2025-03-03 09:00 Standup", "2025-03-10 09:00 Standup", "2025-03-12 11:00 Dentist",
		"2025-03-17 09:00 Standup", "2025-03-24 09:00 Standup", "2025-03-31 09:00 Standup"}
	if got := list(); !slices.Equal(got, want) {
		t.Fatalf("occurrences:\n got %q\nwant %q", got, want)
	}
	if occ, more, _ := s.CalendarOccurrences(ctx, []int64{cal}, from, to, 2); len(occ) != 2 || !more {
		t.Fatalf("limit: %d, %v", len(occ), more)
	}

	// Delete one instance and move another.
	if _, err := s.CancelInstance(ctx, series.ID, time.Date(2025, 3, 10, 9, 0, 0, 0, ny)); err != nil {
		t.Fatal(err)
	}
	moved := &CalendarEvent{UID: series.UID, RecurrenceID: time.Date(2025, 3, 17, 9, 0, 0, 0, ny), Title: "Standup (late)",
		TimeZone: "America/New_York", Start: time.Date(2025, 3, 18, 14, 0, 0, 0, ny), End: time.Date(2025, 3, 18, 14, 30, 0, 0, ny)}
	if n, err := s.PutEvents(ctx, cal, []*CalendarEvent{moved}, false); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	want = []string{"2025-03-03 09:00 Standup", "2025-03-12 11:00 Dentist", "2025-03-18 14:00 Standup (late)",
		"2025-03-24 09:00 Standup", "2025-03-31 09:00 Standup"}
	if got := list(); !slices.Equal(got, want) {
		t.Fatalf("with exceptions:\n got %q\nwant %q", got, want)
	}

	// Moving the series an hour later keeps the deleted instance deleted
	// and the moved one where it was moved to.
	upd, _ := s.GetCalendarEvent(ctx, series.ID)
	upd.Start, upd.End = upd.Start.Add(time.Hour), upd.End.Add(time.Hour)
	if err := s.UpdateCalendarEvent(ctx, upd); err != nil {
		t.Fatal(err)
	}
	want = []string{"2025-03-03 10:00 Standup", "2025-03-12 11:00 Dentist", "2025-03-18 14:00 Standup (late)",
		"2025-03-24 10:00 Standup", "2025-03-31 10:00 Standup"}
	if got := list(); !slices.Equal(got, want) {
		t.Fatalf("after moving the series:\n got %q\nwant %q", got, want)
	}

	// This and following: end the series before March 24 and start a new
	// one at 8:00.
	next := &CalendarEvent{CalendarID: cal, Title: "Early standup", TimeZone: "America/New_York",
		Start: time.Date(2025, 3, 24, 8, 0, 0, 0, ny), End: time.Date(2025, 3, 24, 8, 30, 0, 0, ny), RRule: "FREQ=WEEKLY;COUNT=2"}
	if deleted, err := s.SplitSeries(ctx, series.ID, time.Date(2025, 3, 24, 10, 0, 0, 0, ny), next); err != nil || deleted {
		t.Fatal(deleted, err)
	}
	want = []string{"2025-03-03 10:00 Standup", "2025-03-12 11:00 Dentist", "2025-03-18 14:00 Standup (late)",
		"2025-03-24 08:00 Early standup", "2025-03-31 08:00 Early standup"}
	if got := list(); !slices.Equal(got, want) {
		t.Fatalf("after splitting:\n got %q\nwant %q", got, want)
	}

	// Deleting the series deletes its changed instances.
	if err := s.DeleteCalendarEvent(ctx, series.ID); err != nil {
		t.Fatal(err)
	}
	if rows, _ := s.EventSeries(ctx, cal, series.UID); len(rows) != 0 {
		t.Fatalf("left %d rows", len(rows))
	}
}

func TestPutEventsReplace(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "me@example.com")
	cal, _ := s.DefaultCalendarID(ctx, u.ID)
	start := time.Date(2025, 6, 2, 0, 0, 0, 0, time.UTC)
	series := func(title string) *CalendarEvent {
		return &CalendarEvent{UID: "u1", Title: title, AllDay: true, Start: start, RRule: "FREQ=DAILY;COUNT=5",
			Organizer: "boss@example.org", InvitedAs: "me@example.com", Guests: []EventGuest{{Email: "me@example.com"}}}
	}
	inst := &CalendarEvent{UID: "u1", RecurrenceID: start.AddDate(0, 0, 1), Title: "changed", AllDay: true, Start: start.AddDate(0, 0, 1),
		Organizer: "boss@example.org", InvitedAs: "me@example.com", Guests: []EventGuest{{Email: "me@example.com"}}}
	if n, err := s.PutEvents(ctx, cal, []*CalendarEvent{series("v1"), inst}, true); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if id, _ := s.FindEventCalendar(ctx, u.ID, "u1", true); id != cal {
		t.Fatalf("found in %d", id)
	}
	// A new version of the series without the changed instance replaces
	// both.
	if n, err := s.PutEvents(ctx, cal, []*CalendarEvent{series("v2")}, true); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	rows, _ := s.EventSeries(ctx, cal, "u1")
	if len(rows) != 1 || rows[0].Title != "v2" || rows[0].MyStatus() != PartNeedsAction {
		t.Fatalf("rows = %+v", rows)
	}
	if ok, err := s.SetGuestStatus(ctx, rows[0].ID, "ME@example.com", PartAccepted); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if e, _ := s.GetCalendarEvent(ctx, rows[0].ID); e.MyStatus() != PartAccepted {
		t.Fatalf("status = %s", e.MyStatus())
	}
	if ok, _ := s.SetGuestStatus(ctx, rows[0].ID, "other@example.com", PartAccepted); ok {
		t.Fatal("unknown guest updated")
	}
}

func TestOrganizerScheduleAgentPersistence(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "me@example.com")
	cal, _ := s.DefaultCalendarID(ctx, u.ID)
	at := time.Date(2025, 6, 2, 9, 0, 0, 0, time.UTC)
	e := &CalendarEvent{CalendarID: cal, Organizer: "me@example.com", OrganizerScheduleAgent: " client ",
		Start: at, End: at.Add(time.Hour), Guests: []EventGuest{{Email: "guest@example.org", ScheduleAgent: "CLIENT"}}}
	if err := s.CreateCalendarEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetCalendarEvent(ctx, e.ID)
	if err != nil || got.OrganizerScheduleAgent != "CLIENT" || got.Guest("guest@example.org").ScheduleAgent != "CLIENT" {
		t.Fatalf("created event scheduling agents: %+v, %v", got, err)
	}
	got.OrganizerScheduleAgent = "NONE"
	if err := s.UpdateCalendarEvent(ctx, got); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetCalendarEvent(ctx, e.ID)
	if err != nil || got.OrganizerScheduleAgent != "NONE" {
		t.Fatalf("updated organizer scheduling agent: %+v, %v", got, err)
	}
}

func TestOutOfOfficeLookups(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "me@example.com")
	cal, _ := s.DefaultCalendarID(ctx, u.ID)
	nairobi := mustZone(t, "Africa/Nairobi")
	// Out of office on June 2-3 in Nairobi (UTC+3).
	oof := &CalendarEvent{CalendarID: cal, Kind: KindOutOfOffice, Title: "Away", AllDay: true, TimeZone: "Africa/Nairobi",
		Start: time.Date(2025, 6, 2, 0, 0, 0, 0, time.UTC), End: time.Date(2025, 6, 4, 0, 0, 0, 0, time.UTC),
		OOFReply: true, OOFDecline: DeclineNew, OOFMessage: "On leave"}
	if err := s.CreateCalendarEvent(ctx, oof); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		at     time.Time
		active bool
	}{
		{time.Date(2025, 6, 1, 23, 59, 0, 0, nairobi), false},
		{time.Date(2025, 6, 2, 0, 0, 0, 0, nairobi), true},
		{time.Date(2025, 6, 3, 23, 59, 0, 0, nairobi), true},
		{time.Date(2025, 6, 4, 0, 0, 0, 0, nairobi), false},
	} {
		e, err := s.ActiveOutOfOffice(ctx, u.ID, tc.at)
		if err != nil || (e != nil) != tc.active {
			t.Errorf("at %v: %v, %v", tc.at, e, err)
		}
	}
	meeting := func(h int) (time.Time, time.Time) {
		st := time.Date(2025, 6, 4, h, 0, 0, 0, nairobi)
		return st, st.Add(time.Hour)
	}
	if e, _ := s.DecliningOutOfOffice(ctx, u.ID, time.Date(2025, 6, 1, 23, 30, 0, 0, nairobi), time.Date(2025, 6, 2, 0, 30, 0, 0, nairobi)); e == nil || e.OOFMessage != "On leave" {
		t.Fatalf("overlapping meeting not declined: %v", e)
	}
	st, end := meeting(9)
	if e, _ := s.DecliningOutOfOffice(ctx, u.ID, st, end); e != nil {
		t.Fatalf("meeting after the absence declined: %v", e)
	}

	inv := &CalendarEvent{CalendarID: cal, Title: "Review", TimeZone: "UTC", Start: time.Date(2025, 6, 3, 9, 0, 0, 0, time.UTC),
		End: time.Date(2025, 6, 3, 10, 0, 0, 0, time.UTC), Organizer: "boss@example.org", InvitedAs: "me@example.com",
		Guests: []EventGuest{{Email: "me@example.com", Status: PartAccepted}}}
	if err := s.CreateCalendarEvent(ctx, inv); err != nil {
		t.Fatal(err)
	}
	open, err := s.OpenInvitations(ctx, u.ID, time.Date(2025, 6, 1, 21, 0, 0, 0, time.UTC), time.Date(2025, 6, 3, 21, 0, 0, 0, time.UTC))
	if err != nil || len(open) != 1 || open[0].ID != inv.ID {
		t.Fatalf("open invitations = %v, %v", open, err)
	}
}
