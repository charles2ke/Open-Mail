package ical

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	// Embed the time zone database so zones work on minimal images.
	_ "time/tzdata"
)

// windowsZones maps the Windows time zone names used by Outlook and
// Exchange to IANA zones (from CLDR windowsZones.xml, territory 001).
var windowsZones = map[string]string{
	"Dateline Standard Time":          "Etc/GMT+12",
	"UTC-11":                          "Etc/GMT+11",
	"Aleutian Standard Time":          "America/Adak",
	"Hawaiian Standard Time":          "Pacific/Honolulu",
	"Marquesas Standard Time":         "Pacific/Marquesas",
	"Alaskan Standard Time":           "America/Anchorage",
	"UTC-09":                          "Etc/GMT+9",
	"Pacific Standard Time (Mexico)":  "America/Tijuana",
	"UTC-08":                          "Etc/GMT+8",
	"Pacific Standard Time":           "America/Los_Angeles",
	"US Mountain Standard Time":       "America/Phoenix",
	"Mountain Standard Time (Mexico)": "America/Mazatlan",
	"Mountain Standard Time":          "America/Denver",
	"Yukon Standard Time":             "America/Whitehorse",
	"Central America Standard Time":   "America/Guatemala",
	"Central Standard Time":           "America/Chicago",
	"Easter Island Standard Time":     "Pacific/Easter",
	"Central Standard Time (Mexico)":  "America/Mexico_City",
	"Canada Central Standard Time":    "America/Regina",
	"SA Pacific Standard Time":        "America/Bogota",
	"Eastern Standard Time (Mexico)":  "America/Cancun",
	"Eastern Standard Time":           "America/New_York",
	"Haiti Standard Time":             "America/Port-au-Prince",
	"Cuba Standard Time":              "America/Havana",
	"US Eastern Standard Time":        "America/Indiana/Indianapolis",
	"Turks And Caicos Standard Time":  "America/Grand_Turk",
	"Paraguay Standard Time":          "America/Asuncion",
	"Atlantic Standard Time":          "America/Halifax",
	"Venezuela Standard Time":         "America/Caracas",
	"Central Brazilian Standard Time": "America/Cuiaba",
	"SA Western Standard Time":        "America/La_Paz",
	"Pacific SA Standard Time":        "America/Santiago",
	"Newfoundland Standard Time":      "America/St_Johns",
	"Tocantins Standard Time":         "America/Araguaina",
	"E. South America Standard Time":  "America/Sao_Paulo",
	"SA Eastern Standard Time":        "America/Cayenne",
	"Argentina Standard Time":         "America/Argentina/Buenos_Aires",
	"Greenland Standard Time":         "America/Nuuk",
	"Montevideo Standard Time":        "America/Montevideo",
	"Magallanes Standard Time":        "America/Punta_Arenas",
	"Saint Pierre Standard Time":      "America/Miquelon",
	"Bahia Standard Time":             "America/Bahia",
	"UTC-02":                          "Etc/GMT+2",
	"Mid-Atlantic Standard Time":      "Etc/GMT+2",
	"Azores Standard Time":            "Atlantic/Azores",
	"Cape Verde Standard Time":        "Atlantic/Cape_Verde",
	"UTC":                             "Etc/UTC",
	"Coordinated Universal Time":      "Etc/UTC",
	"GMT Standard Time":               "Europe/London",
	"Greenwich Standard Time":         "Atlantic/Reykjavik",
	"Sao Tome Standard Time":          "Africa/Sao_Tome",
	"Morocco Standard Time":           "Africa/Casablanca",
	"W. Europe Standard Time":         "Europe/Berlin",
	"Central Europe Standard Time":    "Europe/Budapest",
	"Romance Standard Time":           "Europe/Paris",
	"Central European Standard Time":  "Europe/Warsaw",
	"W. Central Africa Standard Time": "Africa/Lagos",
	"Jordan Standard Time":            "Asia/Amman",
	"GTB Standard Time":               "Europe/Bucharest",
	"Middle East Standard Time":       "Asia/Beirut",
	"Egypt Standard Time":             "Africa/Cairo",
	"E. Europe Standard Time":         "Europe/Chisinau",
	"Syria Standard Time":             "Asia/Damascus",
	"West Bank Standard Time":         "Asia/Hebron",
	"South Africa Standard Time":      "Africa/Johannesburg",
	"FLE Standard Time":               "Europe/Kiev",
	"Israel Standard Time":            "Asia/Jerusalem",
	"South Sudan Standard Time":       "Africa/Juba",
	"Kaliningrad Standard Time":       "Europe/Kaliningrad",
	"Sudan Standard Time":             "Africa/Khartoum",
	"Libya Standard Time":             "Africa/Tripoli",
	"Namibia Standard Time":           "Africa/Windhoek",
	"Arabic Standard Time":            "Asia/Baghdad",
	"Turkey Standard Time":            "Europe/Istanbul",
	"Arab Standard Time":              "Asia/Riyadh",
	"Belarus Standard Time":           "Europe/Minsk",
	"Russian Standard Time":           "Europe/Moscow",
	"E. Africa Standard Time":         "Africa/Nairobi",
	"Volgograd Standard Time":         "Europe/Volgograd",
	"Iran Standard Time":              "Asia/Tehran",
	"Arabian Standard Time":           "Asia/Dubai",
	"Astrakhan Standard Time":         "Europe/Astrakhan",
	"Azerbaijan Standard Time":        "Asia/Baku",
	"Russia Time Zone 3":              "Europe/Samara",
	"Mauritius Standard Time":         "Indian/Mauritius",
	"Saratov Standard Time":           "Europe/Saratov",
	"Georgian Standard Time":          "Asia/Tbilisi",
	"Caucasus Standard Time":          "Asia/Yerevan",
	"Afghanistan Standard Time":       "Asia/Kabul",
	"West Asia Standard Time":         "Asia/Tashkent",
	"Ekaterinburg Standard Time":      "Asia/Yekaterinburg",
	"Pakistan Standard Time":          "Asia/Karachi",
	"Qyzylorda Standard Time":         "Asia/Qyzylorda",
	"India Standard Time":             "Asia/Kolkata",
	"Sri Lanka Standard Time":         "Asia/Colombo",
	"Nepal Standard Time":             "Asia/Kathmandu",
	"Central Asia Standard Time":      "Asia/Almaty",
	"Bangladesh Standard Time":        "Asia/Dhaka",
	"Omsk Standard Time":              "Asia/Omsk",
	"Myanmar Standard Time":           "Asia/Yangon",
	"SE Asia Standard Time":           "Asia/Bangkok",
	"Altai Standard Time":             "Asia/Barnaul",
	"W. Mongolia Standard Time":       "Asia/Hovd",
	"North Asia Standard Time":        "Asia/Krasnoyarsk",
	"N. Central Asia Standard Time":   "Asia/Novosibirsk",
	"Tomsk Standard Time":             "Asia/Tomsk",
	"China Standard Time":             "Asia/Shanghai",
	"North Asia East Standard Time":   "Asia/Irkutsk",
	"Singapore Standard Time":         "Asia/Singapore",
	"W. Australia Standard Time":      "Australia/Perth",
	"Taipei Standard Time":            "Asia/Taipei",
	"Ulaanbaatar Standard Time":       "Asia/Ulaanbaatar",
	"Aus Central W. Standard Time":    "Australia/Eucla",
	"Transbaikal Standard Time":       "Asia/Chita",
	"Tokyo Standard Time":             "Asia/Tokyo",
	"North Korea Standard Time":       "Asia/Pyongyang",
	"Korea Standard Time":             "Asia/Seoul",
	"Yakutsk Standard Time":           "Asia/Yakutsk",
	"Cen. Australia Standard Time":    "Australia/Adelaide",
	"AUS Central Standard Time":       "Australia/Darwin",
	"E. Australia Standard Time":      "Australia/Brisbane",
	"AUS Eastern Standard Time":       "Australia/Sydney",
	"West Pacific Standard Time":      "Pacific/Port_Moresby",
	"Tasmania Standard Time":          "Australia/Hobart",
	"Vladivostok Standard Time":       "Asia/Vladivostok",
	"Lord Howe Standard Time":         "Australia/Lord_Howe",
	"Bougainville Standard Time":      "Pacific/Bougainville",
	"Russia Time Zone 10":             "Asia/Srednekolymsk",
	"Magadan Standard Time":           "Asia/Magadan",
	"Norfolk Standard Time":           "Pacific/Norfolk",
	"Sakhalin Standard Time":          "Asia/Sakhalin",
	"Central Pacific Standard Time":   "Pacific/Guadalcanal",
	"Russia Time Zone 11":             "Asia/Kamchatka",
	"New Zealand Standard Time":       "Pacific/Auckland",
	"UTC+12":                          "Etc/GMT-12",
	"Fiji Standard Time":              "Pacific/Fiji",
	"Chatham Islands Standard Time":   "Pacific/Chatham",
	"UTC+13":                          "Etc/GMT-13",
	"Tonga Standard Time":             "Pacific/Tongatapu",
	"Samoa Standard Time":             "Pacific/Apia",
	"Line Islands Standard Time":      "Pacific/Kiritimati",
}

