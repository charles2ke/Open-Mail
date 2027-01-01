package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDAVEventMetadata(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	u := newTestUser(t, st, "ann@example.test")
	cal, err := st.DefaultCalendarID(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2030, 1, 7, 9, 0, 0, 0, time.UTC)
	for _, name := range []string{"a", "b"} {
		ev := &CalendarEvent{UID: name, Kind: KindEvent, Start: start, End: start.Add(time.Hour), TimeZone: "UTC"}
		if err := st.PutDAVEvent(ctx, cal, name+".ics", 0, []*CalendarEvent{ev}, []byte("extra")); err != nil {
			t.Fatal(err)
		}
	}
	list, err := st.DAVEventMetadata(ctx, cal, 0, 1)
	if err != nil || len(list) != 1 || list[0].Name != "a.ics" || !list[0].MetadataOnly || list[0].Data != nil {
		t.Fatalf("limited metadata: %+v, %v", list, err)
	}
	second, err := st.DAVEventMetadataByName(ctx, cal, "b.ics")
	if err != nil || !second.MetadataOnly || second.Data != nil {
		t.Fatalf("metadata by name: %+v, %v", second, err)
	}
	full, err := st.DAVEvent(ctx, cal, "b.ics")
	if err != nil || full.Rev != second.Rev || string(full.Data) != "extra" {
		t.Fatalf("full event: %+v, %v", full, err)
	}
}

