package ical

import (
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
		Organizer:   &Attendee{Email: "alice@example.test", Name: "Alice, A."},
		Attendees: []Attendee{
			{Email: "bob@example.test", Name: `Team^nWest, "Ops"`, PartStat: Accepted, RSVP: true},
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
	if out.Organizer == nil || out.Organizer.Email != "alice@example.test" || out.Organizer.Name != "Alice, A." {
		t.Errorf("organizer: %+v", out.Organizer)
	}
	if len(out.Attendees) != 2 || out.Attendees[0].Name != in.Attendees[0].Name ||
		out.Attendees[0].PartStat != Accepted || !out.Attendees[0].RSVP || out.Attendees[1].Role != "OPT-PARTICIPANT" {
		t.Errorf("attendees: %+v", out.Attendees)
	}
}

func TestCalendarEncodeZoneRange(t *testing.T) {
	ny := mustZone(t, "America/New_York")
	old := &Event{UID: "old", Start: time.Date(2000, 1, 1, 9, 0, 0, 0, ny), End: time.Date(2000, 1, 1, 10, 0, 0, 0, ny), Zone: ny.String()}
	future := &Event{UID: "future", Start: time.Date(2030, 3, 11, 9, 0, 0, 0, ny), End: time.Date(2030, 3, 11, 10, 0, 0, 0, ny), Zone: ny.String()}
	data := string((&Calendar{Events: []*Event{old, future}}).Encode())
	for _, want := range []string{"DTSTART:20000402T020000", "DTSTART:20300310T020000"} {
		if !strings.Contains(data, want) {
			t.Errorf("exported VTIMEZONE lacks %q", want)
		}
	}
	if strings.Contains(data, "RRULE:FREQ=YEARLY") {
		t.Error("finite events should use explicit transitions, not extrapolated rules")
	}

	finite := &Event{UID: "finite", Start: time.Date(2024, 12, 30, 9, 0, 0, 0, ny),
		End: time.Date(2024, 12, 30, 10, 0, 0, 0, ny), Zone: ny.String(), RRule: "FREQ=DAILY;COUNT=5"}
	data = string((&Calendar{Events: []*Event{finite}}).Encode())
	if !strings.Contains(data, "DTSTART:20250309T020000") || strings.Contains(data, "RRULE:FREQ=YEARLY") {
		t.Errorf("finite recurrence is not covered by explicit zone transitions:\n%s", data)
	}

	recurring := &Event{UID: "recurring", Start: time.Date(2024, 3, 1, 9, 0, 0, 0, ny),
		End: time.Date(2024, 3, 1, 10, 0, 0, 0, ny), Zone: ny.String(), RRule: "FREQ=YEARLY"}
	data = string((&Calendar{Events: []*Event{recurring}}).Encode())
	if !strings.Contains(data, "RRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=2SU") ||
		!strings.Contains(data, "DTSTART:20250309T020000") {
		t.Errorf("unbounded recurrence has no future zone rules:\n%s", data)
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
	vt := string(VTimezone("America/New_York", 2024).Encode())
	for _, want := range []string{"TZID:America/New_York", "BEGIN:DAYLIGHT", "TZOFFSETTO:-0400",
		"RRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=2SU", "RRULE:FREQ=YEARLY;BYMONTH=11;BYDAY=1SU", "DTSTART:20231105T020000"} {
		if !strings.Contains(vt, want) {
			t.Errorf("VTIMEZONE lacks %q:\n%s", want, vt)
		}
	}
	if vt := string(VTimezone("Africa/Nairobi", 2024).Encode()); !strings.Contains(vt, "TZOFFSETTO:+0300") || strings.Contains(vt, "DAYLIGHT") {
		t.Errorf("Nairobi:\n%s", vt)
	}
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