var zoneCache sync.Map // name -> *time.Location

// LoadZone resolves an IANA time zone name, a Windows time zone name or a
// vendor-prefixed IANA name (such as /mozilla.org/20050126_1/Europe/Paris).
// It returns nil for unknown names, "" and "Local".
func LoadZone(name string) *time.Location {
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, "local") || len(name) > 100 {
		return nil
	}
	if v, ok := zoneCache.Load(name); ok {
		return v.(*time.Location)
	}
	loc := loadZone(name)
	if loc != nil {
		zoneCache.Store(name, loc)
	}
	return loc
}

func loadZone(name string) *time.Location {
	if loc, err := time.LoadLocation(name); err == nil {
		return loc
	}
	if iana, ok := windowsZones[name]; ok {
		if loc, err := time.LoadLocation(iana); err == nil {
			return loc
		}
	}
	parts := strings.Split(name, "/")
	for i := 1; i < len(parts)-1; i++ {
		if loc, err := time.LoadLocation(strings.Join(parts[i:], "/")); err == nil {
			return loc
		}
	}
	return nil
}

// ValidZone reports whether name is the canonical name of an IANA time
// zone, which can be stored with an event.
func ValidZone(name string) bool {
	loc := LoadZone(name)
	return loc != nil && loc.String() == name
}

