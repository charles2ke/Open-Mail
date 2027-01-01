package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charles2ke/TitoMail/internal/delivery"
	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/holidays"
	"github.com/charles2ke/TitoMail/internal/ical"
	"github.com/charles2ke/TitoMail/internal/store"
)

func (c *client) calendars() []calendarView {
	c.e.t.Helper()
	var cals []calendarView
	c.must("GET", "/api/calendars", nil, &cals)
	return cals
}

// events lists the occurrences of events in [from, to); query adds to the
// query string.
func (c *client) events(from, to time.Time, query string) []*eventView {
	c.e.t.Helper()
	var res struct {
		Events []*eventView `json:"events"`
	}
	q := url.Values{"from": {from.Format(time.RFC3339)}, "to": {to.Format(time.RFC3339)}}
	c.must("GET", "/api/calendar/events?"+q.Encode()+query, nil, &res)
	return res.Events
}

// body sends a request and returns the status and body of the response.
func (c *client) body(method, path string, data []byte) (int, []byte, http.Header) {
	c.e.t.Helper()
	var rd io.Reader
	if data != nil {
		rd = bytes.NewReader(data)
	}
	resp := c.request(method, path, rd, "text/calendar")
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		c.e.t.Fatal(err)
	}
	return resp.StatusCode, b, resp.Header
}

func eventPath(id int64, rest string) string {
	return fmt.Sprintf("/api/calendar/events/%d%s", id, rest)
}

func instanceQuery(scope string, t time.Time) string {
	return "?scope=" + scope + "&instance=" + url.QueryEscape(t.UTC().Format(time.RFC3339))
}

// occurrences describes events as "title start" in UTC.
func occurrences(evs []*eventView) []string {
	out := make([]string, 0, len(evs))
	for _, v := range evs {
		out = append(out, v.Title+" "+v.Start.UTC().Format("Jan 2 15:04"))
	}
	return out
}

func guestStatus(v *eventView, addr string) string {
	for _, g := range v.Guests {
		if g.Email == addr {
			return g.Status
		}
	}
	return ""
}

