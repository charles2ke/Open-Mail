package ical

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Participation statuses of attendees.
const (
	NeedsAction = "NEEDS-ACTION"
	Accepted    = "ACCEPTED"
	Declined    = "DECLINED"
	Tentative   = "TENTATIVE"
)

// Attendee is the organizer or an attendee of an event.
type Attendee struct {
	Email         string
	Name          string
	PartStat      string
	Role          string
	ScheduleAgent string
	RSVP          bool
}

// Event is a VEVENT. Timed events have Start and End in the location of
// Zone. All-day events have them at midnight UTC, with End exclusive, and
// no Zone. ExDates and RecurrenceID use the same form as Start.
type Event struct {
	UID          string
	Sequence     int
	Summary      string
	Description  string
	Location     string
	Start, End   time.Time
	AllDay       bool
	Zone         string
	RRule        string
	ExDates      []time.Time
	RecurrenceID time.Time
	Status       string
	Transparent  bool
	OutOfOffice  bool
	Organizer    *Attendee
	Attendees    []Attendee
	Comment      string
	Stamp        time.Time
	URL          string
	// Source is the component a parsed event comes from.
	Source *Component
	// Extra holds further properties and components, such as alarms, to
	// encode with the event.
	Extra *Component
}

// Calendar is a VCALENDAR with its events.
type Calendar struct {
	Method   string
	Name     string
	TimeZone string
	Events   []*Event
}

// ParseCalendar parses an iCalendar stream. Floating times are read in
// the calendar's X-WR-TIMEZONE, or else in defLoc (UTC if nil). Events
// with unsupported recurrence rules keep only their first occurrence.
func ParseCalendar(data []byte, defLoc *time.Location) (*Calendar, error) {
	root, err := Parse(data)
	if err != nil {
		return nil, err
	}
	cal := &Calendar{
		Method: strings.ToUpper(strings.TrimSpace(root.Text("METHOD"))),
		Name:   strings.TrimSpace(root.Text("X-WR-CALNAME")),
	}
	if defLoc == nil {
		defLoc = time.UTC
	}
	r := &resolver{def: defLoc, vtz: map[string]*Component{}}
	for _, ch := range root.Children {
		if ch.Name == "VTIMEZONE" {
			if id := strings.TrimSpace(ch.Text("TZID")); id != "" {
				r.vtz[id] = ch
			}
		}
	}
	if loc := LoadZone(root.Text("X-WR-TIMEZONE")); loc != nil {
		r.def = loc
		cal.TimeZone = zoneName(loc)
	}
	for _, ch := range root.Children {
		if ch.Name == "VEVENT" {
			cal.Events = append(cal.Events, parseEvent(ch, r))
		}
	}
	return cal, nil
}

// parseTime parses a DATE or DATE-TIME value of property p.
func parseTime(p *Prop, value string, r *resolver) (t time.Time, allDay bool, err error) {
	value = strings.TrimSpace(value)
	if strings.EqualFold(p.Param("VALUE"), "DATE") || len(value) == 8 {
		t, err = time.Parse("20060102", value[:min(len(value), 8)])
		return t, true, err
	}
	if strings.HasSuffix(value, "Z") || strings.HasSuffix(value, "z") {
		t, err = time.Parse("20060102T150405Z", strings.ToUpper(value))
		return t, false, err
	}
	t, err = time.ParseInLocation("20060102T150405", value, r.location(p.Param("TZID")))
	return t, false, err
}

// align converts a time read from EXDATE or RECURRENCE-ID to the form of
// the event's start.
func (e *Event) align(t time.Time, allDay bool) time.Time {
	switch {
	case e.AllDay:
		y, m, d := t.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	case allDay:
		y, m, d := t.Date()
		hh, mm, ss := e.Start.Clock()
		return time.Date(y, m, d, hh, mm, ss, 0, e.Start.Location())
	}
	return t.In(e.Start.Location())
}