// zoneName returns the name under which times in loc are stored: the IANA
// name of the zone, or "UTC" for UTC and for unnamed zones.
func zoneName(loc *time.Location) string {
	if loc == nil {
		return "UTC"
	}
	if n := loc.String(); ValidZone(n) {
		return n
	}
	return "UTC"
}

// locationOf returns the location of a stored zone name, UTC if unknown.
func locationOf(zone string) *time.Location {
	if loc := LoadZone(zone); loc != nil {
		return loc
	}
	return time.UTC
}

// resolver turns TZID parameters into locations.
type resolver struct {
	def   *time.Location
	vtz   map[string]*Component
	cache map[string]*time.Location
}

func (r *resolver) location(tzid string) *time.Location {
	tzid = strings.TrimSpace(tzid)
	if tzid == "" {
		return r.def
	}
	if loc, ok := r.cache[tzid]; ok {
		return loc
	}
	loc := LoadZone(tzid)
	if loc == nil && r.vtz[tzid] != nil {
		loc = guessZone(r.vtz[tzid])
	}
	if loc == nil {
		loc = r.def
	}
	if r.cache == nil {
		r.cache = map[string]*time.Location{}
	}
	r.cache[tzid] = loc
	return loc
}

func parseOffset(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if len(s) != 5 && len(s) != 7 || (s[0] != '+' && s[0] != '-') {
		return 0, false
	}
	var h, m, sec int
	if _, err := fmt.Sscanf(s[1:3], "%d", &h); err != nil {
		return 0, false
	}
	if _, err := fmt.Sscanf(s[3:5], "%d", &m); err != nil {
		return 0, false
	}
	if len(s) == 7 {
		if _, err := fmt.Sscanf(s[5:7], "%d", &sec); err != nil {
			return 0, false
		}
	}
	off := h*3600 + m*60 + sec
	if s[0] == '-' {
		off = -off
	}
	return off, true
}