func inbox(t *testing.T, e *env, u *store.User) []*store.Message {
	t.Helper()
	ctx := context.Background()
	mb, err := e.st.MailboxBySpecial(ctx, u.ID, store.SpecialInbox)
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := e.st.AllMessagesInMailbox(ctx, mb.ID)
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

func (c *client) invite(id int64) *inviteView {
	c.e.t.Helper()
	var mv struct {
		Invite *inviteView `json:"invite"`
	}
	c.must("GET", fmt.Sprintf("/api/messages/%d", id), nil, &mv)
	return mv.Invite
}

func TestCalendarSharing(t *testing.T) {
	e := newEnv(t, Options{})
	e.user("alice@example.test", false)
	e.user("bob@example.test", false)
	alice, bob := e.login("alice@example.test"), e.login("bob@example.test")

	cals := alice.calendars()
	if len(cals) != 1 || !cals[0].IsDefault || cals[0].Role != store.RoleOwner || !cals[0].CanEdit || cals[0].HasFeed {
		t.Fatalf("calendars of a new user: %+v", cals)
	}
	if code := alice.do("DELETE", fmt.Sprintf("/api/calendars/%d", cals[0].ID), nil, nil); code != http.StatusBadRequest {
		t.Errorf("deleting the default calendar: %d", code)
	}
	var team calendarView
	alice.must("POST", "/api/calendars", map[string]string{"name": "Team", "color": "#33B679"}, &team)
	if team.Name != "Team" || team.Color != "#33b679" || team.IsDefault || !team.CanEdit {
		t.Fatalf("new calendar: %+v", team.Calendar)
	}
	start := time.Date(2030, 5, 6, 15, 0, 0, 0, time.UTC)
	var plan, lunch eventView
	alice.must("POST", "/api/calendar/events", map[string]any{"calendar_id": team.ID, "title": "Secret plan",
		"location": "Room 1", "start": start, "end": start.Add(time.Hour), "time_zone": "Europe/Paris"}, &plan)
	if plan.Title != "Secret plan" || !plan.Busy || plan.TimeZone != "Europe/Paris" || !plan.CanEdit || plan.CalendarID != team.ID {
		t.Fatalf("new event: %+v", plan)
	}
	alice.must("POST", "/api/calendar/events", map[string]any{"calendar_id": team.ID, "title": "Lunch",
		"start": start.Add(2 * time.Hour), "busy": false}, &lunch)
	if lunch.Busy || !lunch.End.Equal(start.Add(150*time.Minute)) {
		t.Fatalf("free event of the default length: %+v", lunch)
	}
	if code := bob.do("GET", eventPath(plan.ID, ""), nil, nil); code != http.StatusNotFound {
		t.Fatalf("reading an event of a calendar not shared: %d", code)
	}

	shares := fmt.Sprintf("/api/calendars/%d/shares", team.ID)
	for _, req := range []map[string]string{
		{"email": "nobody@example.test", "role": store.RoleRead},
		{"email": "alice@example.test", "role": store.RoleRead},
		{"email": "bob@example.test", "role": store.RoleOwner},
	} {
		if code := alice.do("PUT", shares, req, nil); code != http.StatusBadRequest {
			t.Errorf("sharing %v: %d", req, code)
		}
	}
	var sharing sharingView
	alice.must("PUT", shares, map[string]string{"email": "Bob@Example.test", "role": store.RoleFreeBusy}, &sharing)
	if len(sharing.Shares) != 1 || sharing.Shares[0].Email != "bob@example.test" || sharing.Shares[0].Role != store.RoleFreeBusy || sharing.FeedURL != "" {
		t.Fatalf("sharing: %+v", sharing)
	}

	// Free/busy: Bob sees when Alice is busy, nothing else.
	from, to := start.Add(-24*time.Hour), start.Add(24*time.Hour)
	evs := bob.events(from, to, fmt.Sprintf("&calendars=%d", team.ID))
	if len(evs) != 1 || evs[0].Title != "Busy" || !evs[0].Private || evs[0].Location != "" || evs[0].UID != "" || evs[0].CanEdit {
		t.Fatalf("free/busy view: %+v", evs)
	}
	if code := bob.do("GET", eventPath(lunch.ID, ""), nil, nil); code != http.StatusNotFound {
		t.Errorf("reading a free event as free/busy: %d", code)
	}
	for _, path := range []string{"/sharing", "/export"} {
		if code := bob.do("GET", fmt.Sprintf("/api/calendars/%d%s", team.ID, path), nil, nil); code != http.StatusForbidden {
			t.Errorf("GET %s as free/busy: %d", path, code)
		}
	}
	if code := bob.do("POST", "/api/calendar/events", map[string]any{"calendar_id": team.ID, "title": "x", "start": start}, nil); code != http.StatusForbidden {
		t.Errorf("adding an event as free/busy: %d", code)
	}

	// Write access: Bob sees and adds events, but no meetings.
	alice.must("PUT", shares, map[string]string{"email": "bob@example.test", "role": store.RoleWrite}, &sharing)
	evs = bob.events(from, to, fmt.Sprintf("&calendars=%d", team.ID))
	if got := occurrences(evs); !slices.Equal(got, []string{"Secret plan May 6 15:00", "Lunch May 6 17:00"}) || !evs[0].CanEdit {
		t.Fatalf("shared events: %q", got)
	}
	var slot eventView
	bob.must("POST", "/api/calendar/events", map[string]any{"calendar_id": team.ID, "title": "Bob's slot", "start": start.Add(4 * time.Hour)}, &slot)
	for _, req := range []map[string]any{
		{"calendar_id": team.ID, "title": "Meeting", "start": start, "guests": []map[string]string{{"email": "carol@example.test"}}},
		{"calendar_id": team.ID, "title": "Away", "start": start, "kind": store.KindOutOfOffice},
	} {
		if code := bob.do("POST", "/api/calendar/events", req, nil); code != http.StatusForbidden {
			t.Errorf("adding %v to a shared calendar: %d", req["title"], code)
		}
	}
	// Bob picks his own color, nothing else.
	var bobsTeam calendarView
	bob.must("PATCH", fmt.Sprintf("/api/calendars/%d", team.ID), map[string]string{"name": "Mine now", "color": "#d50000"}, &bobsTeam)
	if bobsTeam.Name != "Team" || bobsTeam.Color != "#d50000" || bobsTeam.Role != store.RoleWrite || bobsTeam.OwnerEmail != "alice@example.test" {
		t.Errorf("shared calendar after Bob's change: %+v", bobsTeam.Calendar)
	}
	if c := alice.calendars(); c[1].Name != "Team" || c[1].Color != "#33b679" {
		t.Errorf("Alice's calendar after Bob's change: %+v", c[1].Calendar)
	}

	alice.must("DELETE", shares+"/bob@example.test", nil, &sharing)
	if len(sharing.Shares) != 0 {
		t.Fatalf("shares after unsharing: %+v", sharing.Shares)
	}
	if c := bob.calendars(); len(c) != 1 || c[0].OwnerEmail != "bob@example.test" {
		t.Errorf("Bob's calendars after unsharing: %+v", c)
	}
	if code := bob.do("GET", eventPath(slot.ID, ""), nil, nil); code != http.StatusNotFound {
		t.Errorf("reading an event after unsharing: %d", code)
	}
	alice.must("DELETE", fmt.Sprintf("/api/calendars/%d", team.ID), nil, nil)
	if code := alice.do("GET", eventPath(plan.ID, ""), nil, nil); code != http.StatusNotFound {
		t.Errorf("reading an event of a deleted calendar: %d", code)
	}
}

func TestHolidayCalendars(t *testing.T) {
	e := newEnv(t, Options{})
	e.user("alice@example.test", false)
	alice := e.login("alice@example.test")

	var regions []holidays.Region
	alice.must("GET", "/api/holidays/regions", nil, &regions)
	if !slices.Contains(regions, holidays.Region{Code: "US", Name: "United States"}) {
		t.Fatalf("regions: %+v", regions)
	}
	var us calendarView
	alice.must("POST", "/api/calendars", map[string]string{"holiday_region": "US"}, &us)
	if us.Name != "Holidays in United States" || us.HolidayRegion != "US" || us.CanEdit {
		t.Fatalf("holiday calendar: %+v", us)
	}
	if code := alice.do("POST", "/api/calendars", map[string]string{"holiday_region": "US"}, nil); code != http.StatusConflict {
		t.Errorf("adding a holiday calendar twice: %d", code)
	}
	if code := alice.do("POST", "/api/calendars", map[string]string{"holiday_region": "XX"}, nil); code != http.StatusBadRequest {
		t.Errorf("adding an unknown holiday calendar: %d", code)
	}

	// A week seen from New York shows the holiday on its date.
	ny, _ := time.LoadLocation("America/New_York")
	from := time.Date(2030, 12, 22, 0, 0, 0, 0, ny)
	evs := alice.events(from, from.AddDate(0, 0, 7), "")
	if len(evs) != 1 || evs[0].Title != "Christmas Day" || !evs[0].Holiday || !evs[0].AllDay || evs[0].Busy || evs[0].ID != 0 ||
		!evs[0].Start.Equal(time.Date(2030, 12, 25, 0, 0, 0, 0, time.UTC)) || evs[0].UID != "holiday-us-20301225" || evs[0].CanEdit {
		t.Fatalf("holidays: %+v", evs)
	}
	def := alice.calendars()[0]
	if evs := alice.events(from, from.AddDate(0, 0, 7), fmt.Sprintf("&calendars=%d", def.ID)); len(evs) != 0 {
		t.Errorf("holidays of a hidden calendar: %+v", evs)
	}
	if code := alice.do("POST", "/api/calendar/events", map[string]any{"calendar_id": us.ID, "title": "x", "start": from}, nil); code != http.StatusForbidden {
		t.Errorf("adding an event to a holiday calendar: %d", code)
	}
	code, data, _ := alice.body("GET", fmt.Sprintf("/api/calendars/%d/export", us.ID), nil)
	if code != http.StatusOK || !bytes.Contains(data, []byte("SUMMARY:Christmas Day")) || !bytes.Contains(data, []byte("TRANSP:TRANSPARENT")) {
		t.Errorf("exported holidays: %d\n%s", code, data)
	}
}

func TestCalendarFeedExportImport(t *testing.T) {
	e := newEnv(t, Options{PublicURL: "https://mail.example.test/"})
	e.user("alice@example.test", false)
	alice := e.login("alice@example.test")
	def := alice.calendars()[0]
	start := time.Date(2030, 6, 3, 9, 0, 0, 0, time.UTC)
	alice.must("POST", "/api/calendar/events", map[string]any{"title": "Yoga", "description": "Bring a mat", "start": start,
		"end": start.Add(time.Hour), "time_zone": "Europe/London", "rrule": "RRULE:FREQ=WEEKLY;COUNT=4"}, nil)
	alice.must("POST", "/api/calendar/events", map[string]any{"title": "Trip", "start": "2030-07-01T00:00:00Z",
		"end": "2030-07-05T00:00:00Z", "all_day": true}, nil)

	feed := fmt.Sprintf("/api/calendars/%d/feed", def.ID)
	var sharing sharingView
	alice.must("POST", feed, map[string]bool{"enabled": true}, &sharing)
	path, found := strings.CutPrefix(sharing.FeedURL, "https://mail.example.test/ical/")
	if !found || !strings.HasSuffix(path, "/basic.ics") {
		t.Fatalf("feed address: %q", sharing.FeedURL)
	}
	path = "/ical/" + path
	anon := e.client()
	code, data, h := anon.body("GET", path, nil)
	if code != http.StatusOK || h.Get("Content-Type") != "text/calendar; charset=utf-8" || h.Get("Cache-Control") != "private, no-cache" ||
		!bytes.Contains(data, []byte("SUMMARY:Yoga")) || !bytes.Contains(data, []byte("RRULE:FREQ=WEEKLY;COUNT=4")) {
		t.Fatalf("feed: %d %v\n%s", code, h, data)
	}
	if c := alice.calendars(); !c[0].HasFeed {
		t.Errorf("calendar with a feed: %+v", c[0])
	}
	alice.must("POST", feed, map[string]bool{"enabled": false}, &sharing)
	if code, _, _ := anon.body("GET", path, nil); code != http.StatusNotFound || sharing.FeedURL != "" {
		t.Errorf("feed after turning it off: %d %q", code, sharing.FeedURL)
	}
	alice.must("POST", feed, map[string]bool{"enabled": true}, &sharing)
	if strings.Contains(sharing.FeedURL, path) {
		t.Errorf("feed address did not change: %q", sharing.FeedURL)
	}

	code, exported, h := alice.body("GET", fmt.Sprintf("/api/calendars/%d/export", def.ID), nil)
	if code != http.StatusOK || !strings.Contains(h.Get("Content-Disposition"), "Calendar.ics") || !bytes.Contains(exported, []byte("SUMMARY:Trip")) {
		t.Fatalf("export: %d %v\n%s", code, h, exported)
	}

	var imported, holidayCal calendarView
	alice.must("POST", "/api/calendars", map[string]string{"name": "Imported"}, &imported)
	alice.must("POST", "/api/calendars", map[string]string{"holiday_region": "GB"}, &holidayCal)
	importICS := func(calID int64, data []byte) (int, map[string]int) {
		t.Helper()
		code, body, _ := alice.body("POST", fmt.Sprintf("/api/calendars/%d/import", calID), data)
		var res map[string]int
		if code == http.StatusOK {
			if err := json.Unmarshal(body, &res); err != nil {
				t.Fatal(err)
			}
		}
		return code, res
	}
	if code, res := importICS(imported.ID, exported); code != http.StatusOK || res["added"] != 2 || res["updated"] != 0 || res["skipped"] != 0 {
		t.Fatalf("import: %d %v", code, res)
	}
	if code, res := importICS(imported.ID, exported); code != http.StatusOK || res["added"] != 0 || res["updated"] != 2 {
		t.Fatalf("importing again: %d %v", code, res)
	}
	evs := alice.events(start.Add(-time.Hour), start.AddDate(0, 2, 0), fmt.Sprintf("&calendars=%d", imported.ID))
	if got := occurrences(evs); !slices.Equal(got, []string{"Yoga Jun 3 09:00", "Yoga Jun 10 09:00", "Yoga Jun 17 09:00", "Yoga Jun 24 09:00", "Trip Jul 1 00:00"}) {
		t.Fatalf("imported events: %q", got)
	}
	if y, trip := evs[0], evs[4]; y.Description != "Bring a mat" || y.TimeZone != "Europe/London" || !y.Recurring ||
		!trip.AllDay || !trip.End.Equal(time.Date(2030, 7, 5, 0, 0, 0, 0, time.UTC)) || trip.Busy {
		t.Errorf("imported details: %+v %+v", y, trip)
	}

	// Events without a UID keep the one they get; meetings are not
	// replaced.
	var meeting eventView
	alice.must("POST", "/api/calendar/events", map[string]any{"calendar_id": imported.ID, "title": "Board meeting", "start": start,
		"guests": []map[string]string{{"email": "carol@remote.test"}}}, &meeting)
	ics := []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\n" +
		"BEGIN:VEVENT\r\nSUMMARY:No UID\r\nDTSTART:20300610T120000Z\r\nDTEND:20300610T130000Z\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nUID:" + meeting.UID + "\r\nSUMMARY:Hijacked\r\nDTSTART:20300603T090000Z\r\nDTEND:20300603T100000Z\r\nEND:VEVENT\r\n" +
		"END:VCALENDAR\r\n")
	if code, res := importICS(imported.ID, ics); code != http.StatusOK || res["added"] != 1 || res["skipped"] != 1 {
		t.Fatalf("import with a meeting: %d %v", code, res)
	}
	if code, res := importICS(imported.ID, ics); code != http.StatusOK || res["added"] != 0 || res["updated"] != 1 {
		t.Fatalf("importing an event without UID again: %d %v", code, res)
	}
	alice.must("GET", eventPath(meeting.ID, ""), nil, &meeting)
	if meeting.Title != "Board meeting" || len(meeting.Guests) != 1 {
		t.Errorf("meeting after import: %+v", meeting)
	}
	if code, _ := importICS(imported.ID, []byte("not a calendar")); code != http.StatusBadRequest {
		t.Errorf("importing garbage: %d", code)
	}
	if code, _ := importICS(holidayCal.ID, exported); code != http.StatusForbidden {
		t.Errorf("importing into a holiday calendar: %d", code)
	}
}