func parseAttendee(p *Prop) (Attendee, bool) {
	addr := strings.TrimSpace(p.Value)
	if len(addr) >= 7 && strings.EqualFold(addr[:7], "mailto:") {
		addr = addr[7:]
	}
	if dec, err := url.PathUnescape(addr); err == nil {
		addr = dec
	}
	addr = strings.TrimSpace(addr)
	if !strings.Contains(addr, "@") {
		addr = strings.TrimSpace(p.Param("EMAIL"))
	}
	if !strings.Contains(addr, "@") || strings.ContainsAny(addr, " <>\"") {
		return Attendee{}, false
	}
	a := Attendee{
		Email:         addr,
		Name:          strings.TrimSpace(p.Param("CN")),
		PartStat:      strings.ToUpper(strings.TrimSpace(p.Param("PARTSTAT"))),
		Role:          strings.ToUpper(strings.TrimSpace(p.Param("ROLE"))),
		ScheduleAgent: strings.ToUpper(strings.TrimSpace(p.Param("SCHEDULE-AGENT"))),
		RSVP:          strings.EqualFold(p.Param("RSVP"), "TRUE"),
	}
	if a.PartStat == "" {
		a.PartStat = NeedsAction
	}
	return a, true
}

func parseEvent(c *Component, r *resolver) *Event {
	e := &Event{
		Source:      c,
		UID:         strings.TrimSpace(c.Text("UID")),
		Summary:     strings.TrimSpace(c.Text("SUMMARY")),
		Description: strings.TrimSpace(c.Text("DESCRIPTION")),
		Location:    strings.TrimSpace(c.Text("LOCATION")),
		Status:      strings.ToUpper(strings.TrimSpace(c.Text("STATUS"))),
		Comment:     strings.TrimSpace(c.Text("COMMENT")),
		Transparent: strings.EqualFold(strings.TrimSpace(c.Text("TRANSP")), "TRANSPARENT"),
	}
	if p := c.Get("URL"); p != nil {
		e.URL = strings.TrimSpace(p.Value)
	}
	if n, err := strconv.Atoi(strings.TrimSpace(c.Text("SEQUENCE"))); err == nil && n > 0 {
		e.Sequence = n
	}
	switch strings.ToUpper(strings.TrimSpace(c.Text("X-MICROSOFT-CDO-BUSYSTATUS"))) {
	case "OOF":
		e.OutOfOffice = true
	case "FREE":
		e.Transparent = true
	}
	if p := c.Get("DTSTAMP"); p != nil {
		if t, _, err := parseTime(p, p.Value, r); err == nil {
			e.Stamp = t.UTC()
		}
	}
	if p := c.Get("DTSTART"); p != nil {
		if start, allDay, err := parseTime(p, p.Value, r); err == nil {
			e.Start, e.AllDay = start, allDay
			if !allDay {
				e.Zone = zoneName(start.Location())
				e.Start = start.In(locationOf(e.Zone))
			}
		}
	}
	if !e.Start.IsZero() {
		e.parseEnd(c, r)
		if p := c.Get("RRULE"); p != nil {
			if rule, err := ParseRRule(p.Value); err == nil {
				rule.Normalize(e.Start.Location(), e.AllDay)
				e.RRule = rule.String()
			}
		}
		for _, p := range c.GetAll("EXDATE") {
			for _, v := range strings.Split(p.Value, ",") {
				if t, allDay, err := parseTime(p, v, r); err == nil {
					e.ExDates = append(e.ExDates, e.align(t, allDay))
				}
			}
		}
	}
	if p := c.Get("RECURRENCE-ID"); p != nil {
		if t, allDay, err := parseTime(p, p.Value, r); err == nil {
			if e.Start.IsZero() {
				e.RecurrenceID = t
			} else {
				e.RecurrenceID = e.align(t, allDay)
			}
		}
	}
	if p := c.Get("ORGANIZER"); p != nil {
		if a, ok := parseAttendee(p); ok {
			e.Organizer = &a
		}
	}
	seen := map[string]bool{}
	for _, p := range c.GetAll("ATTENDEE") {
		if a, ok := parseAttendee(p); ok && !seen[strings.ToLower(a.Email)] {
			seen[strings.ToLower(a.Email)] = true
			e.Attendees = append(e.Attendees, a)
		}
	}
	return e
}