func formatOffset(off int) string {
	sign := "+"
	if off < 0 {
		sign, off = "-", -off
	}
	s := fmt.Sprintf("%s%02d%02d", sign, off/3600, off/60%60)
	if off%60 != 0 {
		s += fmt.Sprintf("%02d", off%60)
	}
	return s
}

var candidateZones = func() []string {
	seen := map[string]bool{}
	var out []string
	for _, z := range windowsZones {
		if !seen[z] {
			seen[z] = true
			out = append(out, z)
		}
	}
	slices.Sort(out)
	return out
}()

// guessZone finds an IANA zone with the offsets of an unnamed VTIMEZONE.
func guessZone(vt *Component) *time.Location {
	var std, dst int
	hasStd, hasDst := false, false
	for _, ch := range vt.Children {
		off, ok := parseOffset(ch.Text("TZOFFSETTO"))
		if !ok {
			continue
		}
		switch ch.Name {
		case "STANDARD":
			std, hasStd = off, true
		case "DAYLIGHT":
			dst, hasDst = off, true
		}
	}
	switch {
	case !hasStd && !hasDst:
		return nil
	case !hasStd:
		std = dst
	case !hasDst:
		dst = std
	}
	year := time.Now().Year()
	for _, name := range candidateZones {
		loc := LoadZone(name)
		if loc == nil {
			continue
		}
		_, jan := time.Date(year, 1, 15, 12, 0, 0, 0, loc).Zone()
		_, jul := time.Date(year, 7, 15, 12, 0, 0, 0, loc).Zone()
		if (jan == std && jul == dst) || (jan == dst && jul == std) {
			return loc
		}
	}
	return time.FixedZone("", std)
}

// zoneYears is how many years past the last event a VTIMEZONE describes
// the changes of offset of its zone.
const zoneYears = 60

// settledYear is a year by which the time zone data of every zone has
// settled into yearly rules. Before it, changes that follow no yearly
// rule, such as Palestine's around Ramadan, may be listed one by one.
const settledYear = 2200

// weekdayCycle is how many years it takes the weekday of a date to cycle
// through every position. Rules that held that long at the end of a
// VTIMEZONE are taken to hold for good.
const weekdayCycle = 28

const localTime = "20060102T150405"

type transition struct {
	at       time.Time // in UTC
	from, to int
	abbr     string
	dst      bool
}

// onset returns the wall-clock time of the change, before it, as
// VTIMEZONE observances state it.
func (tr transition) onset() time.Time {
	return tr.at.In(time.FixedZone("", tr.from))
}

