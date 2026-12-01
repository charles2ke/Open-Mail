package ical

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrUnsupportedRule is returned for valid recurrence rules that use parts
// TitoMail does not implement (such as FREQ=HOURLY or BYWEEKNO).
var ErrUnsupportedRule = errors.New("unsupported recurrence rule")

// MaxCount is the largest supported COUNT of a recurrence rule.
const MaxCount = 5000

var dayNames = [7]string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

// WeekdayNum is a BYDAY entry such as MO, 2TU or -1FR.
type WeekdayNum struct {
	N   int
	Day time.Weekday
}

func (w WeekdayNum) String() string {
	if w.N == 0 {
		return dayNames[w.Day]
	}
	return strconv.Itoa(w.N) + dayNames[w.Day]
}

// RRule is a recurrence rule (RFC 5545 section 3.3.10). The DAILY, WEEKLY,
// MONTHLY and YEARLY frequencies are supported with INTERVAL, COUNT, UNTIL,
// BYDAY, BYMONTHDAY, BYMONTH, BYSETPOS and WKST.
type RRule struct {
	Freq     string
	Interval int
	Count    int
	// Until limits the last occurrence. With UntilDate it is a date
	// (midnight UTC) and the whole local day is included; with
	// UntilFloating it is a wall-clock time in the event's time zone,
	// stored as if it were UTC. Otherwise it is an instant.
	Until         time.Time
	UntilDate     bool
	UntilFloating bool
	ByDay         []WeekdayNum
	ByMonthDay    []int
	ByMonth       []int
	BySetPos      []int
	WeekStart     time.Weekday
}

func parseDay(s string) (time.Weekday, bool) {
	for i, n := range dayNames {
		if n == s {
			return time.Weekday(i), true
		}
	}
	return 0, false
}

func parseInts(v string, lo, hi int) ([]int, error) {
	var out []int
	for _, s := range strings.Split(v, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n < lo || n > hi || n == 0 {
			return nil, fmt.Errorf("invalid recurrence rule value %q", s)
		}
		out = append(out, n)
	}
	return out, nil
}

// ParseRRule parses the value of an RRULE property.
func ParseRRule(s string) (*RRule, error) {
	s = strings.TrimSpace(s)
	if len(s) > 6 && strings.EqualFold(s[:6], "RRULE:") {
		s = s[6:]
	}
	r := &RRule{Interval: 1, WeekStart: time.Monday}
	for _, part := range strings.Split(s, ";") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			return nil, fmt.Errorf("invalid recurrence rule part %q", part)
		}
		k, v = strings.ToUpper(strings.TrimSpace(k)), strings.ToUpper(strings.TrimSpace(v))
		var err error
		switch k {
		case "FREQ":
			switch v {
			case "DAILY", "WEEKLY", "MONTHLY", "YEARLY":
				r.Freq = v
			case "SECONDLY", "MINUTELY", "HOURLY":
				return nil, ErrUnsupportedRule
			default:
				return nil, fmt.Errorf("invalid recurrence frequency %q", v)
			}
		case "INTERVAL":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 1000 {
				return nil, fmt.Errorf("invalid recurrence interval %q", v)
			}
			r.Interval = n
		case "COUNT":
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return nil, fmt.Errorf("invalid recurrence count %q", v)
			}
			r.Count = min(n, MaxCount)
		case "UNTIL":
			switch {
			case len(v) == 8:
				r.Until, err = time.Parse("20060102", v)
				r.UntilDate = true
			case strings.HasSuffix(v, "Z"):
				r.Until, err = time.Parse("20060102T150405Z", v)
			default:
				r.Until, err = time.Parse("20060102T150405", v)
				r.UntilFloating = true
			}
			if err != nil {
				return nil, fmt.Errorf("invalid recurrence end %q", v)
			}
		case "BYDAY":
			for _, d := range strings.Split(v, ",") {
				d = strings.TrimSpace(d)
				if len(d) < 2 {
					return nil, fmt.Errorf("invalid weekday %q", d)
				}
				day, ok := parseDay(d[len(d)-2:])
				if !ok {
					return nil, fmt.Errorf("invalid weekday %q", d)
				}
				n := 0
				if num := d[:len(d)-2]; num != "" {
					n, err = strconv.Atoi(num)
					if err != nil || n == 0 || n < -53 || n > 53 {
						return nil, fmt.Errorf("invalid weekday %q", d)
					}
				}
				r.ByDay = append(r.ByDay, WeekdayNum{N: n, Day: day})
			}
		case "BYMONTHDAY":
			r.ByMonthDay, err = parseInts(v, -31, 31)
		case "BYMONTH":
			r.ByMonth, err = parseInts(v, 1, 12)
		case "BYSETPOS":
			r.BySetPos, err = parseInts(v, -366, 366)
		case "WKST":
			day, ok := parseDay(v)
			if !ok {
				return nil, fmt.Errorf("invalid week start %q", v)
			}
			r.WeekStart = day
		case "BYWEEKNO", "BYYEARDAY", "BYHOUR", "BYMINUTE", "BYSECOND", "RSCALE", "SKIP":
			return nil, ErrUnsupportedRule
		}
		if err != nil {
			return nil, err
		}
	}
	if r.Freq == "" {
		return nil, errors.New("recurrence rule has no frequency")
	}
	if r.Freq != "MONTHLY" && r.Freq != "YEARLY" {
		for _, d := range r.ByDay {
			if d.N != 0 {
				return nil, fmt.Errorf("numbered weekdays need a monthly or yearly rule")
			}
		}
	}
	return r, nil
}

