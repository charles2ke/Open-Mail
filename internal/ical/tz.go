package ical

import (
	"fmt"
	"slices"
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

type transition struct {
	at       time.Time
	from, to int
	abbr     string
	dst      bool
}

// transitions returns the UTC offset changes of loc during year.
func transitions(loc *time.Location, year int) []transition {
	var out []transition
	t := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(year+1, 1, 1, 0, 0, 0, 0, time.UTC)
	_, prev := t.In(loc).Zone()
	for t.Before(end) {
		next := t.Add(24 * time.Hour)
		if _, off := next.In(loc).Zone(); off != prev {
			lo, hi := t, next
			for hi.Sub(lo) > time.Second {
				mid := lo.Add(hi.Sub(lo) / 2).Truncate(time.Second)
				if _, o := mid.In(loc).Zone(); o == prev {
					lo = mid
				} else {
					hi = mid
				}
			}
			local := hi.In(loc)
			abbr, _ := local.Zone()
			out = append(out, transition{at: hi, from: prev, to: off, abbr: abbr, dst: local.IsDST()})
			prev = off
		}
		t = next
	}
	return out
}

// VTimezone returns a VTIMEZONE component that describes the rules of an
// IANA zone around year and for future recurring transitions, or nil if the
// zone is unknown.
func VTimezone(name string, year int) *Component {
	return vtimezoneRange(name, year-1, year+1, true)
}

func vtimezoneRange(name string, firstYear, lastYear int, recurring bool) *Component {
	loc := LoadZone(name)
	if loc == nil {
		return nil
	}
	if firstYear > lastYear {
		firstYear, lastYear = lastYear, firstYear
	}
	if firstYear < 1 {
		firstYear = 1
	}
	c := &Component{Name: "VTIMEZONE"}
	c.Add("TZID", name)
	var trans []transition
	for y := firstYear; y <= lastYear; y++ {
		trans = append(trans, transitions(loc, y)...)
	}
	var future []transition
	if recurring && lastYear < 9995 {
		future = recurringTransitions(loc, lastYear+1)
	}
	if len(trans) == 0 && len(future) == 0 {
		abbr, off := time.Date(firstYear, 1, 1, 0, 0, 0, 0, loc).Zone()
		std := &Component{Name: "STANDARD"}
		std.Add("DTSTART", "19700101T000000")
		std.Add("TZOFFSETFROM", formatOffset(off))
		std.Add("TZOFFSETTO", formatOffset(off))
		std.AddText("TZNAME", abbr)
		c.Children = append(c.Children, std)
		return c
	}
	for _, tr := range trans {
		c.Children = append(c.Children, transitionComponent(tr, false))
	}
	for _, tr := range future {
		c.Children = append(c.Children, transitionComponent(tr, true))
	}
	return c
}

func recurringTransitions(loc *time.Location, firstYear int) []transition {
	const years = 4
	var sample [][]transition
	for i := 0; i < years; i++ {
		sample = append(sample, transitions(loc, firstYear+i))
	}
	if len(sample[0]) == 0 {
		return nil
	}
	for _, year := range sample[1:] {
		if len(year) != len(sample[0]) {
			return nil
		}
		for i := range year {
			if !sameAnnualTransition(sample[0][i], year[i]) {
				return nil
			}
		}
	}
	return sample[0]
}

func sameAnnualTransition(a, b transition) bool {
	localA := a.at.In(time.FixedZone("", a.from))
	localB := b.at.In(time.FixedZone("", b.from))
	_, monthA, dayA := localA.Date()
	_, monthB, dayB := localB.Date()
	weekA := (dayA-1)/7 + 1
	weekB := (dayB-1)/7 + 1
	if dayA+7 > daysIn(localA.Year(), monthA) {
		weekA = -1
	}
	if dayB+7 > daysIn(localB.Year(), monthB) {
		weekB = -1
	}
	return a.from == b.from && a.to == b.to && a.abbr == b.abbr && a.dst == b.dst &&
		monthA == monthB && weekA == weekB && localA.Weekday() == localB.Weekday() &&
		localA.Hour() == localB.Hour() && localA.Minute() == localB.Minute() && localA.Second() == localB.Second()
}

func transitionComponent(tr transition, recurring bool) *Component {
	kind := "STANDARD"
	if tr.dst {
		kind = "DAYLIGHT"
	}
	sub := &Component{Name: kind}
	local := tr.at.In(time.FixedZone("", tr.from))
	sub.Add("DTSTART", local.Format("20060102T150405"))
	sub.Add("TZOFFSETFROM", formatOffset(tr.from))
	sub.Add("TZOFFSETTO", formatOffset(tr.to))
	sub.AddText("TZNAME", tr.abbr)
	if recurring {
		_, m, d := local.Date()
		n := (d-1)/7 + 1
		if d+7 > daysIn(local.Year(), m) {
			n = -1
		}
		sub.Add("RRULE", fmt.Sprintf("FREQ=YEARLY;BYMONTH=%d;BYDAY=%d%s", m, n, dayNames[local.Weekday()]))
	}
	return sub
}