// transitions returns the UTC offset changes of loc before until, from the
// one that set the offset in effect at from. Changes of the abbreviation
// alone are left out.
func transitions(loc *time.Location, from, until time.Time) []transition {
	t := from.In(loc)
	_, off := t.Zone()
	for {
		start, _ := t.ZoneBounds()
		if start.IsZero() {
			break
		}
		t = start.Add(-time.Second)
		if _, o := t.Zone(); o != off {
			break
		}
	}
	var out []transition
	for {
		_, prev := t.Zone()
		_, end := t.ZoneBounds()
		if !end.IsZero() && !end.After(t) {
			// For times that follow a zone's TZ rule, Go gives the bounds
			// of years and stalls at the last day of leap years.
			end = t.Add(24 * time.Hour)
			if _, off := end.Zone(); off != prev {
				end = changeIn(t, end)
			}
		}
		if end.IsZero() || !end.Before(until) {
			return out
		}
		if abbr, off := end.Zone(); off != prev {
			out = append(out, transition{at: end.UTC(), from: prev, to: off, abbr: abbr, dst: end.IsDST()})
		}
		t = end
	}
}

// changeIn returns when the offset changes in (lo, hi], given that it
// differs at hi from that at lo.
func changeIn(lo, hi time.Time) time.Time {
	_, off := lo.Zone()
	for hi.Sub(lo) > time.Second {
		mid := lo.Add((hi.Sub(lo) / 2).Truncate(time.Second))
		if _, o := mid.Zone(); o == off {
			lo = mid
		} else {
			hi = mid
		}
	}
	return hi
}

// observance is a STANDARD or DAYLIGHT sub-component: a change of offset
// in each of a run of years, by a yearly rule, or changes on given dates.
type observance struct {
	trans  []transition
	onsets []time.Time
	rule   string // the BYxxx parts of a yearly RRULE, if any
}

type observanceKey struct {
	from, to int
	abbr     string
	dst      bool
	month    time.Month
	clock    int
}

// yearlyRule returns the BYxxx parts of a yearly RRULE that gives onsets,
// which are in consecutive years and the same month, or "" if none does.
func yearlyRule(onsets []time.Time) string {
	first := onsets[0]
	wd, n := first.Weekday(), (first.Day()-1)/7
	sameWd, sameN, last, sameDay := true, first.Day() <= 28, true, true
	lo, hi := first.Day(), first.Day()
	for _, t := range onsets {
		d := t.Day()
		sameWd = sameWd && t.Weekday() == wd
		sameN = sameN && (d-1)/7 == n
		last = last && d+7 > daysIn(t.Year(), t.Month())
		sameDay = sameDay && d == first.Day()
		lo, hi = min(lo, d), max(hi, d)
	}
	switch {
	case sameWd && sameN:
		return fmt.Sprintf("BYDAY=%d%s", n+1, dayNames[wd])
	case sameWd && last:
		return "BYDAY=-1" + dayNames[wd]
	case sameDay:
		return "BYMONTHDAY=" + strconv.Itoa(first.Day())
	case sameWd && hi-lo < 7:
		// A rule such as "the first Sunday on or after the 2nd".
		days := make([]string, 0, 7)
		for d := lo; d < lo+7 && d <= 31; d++ {
			days = append(days, strconv.Itoa(d))
		}
		return "BYDAY=" + dayNames[wd] + ";BYMONTHDAY=" + strings.Join(days, ",")
	}
	return ""
}

// observances groups changes of offset into yearly rules where they
// follow one, keeping the rule changes of the zone's history. Changes
// that follow no rule share a component per offset and name.
func observances(trans []transition) []*observance {
	var all []*observance
	runs := map[observanceKey]*observance{}
	for _, tr := range trans {
		on := tr.onset()
		h, m, s := on.Clock()
		k := observanceKey{tr.from, tr.to, tr.abbr, tr.dst, on.Month(), h*3600 + m*60 + s}
		if o := runs[k]; o != nil && o.onsets[len(o.onsets)-1].Year()+1 == on.Year() {
			if rule := yearlyRule(append(o.onsets, on)); rule != "" {
				o.trans, o.onsets, o.rule = append(o.trans, tr), append(o.onsets, on), rule
				continue
			}
		}
		o := &observance{trans: []transition{tr}, onsets: []time.Time{on}}
		runs[k] = o
		all = append(all, o)
	}
	var out []*observance
	dates := map[observanceKey]*observance{}
	for _, o := range all {
		if len(o.trans) > 1 {
			out = append(out, o)
			continue
		}
		tr := o.trans[0]
		k := observanceKey{from: tr.from, to: tr.to, abbr: tr.abbr, dst: tr.dst}
		if d := dates[k]; d != nil {
			d.trans, d.onsets = append(d.trans, tr), append(d.onsets, o.onsets[0])
			continue
		}
		dates[k] = o
		out = append(out, o)
	}
	return out
}