func TestDAVOrganizerScheduleAgentAndRange(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, Options{AllowInsecureAuth: true})
	alice := e.user("alice@example.test", false)
	c := e.dav(alice)
	calID, calPath := c.calendar(alice)
	data := vevent("organizer-agent", `
ORGANIZER;SCHEDULE-AGENT=CLIENT:mailto:alice@example.test
ATTENDEE:mailto:bob@example.test
DTSTART:20300311T140000Z
DTEND:20300311T150000Z
SUMMARY:Planning`)
	path := calPath + "organizer-agent.ics"
	c.want(http.StatusCreated, "PUT", path, data)
	rows, err := e.st.EventSeries(ctx, calID, "organizer-agent")
	if err != nil || len(rows) != 1 || rows[0].OrganizerScheduleAgent != "CLIENT" {
		t.Fatalf("stored organizer agent: %+v, %v", rows, err)
	}
	code, exported, _ := c.do("GET", path, "")
	if code != http.StatusOK || !strings.Contains(exported, "SCHEDULE-AGENT=CLIENT:mailto:alice@example.test") {
		t.Fatalf("CalDAV response lost organizer agent: %d\n%s", code, exported)
	}
	if q, err := e.st.ListQueue(ctx, alice.ID); err != nil || len(q) != 1 {
		t.Fatalf("organizer agent suppressed invitation to server-managed attendee: %+v, %v", q, err)
	}
	updated := strings.Replace(exported, ";SCHEDULE-AGENT=CLIENT:mailto:alice@example.test", ":mailto:alice@example.test", 1)
	if updated == exported {
		t.Fatalf("organizer agent was not removed from:\n%s", exported)
	}
	c.want(http.StatusNoContent, "PUT", path, updated)
	rows, err = e.st.EventSeries(ctx, calID, "organizer-agent")
	if err != nil || len(rows) != 1 || rows[0].OrganizerScheduleAgent != "" {
		t.Fatalf("updated organizer agent: %+v, %v", rows, err)
	}
	if q, err := e.st.ListQueue(ctx, alice.ID); err != nil || len(q) != 1 {
		t.Fatalf("changing only the organizer agent sent an invitation: %+v, %v", q, err)
	}

	rangeData := crlf(`BEGIN:VCALENDAR
VERSION:2.0
BEGIN:VEVENT
UID:range-event
DTSTART:20300304T140000Z
DTEND:20300304T150000Z
RRULE:FREQ=WEEKLY;COUNT=4
SUMMARY:Weekly
END:VEVENT
BEGIN:VEVENT
UID:range-event
RECURRENCE-ID;RANGE=THISANDFUTURE:20300311T140000Z
DTSTART:20300311T150000Z
DTEND:20300311T160000Z
SUMMARY:Shifted onward
END:VEVENT
END:VCALENDAR
`)
	code, body, _ := c.do("PUT", calPath+"range-event.ics", rangeData)
	if code != http.StatusForbidden || !strings.Contains(body, "recurrence ranges are not supported") {
		t.Fatalf("RANGE PUT: %d %s", code, body)
	}
	if rows, err := e.st.EventSeries(ctx, calID, "range-event"); err != nil || len(rows) != 0 {
		t.Fatalf("unsupported range was stored: %+v, %v", rows, err)
	}
}

func TestDAVReplyUsesOrganizerScheduleAgent(t *testing.T) {
	d := &davReq{r: httptest.NewRequest(http.MethodPut, "/", nil)}
	for _, tc := range []struct {
		organizerAgent string
		attendeeAgent  string
		wantReply      bool
	}{
		{"CLIENT", "SERVER", false},
		{"NONE", "SERVER", false},
		{"SERVER", "CLIENT", false},
		{"", "NONE", false},
		{"SERVER", "SERVER", true},
		{"", "", true},
	} {
		row := &store.CalendarEvent{OrganizerScheduleAgent: tc.organizerAgent, InvitedAs: "me@example.test",
			Guests: []store.EventGuest{{Email: "me@example.test", ScheduleAgent: tc.attendeeAgent}}}
		got := d.serverReplyRows([]*store.CalendarEvent{row})
		if (len(got) == 1) != tc.wantReply {
			t.Errorf("organizer agent %q, attendee agent %q: got %d replies, want %v",
				tc.organizerAgent, tc.attendeeAgent, len(got), tc.wantReply)
		}
	}
}

