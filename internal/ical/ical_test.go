package ical

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestUnfoldManyContinuations(t *testing.T) {
	const continuations = 10000
	var data strings.Builder
	data.WriteString("SUMMARY:")
	for range continuations {
		data.WriteString("\r\n x")
	}

	got := unfold([]byte(data.String()))
	want := "SUMMARY:" + strings.Repeat("x", continuations)
	if len(got) != 1 || got[0] != want {
		t.Fatalf("unfolded line does not match expected value")
	}
}

func TestEncodeRoundTrip(t *testing.T) {
	ny := mustZone(t, "America/New_York")
	in := &Event{
		UID:         "abc,123@example.test",
		Sequence:    2,
		Summary:     "Plan; review, and ship",
		Description: "Line one\nLine two with" + strings.Repeat(" ünïcödé", 20),
		Location:    `Room "4"`,
		Start:       time.Date(2024, 3, 8, 9, 30, 0, 0, ny),
		End:         time.Date(2024, 3, 8, 10, 0, 0, 0, ny),
		Zone:        "America/New_York",
		RRule:       "FREQ=WEEKLY;BYDAY=FR",
		ExDates:     []time.Time{time.Date(2024, 3, 15, 9, 30, 0, 0, ny)},
		Organizer:   &Attendee{Email: "alice@example.test", Name: "Alice, A.", ScheduleAgent: "CLIENT"},
		Attendees: []Attendee{
			{Email: "bob@example.test", Name: `Team^nWest, "Ops"`, PartStat: Accepted, ScheduleAgent: "NONE", RSVP: true},
			{Email: "carol@example.test", PartStat: NeedsAction, Role: "OPT-PARTICIPANT"},
		},
	}
	data := (&Calendar{Method: "REQUEST", Events: []*Event{in}}).Encode()
	if !strings.Contains(string(data), `CN="Team^^nWest, ^'Ops^'"`) {
		t.Errorf("parameter is not RFC 6868 escaped: %s", data)
	}
	for _, line := range strings.Split(string(data), "\r\n") {
		if len(line) > 75 || !utf8.ValidString(line) {
			t.Fatalf("bad folded line %q", line)
		}
	}
	if !strings.Contains(string(data), "BEGIN:VTIMEZONE") {
		t.Fatal("missing VTIMEZONE")
	}
	cal, err := ParseCalendar(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cal.Method != "REQUEST" || len(cal.Events) != 1 {
		t.Fatalf("got %+v", cal)
	}
	out := cal.Events[0]
	if out.UID != in.UID || out.Summary != in.Summary || out.Description != in.Description || out.Location != in.Location {
		t.Errorf("text fields: %+v", out)
	}
	if !out.Start.Equal(in.Start) || !out.End.Equal(in.End) || out.Zone != in.Zone || out.AllDay {
		t.Errorf("times: %v %v %q", out.Start, out.End, out.Zone)
	}
	if out.Sequence != 2 || out.RRule != in.RRule || len(out.ExDates) != 1 || !out.ExDates[0].Equal(in.ExDates[0]) {
		t.Errorf("recurrence: %d %q %v", out.Sequence, out.RRule, out.ExDates)
	}
	if out.Organizer == nil || out.Organizer.Email != "alice@example.test" || out.Organizer.Name != "Alice, A." ||
		out.Organizer.ScheduleAgent != "CLIENT" {
		t.Errorf("organizer: %+v", out.Organizer)
	}
	if len(out.Attendees) != 2 || out.Attendees[0].Name != in.Attendees[0].Name ||
		out.Attendees[0].PartStat != Accepted || out.Attendees[0].ScheduleAgent != "NONE" ||
		!out.Attendees[0].RSVP || out.Attendees[1].Role != "OPT-PARTICIPANT" {
		t.Errorf("attendees: %+v", out.Attendees)
	}
}

func TestParseOutlookInvite(t *testing.T) {
	data := "BEGIN:VCALENDAR\r\nMETHOD:REQUEST\r\nPRODID:Microsoft Exchange Server 2010\r\n" +
		"BEGIN:VTIMEZONE\r\nTZID:W. Europe Standard Time\r\nBEGIN:STANDARD\r\nDTSTART:16010101T030000\r\n" +
		"TZOFFSETFROM:+0200\r\nTZOFFSETTO:+0100\r\nEND:STANDARD\r\nBEGIN:DAYLIGHT\r\nDTSTART:16010101T020000\r\n" +
		"TZOFFSETFROM:+0100\r\nTZOFFSETTO:+0200\r\nEND:DAYLIGHT\r\nEND:VTIMEZONE\r\n" +
		"BEGIN:VTIMEZONE\r\nTZID:Custom Zone\r\nBEGIN:STANDARD\r\nDTSTART:16010101T030000\r\n" +
		"TZOFFSETFROM:+0200\r\nTZOFFSETTO:+0100\r\nEND:STANDARD\r\nBEGIN:DAYLIGHT\r\nDTSTART:16010101T020000\r\n" +
		"TZOFFSETFROM:+0100\r\nTZOFFSETTO:+0200\r\nEND:DAYLIGHT\r\nEND:VTIMEZONE\r\n" +
		"BEGIN:VEVENT\r\nORGANIZER;CN=\"Doe, Jane\":MAILTO:jane@example.test\r\n" +
		"ATTENDEE;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE;CN=bob@example.test:mailto:bob@example.test\r\n" +
		"SUMMARY;LANGUAGE=en-US:Quarterly\r\n  review\r\nDTSTART;TZID=W. Europe Standard Time:20240710T140000\r\n" +
		"DTEND;TZID=Custom Zone:20240710T150000\r\nUID:040000008200E00074C5B7101A82E008\r\nSEQUENCE:0\r\n" +
		"DTSTAMP:20240701T120000Z\r\nX-MICROSOFT-CDO-BUSYSTATUS:OOF\r\n" +
		"EXDATE;TZID=W. Europe Standard Time:20240717T140000,20240724T140000\r\n" +
		"RRULE:FREQ=WEEKLY;UNTIL=20240731T120000Z;BYDAY=WE\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	cal, err := ParseCalendar([]byte(data), nil)
	if err != nil {
		t.Fatal(err)
	}
	e := cal.Events[0]
	if e.Zone != "Europe/Berlin" || e.Summary != "Quarterly review" || !e.OutOfOffice {
		t.Fatalf("got zone %q summary %q oof %v", e.Zone, e.Summary, e.OutOfOffice)
	}
	if got := e.Start.UTC(); !got.Equal(time.Date(2024, 7, 10, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("start %v", got)
	}
	// Custom Zone is guessed from its offsets.
	if d := e.End.Sub(e.Start); d != time.Hour {
		t.Errorf("duration %v", d)
	}
	if e.Organizer == nil || e.Organizer.Name != "Doe, Jane" || e.Organizer.Email != "jane@example.test" {
		t.Errorf("organizer %+v", e.Organizer)
	}
	if len(e.ExDates) != 2 || e.RRule != "FREQ=WEEKLY;UNTIL=20240731T120000Z;BYDAY=WE" {
		t.Errorf("exdates %v rule %q", e.ExDates, e.RRule)
	}
}

func TestParseAllDayAndDuration(t *testing.T) {
	data := "BEGIN:VCALENDAR\nX-WR-TIMEZONE:Africa/Nairobi\nBEGIN:VEVENT\nUID:a\nDTSTART;VALUE=DATE:20241225\nEND:VEVENT\n" +
		"BEGIN:VEVENT\nUID:b\nDTSTART:20241225T090000\nDURATION:PT1H30M\nRRULE:FREQ=DAILY;UNTIL=20241228T090000\nEND:VEVENT\nEND:VCALENDAR\n"
	cal, err := ParseCalendar([]byte(data), nil)
	if err != nil {
		t.Fatal(err)
	}
	a, b := cal.Events[0], cal.Events[1]
	if !a.AllDay || a.Zone != "" || !a.End.Equal(time.Date(2024, 12, 26, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("all-day %+v", a)
	}
	if b.Zone != "Africa/Nairobi" || b.Start.UTC().Hour() != 6 || b.End.Sub(b.Start) != 90*time.Minute {
		t.Errorf("floating %+v", b)
	}
	// A floating UNTIL becomes UTC.
	if b.RRule != "FREQ=DAILY;UNTIL=20241228T060000Z" {
		t.Errorf("rule %q", b.RRule)
	}
}

func TestParseDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"P1D": 24 * time.Hour, "PT15M": 15 * time.Minute, "-PT1H": -time.Hour,
		"P1W": 7 * 24 * time.Hour, "P1DT2H3M4S": 26*time.Hour + 3*time.Minute + 4*time.Second,
	} {
		days, d, ok := ParseDuration(in)
		if got := time.Duration(days)*24*time.Hour + d; !ok || got != want {
			t.Errorf("%s = %v %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "P", "PT", "1D", "PD", "P1H", "PT1D", "P1DT"} {
		if _, _, ok := ParseDuration(in); ok {
			t.Errorf("%q parsed", in)
		}
	}
}

func dates(ts []time.Time) string {
	s := make([]string, len(ts))
	for i, t := range ts {
		s[i] = t.Format("2006-01-02 15:04 MST")
	}
	return strings.Join(s, ", ")
}

func expand(t *testing.T, rule string, start, from, to time.Time) string {
	t.Helper()
	r, err := ParseRRule(rule)
	if err != nil {
		t.Fatalf("%s: %v", rule, err)
	}
	return dates(r.Expand(start, from, to, 100))
}

func TestExpand(t *testing.T) {
	ny := mustZone(t, "America/New_York")
	utc := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	tests := []struct {
		rule     string
		start    time.Time
		from, to time.Time
		want     string
	}{
		// Wall-clock time is kept across the DST change on March 10.
		{"FREQ=WEEKLY;BYDAY=MO,FR", time.Date(2024, 3, 4, 9, 0, 0, 0, ny), utc(2024, 3, 1), utc(2024, 3, 13),
			"2024-03-04 09:00 EST, 2024-03-08 09:00 EST, 2024-03-11 09:00 EDT"},
		{"FREQ=MONTHLY;BYDAY=-1FR", utc(2024, 1, 26), utc(2024, 1, 1), utc(2024, 5, 1),
			"2024-01-26 00:00 UTC, 2024-02-23 00:00 UTC, 2024-03-29 00:00 UTC, 2024-04-26 00:00 UTC"},
		{"FREQ=YEARLY;BYMONTH=11;BYDAY=4TH", utc(2024, 11, 28), utc(2024, 1, 1), utc(2027, 1, 1),
			"2024-11-28 00:00 UTC, 2025-11-27 00:00 UTC, 2026-11-26 00:00 UTC"},
		{"FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1", utc(2024, 1, 31), utc(2024, 1, 1), utc(2024, 4, 1),
			"2024-01-31 00:00 UTC, 2024-02-29 00:00 UTC, 2024-03-29 00:00 UTC"},
		// Months without a 31st are skipped.
		{"FREQ=MONTHLY", utc(2024, 1, 31), utc(2024, 1, 1), utc(2024, 6, 1),
			"2024-01-31 00:00 UTC, 2024-03-31 00:00 UTC, 2024-05-31 00:00 UTC"},
		{"FREQ=DAILY;INTERVAL=2;COUNT=3", utc(2024, 1, 1), utc(2024, 1, 2), utc(2025, 1, 1),
			"2024-01-03 00:00 UTC, 2024-01-05 00:00 UTC"},
		{"FREQ=DAILY;UNTIL=20240103", utc(2024, 1, 1), utc(2024, 1, 1), utc(2025, 1, 1),
			"2024-01-01 00:00 UTC, 2024-01-02 00:00 UTC, 2024-01-03 00:00 UTC"},
		// DTSTART counts as the first occurrence even if the rule skips it.
		{"FREQ=WEEKLY;BYDAY=TU;COUNT=2", utc(2024, 1, 1), utc(2024, 1, 1), utc(2025, 1, 1),
			"2024-01-01 00:00 UTC, 2024-01-02 00:00 UTC"},
		// Far-away windows of endless rules are found quickly.
		{"FREQ=DAILY", time.Date(2000, 1, 1, 8, 0, 0, 0, ny), utc(2090, 6, 1), utc(2090, 6, 3),
			"2090-06-01 08:00 EDT, 2090-06-02 08:00 EDT"},
		{"FREQ=YEARLY", utc(2024, 2, 29), utc(2024, 1, 1), utc(2033, 1, 1),
			"2024-02-29 00:00 UTC, 2028-02-29 00:00 UTC, 2032-02-29 00:00 UTC"},
		{"FREQ=WEEKLY;INTERVAL=2;BYDAY=SU;WKST=SU", utc(2024, 1, 7), utc(2024, 1, 1), utc(2024, 2, 1),
			"2024-01-07 00:00 UTC, 2024-01-21 00:00 UTC"},
	}
	for _, tc := range tests {
		if got := expand(t, tc.rule, tc.start, tc.from, tc.to); got != tc.want {
			t.Errorf("%s from %v:\n got %s\nwant %s", tc.rule, tc.start, got, tc.want)
		}
	}
}

func TestRRuleParse(t *testing.T) {
	for _, bad := range []string{"", "FREQ=HOURLY", "FREQ=DAILY;BYWEEKNO=1", "FREQ=WEEKLY;BYDAY=1MO", "FREQ=DAILY;INTERVAL=0", "FREQ=SOMETIMES"} {
		if _, err := ParseRRule(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
	r, err := ParseRRule("RRULE:freq=monthly;count=99999;byday=2mo,-1fr;wkst=su")
	if err != nil {
		t.Fatal(err)
	}
	if got := r.String(); got != "FREQ=MONTHLY;COUNT=5000;BYDAY=2MO,-1FR;WKST=SU" {
		t.Errorf("got %s", got)
	}
	last, ok := mustRule(t, "FREQ=DAILY;COUNT=3").LastStart(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	if !ok || !last.Equal(time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("last %v %v", last, ok)
	}
	if _, ok := mustRule(t, "FREQ=DAILY").LastStart(time.Now()); ok {
		t.Error("endless rule has an end")
	}
}

func mustRule(t *testing.T, s string) *RRule {
	t.Helper()
	r, err := ParseRRule(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestZones(t *testing.T) {
	for in, want := range map[string]string{
		"E. Africa Standard Time":                 "Africa/Nairobi",
		"/mozilla.org/20050126_1/America/Chicago": "America/Chicago",
		"Europe/Paris":                            "Europe/Paris",
	} {
		if loc := LoadZone(in); loc == nil || loc.String() != want {
			t.Errorf("LoadZone(%q) = %v", in, loc)
		}
	}
	for _, bad := range []string{"", "Local", "Mars/Olympus"} {
		if LoadZone(bad) != nil {
			t.Errorf("LoadZone(%q) succeeded", bad)
		}
	}
	if !ValidZone("Asia/Tokyo") || ValidZone("Tokyo Standard Time") || ValidZone("Local") {
		t.Error("ValidZone")
	}
	vt := string(VTimezone("America/New_York", 2024, 2024).Encode())
	for _, want := range []string{"TZID:America/New_York", "BEGIN:DAYLIGHT", "TZOFFSETTO:-0400",
		"RRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=2SU", "RRULE:FREQ=YEARLY;BYMONTH=11;BYDAY=1SU", "DTSTART:20231105T020000"} {
		if !strings.Contains(vt, want) {
			t.Errorf("VTIMEZONE lacks %q:\n%s", want, vt)
		}
	}
	if vt := string(VTimezone("Africa/Nairobi", 2024, 2024).Encode()); !strings.Contains(vt, "TZOFFSETTO:+0300") || strings.Contains(vt, "DAYLIGHT") {
		t.Errorf("Nairobi:\n%s", vt)
	}
}

// checkVTimezone reads the observances of vt as a client does and checks
// that they give the offsets of loc from start until until, just before
// and at every change of either.
func checkVTimezone(t *testing.T, vt *Component, loc *time.Location, start, until time.Time) {
	t.Helper()
	var described []transition
	for _, obs := range vt.Children {
		from, ok1 := parseOffset(obs.Get("TZOFFSETFROM").Value)
		to, ok2 := parseOffset(obs.Get("TZOFFSETTO").Value)
		if !ok1 || !ok2 {
			t.Fatalf("bad offsets in\n%s", obs.Encode())
		}
		local := time.FixedZone("", from)
		onset := func(v string) time.Time {
			on, err := time.ParseInLocation(localTime, v, local)
			if err != nil {
				t.Fatalf("bad onset %q", v)
			}
			return on
		}
		first := onset(obs.Get("DTSTART").Value)
		onsets := []time.Time{first}
		if p := obs.Get("RRULE"); p != nil {
			r, err := ParseRRule(p.Value)
			if err != nil {
				t.Fatal(err)
			}
			onsets = r.Expand(first, first, until, 1<<20)
		}
		for _, p := range obs.GetAll("RDATE") {
			for _, v := range strings.Split(p.Value, ",") {
				onsets = append(onsets, onset(v))
			}
		}
		for _, on := range onsets {
			described = append(described, transition{at: on.UTC(), to: to})
		}
	}
	slices.SortFunc(described, func(a, b transition) int { return a.at.Compare(b.at) })
	points := []time.Time{start}
	for _, tr := range described {
		points = append(points, tr.at.Add(-time.Second), tr.at)
	}
	offset := func(at time.Time) int {
		_, off := at.In(loc).Zone()
		return off
	}
	// The zone's own changes, found by the day rather than by ZoneBounds.
	for day := start; day.Before(until); day = day.Add(24 * time.Hour) {
		if next := day.Add(24 * time.Hour); offset(day) != offset(next) {
			at := changeIn(day.In(loc), next.In(loc))
			points = append(points, at.Add(-time.Second), at)
		}
	}
	for _, at := range points {
		if at.Before(start) || !at.Before(until) {
			continue
		}
		n, _ := slices.BinarySearchFunc(described, at, func(tr transition, at time.Time) int {
			if tr.at.After(at) {
				return 1
			}
			return -1
		})
		if want := offset(at); n == 0 || described[n-1].to != want {
			t.Fatalf("%s at %s: the VTIMEZONE gives %d changes, the zone offset %d:\n%s",
				loc, at.UTC(), n, want, vt.Encode())
		}
	}
}

func TestVTimezoneHistory(t *testing.T) {
	until := time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		zone     string
		from, to int
	}{
		{"America/New_York", 2000, 2030}, // the US changed its rules in 2007
		{"America/New_York", 2024, 2024},
		{"Europe/London", 1960, 2024},
		{"Europe/Dublin", 2000, 2000}, // winter time is daylight time
		{"Europe/Moscow", 2000, 2024},
		{"Asia/Jerusalem", 2000, 2024},
		{"America/Santiago", 2010, 2024},
		{"Australia/Sydney", 2024, 2024},
		{"Pacific/Apia", 2010, 2024}, // skipped a day in 2011
		{"Asia/Tokyo", 1948, 1951},
		{"Africa/Nairobi", 1900, 2024},
		{"Africa/Casablanca", 2015, 2030},
		{"Asia/Gaza", 2015, settledYear}, // changes around Ramadan
	} {
		loc := LoadZone(c.zone)
		vt := VTimezone(c.zone, c.from, c.to)
		checkVTimezone(t, vt, loc, time.Date(c.from, 1, 1, 0, 0, 0, 0, loc), until)
		// ical.js reads one date per RDATE, and only RDATEs when there
		// are any.
		for _, obs := range vt.Children {
			rdates := obs.GetAll("RDATE")
			if len(rdates) > 0 && rdates[0].Value != obs.Get("DTSTART").Value {
				t.Errorf("%s: RDATEs lack DTSTART:\n%s", c.zone, obs.Encode())
			}
			for _, p := range rdates {
				if strings.Contains(p.Value, ",") {
					t.Errorf("%s: RDATE with several dates:\n%s", c.zone, obs.Encode())
				}
			}
		}
	}
	// Rules that held until the end are given for good, earlier ones end.
	vt := string(VTimezone("America/New_York", 2000, 2030).Encode())
	for _, want := range []string{
		"DTSTART:19991031T020000\r\n", "RRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU;UNTIL=20061029T060000Z\r\n",
		"DTSTART:20000402T020000\r\n", "RRULE:FREQ=YEARLY;BYMONTH=4;BYDAY=1SU;UNTIL=20060402T070000Z\r\n",
		"DTSTART:20070311T020000\r\n", "RRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=2SU\r\n",
		"DTSTART:20071104T020000\r\n", "RRULE:FREQ=YEARLY;BYMONTH=11;BYDAY=1SU\r\n",
	} {
		if !strings.Contains(vt, want) {
			t.Errorf("VTIMEZONE lacks %q:\n%s", want, vt)
		}
	}
	if n := strings.Count(vt, "BEGIN:STANDARD") + strings.Count(vt, "BEGIN:DAYLIGHT"); n != 4 {
		t.Errorf("%d observances:\n%s", n, vt)
	}
	if vt := string(VTimezone("Asia/Jerusalem", 2024, 2024).Encode()); !strings.Contains(vt, "BYMONTH=3;BYDAY=FR;BYMONTHDAY=23,24,25,26,27,28,29\r\n") {
		t.Errorf("Jerusalem:\n%s", vt)
	}
}

// Calendars describe each zone for all their events, recurring ones to
// their end.
func TestEncodeZoneSpans(t *testing.T) {
	ny, gaza := mustZone(t, "America/New_York"), mustZone(t, "Asia/Gaza")
	event := func(start time.Time, zone, rrule string) *Event {
		return &Event{UID: start.String(), Start: start, End: start.Add(time.Hour), Zone: zone, RRule: rrule}
	}
	type span struct{ from, until time.Time }
	check := func(events []*Event, spans map[string]span) {
		t.Helper()
		root, err := Parse((&Calendar{Events: events}).Encode())
		if err != nil {
			t.Fatal(err)
		}
		zones := 0
		for _, c := range root.Children {
			if c.Name != "VTIMEZONE" {
				continue
			}
			zones++
			tzid := c.Get("TZID").Value
			if s, ok := spans[tzid]; ok {
				checkVTimezone(t, c, s.from.Location(), s.from, s.until)
			} else {
				t.Errorf("VTIMEZONE for %s", tzid)
			}
		}
		if zones != len(spans) {
			t.Errorf("%d VTIMEZONEs, want %d", zones, len(spans))
		}
	}
	check([]*Event{
		event(time.Date(2030, 3, 20, 9, 0, 0, 0, ny), "America/New_York", ""),
		// In UTC, but on New Year's Eve 1999 in New York.
		event(time.Date(2000, 1, 1, 3, 0, 0, 0, time.UTC), "America/New_York", ""),
		// Endless, in a zone whose changes around Ramadan are listed for
		// decades ahead.
		event(time.Date(2020, 5, 1, 9, 0, 0, 0, gaza), "Asia/Gaza", "FREQ=WEEKLY"),
	}, map[string]span{
		"America/New_York": {time.Date(1999, 1, 1, 0, 0, 0, 0, ny), time.Date(2031, 1, 1, 0, 0, 0, 0, ny)},
		"Asia/Gaza":        {time.Date(2020, 1, 1, 0, 0, 0, 0, gaza), time.Date(2300, 1, 1, 0, 0, 0, 0, gaza)},
	})
	// A series that ends long after it starts, through several rule changes.
	check([]*Event{event(time.Date(1950, 6, 1, 9, 0, 0, 0, ny), "America/New_York", "FREQ=YEARLY;COUNT=81")},
		map[string]span{"America/New_York": {time.Date(1950, 1, 1, 0, 0, 0, 0, ny), time.Date(2031, 1, 1, 0, 0, 0, 0, ny)}})
}

func TestParseLimits(t *testing.T) {
	if _, err := Parse([]byte("hello")); err != ErrNotCalendar {
		t.Errorf("err = %v", err)
	}
	deep := "BEGIN:VCALENDAR\n" + strings.Repeat("BEGIN:X\n", 20)
	if _, err := Parse([]byte(deep)); err == nil {
		t.Error("deep nesting accepted")
	}
	// Missing END lines are tolerated.
	cal, err := ParseCalendar([]byte("BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:x\nDTSTART:20240101T000000Z\n"), nil)
	if err != nil || len(cal.Events) != 1 || cal.Events[0].UID != "x" {
		t.Errorf("got %+v %v", cal, err)
	}
	if got := UnescapeText(EscapeText("a;b,c\\d\ne")); got != "a;b,c\\d\ne" {
		t.Errorf("text round trip %q", got)
	}
}

func TestVCardPreferenceAndTelephoneValues(t *testing.T) {
	card, err := ParseVCard([]byte("BEGIN:VCARD\nVERSION:4.0\nFN:Example\n" +
		"EMAIL;PREF=50:middle@example.test\nEMAIL;PREF=10:second@example.test\n" +
		"EMAIL;PREF=1:first@example.test\nEMAIL;TYPE=HOME,PREF:legacy@example.test\n" +
		"EMAIL:other@example.test\nTEL;VALUE=uri:tel:+1-555-0100;ext=42\nEND:VCARD\n"))
	if err != nil {
		t.Fatal(err)
	}
	person := card.Person()
	wantEmails := []string{"first@example.test", "legacy@example.test", "second@example.test", "middle@example.test", "other@example.test"}
	if strings.Join(person.Emails, ",") != strings.Join(wantEmails, ",") {
		t.Errorf("email preference order = %v, want %v", person.Emails, wantEmails)
	}
	card.SetEmail("middle@example.test")
	if got := strings.Join(card.Person().Emails, ","); got != "middle@example.test,first@example.test,legacy@example.test,second@example.test,other@example.test" {
		t.Errorf("updated vCard 4 email preference order = %q", got)
	}
	if !strings.Contains(string(card.Encode()), "EMAIL;PREF=2;TYPE=HOME:legacy@example.test") {
		t.Error("legacy TYPE=PREF address lost its rank after promotion")
	}
	if person.Phone != "+1-555-0100;ext=42" {
		t.Errorf("phone = %q, want URI extension preserved", person.Phone)
	}

	card.SetPhone("555 0200")
	if got := string(card.Encode()); !strings.Contains(got, "TEL;VALUE=text:555 0200\r\n") {
		t.Errorf("edited vCard 4 telephone is not explicitly text: %s", got)
	}
	if got := card.Person().Phone; got != "555 0200" {
		t.Errorf("edited vCard 4 text telephone = %q", got)
	}

	emptyCard, err := ParseVCard([]byte("BEGIN:VCARD\nVERSION:4.0\nFN:Example\nEND:VCARD\n"))
	if err != nil {
		t.Fatal(err)
	}
	emptyCard.SetPhone("555 0300")
	if got := string(emptyCard.Encode()); !strings.Contains(got, "TEL;VALUE=text:555 0300\r\n") {
		t.Errorf("new vCard 4 telephone is not explicitly text: %s", got)
	}

	card3, err := ParseVCard([]byte("BEGIN:VCARD\nVERSION:3.0\nFN:Example\n" +
		"TEL;VALUE=uri:tel:+1-555-0100;ext=42\nEND:VCARD\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := card3.Person().Phone; got != "+1-555-0100" {
		t.Errorf("vCard 3 URI telephone = %q, want legacy parameter stripping", got)
	}
	card3.SetPhone("555 0400")
	if got := string(card3.Encode()); !strings.Contains(got, "TEL:555 0400\r\n") || strings.Contains(got, "VALUE=uri") {
		t.Errorf("vCard 3 URI telephone edit did not become text: %s", got)
	}
}

func TestVCardSetEmailPreservesRemainingPreferenceOrder(t *testing.T) {
	card, err := ParseVCard([]byte("BEGIN:VCARD\nVERSION:4.0\nFN:Example\n" +
		"EMAIL;PREF=1:a@example.test\nEMAIL:b@example.test\n" +
		"EMAIL:d@example.test\nEMAIL;PREF=2:c@example.test\nEMAIL;PREF=100:e@example.test\nEND:VCARD\n"))
	if err != nil {
		t.Fatal(err)
	}
	card.SetEmail("b@example.test")
	updated, err := ParseVCard(card.Encode())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"b@example.test", "a@example.test", "c@example.test", "e@example.test", "d@example.test"}
	if got := strings.Join(updated.Person().Emails, ","); got != strings.Join(want, ",") {
		t.Fatalf("email preference order = %v, want %v", updated.Person().Emails, want)
	}
	if strings.Contains(string(updated.Encode()), "PREF=101:e@example.test") {
		t.Fatal("incremented PREF=100 beyond the supported range")
	}
}

func TestVCardSetEmailPreservesOverflowPreferenceOrder(t *testing.T) {
	var data strings.Builder
	data.WriteString("BEGIN:VCARD\nVERSION:4.0\nFN:Example\nEMAIL:promoted@example.test\n")
	want := []string{"promoted@example.test"}
	for rank := 100; rank >= 1; rank-- {
		value := strconv.Itoa(rank)
		data.WriteString("EMAIL;PREF=" + value + ":rank" + value + "@example.test\n")
	}
	for rank := 1; rank <= 100; rank++ {
		want = append(want, "rank"+strconv.Itoa(rank)+"@example.test")
	}
	data.WriteString("END:VCARD\n")
	card, err := ParseVCard([]byte(data.String()))
	if err != nil {
		t.Fatal(err)
	}
	card.SetEmail("promoted@example.test")
	updated, err := ParseVCard(card.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if got := updated.Person().Emails; !slices.Equal(got, want) {
		t.Fatalf("email preference order = %v, want %v", got, want)
	}
}
