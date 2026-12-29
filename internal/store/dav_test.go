package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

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