func (e *Event) parseEnd(c *Component, r *resolver) {
	if p := c.Get("DTEND"); p != nil {
		if end, endAllDay, err := parseTime(p, p.Value, r); err == nil {
			y, m, d := end.Date()
			switch {
			case e.AllDay:
				e.End = time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
			case endAllDay:
				e.End = time.Date(y, m, d, 0, 0, 0, 0, e.Start.Location())
			default:
				e.End = end.In(e.Start.Location())
			}
		}
	} else if p := c.Get("DURATION"); p != nil {
		if days, d, ok := ParseDuration(p.Value); ok {
			e.End = e.Start.AddDate(0, 0, days).Add(d)
		}
	}
	if e.AllDay {
		y, m, d := e.End.Date()
		e.End = time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		if !e.End.After(e.Start) {
			e.End = e.Start.AddDate(0, 0, 1)
		}
	} else if e.End.Before(e.Start) {
		e.End = e.Start
	}
}

// ParseDuration parses a DURATION value such as P1D, -PT15M or P1DT2H
// into whole days and a remaining exact duration.
func ParseDuration(s string) (days int, d time.Duration, ok bool) {
	s = strings.ToUpper(strings.TrimSpace(s))
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimLeft(s, "+-")
	if len(s) < 3 || s[0] != 'P' {
		return 0, 0, false
	}
	inTime, timeParts, num, hasNum := false, 0, 0, false
	for _, ch := range s[1:] {
		if ch >= '0' && ch <= '9' {
			num, hasNum = num*10+int(ch-'0'), true
			if num > 10_000_000 {
				return 0, 0, false
			}
			continue
		}
		if ch == 'T' && !inTime && !hasNum {
			inTime = true
			continue
		}
		if !hasNum {
			return 0, 0, false
		}
		switch {
		case ch == 'W' && !inTime:
			days += 7 * num
		case ch == 'D' && !inTime:
			days += num
		case ch == 'H' && inTime:
			d += time.Duration(num) * time.Hour
		case ch == 'M' && inTime:
			d += time.Duration(num) * time.Minute
		case ch == 'S' && inTime:
			d += time.Duration(num) * time.Second
		default:
			return 0, 0, false
		}
		if inTime {
			timeParts++
		}
		num, hasNum = 0, false
	}
	if hasNum || (inTime && timeParts == 0) || days > 100_000 {
		return 0, 0, false
	}
	if neg {
		days, d = -days, -d
	}
	return days, d, true
}

// formatTime returns the value and parameters for a time of the event.
func (e *Event) formatTime(t time.Time) (string, map[string][]string) {
	switch {
	case e.AllDay:
		return t.UTC().Format("20060102"), map[string][]string{"VALUE": {"DATE"}}
	case e.Zone == "" || e.Zone == "UTC":
		return t.UTC().Format("20060102T150405Z"), nil
	}
	return t.In(locationOf(e.Zone)).Format("20060102T150405"), map[string][]string{"TZID": {e.Zone}}
}

func (e *Event) addTime(c *Component, name string, t time.Time) {
	v, params := e.formatTime(t)
	c.Props = append(c.Props, &Prop{Name: name, Params: params, Value: v})
}

func attendeeProp(name string, a Attendee, attendee bool) *Prop {
	p := &Prop{Name: name, Value: "mailto:" + a.Email}
	if a.Name != "" {
		p.SetParam("CN", a.Name)
	}
	if attendee {
		p.SetParam("CUTYPE", "INDIVIDUAL")
		role := a.Role
		if role == "" {
			role = "REQ-PARTICIPANT"
		}
		p.SetParam("ROLE", role)
		if a.ScheduleAgent != "" && !strings.EqualFold(a.ScheduleAgent, "SERVER") {
			p.SetParam("SCHEDULE-AGENT", a.ScheduleAgent)
		}
		stat := a.PartStat
		if stat == "" {
			stat = NeedsAction
		}
		p.SetParam("PARTSTAT", stat)
		if a.RSVP {
			p.SetParam("RSVP", "TRUE")
		}
	}
	return p
}

