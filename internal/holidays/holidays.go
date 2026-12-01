// Package holidays computes the national public holidays of a few
// countries for TitoMail's holiday calendars. Holidays that follow a lunar
// calendar (such as Eid) and one-off holidays proclaimed for a single year
// are not included.
package holidays

import (
	"slices"
	"strings"
	"time"
)

// Region is a country whose public holidays are known.
type Region struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// Holiday is a public holiday. Date is midnight UTC.
type Holiday struct {
	Date time.Time
	Name string
}

// substitution says when a holiday that falls on a weekend gives a day off
// on another day.
type substitution int

const (
	// usObserved moves Saturday holidays to Friday and Sunday ones to
	// Monday.
	usObserved substitution = iota + 1
	// nextWeekday moves weekend holidays to the next weekday that is not
	// a holiday.
	nextWeekday
	// sundayNext moves Sunday holidays to the next day that is not a
	// holiday.
	sundayNext
)

type day struct {
	date time.Time
	name string
	// sub marks holidays with a substitute day off.
	sub bool
}

type country struct {
	name   string
	sub    substitution
	suffix string
	days   func(y int) []day
}

func date(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// nth returns the n-th weekday wd of a month, counting from its end if n
// is negative.
func nth(y int, m time.Month, wd time.Weekday, n int) time.Time {
	if n > 0 {
		first := date(y, m, 1)
		return first.AddDate(0, 0, (int(wd)-int(first.Weekday())+7)%7+7*(n-1))
	}
	last := date(y, m+1, 0)
	return last.AddDate(0, 0, -((int(last.Weekday())-int(wd)+7)%7)-7*(-n-1))
}

// easter returns Easter Sunday (Gregorian, anonymous algorithm).
func easter(y int) time.Time {
	a, b, c := y%19, y/100, y%100
	d, e := b/4, b%4
	f := (b + 8) / 25
	g := (b - f + 1) / 3
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	month := (h + l - 7*m + 114) / 31
	return date(y, time.Month(month), (h+l-7*m+114)%31+1)
}

func fixed(y int, m time.Month, d int, name string) day {
	return day{date: date(y, m, d), name: name}
}

func sub(y int, m time.Month, d int, name string) day {
	return day{date: date(y, m, d), name: name, sub: true}
}

func at(t time.Time, name string) day { return day{date: t, name: name} }

var countries = map[string]country{
	"US": {name: "United States", sub: usObserved, suffix: " (observed)", days: func(y int) []day {
		out := []day{
			sub(y, 1, 1, "New Year's Day"),
			at(nth(y, 1, time.Monday, 3), "Martin Luther King Jr. Day"),
			at(nth(y, 2, time.Monday, 3), "Presidents' Day"),
			at(nth(y, 5, time.Monday, -1), "Memorial Day"),
		}
		if y >= 2021 {
			out = append(out, sub(y, 6, 19, "Juneteenth"))
		}
		return append(out,
			sub(y, 7, 4, "Independence Day"),
			at(nth(y, 9, time.Monday, 1), "Labor Day"),
			at(nth(y, 10, time.Monday, 2), "Columbus Day"),
			sub(y, 11, 11, "Veterans Day"),
			at(nth(y, 11, time.Thursday, 4), "Thanksgiving Day"),
			sub(y, 12, 25, "Christmas Day"),
		)
	}},
	"GB": {name: "United Kingdom (England and Wales)", sub: nextWeekday, suffix: " (substitute day)", days: func(y int) []day {
		e := easter(y)
		return []day{
			sub(y, 1, 1, "New Year's Day"),
			at(e.AddDate(0, 0, -2), "Good Friday"),
			at(e.AddDate(0, 0, 1), "Easter Monday"),
			at(nth(y, 5, time.Monday, 1), "Early May Bank Holiday"),
			at(nth(y, 5, time.Monday, -1), "Spring Bank Holiday"),
			at(nth(y, 8, time.Monday, -1), "Summer Bank Holiday"),
			sub(y, 12, 25, "Christmas Day"),
			sub(y, 12, 26, "Boxing Day"),
		}
	}},
	"IE": {name: "Ireland", sub: nextWeekday, suffix: " (observed)", days: func(y int) []day {
		out := []day{sub(y, 1, 1, "New Year's Day")}
		if y >= 2023 {
			brigid := nth(y, 2, time.Monday, 1)
			if date(y, 2, 1).Weekday() == time.Friday {
				brigid = date(y, 2, 1)
			}
			out = append(out, at(brigid, "St. Brigid's Day"))
		}
		return append(out,
			sub(y, 3, 17, "St. Patrick's Day"),
			at(easter(y).AddDate(0, 0, 1), "Easter Monday"),
			at(nth(y, 5, time.Monday, 1), "May Bank Holiday"),
			at(nth(y, 6, time.Monday, 1), "June Bank Holiday"),
			at(nth(y, 8, time.Monday, 1), "August Bank Holiday"),
			at(nth(y, 10, time.Monday, -1), "October Bank Holiday"),
			sub(y, 12, 25, "Christmas Day"),
			sub(y, 12, 26, "St. Stephen's Day"),
		)
	}},
	"CA": {name: "Canada", sub: nextWeekday, suffix: " (observed)", days: func(y int) []day {
		e := easter(y)
		victoria := date(y, 5, 24)
		victoria = victoria.AddDate(0, 0, -((int(victoria.Weekday()) - int(time.Monday) + 7) % 7))
		out := []day{
			sub(y, 1, 1, "New Year's Day"),
			at(e.AddDate(0, 0, -2), "Good Friday"),
			at(e.AddDate(0, 0, 1), "Easter Monday"),
			at(victoria, "Victoria Day"),
			sub(y, 7, 1, "Canada Day"),
			at(nth(y, 8, time.Monday, 1), "Civic Holiday"),
			at(nth(y, 9, time.Monday, 1), "Labour Day"),
		}
		if y >= 2021 {
			out = append(out, fixed(y, 9, 30, "National Day for Truth and Reconciliation"))
		}
		return append(out,
			at(nth(y, 10, time.Monday, 2), "Thanksgiving"),
			fixed(y, 11, 11, "Remembrance Day"),
			sub(y, 12, 25, "Christmas Day"),
			sub(y, 12, 26, "Boxing Day"),
		)
	}},
	"AU": {name: "Australia", sub: nextWeekday, suffix: " (observed)", days: func(y int) []day {
		e := easter(y)
		birthday := "King's Birthday"
		if y < 2023 {
			birthday = "Queen's Birthday"
		}
		return []day{
			sub(y, 1, 1, "New Year's Day"),
			sub(y, 1, 26, "Australia Day"),
			at(e.AddDate(0, 0, -2), "Good Friday"),
			at(e.AddDate(0, 0, -1), "Easter Saturday"),
			at(e.AddDate(0, 0, 1), "Easter Monday"),
			fixed(y, 4, 25, "Anzac Day"),
			at(nth(y, 6, time.Monday, 2), birthday),
			sub(y, 12, 25, "Christmas Day"),
			sub(y, 12, 26, "Boxing Day"),
		}
	}},
	"KE": {name: "Kenya", sub: sundayNext, suffix: " (observed)", days: func(y int) []day {
		e := easter(y)
		oct10 := "Mazingira Day"
		if y < 2024 {
			oct10 = "Utamaduni Day"
		}
		return []day{
			sub(y, 1, 1, "New Year's Day"),
			at(e.AddDate(0, 0, -2), "Good Friday"),
			at(e.AddDate(0, 0, 1), "Easter Monday"),
			sub(y, 5, 1, "Labour Day"),
			sub(y, 6, 1, "Madaraka Day"),
			sub(y, 10, 10, oct10),
			sub(y, 10, 20, "Mashujaa Day"),
			sub(y, 12, 12, "Jamhuri Day"),
			sub(y, 12, 25, "Christmas Day"),
			sub(y, 12, 26, "Boxing Day"),
		}
	}},
	"ZA": {name: "South Africa", sub: sundayNext, suffix: " (observed)", days: func(y int) []day {
		e := easter(y)
		return []day{
			sub(y, 1, 1, "New Year's Day"),
			sub(y, 3, 21, "Human Rights Day"),
			at(e.AddDate(0, 0, -2), "Good Friday"),
			at(e.AddDate(0, 0, 1), "Family Day"),
			sub(y, 4, 27, "Freedom Day"),
			sub(y, 5, 1, "Workers' Day"),
			sub(y, 6, 16, "Youth Day"),
			sub(y, 8, 9, "National Women's Day"),
			sub(y, 9, 24, "Heritage Day"),
			sub(y, 12, 16, "Day of Reconciliation"),
			sub(y, 12, 25, "Christmas Day"),
			sub(y, 12, 26, "Day of Goodwill"),
		}
	}},
	"DE": {name: "Germany", days: func(y int) []day {
		e := easter(y)
		return []day{
			fixed(y, 1, 1, "New Year's Day"),
			at(e.AddDate(0, 0, -2), "Good Friday"),
			at(e.AddDate(0, 0, 1), "Easter Monday"),
			fixed(y, 5, 1, "Labour Day"),
			at(e.AddDate(0, 0, 39), "Ascension Day"),
			at(e.AddDate(0, 0, 50), "Whit Monday"),
			fixed(y, 10, 3, "German Unity Day"),
			fixed(y, 12, 25, "Christmas Day"),
			fixed(y, 12, 26, "Second Day of Christmas"),
		}
	}},
	"FR": {name: "France", days: func(y int) []day {
		e := easter(y)
		return []day{
			fixed(y, 1, 1, "New Year's Day"),
			at(e.AddDate(0, 0, 1), "Easter Monday"),
			fixed(y, 5, 1, "Labour Day"),
			fixed(y, 5, 8, "Victory in Europe Day"),
			at(e.AddDate(0, 0, 39), "Ascension Day"),
			at(e.AddDate(0, 0, 50), "Whit Monday"),
			fixed(y, 7, 14, "Bastille Day"),
			fixed(y, 8, 15, "Assumption Day"),
			fixed(y, 11, 1, "All Saints' Day"),
			fixed(y, 11, 11, "Armistice Day"),
			fixed(y, 12, 25, "Christmas Day"),
		}
	}},
	"NL": {name: "Netherlands", days: func(y int) []day {
		e := easter(y)
		royal, name := date(y, 4, 27), "King's Day"
		if y < 2014 {
			royal, name = date(y, 4, 30), "Queen's Day"
		}
		if royal.Weekday() == time.Sunday {
			royal = royal.AddDate(0, 0, -1)
		}
		return []day{
			fixed(y, 1, 1, "New Year's Day"),
			at(e.AddDate(0, 0, -2), "Good Friday"),
			at(e, "Easter Sunday"),
			at(e.AddDate(0, 0, 1), "Easter Monday"),
			at(royal, name),
			fixed(y, 5, 5, "Liberation Day"),
			at(e.AddDate(0, 0, 39), "Ascension Day"),
			at(e.AddDate(0, 0, 49), "Whit Sunday"),
			at(e.AddDate(0, 0, 50), "Whit Monday"),
			fixed(y, 12, 25, "Christmas Day"),
			fixed(y, 12, 26, "Second Day of Christmas"),
		}
	}},
}

// Regions returns the supported countries sorted by name.
func Regions() []Region {
	out := make([]Region, 0, len(countries))
	for code, c := range countries {
		out = append(out, Region{Code: code, Name: c.name})
	}
	slices.SortFunc(out, func(a, b Region) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Valid reports whether code is a supported region.
func Valid(code string) bool {
	_, ok := countries[code]
	return ok
}

// Name returns the name of a region, or "" if it is not supported.
func Name(code string) string { return countries[code].name }

func weekend(t time.Time) bool {
	return t.Weekday() == time.Saturday || t.Weekday() == time.Sunday
}

func (c country) year(y int) []Holiday {
	days := c.days(y)
	taken := map[time.Time]bool{}
	for _, d := range days {
		taken[d.date] = true
	}
	out := make([]Holiday, 0, len(days)+2)
	for _, d := range days {
		out = append(out, Holiday{Date: d.date, Name: d.name})
		if !d.sub {
			continue
		}
		var obs time.Time
		switch {
		case c.sub == usObserved && d.date.Weekday() == time.Saturday:
			obs = d.date.AddDate(0, 0, -1)
		case c.sub == usObserved && d.date.Weekday() == time.Sunday:
			obs = d.date.AddDate(0, 0, 1)
		case c.sub == nextWeekday && weekend(d.date):
			obs = d.date.AddDate(0, 0, 1)
			for weekend(obs) || taken[obs] {
				obs = obs.AddDate(0, 0, 1)
			}
		case c.sub == sundayNext && d.date.Weekday() == time.Sunday:
			obs = d.date.AddDate(0, 0, 1)
			for taken[obs] {
				obs = obs.AddDate(0, 0, 1)
			}
		}
		if !obs.IsZero() {
			taken[obs] = true
			out = append(out, Holiday{Date: obs, Name: d.name + c.suffix})
		}
	}
	return out
}

// Between returns the holidays of a region on the dates from (inclusive)
// to (exclusive), sorted by date. Both are dates at midnight UTC.
func Between(code string, from, to time.Time) []Holiday {
	c, ok := countries[code]
	if !ok || !from.Before(to) {
		return nil
	}
	var out []Holiday
	// Observed days can fall in the previous or next year.
	for y := max(from.Year()-1, 1900); y <= min(to.Year()+1, 2200); y++ {
		for _, h := range c.year(y) {
			if !h.Date.Before(from) && h.Date.Before(to) {
				out = append(out, h)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Holiday) int { return a.Date.Compare(b.Date) })
	return out
}