func (o *observance) component(forever bool) *Component {
	tr := o.trans[0]
	sub := &Component{Name: "STANDARD"}
	if tr.dst {
		sub.Name = "DAYLIGHT"
	}
	sub.Add("DTSTART", o.onsets[0].Format(localTime))
	sub.Add("TZOFFSETFROM", formatOffset(tr.from))
	sub.Add("TZOFFSETTO", formatOffset(tr.to))
	sub.AddText("TZNAME", tr.abbr)
	switch {
	case o.rule != "":
		rule := fmt.Sprintf("FREQ=YEARLY;BYMONTH=%d;%s", o.onsets[0].Month(), o.rule)
		if !forever {
			rule += ";UNTIL=" + o.trans[len(o.trans)-1].at.Format(localTime) + "Z"
		}
		sub.Add("RRULE", rule)
	case len(o.onsets) > 1:
		// One date per property, the first too: some clients (ical.js)
		// read only the first date of each RDATE, and ignore DTSTART in
		// observances with RDATEs.
		for _, on := range o.onsets {
			sub.Add("RDATE", on.Format(localTime))
		}
	}
	return sub
}

// VTimezone returns a VTIMEZONE component that describes an IANA zone for
// times from the start of year from, or nil if the zone is unknown. It
// lists the changes of offset until zoneYears after year to, by the
// zone's rules of each period, so that clients that use it rather than
// their own time zone data place events of any year correctly. The rules
// in effect at the end repeat forever if they held for a weekday cycle.
func VTimezone(name string, from, to int) *Component {
	loc := LoadZone(name)
	if loc == nil {
		return nil
	}
	c := &Component{Name: "VTIMEZONE"}
	c.Add("TZID", name)
	start := time.Date(from, 1, 1, 0, 0, 0, 0, loc)
	// The rules of settledYear hold for good, so later years need no
	// listing; and iCalendar years have four digits.
	end := min(max(from, min(to, settledYear))+zoneYears, 9999)
	trans := transitions(loc, start, time.Date(end+1, 1, 1, 0, 0, 0, 0, time.UTC))
	if len(trans) == 0 || trans[0].at.After(start) {
		// The offset at start has held since the zone's data begins.
		abbr, off := start.Zone()
		base := &Component{Name: "STANDARD"}
		if start.IsDST() {
			base.Name = "DAYLIGHT"
		}
		base.Add("DTSTART", start.Format(localTime))
		base.Add("TZOFFSETFROM", formatOffset(off))
		base.Add("TZOFFSETTO", formatOffset(off))
		base.AddText("TZNAME", abbr)
		c.Children = append(c.Children, base)
	}
	obs := observances(trans)
	cycle := time.Date(end-weekdayCycle+1, 1, 1, 0, 0, 0, 0, time.UTC)
	forever := false
	for _, o := range obs {
		if o.trans[len(o.trans)-1].at.Before(cycle) {
			continue
		}
		if o.rule == "" || !o.trans[0].at.Before(cycle) || o.trans[len(o.trans)-1].at.Year() != end {
			forever = false
			break
		}
		forever = true
	}
	for _, o := range obs {
		c.Children = append(c.Children, o.component(forever && o.rule != "" && !o.trans[len(o.trans)-1].at.Before(cycle)))
	}
	return c
}