func joinInts(list []int) string {
	s := make([]string, len(list))
	for i, n := range list {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ",")
}

// String returns the rule in its canonical form.
func (r *RRule) String() string {
	parts := []string{"FREQ=" + r.Freq}
	if r.Interval > 1 {
		parts = append(parts, "INTERVAL="+strconv.Itoa(r.Interval))
	}
	if r.Count > 0 {
		parts = append(parts, "COUNT="+strconv.Itoa(r.Count))
	}
	if !r.Until.IsZero() {
		switch {
		case r.UntilDate:
			parts = append(parts, "UNTIL="+r.Until.Format("20060102"))
		case r.UntilFloating:
			parts = append(parts, "UNTIL="+r.Until.Format("20060102T150405"))
		default:
			parts = append(parts, "UNTIL="+r.Until.UTC().Format("20060102T150405Z"))
		}
	}
	if len(r.ByMonth) > 0 {
		parts = append(parts, "BYMONTH="+joinInts(r.ByMonth))
	}
	if len(r.ByMonthDay) > 0 {
		parts = append(parts, "BYMONTHDAY="+joinInts(r.ByMonthDay))
	}
	if len(r.ByDay) > 0 {
		days := make([]string, len(r.ByDay))
		for i, d := range r.ByDay {
			days[i] = d.String()
		}
		parts = append(parts, "BYDAY="+strings.Join(days, ","))
	}
	if len(r.BySetPos) > 0 {
		parts = append(parts, "BYSETPOS="+joinInts(r.BySetPos))
	}
	if r.WeekStart != time.Monday {
		parts = append(parts, "WKST="+dayNames[r.WeekStart])
	}
	return strings.Join(parts, ";")
}

// Normalize converts UNTIL to the form RFC 5545 requires for an event
// starting in loc: a date for all-day events and a UTC time otherwise.
func (r *RRule) Normalize(loc *time.Location, allDay bool) {
	if r.Until.IsZero() {
		r.UntilDate, r.UntilFloating = false, false
		return
	}
	last := r.lastAllowed(loc)
	if allDay {
		y, m, d := last.In(loc).Date()
		r.Until = time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		r.UntilDate, r.UntilFloating = true, false
		return
	}
	r.Until = last.UTC().Truncate(time.Second)
	r.UntilDate, r.UntilFloating = false, false
}

// lastAllowed returns the latest instant at which an occurrence may start.
func (r *RRule) lastAllowed(loc *time.Location) time.Time {
	switch {
	case r.Until.IsZero():
		return time.Time{}
	case r.UntilDate:
		y, m, d := r.Until.Date()
		return time.Date(y, m, d+1, 0, 0, 0, 0, loc).Add(-time.Second)
	case r.UntilFloating:
		y, m, d := r.Until.Date()
		h, mi, s := r.Until.Clock()
		return time.Date(y, m, d, h, mi, s, 0, loc)
	}
	return r.Until
}

