package api

import (
	"context"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charles2ke/TitoMail/internal/store"
)

// davClient is a calendar and contacts app.
type davClient struct {
	e          *env
	user, pass string
	home       string
}

func (e *env) dav(u *store.User) *davClient {
	return &davClient{e: e, user: u.Email, pass: "correct horse", home: davRoot + strconv.FormatInt(u.ID, 10) + "/"}
}

func (c *davClient) do(method, path, body string, headers ...string) (int, string, http.Header) {
	c.e.t.Helper()
	req, err := http.NewRequest(method, c.e.srv.URL+path, strings.NewReader(body))
	if err != nil {
		c.e.t.Fatal(err)
	}
	if c.user != "" {
		req.SetBasicAuth(c.user, c.pass)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := hc.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data), resp.Header
}

// want sends a request that must be answered with the status.
func (c *davClient) want(status int, method, path, body string, headers ...string) string {
	c.e.t.Helper()
	code, data, _ := c.do(method, path, body, headers...)
	if code != status {
		c.e.t.Fatalf("%s %s: status %d, want %d: %s", method, path, code, status, data)
	}
	return data
}

func (c *davClient) etag(path string) string {
	c.e.t.Helper()
	code, _, h := c.do("GET", path, "")
	if code != 200 {
		c.e.t.Fatalf("GET %s: status %d", path, code)
	}
	return h.Get("ETag")
}

var (
	reToken = regexp.MustCompile(`<D:sync-token>([^<]+)</D:sync-token></D:multistatus>`)
	reHref  = regexp.MustCompile(`<D:response><D:href>([^<]+)</D:href>`)
	reStamp = regexp.MustCompile(`(?m)^(DTSTAMP|LAST-MODIFIED|CREATED):.*$`)
)

// sync returns the items changed since the token, the deleted ones and the
// new token.
func (c *davClient) sync(coll, token string) (changed, gone []string, next string) {
	c.e.t.Helper()
	out := c.want(207, "REPORT", coll, `<sync-collection xmlns="DAV:"><sync-token>`+token+
		`</sync-token><sync-level>1</sync-level><prop><getetag/></prop></sync-collection>`)
	for _, r := range strings.Split(out, "</D:response>") {
		if m := reHref.FindStringSubmatch(r); m != nil {
			if strings.Contains(r, " 404 ") {
				gone = append(gone, m[1])
			} else {
				changed = append(changed, m[1])
			}
		}
	}
	m := reToken.FindStringSubmatch(out)
	if m == nil {
		c.e.t.Fatalf("no sync token in %s", out)
	}
	return changed, gone, m[1]
}

func crlf(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

func vevent(uid, props string) string {
	return crlf("BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:-//Phone//EN\nBEGIN:VEVENT\nUID:" + uid +
		"\nDTSTAMP:20300101T000000Z\n" + strings.TrimSpace(props) + "\nEND:VEVENT\nEND:VCALENDAR\n")
}

func vcard(uid, props string) string {
	return crlf("BEGIN:VCARD\nVERSION:3.0\nUID:" + uid + "\n" + strings.TrimSpace(props) + "\nEND:VCARD\n")
}

func contains(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Errorf("missing %q in:\n%s", p, s)
		}
	}
}

func lacks(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if strings.Contains(s, p) {
			t.Errorf("unexpected %q in:\n%s", p, s)
		}
	}
}

// calendar returns the ID and path of the user's default calendar.
func (c *davClient) calendar(u *store.User) (int64, string) {
	c.e.t.Helper()
	id, err := c.e.st.DefaultCalendarID(context.Background(), u.ID)
	if err != nil {
		c.e.t.Fatal(err)
	}
	return id, calendarHref(c.home, id)
}