// Component returns the VEVENT component of e.
func (e *Event) Component() *Component {
	c := &Component{Name: "VEVENT"}
	c.AddText("UID", e.UID)
	stamp := e.Stamp
	if stamp.IsZero() {
		stamp = time.Now()
	}
	c.Add("DTSTAMP", stamp.UTC().Format("20060102T150405Z"))
	c.Add("SEQUENCE", strconv.Itoa(e.Sequence))
	if !e.Start.IsZero() {
		e.addTime(c, "DTSTART", e.Start)
		if !e.End.IsZero() {
			e.addTime(c, "DTEND", e.End)
		}
	}
	if !e.RecurrenceID.IsZero() {
		e.addTime(c, "RECURRENCE-ID", e.RecurrenceID)
	}
	if e.RRule != "" {
		c.Add("RRULE", e.RRule)
	}
	if len(e.ExDates) > 0 {
		ex := slices.Clone(e.ExDates)
		slices.SortFunc(ex, func(a, b time.Time) int { return a.Compare(b) })
		vals := make([]string, len(ex))
		var params map[string][]string
		for i, t := range ex {
			vals[i], params = e.formatTime(t)
		}
		c.Props = append(c.Props, &Prop{Name: "EXDATE", Params: params, Value: strings.Join(vals, ",")})
	}
	if e.Summary != "" {
		c.AddText("SUMMARY", e.Summary)
	}
	if e.Location != "" {
		c.AddText("LOCATION", e.Location)
	}
	if e.Description != "" {
		c.AddText("DESCRIPTION", e.Description)
	}
	if e.Status != "" {
		c.Add("STATUS", e.Status)
	}
	transp, busy := "OPAQUE", "BUSY"
	if e.Transparent {
		transp, busy = "TRANSPARENT", "FREE"
	}
	if e.OutOfOffice {
		busy = "OOF"
	}
	c.Add("TRANSP", transp)
	c.Add("X-MICROSOFT-CDO-BUSYSTATUS", busy)
	if e.Organizer != nil {
		c.Props = append(c.Props, attendeeProp("ORGANIZER", *e.Organizer, false))
	}
	for _, a := range e.Attendees {
		c.Props = append(c.Props, attendeeProp("ATTENDEE", a, true))
	}
	if e.Comment != "" {
		c.AddText("COMMENT", e.Comment)
	}
	if e.URL != "" {
		c.Add("URL", e.URL)
	}
	if e.Extra != nil {
		c.Props = append(c.Props, e.Extra.Props...)
		c.Children = append(c.Children, e.Extra.Children...)
	}
	return c
}

// Encode serializes the calendar with a VTIMEZONE for every time zone its
// events use.
func (cal *Calendar) Encode() []byte {
	root := &Component{Name: "VCALENDAR"}
	root.Add("VERSION", "2.0")
	root.Add("PRODID", "-//TitoMail//Calendar//EN")
	root.Add("CALSCALE", "GREGORIAN")
	if cal.Method != "" {
		root.Add("METHOD", cal.Method)
	}
	if cal.Name != "" {
		root.AddText("X-WR-CALNAME", cal.Name)
	}
	if cal.TimeZone != "" {
		root.AddText("X-WR-TIMEZONE", cal.TimeZone)
	}
	type span struct{ from, to int }
	spans := map[string]span{}
	for _, e := range cal.Events {
		if e.AllDay || e.Zone == "" || e.Zone == "UTC" || e.Start.IsZero() {
			continue
		}
		loc := LoadZone(e.Zone)
		if loc == nil {
			continue
		}
		start := e.Start.In(loc)
		s := span{start.Year(), max(start.Year(), e.End.In(loc).Year())}
		if e.RRule != "" {
			if r, err := ParseRRule(e.RRule); err == nil {
				if last, ok := r.LastStart(start); ok {
					s.to = max(s.to, last.Year())
				} else {
					s.to = max(s.to, settledYear)
				}
			}
		}
		if old, ok := spans[e.Zone]; ok {
			s.from, s.to = min(s.from, old.from), max(s.to, old.to)
		}
		spans[e.Zone] = s
	}
	zones := make([]string, 0, len(spans))
	for z := range spans {
		zones = append(zones, z)
	}
	slices.Sort(zones)
	for _, z := range zones {
		if vt := VTimezone(z, spans[z].from, spans[z].to); vt != nil {
			root.Children = append(root.Children, vt)
		}
	}
	for _, e := range cal.Events {
		root.Children = append(root.Children, e.Component())
	}
	return root.Encode()
}