// LastStart returns the latest time at which an occurrence of the rule
// may start for an event first starting at dtstart, or false if the rule
// repeats forever.
func (r *RRule) LastStart(dtstart time.Time) (time.Time, bool) {
	switch {
	case r.Count > 0:
		occ := r.Expand(dtstart, dtstart, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), r.Count)
		if len(occ) == 0 {
			return dtstart, true
		}
		last := occ[len(occ)-1]
		if u := r.lastAllowed(dtstart.Location()); !u.IsZero() && u.Before(last) {
			last = u
		}
		return last, true
	case !r.Until.IsZero():
		u := r.lastAllowed(dtstart.Location())
		if u.Before(dtstart) {
			return dtstart, true
		}
		return u, true
	}
	return time.Time{}, false
}

func daysIn(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func (r *RRule) dayMatches(wd time.Weekday) bool {
	if len(r.ByDay) == 0 {
		return true
	}
	for _, d := range r.ByDay {
		if d.Day == wd {
			return true
		}
	}
	return false
}

func (r *RRule) monthMatches(m time.Month) bool {
	return len(r.ByMonth) == 0 || slices.Contains(r.ByMonth, int(m))
}

func (r *RRule) monthDayMatches(year int, month time.Month, day int) bool {
	if len(r.ByMonthDay) == 0 {
		return true
	}
	dim := daysIn(year, month)
	for _, md := range r.ByMonthDay {
		if md == day || (md < 0 && dim+md+1 == day) {
			return true
		}
	}
	return false
}

// nthWeekdays returns the days (1-based, counted from first) of all
// weekdays wd in a span of n days whose first day is a firstWd, selected
// by num as in BYDAY (0 for all).
func nthWeekdays(firstWd, wd time.Weekday, n, num int) []int {
	var all []int
	for day := 1 + (int(wd)-int(firstWd)+7)%7; day <= n; day += 7 {
		all = append(all, day)
	}
	switch {
	case num == 0:
		return all
	case num > 0 && num <= len(all):
		return all[num-1 : num]
	case num < 0 && -num <= len(all):
		return all[len(all)+num : len(all)+num+1]
	}
	return nil
}

// monthDays returns the days of a month selected by the rule; defDay is
// used when the rule has neither BYMONTHDAY nor BYDAY.
func (r *RRule) monthDays(year int, month time.Month, defDay int) []int {
	dim := daysIn(year, month)
	var days []int
	switch {
	case len(r.ByMonthDay) > 0:
		for _, md := range r.ByMonthDay {
			day := md
			if md < 0 {
				day = dim + md + 1
			}
			if day >= 1 && day <= dim && r.dayMatches(time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Weekday()) {
				days = append(days, day)
			}
		}
	case len(r.ByDay) > 0:
		first := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC).Weekday()
		for _, d := range r.ByDay {
			days = append(days, nthWeekdays(first, d.Day, dim, d.N)...)
		}
	case defDay <= dim:
		days = append(days, defDay)
	}
	return days
}

func (r *RRule) applySetPos(c []time.Time) []time.Time {
	slices.SortFunc(c, func(a, b time.Time) int { return a.Compare(b) })
	c = slices.CompactFunc(c, func(a, b time.Time) bool { return a.Equal(b) })
	if len(r.BySetPos) == 0 {
		return c
	}
	var out []time.Time
	for _, p := range r.BySetPos {
		i := p - 1
		if p < 0 {
			i = len(c) + p
		}
		if i >= 0 && i < len(c) {
			out = append(out, c[i])
		}
	}
	slices.SortFunc(out, func(a, b time.Time) int { return a.Compare(b) })
	return slices.CompactFunc(out, func(a, b time.Time) bool { return a.Equal(b) })
}