func TestDAVSignInAndDiscovery(t *testing.T) {
	e := newEnv(t, Options{})
	ann := e.user("ann@example.test", false)
	bob := e.user("bob@example.test", false)
	c := e.dav(ann)

	c.want(http.StatusForbidden, "PROPFIND", davRoot, "", "Depth", "0")
	e.api.opts.AllowInsecureAuth = true

	if code, _, h := c.do("GET", "/.well-known/caldav", ""); code != 301 || h.Get("Location") != davRoot {
		t.Errorf("well-known: %d %q", code, h.Get("Location"))
	}
	c.want(301, "PROPFIND", "/.well-known/carddav", "")
	anon := &davClient{e: e}
	if code, _, h := anon.do("PROPFIND", davRoot, "", "Depth", "0"); code != 401 || !strings.HasPrefix(h.Get("WWW-Authenticate"), "Basic") {
		t.Errorf("anonymous: %d %v", code, h)
	}
	if code, _, h := anon.do("OPTIONS", davRoot, ""); code != 200 || !strings.Contains(h.Get("DAV"), "calendar-access") || !strings.Contains(h.Get("DAV"), "addressbook") {
		t.Errorf("OPTIONS: %d %v", code, h)
	}

	contains(t, c.want(207, "PROPFIND", davRoot, `<propfind xmlns="DAV:"><prop><current-user-principal/></prop></propfind>`, "Depth", "0"),
		"<D:current-user-principal><D:href>"+c.home+"</D:href>")
	out := c.want(207, "PROPFIND", c.home, `<propfind xmlns="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:a="urn:ietf:params:xml:ns:carddav"><prop>
		<c:calendar-home-set/><a:addressbook-home-set/><c:calendar-user-address-set/><x xmlns="urn:none"/></prop></propfind>`, "Depth", "0")
	contains(t, out, c.home+"calendars/", c.home+"contacts/", "mailto:ann@example.test", `<x xmlns="urn:none"/></D:prop><D:status>HTTP/1.1 404`)
	_, cal := c.calendar(ann)
	contains(t, c.want(207, "PROPFIND", c.home+"calendars/", "", "Depth", "1"), cal, "<C:calendar/>", "<S:getctag>", "schedule-inbox")
	contains(t, c.want(207, "PROPFIND", c.home+"contacts/", "", "Depth", "1"), c.home+"contacts/book/", "<A:addressbook/>")
	c.want(403, "PROPFIND", c.home, "", "Depth", "infinity")
	c.want(400, "PROPFIND", c.home, "<propfind", "Depth", "0")

	// Other users' trees do not exist.
	c.want(404, "PROPFIND", e.dav(bob).home, "", "Depth", "1")
	id, _ := e.dav(bob).calendar(bob)
	c.want(404, "PROPFIND", calendarHref(c.home, id), "", "Depth", "1")

	// With two-factor authentication on, only app passwords work.
	web := e.login(ann.Email)
	enable2FA(t, web)
	c.want(401, "PROPFIND", c.home, "", "Depth", "0")
	var app struct{ Secret string }
	web.must("POST", "/api/account/app-passwords", map[string]string{"name": "Phone", "password": testPassword}, &app)
	c.pass = app.Secret
	c.want(207, "PROPFIND", c.home, "", "Depth", "0")
}