func TestDAVInvitationAnswerUsesIncomingAgents(t *testing.T) {
	d := &davReq{r: httptest.NewRequest(http.MethodPut, "/", nil)}
	for _, tc := range []struct {
		name, oldOrganizer, newOrganizer, oldAttendee, newAttendee string
		wantReply                                                  bool
	}{
		{"organizer disables", "", "CLIENT", "", "", false},
		{"organizer clears", "CLIENT", "", "", "", true},
		{"attendee disables", "", "", "", "NONE", false},
		{"attendee clears", "", "", "CLIENT", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := &store.CalendarEvent{Organizer: "alice@example.test", OrganizerScheduleAgent: tc.oldOrganizer,
				InvitedAs: "bob@example.test", Guests: []store.EventGuest{
					{Email: "bob@example.test", Status: store.PartNeedsAction, ScheduleAgent: tc.oldAttendee},
					{Email: "carol@example.test", ScheduleAgent: "CLIENT"},
				}}
			ev := &ical.Event{Organizer: &ical.Attendee{Email: "alice@example.test", ScheduleAgent: tc.newOrganizer},
				Attendees: []ical.Attendee{
					{Email: "bob@example.test", PartStat: ical.Accepted, ScheduleAgent: tc.newAttendee},
					{Email: "carol@example.test", ScheduleAgent: "NONE"},
				}}
			rows, replies, err := answerRows([]*store.CalendarEvent{before}, []*ical.Event{ev},
				func(addr string) bool { return addr == "bob@example.test" })
			if err != nil || len(rows) != 1 || len(replies) != 1 {
				t.Fatalf("answer: rows=%+v replies=%+v err=%v", rows, replies, err)
			}
			if rows[0].OrganizerScheduleAgent != tc.newOrganizer || rows[0].Guest("bob@example.test").ScheduleAgent != tc.newAttendee ||
				rows[0].Guest("carol@example.test").ScheduleAgent != "CLIENT" {
				t.Fatalf("incorrect agents after answer: %+v", rows[0])
			}
			if got := len(d.serverReplyRows(replies)) == 1; got != tc.wantReply {
				t.Fatalf("reply=%v, want %v", got, tc.wantReply)
			}
		})
	}
}

func TestDAVInvitationInstanceAgentChangeWithoutStatusChange(t *testing.T) {
	start := time.Date(2030, 3, 11, 14, 0, 0, 0, time.UTC)
	master := &store.CalendarEvent{Start: start, End: start.Add(time.Hour), RRule: "FREQ=DAILY;COUNT=3",
		Organizer: "alice@example.test", InvitedAs: "bob@example.test",
		Guests: []store.EventGuest{{Email: "bob@example.test", Status: store.PartAccepted, ScheduleAgent: "SERVER"}}}
	ev := &ical.Event{RecurrenceID: start.AddDate(0, 0, 1),
		Organizer: &ical.Attendee{Email: "alice@example.test", ScheduleAgent: "CLIENT"},
		Attendees: []ical.Attendee{{Email: "bob@example.test", PartStat: ical.Accepted}}}
	rows, replies, err := answerRows([]*store.CalendarEvent{master}, []*ical.Event{ev},
		func(addr string) bool { return addr == "bob@example.test" })
	if err != nil || len(rows) != 2 || len(replies) != 0 || rows[1].OrganizerScheduleAgent != "CLIENT" {
		t.Fatalf("instance agent update: rows=%+v replies=%+v err=%v", rows, replies, err)
	}
}

func TestDAVRejectsUnsupportedRecurrenceProperties(t *testing.T) {
	e := newEnv(t, Options{AllowInsecureAuth: true})
	user := e.user("alice@example.test", false)
	c := e.dav(user)
	calID, calPath := c.calendar(user)
	for _, property := range []string{"RDATE:20300318T140000Z", "EXRULE:FREQ=WEEKLY"} {
		t.Run(property, func(t *testing.T) {
			data := vevent("unsupported-recurrence", "\nDTSTART:20300311T140000Z\nDTEND:20300311T150000Z\n"+property)
			code, body, _ := c.do(http.MethodPut, calPath+"unsupported.ics", data)
			if code != http.StatusForbidden || !strings.Contains(body, "RDATE and EXRULE are not supported") {
				t.Fatalf("PUT: %d %s", code, body)
			}
			rows, err := e.st.EventSeries(context.Background(), calID, "unsupported-recurrence")
			if err != nil || len(rows) != 0 {
				t.Fatalf("unsupported recurrence was stored: %+v, %v", rows, err)
			}
		})
	}
}

func TestDAVInvitationAcceptanceHonorsOrganizerAgent(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, Options{AllowInsecureAuth: true})
	bob := e.user("bob@example.test", false)
	c := e.dav(bob)
	calID, calPath := c.calendar(bob)
	start := time.Date(2030, 3, 11, 14, 0, 0, 0, time.UTC)
	request := &ical.Calendar{Method: delivery.MethodRequest, Events: []*ical.Event{{
		UID: "client-organizer-invite", Summary: "Planning", Start: start, End: start.Add(time.Hour), Zone: "UTC",
		Organizer: &ical.Attendee{Email: "alice@example.test"},
		Attendees: []ical.Attendee{{Email: bob.Email, PartStat: ical.NeedsAction, ScheduleAgent: "SERVER"}},
	}}}
	row, err := e.d.ApplyRequest(ctx, bob, "alice@example.test", request, true)
	if err != nil || row == nil {
		t.Fatalf("adding invitation: %+v, %v", row, err)
	}
	row.OrganizerScheduleAgent = "CLIENT"
	if err := e.st.UpdateCalendarEvent(ctx, row); err != nil {
		t.Fatal(err)
	}
	objects, err := e.st.DAVEvents(ctx, calID, 0)
	if err != nil || len(objects) != 1 || objects[0].UID != row.UID {
		t.Fatalf("DAV invitation resource: %+v, %v", objects, err)
	}
	path := calPath + objects[0].Name
	code, exported, _ := c.do(http.MethodGet, path, "")
	if code != http.StatusOK || !strings.Contains(exported, "SCHEDULE-AGENT=CLIENT:mailto:alice@example.test") {
		t.Fatalf("invitation roundtrip lost organizer agent: %d\n%s", code, exported)
	}
	accepted := strings.Replace(exported, "PARTSTAT=NEEDS-ACTION", "PARTSTAT=ACCEPTED", 1)
	if accepted == exported {
		t.Fatalf("invitation has no attendee status to accept:\n%s", exported)
	}
	c.want(http.StatusNoContent, http.MethodPut, path, accepted)
	rows, err := e.st.EventSeries(ctx, calID, row.UID)
	if err != nil || len(rows) != 1 || rows[0].MyStatus() != store.PartAccepted {
		t.Fatalf("accepted invitation: %+v, %v", rows, err)
	}
	if q, err := e.st.ListQueue(ctx, bob.ID); err != nil || len(q) != 0 {
		t.Fatalf("server replied despite organizer CLIENT agent: %+v, %v", q, err)
	}
}