func TestDAVTracksEveryChange(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	u := newTestUser(t, st, "ann@example.test")
	cal, err := st.DefaultCalendarID(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateCalendar(ctx, u.ID, CalendarInput{Name: "Other", Color: "#112233"})
	if err != nil {
		t.Fatal(err)
	}
	objects := func(id, since int64) []*DAVObject {
		t.Helper()
		list, err := st.DAVEvents(ctx, id, since)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	start := time.Date(2030, 1, 7, 9, 0, 0, 0, time.UTC)
	event := func() *CalendarEvent {
		return &CalendarEvent{UID: "a", Kind: KindEvent, Title: "A", Start: start, End: start.Add(time.Hour), TimeZone: "UTC"}
	}
	if err := st.PutDAVEvent(ctx, cal, "a.ics", 0, []*CalendarEvent{event()}, []byte("extra")); err != nil {
		t.Fatal(err)
	}
	if err := st.PutDAVEvent(ctx, cal, "a.ics", 0, []*CalendarEvent{event()}, nil); !errors.Is(err, ErrPrecondition) {
		t.Errorf("creating twice: %v", err)
	}
	if err := st.PutDAVEvent(ctx, cal, "b.ics", 0, []*CalendarEvent{event()}, nil); !errors.Is(err, ErrUIDConflict) {
		t.Errorf("same UID: %v", err)
	}
	list := objects(cal, 0)
	if len(list) != 1 || list[0].Name != "a.ics" || string(list[0].Data) != "extra" {
		t.Fatalf("objects: %+v", list)
	}
	rev := list[0].Rev

	// Moving an event to another calendar deletes it from the first one.
	rows, err := st.EventSeries(ctx, cal, "a")
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	if _, err := st.db.Exec(`UPDATE calendar_events SET calendar_id = ? WHERE id = ?`, other.ID, rows[0].ID); err != nil {
		t.Fatal(err)
	}
	if list = objects(cal, rev); len(list) != 1 || !list[0].Deleted || list[0].Rev <= rev {
		t.Errorf("after moving: %+v", list)
	}
	if list = objects(other.ID, 0); len(list) != 1 || string(list[0].Data) != "extra" {
		t.Errorf("moved: %+v", list)
	}
	if err := st.DeleteCalendar(ctx, u.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUser(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"dav_events", "dav_cards"} {
		var n int
		if err := st.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s has %d rows left, %v", table, n, err)
		}
	}
}

func TestDeleteDAVEventChecksRevision(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	u := newTestUser(t, st, "ann@example.test")
	cal, err := st.DefaultCalendarID(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2030, 1, 7, 9, 0, 0, 0, time.UTC)
	event := func(title string) *CalendarEvent {
		return &CalendarEvent{UID: "series", Kind: KindEvent, Title: title, Start: start, End: start.Add(time.Hour), TimeZone: "UTC"}
	}
	if err := st.PutDAVEvent(ctx, cal, "series.ics", 0, []*CalendarEvent{event("Old")}, nil); err != nil {
		t.Fatal(err)
	}
	old, err := st.DAVEvent(ctx, cal, "series.ics")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PutDAVEvent(ctx, cal, "series.ics", old.Rev, []*CalendarEvent{event("New")}, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteDAVEvent(ctx, cal, "series.ics", old.Rev); !errors.Is(err, ErrPrecondition) {
		t.Fatalf("delete with stale revision: %v", err)
	}
	if rows, err := st.EventSeries(ctx, cal, "series"); err != nil || len(rows) != 1 || rows[0].Title != "New" {
		t.Fatalf("event after stale delete: %+v, %v", rows, err)
	}
	current, err := st.DAVEvent(ctx, cal, "series.ics")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteDAVEvent(ctx, cal, "series.ics", current.Rev); err != nil {
		t.Fatal(err)
	}
	if rows, err := st.EventSeries(ctx, cal, "series"); err != nil || len(rows) != 0 {
		t.Fatalf("event after delete: %+v, %v", rows, err)
	}
	changes, err := st.DAVEvents(ctx, cal, current.Rev)
	if err != nil || len(changes) != 1 || !changes[0].Deleted {
		t.Fatalf("deleted object: %+v, %v", changes, err)
	}
}

func TestDAVMetadataSurvivesSeriesSplit(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	u := newTestUser(t, st, "ann@example.test")
	cal, err := st.DefaultCalendarID(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2030, 1, 7, 9, 0, 0, 0, time.UTC)
	series := &CalendarEvent{UID: "series", Kind: KindEvent, Title: "Original", Start: start,
		End: start.Add(time.Hour), TimeZone: "UTC", RRule: "FREQ=DAILY;COUNT=3"}
	const metadata = "serialized DAV metadata"
	if err := st.PutDAVEvent(ctx, cal, "series.ics", 0, []*CalendarEvent{series}, []byte(metadata)); err != nil {
		t.Fatal(err)
	}
	next := &CalendarEvent{CalendarID: cal, Kind: KindEvent, Title: "Following", Start: start.AddDate(0, 0, 1),
		End: start.AddDate(0, 0, 1).Add(time.Hour), TimeZone: "UTC", RRule: "FREQ=DAILY;COUNT=2"}
	if _, err := st.SplitSeries(ctx, series.ID, start.AddDate(0, 0, 1), next); err != nil {
		t.Fatal(err)
	}
	objects, err := st.DAVEvents(ctx, cal, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, obj := range objects {
		if obj.UID == next.UID {
			if string(obj.Data) != metadata {
				t.Fatalf("split metadata: %q", obj.Data)
			}
			return
		}
	}
	t.Fatalf("no DAV object for split UID %q", next.UID)
}

func TestDAVMetadataSurvivesCrossCalendarSeriesSplit(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	u := newTestUser(t, st, "ann@example.test")
	sourceCal, err := st.DefaultCalendarID(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	targetCal, err := st.CreateCalendar(ctx, u.ID, CalendarInput{Name: "Other", Color: "#112233"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2030, 1, 7, 9, 0, 0, 0, time.UTC)
	series := &CalendarEvent{UID: "series", Kind: KindEvent, Title: "Original", Start: start,
		End: start.Add(time.Hour), TimeZone: "UTC", RRule: "FREQ=DAILY;COUNT=3"}
	const metadata = "serialized DAV metadata"
	if err := st.PutDAVEvent(ctx, sourceCal, "series.ics", 0, []*CalendarEvent{series}, []byte(metadata)); err != nil {
		t.Fatal(err)
	}
	next := &CalendarEvent{CalendarID: targetCal.ID, Kind: KindEvent, Title: "Following", Start: start.AddDate(0, 0, 1),
		End: start.AddDate(0, 0, 1).Add(time.Hour), TimeZone: "UTC", RRule: "FREQ=DAILY;COUNT=2"}
	if _, err := st.SplitSeries(ctx, series.ID, start.AddDate(0, 0, 1), next); err != nil {
		t.Fatal(err)
	}
	objects, err := st.DAVEvents(ctx, targetCal.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, obj := range objects {
		if obj.UID == next.UID {
			if string(obj.Data) != metadata {
				t.Fatalf("split metadata: %q", obj.Data)
			}
			return
		}
	}
	t.Fatalf("no DAV object for split UID %q in target calendar", next.UID)
}

func TestDAVCardsAndContacts(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	u := newTestUser(t, st, "ann@example.test")
	put := func(name string, rev int64, addrs ...string) error {
		return st.PutDAVCard(ctx, u.ID, name, "uid-"+name, rev, []byte("card"), Contact{Name: name}, addrs)
	}
	get := func(name string) *DAVObject {
		t.Helper()
		o, err := st.DAVCard(ctx, u.ID, name)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	if err := put("a", 0, "a@example.org", "shared@example.org"); err != nil {
		t.Fatal(err)
	}
	// Taken addresses are skipped; without a free one there is no contact.
	if err := put("b", 0, "a@example.org", "b@example.org"); err != nil {
		t.Fatal(err)
	}
	if err := put("c", 0, "a@example.org"); err != nil {
		t.Fatal(err)
	}
	contacts, err := st.ListContacts(ctx, u.ID, "", true, 0)
	if err != nil || len(contacts) != 2 {
		t.Fatalf("contacts: %+v %v", contacts, err)
	}
	if get("b").ContactID == 0 || get("c").ContactID != 0 {
		t.Errorf("links: %+v %+v", get("b"), get("c"))
	}
	// A new address moves the contact; losing it removes the contact.
	id := get("a").ContactID
	if err := put("a", get("a").Rev, "new@example.org"); err != nil {
		t.Fatal(err)
	}
	if get("a").ContactID != id {
		t.Error("the contact was replaced")
	}
	if err := put("a", 1, "x@example.org"); !errors.Is(err, ErrPrecondition) {
		t.Errorf("stale change: %v", err)
	}
	if err := put("a", get("a").Rev); err != nil {
		t.Fatal(err)
	}
	if contacts, _ = st.ListContacts(ctx, u.ID, "", true, 0); len(contacts) != 1 || contacts[0].Email != "b@example.org" {
		t.Errorf("contacts: %+v", contacts)
	}
	if err := st.DeleteDAVCard(ctx, u.ID, "b", get("b").Rev); err != nil {
		t.Fatal(err)
	}
	cards, err := st.DAVCards(ctx, u.ID, 1)
	if err != nil || len(cards) != 3 || !cards[2].Deleted {
		t.Errorf("cards: %+v %v", cards, err)
	}
}

func TestDAVCardMetadataLimit(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	u := newTestUser(t, st, "ann@example.test")
	other := newTestUser(t, st, "other@example.test")
	for _, name := range []string{"a", "b", "c"} {
		if err := st.PutDAVCard(ctx, u.ID, name, name, 0, []byte("large body"), Contact{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.PutDAVCard(ctx, other.ID, "other", "other", 0, []byte("private"), Contact{}, nil); err != nil {
		t.Fatal(err)
	}
	list, err := st.DAVCardMetadata(ctx, u.ID, 0, 2)
	if err != nil || len(list) != 2 {
		t.Fatalf("metadata: %+v, %v", list, err)
	}
	for _, card := range list {
		if !card.MetadataOnly || card.Data != nil {
			t.Fatalf("body fetched: %+v", card)
		}
	}
	next, err := st.DAVCardMetadata(ctx, u.ID, list[1].Rev, 2)
	if err != nil || len(next) != 1 || next[0].Name != "c" {
		t.Fatalf("next page: %+v, %v", next, err)
	}
	card, err := st.DAVCardMetadataByName(ctx, u.ID, "a")
	if err != nil || !card.MetadataOnly || card.Data != nil {
		t.Fatalf("single metadata: %+v, %v", card, err)
	}
	if _, err := st.DAVCardMetadataByName(ctx, u.ID, "other"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user's card: %v", err)
	}
}

func TestDAVBackfill(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	u := newTestUser(t, st, "ann@example.test")
	cal, err := st.DefaultCalendarID(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2030, 1, 7, 9, 0, 0, 0, time.UTC)
	for _, id := range []string{"a", "b", "c"} {
		e := &CalendarEvent{UID: id, Kind: KindEvent, Title: id, Start: start, End: start.Add(time.Hour), TimeZone: "UTC"}
		if err := st.PutDAVEvent(ctx, cal, id, 0, []*CalendarEvent{e}, nil); err != nil {
			t.Fatal(err)
		}
		if err := st.PutDAVCard(ctx, u.ID, id, id, 0, []byte("x"), Contact{Name: id}, []string{id + "@example.org"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.db.Exec(`DROP TRIGGER dav_event_insert; DROP TRIGGER dav_event_update; DROP TRIGGER dav_event_delete;
		DROP TRIGGER dav_contact_insert; DROP TRIGGER dav_contact_update; DROP TRIGGER dav_contact_delete;
		DROP TABLE dav_cards; DROP TABLE dav_events; DROP TABLE dav_clock;` + schemaV8); err != nil {
		t.Fatal(err)
	}
	events, err := st.DAVEvents(ctx, cal, 0)
	if err != nil {
		t.Fatal(err)
	}
	cards, err := st.DAVCards(ctx, u.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range [][]*DAVObject{events, cards} {
		if len(list) != 3 || list[0].Rev == list[1].Rev || list[1].Rev == list[2].Rev || list[0].Rev < 2 {
			t.Errorf("objects: %+v", list)
		}
	}
	// New changes come after all of the backfill.
	last := max(events[2].Rev, cards[2].Rev)
	if err := st.PutDAVCard(ctx, u.ID, "d", "d", 0, nil, Contact{Name: "d"}, []string{"d@example.org"}); err != nil {
		t.Fatal(err)
	}
	if o, err := st.DAVCard(ctx, u.ID, "d"); err != nil || o.Rev <= last {
		t.Errorf("new card: %+v %v", o, err)
	}
}