func TestDAVEventsSyncBothWays(t *testing.T) {
	e := newEnv(t, Options{AllowInsecureAuth: true})
	ann := e.user("ann@example.test", false)
	c, web := e.dav(ann), e.login("ann@example.test")
	calID, cal := c.calendar(ann)
	from, to := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2030, 3, 1, 0, 0, 0, 0, time.UTC)
	_, _, token := c.sync(cal, "")

	// From the app to the web interface.
	path := cal + "phone-1.ics"
	c.want(201, "PUT", path, vevent("phone-1", `
DTSTART:20300107T090000Z
DTEND:20300107T100000Z
RRULE:FREQ=DAILY;COUNT=3
SUMMARY:Standup
LOCATION:Room 1
GEO:52.5;13.4
CATEGORIES:Work
BEGIN:VALARM
ACTION:DISPLAY
DESCRIPTION:Soon
TRIGGER:-PT10M
END:VALARM`), "If-None-Match", "*")
	evs := web.events(from, to, "")
	if len(evs) != 3 || evs[0].Title != "Standup" {
		t.Fatalf("events: %+v", evs)
	}
	changed, gone, token := c.sync(cal, token)
	if len(changed) != 1 || changed[0] != path || len(gone) != 0 {
		t.Fatalf("sync: %v %v", changed, gone)
	}
	c.want(412, "PUT", path, vevent("phone-1", "DTSTART:20300107T090000Z"), "If-None-Match", "*")
	c.want(409, "PUT", cal+"other.ics", vevent("phone-1", "DTSTART:20300107T090000Z\nSUMMARY:x"))

	// From the web interface to the app: alarms and unknown properties stay.
	old := c.etag(path)
	edit := func(ev *eventView, scope, title, location string) {
		t.Helper()
		web.must("PUT", eventPath(ev.ID, instanceQuery(scope, ev.Start)), map[string]any{"calendar_id": calID, "title": title, "location": location,
			"start": ev.Start, "end": ev.End, "time_zone": ev.TimeZone, "rrule": map[string]string{"all": ev.RRule}[scope], "busy": true}, nil)
	}
	edit(evs[0], "all", "Daily", "Room 2")
	changed, _, token = c.sync(cal, token)
	if len(changed) != 1 {
		t.Fatalf("sync after web edit: %v", changed)
	}
	got := c.want(200, "GET", path, "")
	contains(t, got, "SUMMARY:Daily", "LOCATION:Room 2", "BEGIN:VALARM", "TRIGGER:-PT10M", "CATEGORIES:Work", "RRULE:FREQ=DAILY;COUNT=3")
	lacks(t, got, "GEO", "X-TITOMAIL")
	c.want(412, "PUT", path, got, "If-Match", old)
	c.want(412, "DELETE", path, "", "If-Match", old)

	// One changed instance.
	edit(evs[1], "this", "Special", "")
	got = c.want(200, "GET", path, "")
	contains(t, got, "RECURRENCE-ID", "SUMMARY:Special")
	if strings.Count(got, "BEGIN:VALARM") != 2 {
		t.Errorf("alarms:\n%s", got)
	}
	// What the server sent can be stored unchanged.
	c.want(204, "PUT", path, got, "If-Match", c.etag(path))
	if again := c.want(200, "GET", path, ""); reStamp.ReplaceAllString(again, "") != reStamp.ReplaceAllString(got, "") {
		t.Errorf("round trip:\n%s\nbecame:\n%s", got, again)
	}
	_, _, token = c.sync(cal, token)

	// Reports.
	query := func(start, end string) string {
		return `<C:calendar-query xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns="DAV:"><prop><getetag/><C:calendar-data/></prop>
			<C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VEVENT"><C:time-range start="` + start + `" end="` + end + `"/></C:comp-filter></C:comp-filter></C:filter></C:calendar-query>`
	}
	contains(t, c.want(207, "REPORT", cal, query("20300109T000000Z", "20300110T000000Z"), "Depth", "1"), path, "SUMMARY:Daily")
	lacks(t, c.want(207, "REPORT", cal, query("20300110T000000Z", "20300120T000000Z"), "Depth", "1"), path)
	out := c.want(207, "REPORT", cal, `<C:calendar-multiget xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns="DAV:"><prop><C:calendar-data/></prop><href>`+
		path+`</href><href>`+cal+`none.ics</href></C:calendar-multiget>`)
	contains(t, out, "SUMMARY:Daily", cal+"none.ics</D:href><D:status>HTTP/1.1 404")
	c.want(403, "REPORT", cal, `<sync-collection xmlns="DAV:"><sync-token>`+davSyncToken+`999999</sync-token></sync-collection>`)

	// Deletions, both ways.
	web.must("POST", "/api/calendar/events", map[string]any{"calendar_id": calID, "title": "Lunch", "start": "2030-02-01T12:00:00Z", "end": "2030-02-01T13:00:00Z"}, nil)
	changed, _, token = c.sync(cal, token)
	if len(changed) != 1 {
		t.Fatalf("web event: %v", changed)
	}
	c.want(204, "DELETE", changed[0], "")
	if evs := web.events(from, to, ""); len(evs) != 3 {
		t.Errorf("after delete: %d events", len(evs))
	}
	web.must("DELETE", eventPath(evs[0].ID, instanceQuery("all", evs[0].Start)), nil, nil)
	_, gone, _ = c.sync(cal, token)
	if len(gone) != 2 {
		t.Errorf("deleted: %v", gone)
	}
	c.want(404, "GET", path, "")
	c.want(201, "PUT", path, vevent("phone-1", "DTSTART;VALUE=DATE:20300201\nSUMMARY:Back"))
	got = c.want(200, "GET", path, "")
	contains(t, got, "DTSTART;VALUE=DATE:20300201")
	lacks(t, got, "VALARM")

	// A long sync arrives in parts.
	for i := range 4 {
		c.want(201, "PUT", cal+"n"+strconv.Itoa(i), vevent("n"+strconv.Itoa(i), "DTSTART:20300107T090000Z"))
	}
	seen, next := map[string]bool{}, ""
	for range 10 {
		out := c.want(207, "REPORT", cal, `<sync-collection xmlns="DAV:"><sync-token>`+next+`</sync-token><limit><nresults>2</nresults></limit><prop><getetag/></prop></sync-collection>`)
		for _, m := range reHref.FindAllStringSubmatch(out, -1) {
			seen[m[1]] = true
		}
		next = reToken.FindStringSubmatch(out)[1]
		if !strings.Contains(out, "507") {
			break
		}
	}
	if delete(seen, cal); len(seen) != 5 {
		t.Errorf("parts: %v", seen)
	}

	// Refused.
	c.want(403, "PUT", cal+"todo.ics", crlf("BEGIN:VCALENDAR\nVERSION:2.0\nBEGIN:VTODO\nUID:t\nEND:VTODO\nEND:VCALENDAR\n"))
	c.want(403, "PUT", cal+"bad.ics", "nonsense")
	c.want(403, "PUT", cal+"rule.ics", vevent("rule", "DTSTART:20300107T090000Z\nRRULE:FREQ=SECONDLY"))
	c.want(413, "PUT", cal+"big.ics", strings.Repeat("x", maxDAVEvent+1))
	c.want(403, "MKCALENDAR", c.home+"calendars/new/", "")
	c.want(403, "DELETE", cal, "")
}