func TestDAVInvitationAcceptanceUpdatesOrganizerAgent(t *testing.T) {
	for _, tc := range []struct {
		name, oldAgent, newAgent string
		wantQueue                int
	}{
		{"client to server", "CLIENT", "", 1},
		{"server to client", "", "CLIENT", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t, Options{AllowInsecureAuth: true})
			bob := e.user("bob@example.test", false)
			c := e.dav(bob)
			calID, calPath := c.calendar(bob)
			start := time.Date(2030, 3, 11, 14, 0, 0, 0, time.UTC)
			request := &ical.Calendar{Method: delivery.MethodRequest, Events: []*ical.Event{{
				UID: "agent-change", Start: start, End: start.Add(time.Hour), Zone: "UTC",
				Organizer: &ical.Attendee{Email: "alice@example.test"},
				Attendees: []ical.Attendee{{Email: bob.Email, PartStat: ical.NeedsAction}},
			}}}
			row, err := e.d.ApplyRequest(ctx, bob, "alice@example.test", request, true)
			if err != nil || row == nil {
				t.Fatalf("adding invitation: %+v, %v", row, err)
			}
			row.OrganizerScheduleAgent = tc.oldAgent
			if err := e.st.UpdateCalendarEvent(ctx, row); err != nil {
				t.Fatal(err)
			}
			objects, err := e.st.DAVEvents(ctx, calID, 0)
			if err != nil || len(objects) != 1 {
				t.Fatalf("DAV invitation: %+v, %v", objects, err)
			}
			path := calPath + objects[0].Name
			code, exported, _ := c.do(http.MethodGet, path, "")
			if code != http.StatusOK {
				t.Fatalf("GET: %d", code)
			}
			accepted := strings.Replace(exported, "PARTSTAT=NEEDS-ACTION", "PARTSTAT=ACCEPTED", 1)
			if tc.oldAgent == "CLIENT" {
				accepted = strings.Replace(accepted, ";SCHEDULE-AGENT=CLIENT:mailto:alice@example.test", ":mailto:alice@example.test", 1)
			} else {
				accepted = strings.Replace(accepted, ":mailto:alice@example.test", ";SCHEDULE-AGENT=CLIENT:mailto:alice@example.test", 1)
			}
			c.want(http.StatusNoContent, http.MethodPut, path, accepted)
			rows, err := e.st.EventSeries(ctx, calID, row.UID)
			if err != nil || len(rows) != 1 || rows[0].MyStatus() != store.PartAccepted || rows[0].OrganizerScheduleAgent != tc.newAgent {
				t.Fatalf("updated invitation: %+v, %v", rows, err)
			}
			if q, err := e.st.ListQueue(ctx, bob.ID); err != nil || len(q) != tc.wantQueue {
				t.Fatalf("reply queue: %+v, %v; want %d", q, err, tc.wantQueue)
			}
		})
	}
}

func TestMeetingInvitations(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, Options{})
	aliceU := e.user("alice@example.test", false)
	bobU := e.user("bob@example.test", false)
	carolU := e.user("carol@example.test", false)
	alice, bob, carol := e.login("alice@example.test"), e.login("bob@example.test"), e.login("carol@example.test")

	start := time.Date(2030, 3, 11, 14, 0, 0, 0, time.UTC)
	guests := []map[string]any{{"email": "Bob@Example.test", "name": "Bob"}, {"email": "carol@example.test", "optional": true},
		{"email": "alice@example.test"}}
	var m eventView
	alice.must("POST", "/api/calendar/events", map[string]any{"title": "Planning", "location": "Room 4", "start": start,
		"end": start.Add(30 * time.Minute), "time_zone": "America/New_York", "guests": guests}, &m)
	if m.Organizer != "alice@example.test" || len(m.Guests) != 2 || m.Guests[0].Email != "bob@example.test" || m.Guests[0].Name != "Bob" ||
		!m.Guests[1].Optional || m.Guests[0].Status != store.PartNeedsAction || m.MyStatus != "" {
		t.Fatalf("meeting: %+v", m)
	}
	if code := alice.do("POST", "/api/calendar/events", map[string]any{"title": "x", "start": start,
		"guests": []map[string]string{{"email": "not an address"}}}, nil); code != http.StatusBadRequest {
		t.Errorf("inviting an invalid address: %d", code)
	}
	e.d.ProcessQueue(ctx)

	from, to := start.Add(-time.Hour), start.Add(3*time.Hour)
	evs := bob.events(from, to, "")
	if len(evs) != 1 || evs[0].Title != "Planning" || evs[0].MyStatus != store.PartNeedsAction || evs[0].InvitedAs != "bob@example.test" ||
		evs[0].Organizer != "alice@example.test" || evs[0].ID == m.ID || !evs[0].CanEdit {
		t.Fatalf("Bob's invitation: %+v", evs)
	}
	inv := evs[0]
	msgs := inbox(t, e, bobU)
	if len(msgs) != 1 || !strings.HasPrefix(msgs[0].Subject, "Invitation: Planning") {
		t.Fatalf("Bob's inbox: %+v", msgs)
	}
	firstInvite := msgs[0].ID
	if iv := bob.invite(firstInvite); iv == nil || iv.Method != "REQUEST" || iv.EventID != inv.ID || iv.MyStatus != store.PartNeedsAction ||
		!iv.CanRespond || iv.CanAdd || iv.Location != "Room 4" || iv.Organizer != "alice@example.test" || iv.When == "" {
		t.Fatalf("invitation card: %+v", iv)
	}

	// Bob accepts in the calendar, Carol from the message.
	var answered eventView
	bob.must("POST", eventPath(inv.ID, "/rsvp"), map[string]string{"status": store.PartAccepted, "comment": "See you there"}, &answered)
	if answered.MyStatus != store.PartAccepted {
		t.Fatalf("Bob's answer: %+v", answered)
	}
	if code := bob.do("POST", eventPath(inv.ID, "/rsvp"), map[string]string{"status": "maybe"}, nil); code != http.StatusBadRequest {
		t.Errorf("answering maybe: %d", code)
	}
	if code := alice.do("POST", eventPath(m.ID, "/rsvp"), map[string]string{"status": store.PartAccepted}, nil); code != http.StatusBadRequest {
		t.Errorf("answering one's own meeting: %d", code)
	}
	cmsgs := inbox(t, e, carolU)
	var iv inviteView
	carol.must("POST", fmt.Sprintf("/api/messages/%d/invite", cmsgs[0].ID), map[string]string{"status": store.PartTentative}, &iv)
	if iv.MyStatus != store.PartTentative || iv.EventID == 0 || iv.CanAdd {
		t.Fatalf("Carol's answer: %+v", iv)
	}
	e.d.ProcessQueue(ctx)
	alice.must("GET", eventPath(m.ID, ""), nil, &m)
	if guestStatus(&m, "bob@example.test") != store.PartAccepted || guestStatus(&m, "carol@example.test") != store.PartTentative {
		t.Fatalf("answers in Alice's meeting: %+v", m.Guests)
	}
	replies := inbox(t, e, aliceU)
	if len(replies) != 2 {
		t.Fatalf("Alice's inbox: %+v", replies)
	}
	for _, msg := range replies {
		iv := alice.invite(msg.ID)
		if iv == nil || iv.Method != "REPLY" || iv.EventID != m.ID || iv.CanRespond || iv.CanAdd ||
			(iv.ReplyFrom != "bob@example.test" && iv.ReplyFrom != "carol@example.test") {
			t.Errorf("reply card: %+v", iv)
		}
		if iv != nil && iv.ReplyFrom == "bob@example.test" && (iv.ReplyStatus != store.PartAccepted || iv.Comment != "See you there") {
			t.Errorf("Bob's reply card: %+v", iv)
		}
	}
	reply := &ical.Event{UID: m.UID, Organizer: &ical.Attendee{Email: "alice@example.test"},
		Attendees: []ical.Attendee{{Email: "bob@example.test", PartStat: ical.Accepted}}}
	raw, err := (&email.Outgoing{From: email.Address{Address: "bob@example.test"},
		To: []email.Address{{Address: "alice@example.test"}}, Subject: "Reply without start",
		Text: "Reply", Calendar: (&ical.Calendar{Method: "REPLY", Events: []*ical.Event{reply}}).Encode(),
		CalendarMethod: "REPLY"}).Build(false)
	if err != nil {
		t.Fatal(err)
	}
	noStartReply, err := e.api.inviteFor(ctx, aliceU, raw, email.Parse(raw))
	if err != nil {
		t.Fatal(err)
	}
	if noStartReply == nil || noStartReply.EventID != m.ID || !noStartReply.Start.Equal(start) {
		t.Errorf("reply without DTSTART did not use stored meeting date: %+v", noStartReply)
	}

	// Moving the meeting asks the guests again.
	alice.must("PUT", eventPath(m.ID, ""), map[string]any{"title": "Planning", "location": "Room 4", "start": start.Add(time.Hour),
		"end": start.Add(90 * time.Minute), "time_zone": "America/New_York", "guests": guests}, &m)
	if guestStatus(&m, "bob@example.test") != store.PartNeedsAction {
		t.Fatalf("guests after moving: %+v", m.Guests)
	}
	e.d.ProcessQueue(ctx)
	bob.must("GET", eventPath(inv.ID, ""), nil, &inv)
	if !inv.Start.Equal(start.Add(time.Hour)) || inv.MyStatus != store.PartNeedsAction {
		t.Fatalf("Bob's invitation after moving: %+v", inv)
	}
	if iv := bob.invite(firstInvite); iv == nil || !iv.Outdated || iv.CanRespond {
		t.Errorf("outdated invitation card: %+v", iv)
	}
	// Guests only choose whether invitations show as busy.
	bob.must("PUT", eventPath(inv.ID, ""), map[string]any{"title": "Hijacked", "start": start, "busy": false}, &inv)
	if inv.Title != "Planning" || inv.Busy || !inv.Start.Equal(start.Add(time.Hour)) {
		t.Errorf("Bob's invitation after his change: %+v", inv)
	}

	// Deleting the invitation declines it; deleting the meeting cancels it.
	bob.must("DELETE", eventPath(inv.ID, ""), nil, nil)
	e.d.ProcessQueue(ctx)
	alice.must("GET", eventPath(m.ID, ""), nil, &m)
	if guestStatus(&m, "bob@example.test") != store.PartDeclined {
		t.Errorf("Bob's answer after deleting: %+v", m.Guests)
	}
	alice.must("DELETE", eventPath(m.ID, ""), nil, nil)
	e.d.ProcessQueue(ctx)
	if evs := carol.events(from, to, ""); len(evs) != 1 || evs[0].Status != store.EventCancelled {
		t.Errorf("Carol's copy after cancelling: %+v", evs)
	}
	if evs := bob.events(from, to, ""); len(evs) != 0 {
		t.Errorf("Bob's calendar after cancelling: %+v", evs)
	}
}