// Expand returns, in order and at most limit, the start times of the
// occurrences of an event first starting at dtstart that start in
// [from, to). Occurrences are computed in the location of dtstart, so they
// keep their wall-clock time across daylight saving time changes. All-day
// events use midnight UTC.
func (r *RRule) Expand(dtstart, from, to time.Time, limit int) []time.Time {
	if limit <= 0 || !from.Before(to) {
		return nil
	}
	loc := dtstart.Location()
	y, mo, d := dtstart.Date()
	hh, mm, ss := dtstart.Clock()
	at := func(year int, month time.Month, day int) time.Time {
		return time.Date(year, month, day, hh, mm, ss, 0, loc)
	}
	interval := max(r.Interval, 1)
	last := r.lastAllowed(loc)

	var out []time.Time
	count, done := 0, false
	emit := func(t time.Time) {
		if done || t.Before(dtstart) || (count > 0 && t.Equal(dtstart)) {
			return
		}
		if (!last.IsZero() && t.After(last)) || !t.Before(to) {
			done = true
			return
		}
		count++
		if r.Count > 0 && count > r.Count {
			done = true
			return
		}
		if !t.Before(from) {
			out = append(out, t)
			done = len(out) >= limit
		}
	}

	// DTSTART is always the first occurrence, even if the rule does not
	// match it.
	emit(dtstart)

	// Without COUNT, periods before from cannot matter and are skipped.
	skip := 0
	if r.Count == 0 && from.After(dtstart) {
		days := int(from.Sub(dtstart).Hours() / 24)
		switch r.Freq {
		case "DAILY":
			skip = (days - 2) / interval
		case "WEEKLY":
			skip = (days/7 - 1) / interval
		case "MONTHLY":
			skip = (days/31 - 1) / interval
		case "YEARLY":
			skip = (days/366 - 1) / interval
		}
		skip = max(skip, 0)
	}
	weekOffset := (int(dtstart.Weekday()) - int(r.WeekStart) + 7) % 7
	const maxPeriods = 100000
	for i := skip; i < skip+maxPeriods && !done; i++ {
		n := i * interval
		var periodStart time.Time
		var cands []time.Time
		switch r.Freq {
		case "DAILY":
			periodStart = time.Date(y, mo, d+n, 0, 0, 0, 0, loc)
			t := at(y, mo, d+n)
			ty, tm, td := periodStart.Date()
			if r.monthMatches(tm) && r.monthDayMatches(ty, tm, td) && r.dayMatches(periodStart.Weekday()) {
				cands = append(cands, t)
			}
		case "WEEKLY":
			ws := d - weekOffset + 7*n
			periodStart = time.Date(y, mo, ws, 0, 0, 0, 0, loc)
			days := r.ByDay
			if len(days) == 0 {
				days = []WeekdayNum{{Day: dtstart.Weekday()}}
			}
			for _, wd := range days {
				t := at(y, mo, ws+(int(wd.Day)-int(r.WeekStart)+7)%7)
				if r.monthMatches(t.Month()) {
					cands = append(cands, t)
				}
			}
		case "MONTHLY":
			periodStart = time.Date(y, mo+time.Month(n), 1, 0, 0, 0, 0, loc)
			py, pm, _ := periodStart.Date()
			if r.monthMatches(pm) {
				for _, day := range r.monthDays(py, pm, d) {
					cands = append(cands, at(py, pm, day))
				}
			}
		case "YEARLY":
			year := y + n
			periodStart = time.Date(year, 1, 1, 0, 0, 0, 0, loc)
			switch {
			case len(r.ByMonth) > 0:
				for _, m := range r.ByMonth {
					for _, day := range r.monthDays(year, time.Month(m), d) {
						cands = append(cands, at(year, time.Month(m), day))
					}
				}
			case len(r.ByMonthDay) > 0:
				for m := time.January; m <= time.December; m++ {
					for _, day := range r.monthDays(year, m, d) {
						cands = append(cands, at(year, m, day))
					}
				}
			case len(r.ByDay) > 0:
				first := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC).Weekday()
				ydays := time.Date(year, 12, 31, 0, 0, 0, 0, time.UTC).YearDay()
				for _, wd := range r.ByDay {
					for _, yd := range nthWeekdays(first, wd.Day, ydays, wd.N) {
						cands = append(cands, at(year, 1, yd))
					}
				}
			default:
				for _, day := range r.monthDays(year, mo, d) {
					cands = append(cands, at(year, mo, day))
				}
			}
		}
		if !periodStart.Before(to) || (!last.IsZero() && periodStart.After(last)) {
			break
		}
		for _, t := range r.applySetPos(cands) {
			emit(t)
		}
	}
	return out
}