func TestDAVSharedCalendars(t *testing.T) {
	e := newEnv(t, Options{AllowInsecureAuth: true})
	ann, bob := e.user("ann@example.test", false), e.user("bob@example.test", false)
	a, b := e.dav(ann), e.dav(bob)
	id, cal := a.calendar(ann)
	shared := calendarHref(b.home, id)
	web := e.login(ann.Email)
	share := func(role string) {
		t.Helper()
		web.must("PUT", "/api/calendars/"+strconv.FormatInt(id, 10)+"/shares", map[string]string{"email": bob.Email, "role": role}, nil)
	}
	a.want(201, "PUT", cal+"x.ics", vevent("x", "DTSTART:20300107T090000Z\nSUMMARY:Secret\nBEGIN:VALARM\nACTION:AUDIO\nTRIGGER:-PT5M\nEND:VALARM"))

	share("freebusy")
	b.want(404, "GET", shared+"x.ics", "")
	lacks(t, b.want(207, "PROPFIND", b.home+"calendars/", "", "Depth", "1"), shared)

	share("read")
	got := b.want(200, "GET", shared+"x.ics", "")
	contains(t, got, "SUMMARY:Secret")
	lacks(t, got, "VALARM")
	b.want(403, "PUT", shared+"x.ics", got)
	b.want(403, "DELETE", shared+"x.ics", "")

	share("write")
	b.want(204, "PUT", shared+"x.ics", strings.Replace(got, "Secret", "Changed", 1))
	contains(t, a.want(200, "GET", cal+"x.ics", ""), "SUMMARY:Changed", "TRIGGER:-PT5M")
	b.want(403, "PUT", shared+"m.ics", vevent("m", "DTSTART:20300107T090000Z\nORGANIZER:mailto:bob@example.test\nATTENDEE:mailto:c@example.org"))

	patch := func(prop string) string {
		return `<propertyupdate xmlns="DAV:"><set><prop>` + prop + `</prop></set></propertyupdate>`
	}
	contains(t, b.want(207, "PROPPATCH", shared, patch("<displayname>Mine</displayname>")), "403")
	contains(t, a.want(207, "PROPPATCH", cal, patch(`<displayname>Work</displayname><calendar-color xmlns="http://apple.com/ns/ical/">#112233FF</calendar-color>`)), "200 OK")
	if c, err := e.st.GetCalendar(context.Background(), ann.ID, id); err != nil || c.Name != "Work" || c.Color != "#112233" {
		t.Errorf("calendar: %+v %v", c, err)
	}
	contains(t, a.want(207, "PROPPATCH", cal, patch(`<displayname>Other</displayname><x xmlns="urn:y"/>`)), "424", "403")
	if c, err := e.st.GetCalendar(context.Background(), ann.ID, id); err != nil || c.Name != "Work" {
		t.Errorf("name changed: %+v %v", c, err)
	}
}