func TestRecurringInvitationAnswers(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, Options{})
	e.user("alice@example.test", false)
	e.user("bob@example.test", false)
	alice, bob := e.login("alice@example.test"), e.login("bob@example.test")
	start := time.Date(2030, 3, 4, 14, 0, 0, 0, time.UTC)
	alice.must("POST", "/api/calendar/events", map[string]any{"title": "Weekly", "start": start, "end": start.Add(time.Hour),
		"rrule": "FREQ=WEEKLY;COUNT=3", "guests": []map[string]string{{"email": "bob@example.test"}}}, nil)
	e.d.ProcessQueue(ctx)
	from, to := start.Add(-time.Hour), start.AddDate(0, 0, 21)
	answers := func(step string, want ...string) []*eventView {
		t.Helper()
		evs := bob.events(from, to, "")
		got := make([]string, 0, len(evs))
		for _, v := range evs {
			got = append(got, v.MyStatus)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s:\n got %q\nwant %q", step, got, want)
		}
		return evs
	}
	evs := answers("invited", store.PartNeedsAction, store.PartNeedsAction, store.PartNeedsAction)

	// Bob declines the second meeting only, which changes that instance.
	bob.must("POST", eventPath(evs[1].ID, "/rsvp"+instanceQuery("this", *evs[1].Instance)), map[string]string{"status": store.PartDeclined}, nil)
	evs = answers("one declined", store.PartNeedsAction, store.PartDeclined, store.PartNeedsAction)
	changed := evs[1].ID
	bob.must("POST", eventPath(changed, "/rsvp?scope=this"), map[string]string{"status": store.PartTentative}, nil)
	answers("changed instance answered", store.PartNeedsAction, store.PartTentative, store.PartNeedsAction)
	// Answering all of them from the changed instance answers the series.
	bob.must("POST", eventPath(changed, "/rsvp?scope=all"), map[string]string{"status": store.PartAccepted}, nil)
	answers("all accepted", store.PartAccepted, store.PartAccepted, store.PartAccepted)
}

