package holidays

import (
	"strings"
	"testing"
	"time"
)

func TestEaster(t *testing.T) {
	for y, want := range map[int]string{2000: "04-23", 2019: "04-21", 2024: "03-31", 2025: "04-20", 2038: "04-25"} {
		if got := easter(y).Format("01-02"); got != want {
			t.Errorf("easter(%d) = %s, want %s", y, got, want)
		}
	}
}

func list(code string, y int) string {
	var s []string
	for _, h := range Between(code, date(y, 1, 1), date(y+1, 1, 1)) {
		s = append(s, h.Date.Format("01-02")+" "+h.Name)
	}
	return strings.Join(s, "\n")
}

func TestHolidays(t *testing.T) {
	tests := []struct {
		code string
		year int
		want []string
	}{
		// Independence Day 2026 is a Saturday; New Year's Day 2022 is
		// observed in the previous year.
		{"US", 2026, []string{"01-19 Martin Luther King Jr. Day", "05-25 Memorial Day", "07-03 Independence Day (observed)", "07-04 Independence Day", "11-26 Thanksgiving Day"}},
		{"US", 2021, []string{"12-24 Christmas Day (observed)", "12-25 Christmas Day", "12-31 New Year's Day (observed)"}},
		// Christmas 2021 is a Saturday, so both substitutes follow.
		{"GB", 2021, []string{"04-02 Good Friday", "04-05 Easter Monday", "12-27 Christmas Day (substitute day)", "12-28 Boxing Day (substitute day)"}},
		{"GB", 2022, []string{"01-03 New Year's Day (substitute day)", "12-27 Christmas Day (substitute day)"}},
		{"KE", 2025, []string{"06-01 Madaraka Day", "06-02 Madaraka Day (observed)", "10-10 Mazingira Day"}},
		{"CA", 2024, []string{"05-20 Victoria Day", "10-14 Thanksgiving"}},
		{"IE", 2025, []string{"02-03 St. Brigid's Day"}},
		{"IE", 2030, []string{"02-01 St. Brigid's Day"}},
		{"DE", 2024, []string{"05-09 Ascension Day", "05-20 Whit Monday", "10-03 German Unity Day"}},
		{"NL", 2025, []string{"04-26 King's Day"}},
		{"AU", 2024, []string{"01-26 Australia Day", "06-10 King's Birthday"}},
	}
	for _, tc := range tests {
		got := list(tc.code, tc.year)
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s %d lacks %q; got\n%s", tc.code, tc.year, w, got)
			}
		}
	}
	if got := list("FR", 2024); strings.Contains(got, "observed") || strings.Count(got, "\n") != 10 {
		t.Errorf("FR 2024:\n%s", got)
	}
	if Between("XX", date(2024, 1, 1), date(2025, 1, 1)) != nil || Valid("XX") || !Valid("KE") {
		t.Error("unknown region")
	}
	if n := len(Regions()); n != len(countries) {
		t.Errorf("%d regions", n)
	}
	if h := Between("US", date(2024, 7, 4), date(2024, 7, 5)); len(h) != 1 || !h[0].Date.Equal(time.Date(2024, 7, 4, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("one day: %v", h)
	}
}