func TestDAVMeetings(t *testing.T) {
	e := newEnv(t, Options{AllowInsecureAuth: true})
	ann, bob := e.user("ann@example.test", false), e.user("bob@example.test", false)
	a, b := e.dav(ann), e.dav(bob)
	annID, annCal := a.calendar(ann)
	bobID, bobCal := b.calendar(bob)
	ctx := context.Background()
	row := func(cal int64) *store.CalendarEvent {
		t.Helper()
		rows, err := e.st.EventSeries(ctx, cal, "meet")
		if err != nil || len(rows) == 0 {
			t.Fatalf("no event: %v", err)
		}
		return rows[0]
	}

	received := func() int {
		t.Helper()
		e.d.ProcessQueue(ctx)
		return len(inbox(t, e, bob))
	}

	// Guests added in an app get an invitation.
	path := annCal + "meet.ics"
	a.want(201, "PUT", path, vevent("meet", `
DTSTART:20300107T090000Z
DTEND:20300107T100000Z
SUMMARY:Plan
ORGANIZER:mailto:ann@example.test
ATTENDEE;PARTSTAT=ACCEPTED:mailto:ann@example.test
ATTENDEE;PARTSTAT=ACCEPTED:mailto:bob@example.test`))
	if n := received(); n != 1 {
		t.Fatalf("bob has %d messages", n)
	}
	if g := row(annID).Guest(bob.Email); g == nil || g.Status != store.PartNeedsAction {
		t.Fatalf("an app cannot reply for guests: %+v", g)
	}
	if r := row(bobID); !r.Invitation() {
		t.Fatalf("bob's row: %+v", r)
	}

	// Bob accepts in his app; Ann learns of it. He cannot change the rest.
	changed, _, _ := b.sync(bobCal, "")
	if len(changed) != 1 {
		t.Fatalf("bob's items: %v", changed)
	}
	got := b.want(200, "GET", changed[0], "")
	contains(t, got, "PARTSTAT=NEEDS-ACTION")
	got = strings.Replace(got, "PARTSTAT=NEEDS-ACTION", "PARTSTAT=ACCEPTED", 1)
	b.want(204, "PUT", changed[0], strings.Replace(got, "SUMMARY:Plan", "SUMMARY:Hijacked", 1))
	if r := row(bobID); r.MyStatus() != store.PartAccepted || r.Title != "Plan" {
		t.Errorf("bob's row: %+v", r)
	}
	received()
	if g := row(annID).Guest(bob.Email); g.Status != store.PartAccepted {
		t.Errorf("bob's status for ann: %+v", g)
	}

	// Storing the same again tells nobody; moving it asks again.
	n := received()
	a.want(204, "PUT", path, a.want(200, "GET", path, ""))
	if received() != n {
		t.Error("an unchanged meeting was sent again")
	}
	a.want(204, "PUT", path, strings.Replace(a.want(200, "GET", path, ""), "T100000", "T110000", 1))
	if received() != n+1 {
		t.Error("the moved meeting was not sent")
	}
	if r := row(annID); r.Sequence == 0 || r.Guest(bob.Email).Status != store.PartNeedsAction {
		t.Errorf("moved: %+v", r)
	}

	// Cancelling.
	a.want(204, "DELETE", path, "")
	if received() != n+2 {
		t.Error("no cancellation")
	}

	// Somebody else's meeting without the user is a plain event.
	a.want(201, "PUT", annCal+"o.ics", vevent("o", "DTSTART:20300107T090000Z\nORGANIZER:mailto:boss@example.org\nATTENDEE:mailto:bob@example.test"))
	rows, err := e.st.EventSeries(ctx, annID, "o")
	if err != nil || len(rows) != 1 || rows[0].Organizer != "" || len(rows[0].Guests) != 0 {
		t.Errorf("copied meeting: %+v %v", rows, err)
	}
	contains(t, a.want(200, "POST", a.home+"calendars/outbox/", crlf("BEGIN:VCALENDAR\nBEGIN:VFREEBUSY\nATTENDEE:mailto:bob@example.test\nEND:VFREEBUSY\nEND:VCALENDAR\n")), "5.3;")
}