func TestRecurringEventScopes(t *testing.T) {
	e := newEnv(t, Options{})
	e.user("alice@example.test", false)
	alice := e.login("alice@example.test")
	ny, _ := time.LoadLocation("America/New_York")
	first := time.Date(2030, 3, 4, 9, 0, 0, 0, ny) // a Monday before daylight saving time
	var s eventView
	alice.must("POST", "/api/calendar/events", map[string]any{"title": "Standup", "start": first, "end": first.Add(15 * time.Minute),
		"time_zone": "America/New_York", "rrule": "FREQ=WEEKLY;COUNT=6"}, &s)
	if !s.Recurring || !strings.Contains(s.RRule, "COUNT=6") || s.Repeat == "" || s.Instance != nil {
		t.Fatalf("series: %+v", s)
	}
	from, to := time.Date(2030, 3, 1, 0, 0, 0, 0, time.UTC), time.Date(2030, 5, 1, 0, 0, 0, 0, time.UTC)
	check := func(step string, want ...string) {
		t.Helper()
		if got := occurrences(alice.events(from, to, "")); !slices.Equal(got, want) {
			t.Fatalf("%s:\n got %q\nwant %q", step, got, want)
		}
	}
	// 9am in New York throughout.
	check("series", "Standup Mar 4 14:00", "Standup Mar 11 13:00", "Standup Mar 18 13:00", "Standup Mar 25 13:00",
		"Standup Apr 1 13:00", "Standup Apr 8 13:00")

	mar11 := time.Date(2030, 3, 11, 13, 0, 0, 0, time.UTC)
	var one eventView
	alice.must("GET", eventPath(s.ID, "?instance="+mar11.Format(time.RFC3339)), nil, &one)
	if one.Instance == nil || !one.Instance.Equal(mar11) || !one.Start.Equal(mar11) || one.ID != s.ID {
		t.Fatalf("instance: %+v", one)
	}
	if code := alice.do("GET", eventPath(s.ID, "?instance=2030-03-11T14:00:00Z"), nil, nil); code != http.StatusNotFound {
		t.Errorf("reading an instance that does not exist: %d", code)
	}
	if code := alice.do("PUT", eventPath(s.ID, "?scope=some"), map[string]any{"title": "x", "start": first}, nil); code != http.StatusBadRequest {
		t.Errorf("unknown scope: %d", code)
	}

	// One instance moves two hours later.
	late := mar11.Add(2 * time.Hour)
	alice.must("PUT", eventPath(s.ID, instanceQuery("this", mar11)), map[string]any{"title": "Standup (late)", "start": late,
		"end": late.Add(15 * time.Minute), "time_zone": "America/New_York"}, &one)
	if one.ID == s.ID || one.Instance == nil || !one.Instance.Equal(mar11) || !one.Recurring {
		t.Fatalf("changed instance: %+v", one)
	}
	if code := alice.do("PUT", eventPath(s.ID, instanceQuery("this", mar11.AddDate(0, 0, 7))), map[string]any{"title": "x",
		"start": "2030-03-18T00:00:00Z", "all_day": true}, nil); code != http.StatusBadRequest {
		t.Errorf("making one instance all-day: %d", code)
	}
	check("one instance changed", "Standup Mar 4 14:00", "Standup (late) Mar 11 15:00", "Standup Mar 18 13:00",
		"Standup Mar 25 13:00", "Standup Apr 1 13:00", "Standup Apr 8 13:00")

	// From March 25 on the series is renamed; the new one keeps the count.
	mar25 := time.Date(2030, 3, 25, 13, 0, 0, 0, time.UTC)
	var next eventView
	alice.must("PUT", eventPath(s.ID, instanceQuery("following", mar25)), map[string]any{"title": "Sync", "start": mar25,
		"end": mar25.Add(15 * time.Minute), "time_zone": "America/New_York", "rrule": "FREQ=WEEKLY;COUNT=6"}, &next)
	if next.ID == s.ID || next.UID == s.UID || next.Instance == nil || !next.Instance.Equal(mar25) || !strings.Contains(next.RRule, "COUNT=3") {
		t.Fatalf("following series: %+v", next)
	}
	check("following renamed", "Standup Mar 4 14:00", "Standup (late) Mar 11 15:00", "Standup Mar 18 13:00",
		"Sync Mar 25 13:00", "Sync Apr 1 13:00", "Sync Apr 8 13:00")

	// Renaming the first series keeps the title the instance has.
	alice.must("GET", eventPath(s.ID, ""), nil, &s)
	rule := s.RRule
	alice.must("PUT", eventPath(s.ID, ""), map[string]any{"title": "Daily standup", "start": first, "end": first.Add(15 * time.Minute),
		"time_zone": "America/New_York", "rrule": rule}, &s)
	check("series renamed", "Daily standup Mar 4 14:00", "Standup (late) Mar 11 15:00", "Daily standup Mar 18 13:00",
		"Sync Mar 25 13:00", "Sync Apr 1 13:00", "Sync Apr 8 13:00")

	apr1 := time.Date(2030, 4, 1, 13, 0, 0, 0, time.UTC)
	alice.must("DELETE", eventPath(next.ID, instanceQuery("this", apr1)), nil, nil)
	alice.must("DELETE", eventPath(s.ID, instanceQuery("following", mar11.AddDate(0, 0, 7))), nil, nil)
	check("instances deleted", "Daily standup Mar 4 14:00", "Standup (late) Mar 11 15:00", "Sync Mar 25 13:00", "Sync Apr 8 13:00")

	// Dragging an instance a day later moves the series along.
	alice.must("GET", eventPath(s.ID, ""), nil, &s)
	tue := first.AddDate(0, 0, 1)
	alice.must("PUT", eventPath(s.ID, instanceQuery("all", first)), map[string]any{"title": "Daily standup", "start": tue,
		"end": tue.Add(15 * time.Minute), "time_zone": "America/New_York", "rrule": s.RRule}, &s)
	check("series moved", "Daily standup Mar 5 14:00", "Standup (late) Mar 11 15:00", "Sync Mar 25 13:00", "Sync Apr 8 13:00")

	alice.must("DELETE", eventPath(s.ID, ""), nil, nil)
	check("series deleted", "Sync Mar 25 13:00", "Sync Apr 8 13:00")
}

func TestOutOfOfficeEvents(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, Options{})
	e.user("alice@example.test", false)
	bobU := e.user("bob@example.test", false)
	alice, bob := e.login("alice@example.test"), e.login("bob@example.test")

	// Bob invites Alice to a meeting in three days.
	day := time.Now().UTC().Truncate(time.Hour).Add(72 * time.Hour)
	var meet eventView
	bob.must("POST", "/api/calendar/events", map[string]any{"title": "Review", "start": day.Add(2 * time.Hour),
		"end": day.Add(3 * time.Hour), "guests": []map[string]string{{"email": "alice@example.test"}}}, &meet)
	e.d.ProcessQueue(ctx)
	if evs := alice.events(day, day.Add(24*time.Hour), ""); len(evs) != 1 || evs[0].MyStatus != store.PartNeedsAction {
		t.Fatalf("Alice's invitation: %+v", evs)
	}

	// Going out of office declines it, with the message.
	var oof eventView
	alice.must("POST", "/api/calendar/events", map[string]any{"kind": store.KindOutOfOffice, "title": "Vacation", "start": day,
		"end": day.Add(48 * time.Hour), "oof_decline": store.DeclineAll, "oof_message": "I am away", "oof_reply": true}, &oof)
	if oof.Kind != store.KindOutOfOffice || oof.OOFDecline != store.DeclineAll || oof.OOFMessage != "I am away" || !oof.OOFReply || !oof.Busy {
		t.Fatalf("out-of-office event: %+v", oof)
	}
	evs := alice.events(day, day.Add(24*time.Hour), "")
	if len(evs) != 2 || evs[0].ID != oof.ID || evs[1].Title != "Review" || evs[1].MyStatus != store.PartDeclined {
		t.Fatalf("Alice's calendar out of office: %+v", evs)
	}
	e.d.ProcessQueue(ctx)
	bob.must("GET", eventPath(meet.ID, ""), nil, &meet)
	if guestStatus(&meet, "alice@example.test") != store.PartDeclined {
		t.Errorf("Alice's answer: %+v", meet.Guests)
	}
	if msgs := inbox(t, e, bobU); len(msgs) != 1 {
		t.Errorf("Bob's inbox: %+v", msgs)
	} else if iv := bob.invite(msgs[0].ID); iv == nil || iv.Method != "REPLY" || iv.ReplyStatus != store.PartDeclined || iv.Comment != "I am away" {
		t.Errorf("decline card: %+v", iv)
	}

	// Only Alice changes her out-of-office events.
	def := alice.calendars()[0]
	alice.must("PUT", fmt.Sprintf("/api/calendars/%d/shares", def.ID), map[string]string{"email": "bob@example.test", "role": store.RoleWrite}, nil)
	var seen eventView
	bob.must("GET", eventPath(oof.ID, ""), nil, &seen)
	if seen.CanEdit || seen.OOFMessage != "I am away" {
		t.Errorf("out-of-office event seen by Bob: %+v", seen)
	}
	if code := bob.do("PUT", eventPath(oof.ID, ""), map[string]any{"title": "Back early", "start": day}, nil); code != http.StatusForbidden {
		t.Errorf("changing somebody's out-of-office event: %d", code)
	}
	if code := bob.do("DELETE", eventPath(oof.ID, ""), nil, nil); code != http.StatusForbidden {
		t.Errorf("deleting somebody's out-of-office event: %d", code)
	}
}