func TestDAVContactsSyncBothWays(t *testing.T) {
	e := newEnv(t, Options{AllowInsecureAuth: true})
	ann := e.user("ann@example.test", false)
	c, web := e.dav(ann), e.login("ann@example.test")
	book := c.home + "contacts/book/"
	list := func() map[string]*store.Contact {
		t.Helper()
		out, err := e.st.ListContacts(context.Background(), ann.ID, "", true, 0)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]*store.Contact{}
		for _, x := range out {
			m[x.Email] = x
		}
		return m
	}
	_, _, token := c.sync(book, "")

	path := book + "zoe.vcf"
	c.want(201, "PUT", path, vcard("zoe", `
FN:Zoë Doe
N:Doe;Zoë;;;
item1.EMAIL;TYPE=home:Zoe@Example.org
EMAIL;TYPE=work:zoe@work.example
item1.X-ABLABEL:Private
TEL;TYPE=cell:+49 1
BDAY:2000-01-02
NOTE:Likes tea\, cake`), "If-None-Match", "*")
	z := list()["zoe@example.org"]
	if z == nil || z.Name != "Zoë Doe" || z.Phone != "+49 1" || z.Notes != "Likes tea, cake" {
		t.Fatalf("contacts: %+v", list())
	}
	_, _, token = c.sync(book, token)

	web.must("PUT", "/api/contacts/"+strconv.FormatInt(z.ID, 10), map[string]string{"email": z.Email, "name": "Zoë Roe", "phone": "+49 2", "notes": z.Notes}, nil)
	changed, _, token := c.sync(book, token)
	if len(changed) != 1 || changed[0] != path {
		t.Fatalf("sync: %v", changed)
	}
	got := c.want(200, "GET", path, "")
	contains(t, got, "FN:Zoë Roe", "N:Roe;Zoë;;;", "item1.EMAIL;TYPE=home:Zoe@Example.org", "EMAIL;TYPE=work:zoe@work.example",
		"item1.X-ABLABEL:Private", "TEL;TYPE=cell:+49 2", "BDAY:2000-01-02", `NOTE:Likes tea\, cake`)
	c.want(204, "PUT", path, got, "If-Match", c.etag(path))

	// Without an address, a card is kept for apps only.
	c.want(201, "PUT", book+"plumber.vcf", vcard("plumber", "FN:Plumber\nTEL:112"))
	if len(list()) != 1 {
		t.Errorf("contacts: %+v", list())
	}
	contains(t, c.want(200, "GET", book+"plumber.vcf", ""), "TEL:112")

	// A contact added in the web interface.
	web.must("POST", "/api/contacts", map[string]string{"email": "max@example.org", "name": "Max"}, nil)
	changed, _, token = c.sync(book, token)
	if len(changed) != 3 {
		t.Fatalf("sync: %v", changed)
	}
	out := c.want(207, "REPORT", book, `<A:addressbook-query xmlns:A="urn:ietf:params:xml:ns:carddav" xmlns="DAV:"><prop><A:address-data/></prop>
		<A:filter><A:prop-filter name="EMAIL"><A:text-match match-type="starts-with">MAX@</A:text-match></A:prop-filter></A:filter></A:addressbook-query>`)
	contains(t, out, "FN:Max", "EMAIL:max@example.org")
	lacks(t, out, "Plumber", "Zoë")

	c.want(204, "DELETE", path, "")
	web.must("DELETE", "/api/contacts/"+strconv.FormatInt(list()["max@example.org"].ID, 10), nil, nil)
	if len(list()) != 0 {
		t.Errorf("contacts left: %+v", list())
	}
	_, gone, _ := c.sync(book, token)
	if len(gone) != 2 {
		t.Errorf("gone: %v", gone)
	}

	c.want(403, "PUT", book+"bad.vcf", crlf("BEGIN:VCARD\nEND:VCARD\n"))
	c.want(409, "PUT", book+"dup.vcf", vcard("plumber", "FN:X"))
}