func TestInvitationInMessage(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, Options{})
	bobU := e.user("bob@example.test", false)
	bob := e.login("bob@example.test")
	start := time.Date(2030, 9, 2, 16, 0, 0, 0, time.UTC)
	// receive delivers a message from Olivia. Unless the From address is
	// verified, nothing in it is added to the calendar by itself.
	receive := func(method string, spam, verified bool, ev *ical.Event) *store.Message {
		t.Helper()
		out := &email.Outgoing{From: email.Address{Name: "Olivia", Address: "olivia@remote.test"}, To: []email.Address{{Address: "bob@example.test"}},
			Subject: ev.Summary, Text: "Join us", Calendar: (&ical.Calendar{Method: method, Events: []*ical.Event{ev}}).Encode(), CalendarMethod: method}
		raw, err := out.Build(false)
		if err != nil {
			t.Fatal(err)
		}
		m, err := e.d.DeliverLocal(ctx, bobU, &delivery.Inbound{Raw: raw, MailFrom: "olivia@remote.test", Spam: spam, FromVerified: verified})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	invitation := func(uid, title string, at time.Time) *ical.Event {
		return &ical.Event{UID: uid, Summary: title, Start: at, End: at.Add(time.Hour), Zone: "Europe/Berlin", Status: "CONFIRMED",
			Organizer: &ical.Attendee{Email: "olivia@remote.test", Name: "Olivia"},
			Attendees: []ical.Attendee{{Email: "bob@example.test", PartStat: ical.NeedsAction, RSVP: true}}}
	}

	m := receive("REQUEST", false, false, invitation("launch-1@remote.test", "Launch", start))
	iv := bob.invite(m.ID)
	if iv == nil || iv.Method != "REQUEST" || iv.EventID != 0 || !iv.CanAdd || !iv.CanRespond || iv.OrganizerName != "Olivia" ||
		iv.TimeZone != "Europe/Berlin" || !iv.Start.Equal(start) || !strings.Contains(iv.When, "2030") {
		t.Fatalf("invitation card: %+v", iv)
	}
	window := func(at time.Time) []*eventView { return bob.events(at.Add(-time.Hour), at.Add(3*time.Hour), "") }
	if evs := window(start); len(evs) != 0 {
		t.Fatalf("calendar before adding: %+v", evs)
	}
	var added inviteView
	bob.must("POST", fmt.Sprintf("/api/messages/%d/invite", m.ID), map[string]string{"status": store.PartAccepted, "comment": "Count me in"}, &added)
	if added.EventID == 0 || added.MyStatus != store.PartAccepted || added.CanAdd || !added.CanRespond {
		t.Fatalf("card after accepting: %+v", added)
	}
	if evs := window(start); len(evs) != 1 || evs[0].Title != "Launch" || evs[0].MyStatus != store.PartAccepted || evs[0].Organizer != "olivia@remote.test" {
		t.Fatalf("calendar after accepting: %+v", evs)
	}
	if q, err := e.st.ListQueue(ctx, bobU.ID); err != nil || len(q) != 1 || !strings.HasPrefix(q[0].Subject, "Accepted: Launch") {
		t.Errorf("reply to the organizer: %+v %v", q, err)
	}

	// A published event is added without an organizer.
	concert := &ical.Event{UID: "concert-7@remote.test", Summary: "Concert", Start: start.AddDate(0, 0, 1),
		End: start.AddDate(0, 0, 1).Add(2 * time.Hour), Zone: "UTC", Status: "CONFIRMED"}
	pm := receive("PUBLISH", false, false, concert)
	if iv := bob.invite(pm.ID); iv == nil || iv.Method != "PUBLISH" || !iv.CanAdd || iv.CanRespond {
		t.Fatalf("published event card: %+v", iv)
	}
	var published inviteView
	bob.must("POST", fmt.Sprintf("/api/messages/%d/invite", pm.ID), map[string]string{}, &published)
	if published.EventID == 0 || published.CanAdd {
		t.Fatalf("card after adding: %+v", published)
	}
	if evs := window(concert.Start); len(evs) != 1 || evs[0].Title != "Concert" || evs[0].Organizer != "" || !evs[0].CanEdit {
		t.Fatalf("calendar after adding: %+v", evs)
	}

	// Invitations in spam are not shown.
	sm := receive("REQUEST", true, false, invitation("phish@remote.test", "Free money", start.AddDate(0, 0, 2)))
	if iv := bob.invite(sm.ID); iv != nil {
		t.Errorf("card of an invitation in spam: %+v", iv)
	}
	if code := bob.do("POST", fmt.Sprintf("/api/messages/%d/invite", sm.ID), map[string]string{}, nil); code != http.StatusBadRequest {
		t.Errorf("adding an invitation in spam: %d", code)
	}

	// Cancellations may leave out when the event takes place; the card
	// shows the time in the calendar then. It says the event is cancelled
	// there only once the cancellation is applied, which takes a verified
	// organizer.
	olivia := &ical.Attendee{Email: "olivia@remote.test", Name: "Olivia"}
	cancelLaunch := &ical.Event{UID: "launch-1@remote.test", Summary: "Launch", Sequence: 1, Status: "CANCELLED",
		Organizer: olivia, Attendees: []ical.Attendee{{Email: "bob@example.test"}}}
	cm := receive("CANCEL", false, false, cancelLaunch)
	iv = bob.invite(cm.ID)
	if iv == nil || iv.Method != "CANCEL" || !iv.Cancelled || iv.EventID != added.EventID || iv.EventCancelled || !iv.Start.Equal(start) ||
		!iv.End.Equal(start.Add(time.Hour)) || iv.AllDay || iv.TimeZone != "Europe/Berlin" || !strings.Contains(iv.When, "Mon Sep 2, 2030") {
		t.Fatalf("card of a cancellation not applied: %+v", iv)
	}
	if evs := window(start); len(evs) != 1 || evs[0].Status != store.EventConfirmed {
		t.Fatalf("calendar after a cancellation not applied: %+v", evs)
	}
	vm := receive("CANCEL", false, true, cancelLaunch)
	if evs := window(start); len(evs) != 1 || evs[0].Status != store.EventCancelled {
		t.Fatalf("calendar after a verified cancellation: %+v", evs)
	}
	for _, id := range []int64{cm.ID, vm.ID} {
		if iv := bob.invite(id); iv == nil || !iv.Cancelled || !iv.EventCancelled || !iv.Start.Equal(start) {
			t.Errorf("card of cancellation %d once applied: %+v", id, iv)
		}
	}

	// A cancelled instance is deleted from its series.
	standup := invitation("standup-3@remote.test", "Standup", start.AddDate(0, 0, 3))
	standup.RRule = "FREQ=WEEKLY;COUNT=4"
	var joined inviteView
	bob.must("POST", fmt.Sprintf("/api/messages/%d/invite", receive("REQUEST", false, false, standup).ID), map[string]string{"status": store.PartAccepted}, &joined)
	if joined.EventID == 0 || joined.Repeat == "" {
		t.Fatalf("card after joining a series: %+v", joined)
	}
	second := standup.Start.AddDate(0, 0, 7)
	om := receive("CANCEL", false, true, &ical.Event{UID: standup.UID, Summary: "Standup", Sequence: 1, RecurrenceID: second,
		Status: "CANCELLED", Organizer: olivia, Attendees: []ical.Attendee{{Email: "bob@example.test"}}})
	if evs := window(second); len(evs) != 0 {
		t.Fatalf("calendar after cancelling an instance: %+v", evs)
	}
	if evs := window(second.AddDate(0, 0, 7)); len(evs) != 1 || evs[0].Title != "Standup" {
		t.Fatalf("next instance: %+v", evs)
	}
	if iv := bob.invite(om.ID); iv == nil || !iv.Cancelled || !iv.EventCancelled || iv.EventID != joined.EventID || !iv.Start.Equal(second) ||
		!iv.End.Equal(second.Add(time.Hour)) || iv.Repeat != "" || !strings.Contains(iv.When, "Thu Sep 12, 2030") {
		t.Fatalf("card of a cancelled instance: %+v", iv)
	}
}
