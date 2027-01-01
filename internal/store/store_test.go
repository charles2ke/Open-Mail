package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charles2ke/TitoMail/internal/totp"
)

func init() { PasswordCost = 4 }

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func newTestUser(t *testing.T, s *Store, addr string) *User {
	t.Helper()
	ctx := context.Background()
	domain := addr[strings.IndexByte(addr, '@')+1:]
	if !s.IsLocalDomain(ctx, domain) {
		if _, err := s.CreateDomain(ctx, domain); err != nil {
			t.Fatal(err)
		}
	}
	u, err := s.CreateUser(ctx, NewUser{Email: addr, Password: "correct horse", DisplayName: "Test User"})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func rawMsg(from, to, subject, msgID, inReplyTo, body string) []byte {
	h := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: Mon, 02 Jan 2006 15:04:05 +0000\r\nMessage-ID: <%s>\r\n", from, to, subject, msgID)
	if inReplyTo != "" {
		h += fmt.Sprintf("In-Reply-To: <%s>\r\nReferences: <%s>\r\n", inReplyTo, inReplyTo)
	}
	return []byte(h + "Content-Type: text/plain; charset=utf-8\r\n\r\n" + body + "\r\n")
}

func mustMailbox(t *testing.T, s *Store, userID int64, special string) *Mailbox {
	t.Helper()
	mb, err := s.MailboxBySpecial(context.Background(), userID, special)
	if err != nil {
		t.Fatal(err)
	}
	return mb
}

func TestUsersAndAuth(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "Alice@Example.com")
	if u.Email != "alice@example.com" {
		t.Errorf("email not normalized: %q", u.Email)
	}
	mbs, err := s.ListMailboxes(ctx, u.ID)
	if err != nil || len(mbs) != 6 || mbs[0].Name != "INBOX" || mbs[5].SpecialUse != SpecialTrash {
		t.Fatalf("default mailboxes = %+v, %v", mbs, err)
	}
	if _, err := s.Authenticate(ctx, "ALICE@example.com", "correct horse"); err != nil {
		t.Errorf("auth failed: %v", err)
	}
	if _, err := s.Authenticate(ctx, "alice@example.com", "wrong"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("expected invalid credentials, got %v", err)
	}
	if _, err := s.CreateUser(ctx, NewUser{Email: "alice@example.com", Password: "correct horse"}); !errors.Is(err, ErrConflict) {
		t.Errorf("expected conflict, got %v", err)
	}
	if _, err := s.CreateUser(ctx, NewUser{Email: "bob@unknown.org", Password: "correct horse"}); err == nil {
		t.Error("expected error for unhosted domain")
	}
	disabled := true
	if err := s.UpdateUser(ctx, u.ID, UserUpdate{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, "alice@example.com", "correct horse"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("disabled user could log in: %v", err)
	}
	d, err := s.DomainByName(ctx, "example.com")
	if err != nil {
		t.Fatal(err)
	}
	if pk, err := d.DKIMPublicKey(); err != nil || len(pk) < 300 {
		t.Errorf("dkim public key = %q, %v", pk, err)
	}
}

func TestRestrictFilesReturnsChmodError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	if err := os.WriteFile(path, []byte("database"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := errors.New("chmod failed")
	err := restrictFilesWith(path, func(string, fs.FileMode) error { return want })
	if !errors.Is(err, want) {
		t.Fatalf("restrictFilesWith error = %v, want %v", err, want)
	}
}

func TestInsertMessageWithQuotaConcurrent(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "alice@example.com")
	inbox := mustMailbox(t, s, u.ID, SpecialInbox)
	raw := rawMsg("sender@other.org", u.Email, "Quota", "quota@example.org", "", "body")
	quota := int64(len(raw))
	if err := s.UpdateUser(ctx, u.ID, UserUpdate{QuotaBytes: &quota}); err != nil {
		t.Fatal(err)
	}

	const attempts = 8
	var wg sync.WaitGroup
	errs := make(chan error, attempts)
	for range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.InsertMessageWithQuota(ctx, NewMessage{UserID: u.ID, MailboxID: inbox.ID, Raw: raw})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)

	var inserted, rejected int
	for err := range errs {
		switch {
		case err == nil:
			inserted++
		case errors.Is(err, ErrQuotaExceeded):
			rejected++
		default:
			t.Errorf("InsertMessageWithQuota() error = %v", err)
		}
	}
	if inserted != 1 || rejected != attempts-1 {
		t.Errorf("inserted %d messages and rejected %d; want 1 and %d", inserted, rejected, attempts-1)
	}
}

func TestResolveAddress(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	alice := newTestUser(t, s, "alice@example.com")
	bob := newTestUser(t, s, "bob@example.com")
	if _, err := s.CreateAlias(ctx, "sales@example.com", alice.ID); err != nil {
		t.Fatal(err)
	}
	cases := map[string]int64{
		"alice@example.com":      alice.ID,
		"ALICE+news@example.com": alice.ID,
		"sales@example.com":      alice.ID,
		"bob@example.com":        bob.ID,
	}
	for addr, want := range cases {
		u, err := s.ResolveAddress(ctx, addr)
		if err != nil || u.ID != want {
			t.Errorf("ResolveAddress(%q) = %v, %v; want user %d", addr, u, err, want)
		}
	}
	if _, err := s.ResolveAddress(ctx, "nobody@example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("expected not found, got %v", err)
	}
	if _, err := s.CreateAlias(ctx, "@example.com", bob.ID); err != nil {
		t.Fatal(err)
	}
	if u, err := s.ResolveAddress(ctx, "nobody@example.com"); err != nil || u.ID != bob.ID {
		t.Errorf("catch-all not applied: %v %v", u, err)
	}
	if !s.CanSendAs(ctx, alice, "sales@example.com") || !s.CanSendAs(ctx, alice, "alice+x@example.com") {
		t.Error("alice should be able to send as her alias / plus address")
	}
	if s.CanSendAs(ctx, alice, "bob@example.com") {
		t.Error("alice must not send as bob")
	}
}

func TestThreadingSearchAndListing(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "me@example.com")
	inbox := mustMailbox(t, s, u.ID, SpecialInbox)
	sent := mustMailbox(t, s, u.ID, SpecialSent)

	var changes []Change
	unsub := s.Subscribe(func(c Change) { changes = append(changes, c) })
	defer unsub()

	insert := func(mb *Mailbox, raw []byte, flags ...string) *Message {
		t.Helper()
		m, err := s.InsertMessage(ctx, NewMessage{UserID: u.ID, MailboxID: mb.ID, Raw: raw, Flags: flags})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	// Reply arrives before its parent: threading must still join them.
	reply := insert(inbox, rawMsg("Ann <ann@other.org>", "me@example.com", "Re: Quarterly plan", "r1@other.org", "p1@example.com", "Sounds great, the budget works"))
	parent := insert(sent, rawMsg("me@example.com", "ann@other.org", "Quarterly plan", "p1@example.com", "", "Here is the plan"), FlagSeen)
	other := insert(inbox, rawMsg("Bob <bob@else.net>", "me@example.com", "Lunch?", "l1@else.net", "", "Tacos at noon"))
	if reply.ThreadID != parent.ThreadID {
		t.Errorf("out-of-order reply not threaded: %d vs %d", reply.ThreadID, parent.ThreadID)
	}
	if other.ThreadID == parent.ThreadID {
		t.Error("unrelated message joined thread")
	}
	if reply.UID != 1 || other.UID != 2 || parent.UID != 1 {
		t.Errorf("uids = %d %d %d", reply.UID, other.UID, parent.UID)
	}
	if len(changes) != 3 || changes[0].Kind != MessagesAdded || changes[0].MailboxID != inbox.ID {
		t.Errorf("changes = %+v", changes)
	}

	res, err := s.ListConversations(ctx, u.ID, ListOptions{View: View{Kind: ViewMailbox, MailboxID: inbox.ID}, Threaded: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 2 || len(res.Conversations) != 2 {
		t.Fatalf("inbox list = %+v", res)
	}
	c := res.Conversations[1] // older: the quarterly plan thread
	if c.Subject != "Re: Quarterly plan" || c.Count != 2 || !c.Unread || len(c.MessageIDs) != 1 || len(c.Participants) != 2 {
		t.Errorf("conversation = %+v", c)
	}

	search := func(q string) []int64 {
		t.Helper()
		r, err := s.ListConversations(ctx, u.ID, ListOptions{View: View{Kind: ViewAll}, Query: q, Threaded: false})
		if err != nil {
			t.Fatalf("search %q: %v", q, err)
		}
		var ids []int64
		for _, c := range r.Conversations {
			ids = append(ids, c.LatestID)
		}
		return ids
	}
	if ids := search("budg"); len(ids) != 1 || ids[0] != reply.ID {
		t.Errorf("prefix full-text search = %v", ids)
	}
	if ids := search(`from:bob`); len(ids) != 1 || ids[0] != other.ID {
		t.Errorf("from: search = %v", ids)
	}
	if ids := search(`is:unread -tacos`); len(ids) != 1 || ids[0] != reply.ID {
		t.Errorf("negated search = %v", ids)
	}
	if ids := search(`"the plan"`); len(ids) != 1 || ids[0] != parent.ID {
		t.Errorf("phrase search = %v", ids)
	}
	if ids := search(`in:sent`); len(ids) != 1 || ids[0] != parent.ID {
		t.Errorf("in:sent search = %v", ids)
	}
	if _, err := s.ListConversations(ctx, u.ID, ListOptions{Query: "is:bogus"}); err == nil {
		t.Error("expected error for invalid operator value")
	}

	thread, err := s.ThreadMessages(ctx, u.ID, parent.ThreadID, false)
	if err != nil || len(thread) != 2 {
		t.Fatalf("thread = %v, %v", thread, err)
	}
}

func TestFlagsMoveCopyExpungeAndBlobGC(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "me@example.com")
	inbox := mustMailbox(t, s, u.ID, SpecialInbox)
	archive := mustMailbox(t, s, u.ID, SpecialArchive)
	raw := rawMsg("x@y.org", "me@example.com", "Hello", "h1@y.org", "", "unique-word-zebra")
	m, err := s.InsertMessage(ctx, NewMessage{UserID: u.ID, MailboxID: inbox.ID, Raw: raw})
	if err != nil {
		t.Fatal(err)
	}

	var changes []Change
	unsub := s.Subscribe(func(c Change) { changes = append(changes, c) })
	defer unsub()

	flags, err := s.UpdateFlags(ctx, u.ID, inbox.ID, []uint32{m.UID}, FlagsAdd, []string{FlagSeen, "$Work"}, "src")
	if err != nil || strings.Join(flags[m.UID], " ") != `\Seen $Work` {
		t.Fatalf("flags = %v, %v", flags, err)
	}
	if len(changes) != 1 || changes[0].Kind != FlagsChanged || changes[0].Source != "src" {
		t.Errorf("flag change = %+v", changes)
	}
	changes = nil
	if _, err := s.UpdateFlags(ctx, u.ID, inbox.ID, []uint32{m.UID}, FlagsAdd, []string{FlagSeen}, nil); err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 {
		t.Errorf("no-op flag update emitted %+v", changes)
	}

	src, dst, err := s.CopyMessages(ctx, u.ID, inbox.ID, []uint32{m.UID}, archive.ID, nil)
	if err != nil || len(src) != 1 || len(dst) != 1 || dst[0] != 1 {
		t.Fatalf("copy = %v %v %v", src, dst, err)
	}
	copies, _ := s.MessagesByUID(ctx, archive.ID, dst)
	if len(copies) != 1 || copies[0].BlobID != m.BlobID || !copies[0].Seen {
		t.Fatalf("copy = %+v", copies)
	}
	// Move inbox -> archive by ID.
	if n, err := s.MoveByID(ctx, u.ID, []int64{m.ID}, archive.ID); err != nil || n != 1 {
		t.Fatalf("move = %d, %v", n, err)
	}
	if uids, _ := s.MailboxUIDs(ctx, archive.ID); len(uids) != 2 || uids[1] != 2 {
		t.Errorf("archive uids = %v", uids)
	}
	if uids, _ := s.MailboxUIDs(ctx, inbox.ID); len(uids) != 0 {
		t.Errorf("inbox uids = %v", uids)
	}
	// Expunge both: blob and FTS row must be garbage collected.
	if _, err := s.UpdateFlags(ctx, u.ID, archive.ID, []uint32{1, 2}, FlagsAdd, []string{FlagDeleted}, nil); err != nil {
		t.Fatal(err)
	}
	removed, err := s.Expunge(ctx, u.ID, archive.ID, []uint32{1}, nil)
	if err != nil || len(removed) != 1 || removed[0] != 1 {
		t.Fatalf("expunge = %v, %v", removed, err)
	}
	if _, err := s.ReadBlob(ctx, m.BlobID); err != nil {
		t.Errorf("blob deleted while still referenced: %v", err)
	}
	if _, err := s.Expunge(ctx, u.ID, archive.ID, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadBlob(ctx, m.BlobID); !errors.Is(err, ErrNotFound) {
		t.Errorf("blob not collected: %v", err)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM messages_fts WHERE messages_fts MATCH 'zebra'`).Scan(&n)
	if n != 0 {
		t.Errorf("fts row not removed (%d)", n)
	}
}

func TestPurgeOldCountsFromMoveIntoTrash(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "me@example.com")
	inbox := mustMailbox(t, s, u.ID, SpecialInbox)
	trash := mustMailbox(t, s, u.ID, SpecialTrash)
	old := time.Now().Add(-90 * 24 * time.Hour)
	m, err := s.InsertMessage(ctx, NewMessage{UserID: u.ID, MailboxID: inbox.ID, Raw: rawMsg("x@y.org", "me@example.com", "Old", "old@y.org", "", "hi"), ReceivedAt: old})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.MoveByID(ctx, u.ID, []int64{m.ID}, trash.ID); err != nil {
		t.Fatal(err)
	}
	// A message received long ago but trashed just now must survive the 30-day purge.
	if n, err := s.PurgeOld(ctx, SpecialTrash, time.Now().Add(-30*24*time.Hour)); err != nil || n != 0 {
		t.Fatalf("purge right after trashing = %d, %v", n, err)
	}
	if n, err := s.PurgeOld(ctx, SpecialTrash, time.Now().Add(time.Minute)); err != nil || n != 1 {
		t.Fatalf("purge after retention = %d, %v", n, err)
	}
}

func TestMailboxRenameAndDelete(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "me@example.com")
	child, err := s.CreateMailbox(ctx, u.ID, "Work/Projects")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := s.MailboxByName(ctx, u.ID, "Work")
	if err != nil {
		t.Fatalf("parent not auto-created: %v", err)
	}
	if err := s.RenameMailbox(ctx, u.ID, parent.ID, "Jobs"); err != nil {
		t.Fatal(err)
	}
	if mb, err := s.GetMailbox(ctx, u.ID, child.ID); err != nil || mb.Name != "Jobs/Projects" {
		t.Errorf("child after rename = %+v, %v", mb, err)
	}
	if err := s.DeleteMailbox(ctx, u.ID, parent.ID, false); err == nil {
		t.Error("expected error deleting folder with children non-recursively")
	}
	if err := s.DeleteMailbox(ctx, u.ID, parent.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMailbox(ctx, u.ID, child.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("child survived recursive delete: %v", err)
	}
	inbox := mustMailbox(t, s, u.ID, SpecialInbox)
	if err := s.DeleteMailbox(ctx, u.ID, inbox.ID, true); err == nil {
		t.Error("inbox must not be deletable")
	}
	if _, err := s.CreateMailbox(ctx, u.ID, "bad*name"); err == nil {
		t.Error("wildcards must be rejected")
	}
}

func TestSubfoldersMatchExactly(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "me@example.com")
	for _, name := range []string{"Work", "work/Reports", "Données/2024", "日本語/子"} {
		if _, err := s.CreateMailbox(ctx, u.ID, name); err != nil {
			t.Fatal(err)
		}
	}
	byName := func(name string) *Mailbox {
		t.Helper()
		mb, err := s.MailboxByName(ctx, u.ID, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return mb
	}
	// Folder names are case-sensitive: "work/Reports" is not inside "Work".
	if has, err := s.HasChildren(ctx, u.ID, "Work"); err != nil || has {
		t.Errorf("HasChildren(Work) = %v, %v; want false", has, err)
	}
	if has, err := s.HasChildren(ctx, u.ID, "work"); err != nil || !has {
		t.Errorf("HasChildren(work) = %v, %v; want true", has, err)
	}
	for from, to := range map[string]string{"Work": "Projects", "Données": "Data", "日本語": "Japanese"} {
		if err := s.RenameMailbox(ctx, u.ID, byName(from).ID, to); err != nil {
			t.Fatalf("rename %s: %v", from, err)
		}
	}
	for _, name := range []string{"Projects", "work/Reports", "Data/2024", "Japanese/子"} {
		byName(name)
	}
	if err := s.DeleteMailbox(ctx, u.ID, byName("Projects").ID, false); err != nil {
		t.Fatalf("delete Projects: %v", err)
	}
	if err := s.DeleteMailbox(ctx, u.ID, byName("work").ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MailboxByName(ctx, u.ID, "work/Reports"); !errors.Is(err, ErrNotFound) {
		t.Errorf("work/Reports survived deleting work: %v", err)
	}
}

func TestQueueLifecycle(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "me@example.com")
	sent := mustMailbox(t, s, u.ID, SpecialSent)
	copyMsg, err := s.InsertMessage(ctx, NewMessage{UserID: u.ID, MailboxID: sent.ID, Raw: rawMsg("me@example.com", "a@x.org", "Hi", "q1@example.com", "", "hi")})
	if err != nil {
		t.Fatal(err)
	}
	e := &QueueEntry{UserID: u.ID, MailFrom: "me@example.com", Data: []byte("data"), SentCopyID: copyMsg.ID}
	now := time.Now()
	if _, err := s.Enqueue(ctx, e, []string{"a@x.org", "b@x.org", "c@y.org", "A@x.org"}, now.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.ClaimDue(ctx, now, time.Minute, 10); len(b) != 0 {
		t.Errorf("claimed before due: %+v", b)
	}
	// Undo send within the delay window.
	if _, err := s.CancelQueued(ctx, u.ID, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetMessage(ctx, u.ID, copyMsg.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("sent copy not removed on undo: %v", err)
	}

	e2 := &QueueEntry{UserID: u.ID, MailFrom: "me@example.com", Data: []byte("data2")}
	if _, err := s.Enqueue(ctx, e2, []string{"a@x.org", "b@x.org", "c@y.org"}, now); err != nil {
		t.Fatal(err)
	}
	batches, err := s.ClaimDue(ctx, now, time.Minute, 10)
	if err != nil || len(batches) != 2 || len(batches[0].Rcpts) != 2 || batches[0].Domain != "x.org" || string(batches[0].Entry.Data) != "data2" {
		t.Fatalf("batches = %+v, %v", batches, err)
	}
	if again, _ := s.ClaimDue(ctx, now, time.Minute, 10); len(again) != 0 {
		t.Errorf("leased recipients claimed twice")
	}
	if _, err := s.CancelQueued(ctx, u.ID, e2.ID); !errors.Is(err, ErrTooLate) {
		t.Errorf("cancel after claim = %v, want ErrTooLate", err)
	}
	var results []RcptResult
	for _, b := range batches {
		for _, r := range b.Rcpts {
			results = append(results, RcptResult{ID: r.ID, Status: RcptSent})
		}
	}
	results[2].Status, results[2].Error = RcptFailed, "550 no such user"
	if err := s.RecordAttempts(ctx, results); err != nil {
		t.Fatal(err)
	}
	done, err := s.CompletedEntries(ctx)
	if err != nil || len(done) != 1 || done[0].Rcpts[2].Status != RcptFailed {
		t.Fatalf("completed = %+v, %v", done, err)
	}
}

func TestScheduledQueueMigration(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "me@example.com")
	if _, err := s.db.ExecContext(ctx, `DROP TRIGGER dav_contact_insert; DROP TRIGGER dav_contact_update; DROP TRIGGER dav_contact_delete;
		DROP TABLE imported_messages; DROP TABLE quarantine; DROP TABLE spam_tokens; DROP TABLE spam_totals; DROP TABLE spam_training;
		DROP TABLE dav_cards; DROP TABLE dav_events; DROP TABLE dav_clock; DROP TABLE two_factor; DROP TABLE recovery_codes; DROP TABLE app_passwords;
		DROP TABLE secure_messages; DROP TABLE event_attendees; DROP TABLE calendar_events; DROP TABLE calendar_shares; DROP TABLE calendars;
		ALTER TABLE queue DROP COLUMN secure; ALTER TABLE queue DROP COLUMN from_verified;
		DROP TABLE audit_log; ALTER TABLE queue DROP COLUMN spam; ALTER TABLE queue DROP COLUMN sender_verified;
		ALTER TABLE queue DROP COLUMN scheduled; UPDATE meta SET value = '1' WHERE key = 'schema_version'`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, delay, lastAttempt, sentCopy int64
	}{
		{1, 120, 0, 1},
		{2, 5, 0, 1},
		{3, 120, 1, 1},
		{4, 120, 0, 0},
	} {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO queue(id, user_id, mail_from, sent_copy_id, data, created_at)
			VALUES (?, ?, '', ?, x'00', 1000)`, tc.id, u.ID, tc.sentCopy); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO queue_rcpts(queue_id, rcpt, domain, next_attempt_at, last_attempt_at)
			VALUES (?, '', '', ?, ?)`, tc.id, 1000+tc.delay, tc.lastAttempt); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for id := int64(1); id <= 4; id++ {
		e, err := s.GetQueueEntry(ctx, id)
		if err != nil || e.Scheduled != (id == 1) {
			t.Fatalf("entry %d: %+v, %v", id, e, err)
		}
	}
}

func TestScheduledQueueMarker(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "me@example.com")
	now := time.Now()
	e := &QueueEntry{UserID: u.ID, Data: []byte("data"), Scheduled: true}
	if _, err := s.Enqueue(ctx, e, []string{"a@x.org", "b@y.org"}, now.Add(20*time.Second)); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListQueue(ctx, u.ID)
	if err != nil || len(list) != 1 || !list[0].Scheduled {
		t.Fatalf("scheduled list: %+v, %v", list, err)
	}
	if _, err := s.ClaimDue(ctx, now.Add(20*time.Second), time.Minute, 1); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetQueueEntry(ctx, e.ID)
	if err != nil || !got.Scheduled || got.Rcpts[0].LastAttemptAt.IsZero() || !got.Rcpts[1].LastAttemptAt.IsZero() {
		t.Fatalf("partially claimed: %+v, %v", got, err)
	}
	if _, err := s.CancelQueued(ctx, u.ID, e.ID); !errors.Is(err, ErrTooLate) {
		t.Fatalf("cancel partially claimed = %v", err)
	}
}

func TestVacationAndSenderPrefs(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "me@example.com")
	ok, _ := s.ClaimVacationReply(ctx, u.ID, "Ann@x.org", 24*time.Hour)
	again, _ := s.ClaimVacationReply(ctx, u.ID, "ann@x.org", 24*time.Hour)
	if !ok || again {
		t.Errorf("vacation claim = %v, %v", ok, again)
	}
	if err := s.SetSenderPref(ctx, u.ID, "@spam.example", SenderBlocked); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSenderPref(ctx, u.ID, "friend@spam.example", SenderTrusted); err != nil {
		t.Fatal(err)
	}
	if k := s.GetSenderPref(ctx, u.ID, "x@spam.example"); k != SenderBlocked {
		t.Errorf("domain pref = %q", k)
	}
	if k := s.GetSenderPref(ctx, u.ID, "Friend@spam.example"); k != SenderTrusted {
		t.Errorf("address pref should win over domain: %q", k)
	}
}

func TestSessionPolicy(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	u := newTestUser(t, s, "sess@example.test")
	other := newTestUser(t, s, "other@example.test")
	policy := SessionPolicy{Lifetime: 24 * time.Hour, IdleTimeout: time.Hour}

	newSession := func(ip string) string {
		t.Helper()
		token, _, err := s.CreateSession(ctx, u.ID, policy, ip, "Agent "+ip)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	// age moves a session back in time as if it had been created and last
	// used the given durations ago, with the expiry stored at its last use.
	age := func(token string, created, seen time.Duration, expires time.Time) {
		t.Helper()
		now := time.Now()
		if _, err := s.db.Exec(`UPDATE sessions SET created_at = ?, last_seen_at = ?, expires_at = ? WHERE id = ?`,
			now.Add(-created).Unix(), now.Add(-seen).Unix(), expires.Unix(), hashToken(token)); err != nil {
			t.Fatal(err)
		}
	}
	valid := func(token string, p SessionPolicy) bool {
		t.Helper()
		_, err := s.SessionByToken(ctx, token, p)
		if err != nil && !errors.Is(err, ErrNotFound) {
			t.Fatal(err)
		}
		return err == nil
	}

	active, idle, old, current := newSession("192.0.2.1"), newSession("192.0.2.2"), newSession("192.0.2.3"), newSession("192.0.2.4")
	age(active, 2*time.Hour, 30*time.Minute, time.Now().Add(30*time.Minute))
	age(idle, 2*time.Hour, 61*time.Minute, time.Now().Add(-time.Minute))
	// Sessions slid their expiry forever before the lifetime was enforced.
	age(old, 25*time.Hour, 2*time.Minute, time.Now().Add(29*24*time.Hour))

	if !valid(active, policy) || valid(idle, policy) || valid(old, policy) || !valid(current, policy) {
		t.Fatal("want only the active and current sessions to be valid")
	}
	sess, err := s.SessionByToken(ctx, active, policy)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(sess.ExpiresAt); d < 59*time.Minute || d > time.Hour {
		t.Errorf("used session expires in %v, want its idle timeout", d)
	}
	// A stricter policy applies to existing sessions.
	if valid(active, SessionPolicy{Lifetime: time.Hour}) {
		t.Error("session older than a shortened lifetime is still valid")
	}

	list, err := s.ListSessions(ctx, u.ID, current, policy)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != SessionID(current) || !list[0].Current || list[1].ID != SessionID(active) || list[1].Current {
		t.Fatalf("sessions = %+v, want the current then the active session", list)
	}
	if list[0].IP != "192.0.2.4" || list[0].UserAgent != "Agent 192.0.2.4" || list[0].CreatedAt.IsZero() {
		t.Errorf("session details = %+v", list[0])
	}

	if _, err := s.RevokeSession(ctx, other.ID, SessionID(active)); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoking another user's session: %v, want ErrNotFound", err)
	}
	if ip, err := s.RevokeSession(ctx, u.ID, SessionID(active)); err != nil || ip != "192.0.2.1" {
		t.Fatalf("RevokeSession = %q, %v", ip, err)
	}
	if valid(active, policy) {
		t.Error("revoked session is still valid")
	}
	n, err := s.DeleteUserSessions(ctx, u.ID, current)
	if err != nil || n != 2 {
		t.Errorf("DeleteUserSessions = %d, %v; want the idle and old sessions ended", n, err)
	}
	if !valid(current, policy) {
		t.Error("kept session was ended")
	}
}

func TestAuditLog(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	add := func(e AuditEntry) {
		t.Helper()
		if err := s.AddAudit(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	add(AuditEntry{Actor: "old@example.test", Action: "login", CreatedAt: time.Now().Add(-48 * time.Hour)})
	for i := range 4 {
		add(AuditEntry{Actor: fmt.Sprintf("user%d@example.test", i), Action: "login", Remote: "192.0.2.1", Source: SourceWeb})
	}
	add(AuditEntry{Actor: "Admin@Example.test", Action: "user.create", Target: "100%_off@example.test", Source: SourceCLI})

	page, more, err := s.ListAudit(ctx, AuditQuery{Limit: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 4 || !more || page[0].Action != "user.create" || page[0].Source != SourceCLI || page[0].CreatedAt.IsZero() {
		t.Fatalf("first page = %+v, more %v", page, more)
	}
	page, more, err = s.ListAudit(ctx, AuditQuery{Before: page[3].ID, Limit: 4})
	if err != nil || len(page) != 2 || more || page[1].Actor != "old@example.test" {
		t.Fatalf("second page = %+v, more %v, err %v", page, more, err)
	}

	for search, want := range map[string]int{"admin@EXAMPLE": 1, "%_": 1, "_": 1, "192.0.2.1": 4, "nothing": 0} {
		got, _, err := s.ListAudit(ctx, AuditQuery{Search: search})
		if err != nil || len(got) != want {
			t.Errorf("search %q: %d entries, %v; want %d", search, len(got), err, want)
		}
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.AddAudit(canceled, AuditEntry{Action: "logout"}); err != nil {
		t.Errorf("recording with a canceled context: %v", err)
	}

	if n, err := s.PruneAudit(ctx, time.Now().Add(-24*time.Hour)); err != nil || n != 1 {
		t.Errorf("PruneAudit = %d, %v; want the old entry deleted", n, err)
	}
	if all, _, _ := s.ListAudit(ctx, AuditQuery{}); len(all) != 6 {
		t.Errorf("%d entries after pruning, want 6", len(all))
	}
}

func TestDatabaseFilesArePrivate(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "titomail.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	newTestUser(t, s, "backup@example.test")
	for _, p := range []string{path, path + "-wal"} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v; want mode 0600", p, fi.Mode().Perm(), err)
		}
	}

	backup := filepath.Join(dir, "backup.db")
	if err := s.Backup(ctx, backup); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(backup); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("backup: %v, %v; want mode 0600", fi.Mode().Perm(), err)
	}
	if err := s.Backup(ctx, backup); !errors.Is(err, fs.ErrExist) {
		t.Errorf("overwriting a backup: %v, want ErrExist", err)
	}
	b, err := Open(backup)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err := b.UserByEmail(ctx, "backup@example.test"); err != nil {
		t.Errorf("user missing from backup: %v", err)
	}
	if err := b.Ping(ctx); err != nil {
		t.Errorf("Ping: %v", err)
	}
}

func TestLegacyPendingTwoFactorSetupCannotEnable(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := newTestUser(t, s, "legacy-2fa@example.test")
	policy := SessionPolicy{Lifetime: time.Hour}
	token, _, err := s.CreateSession(ctx, u.ID, policy, "192.0.2.1", "test")
	if err != nil {
		t.Fatal(err)
	}

	secret, err := s.BeginTwoFactor(ctx, u.ID, token, u.PasswordHash, policy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE two_factor SET setup_token = '' WHERE user_id = ?`, u.ID); err != nil {
		t.Fatal(err)
	}
	code, err := totp.Code(secret, totp.Step(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnableTwoFactor(ctx, u.ID, code, token, policy); err == nil {
		t.Fatal("legacy unbound pending setup was enabled")
	}
	st, err := s.GetTwoFactor(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Enabled {
		t.Fatal("legacy pending setup changed enabled state")
	}
	replacement, err := s.BeginTwoFactor(ctx, u.ID, token, u.PasswordHash, policy)
	if err != nil {
		t.Fatalf("replace legacy pending setup: %v", err)
	}
	if replacement == "" {
		t.Fatal("replacement setup returned an empty secret")
	}
}

func TestEnrollmentRequiresCurrentValidSession(t *testing.T) {
	tests := []struct {
		name   string
		change func(*testing.T, *Store, *User, *User, string)
	}{
		{
			name: "revoked",
			change: func(t *testing.T, s *Store, _ *User, _ *User, token string) {
				t.Helper()
				if err := s.DeleteSession(context.Background(), token); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "wrong owner",
			change: func(t *testing.T, s *Store, _ *User, other *User, token string) {
				t.Helper()
				if _, err := s.db.Exec(`UPDATE sessions SET user_id = ? WHERE id = ?`, other.ID, hashToken(token)); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "disabled account",
			change: func(t *testing.T, s *Store, u *User, _ *User, _ string) {
				t.Helper()
				if _, err := s.db.Exec(`UPDATE users SET disabled = 1 WHERE id = ?`, u.ID); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "lifetime expired",
			change: func(t *testing.T, s *Store, _ *User, _ *User, token string) {
				t.Helper()
				old := time.Now().Add(-25 * time.Hour).Unix()
				if _, err := s.db.Exec(`UPDATE sessions SET created_at = ?, expires_at = ? WHERE id = ?`,
					old, time.Now().Add(time.Hour).Unix(), hashToken(token)); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "idle timeout expired",
			change: func(t *testing.T, s *Store, _ *User, _ *User, token string) {
				t.Helper()
				old := time.Now().Add(-5 * time.Hour).Unix()
				if _, err := s.db.Exec(`UPDATE sessions SET last_seen_at = ?, expires_at = ? WHERE id = ?`,
					old, time.Now().Add(time.Hour).Unix(), hashToken(token)); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestStore(t)
			ctx := context.Background()
			u := newTestUser(t, s, "enroll@example.test")
			other := newTestUser(t, s, "other@example.test")
			policy := SessionPolicy{Lifetime: 24 * time.Hour, IdleTimeout: 4 * time.Hour}
			token, _, err := s.CreateSession(ctx, u.ID, policy, "192.0.2.1", "test")
			if err != nil {
				t.Fatal(err)
			}
			secret, err := s.BeginTwoFactor(ctx, u.ID, token, u.PasswordHash, policy)
			if err != nil {
				t.Fatal(err)
			}
			code, err := totp.Code(secret, totp.Step(time.Now()))
			if err != nil {
				t.Fatal(err)
			}
			tt.change(t, s, u, other, token)
			if _, err := s.EnableTwoFactor(ctx, u.ID, code, token, policy); !errors.Is(err, ErrInvalidCredentials) {
				t.Fatalf("enable after %s change = %v, want invalid credentials", tt.name, err)
			}
			status, err := s.GetTwoFactor(ctx, u.ID)
			if err != nil {
				t.Fatal(err)
			}
			if status.Enabled {
				t.Fatal("two-factor authentication enabled with an invalid session")
			}
		})
	}
}

func TestEnrollmentBindingTracksPasswordWithoutPersistingHash(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := newTestUser(t, s, "password-bound-enroll@example.test")
	verified, err := s.Authenticate(ctx, u.Email, "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	policy := SessionPolicy{Lifetime: time.Hour}
	token, _, err := s.CreateSession(ctx, u.ID, policy, "192.0.2.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	secret, err := s.BeginTwoFactor(ctx, u.ID, token, verified.PasswordHash, policy)
	if err != nil {
		t.Fatal(err)
	}
	var binding string
	if err := s.db.QueryRowContext(ctx, `SELECT setup_token FROM two_factor WHERE user_id = ?`, u.ID).Scan(&binding); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(binding, verified.PasswordHash) {
		t.Fatal("pending enrollment persisted the raw password hash")
	}
	if !strings.Contains(binding, hashToken(verified.PasswordHash)) {
		t.Fatal("pending enrollment is not bound to the password-hash fingerprint")
	}
	code, err := totp.Code(secret, totp.Step(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	// This lower-level reset retains the current web session.
	if err := s.SetPassword(ctx, u.ID, "changed password"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnableTwoFactor(ctx, u.ID, code, token, policy); err == nil {
		t.Fatal("enrollment enabled after the confirmed password changed")
	}
	status, err := s.GetTwoFactor(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status.Enabled {
		t.Fatal("password change did not invalidate pending enrollment")
	}
}

func TestAuthorizedTwoFactorMutationsBindVerifiedPassword(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := newTestUser(t, s, "atomic-authorization@example.test")
	verified, err := s.Authenticate(ctx, u.Email, "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetPassword(ctx, u.ID, "new correct horse"); err != nil {
		t.Fatal(err)
	}
	policy := SessionPolicy{Lifetime: time.Hour}
	token, _, err := s.CreateSession(ctx, u.ID, policy, "192.0.2.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateAppPassword(ctx, u.ID, "Phone", verified.PasswordHash, token, policy); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("app password with stale verified password = %v, want invalid credentials", err)
	}
	appPasswords, err := s.ListAppPasswords(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(appPasswords) != 0 {
		t.Fatalf("stale authorization created app passwords: %+v", appPasswords)
	}

	verified, err = s.Authenticate(ctx, u.Email, "new correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSession(ctx, token); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateAppPassword(ctx, u.ID, "Revoked session", verified.PasswordHash, token, policy); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("app password with revoked session = %v, want invalid credentials", err)
	}
	token, _, err = s.CreateSession(ctx, u.ID, policy, "192.0.2.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	secret, err := s.BeginTwoFactor(ctx, u.ID, token, verified.PasswordHash, policy)
	if err != nil {
		t.Fatal(err)
	}
	code, err := totp.Code(secret, totp.Step(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnableTwoFactor(ctx, u.ID, code, token, policy); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPassword(ctx, u.ID, "latest correct horse"); err != nil {
		t.Fatal(err)
	}
	if err := s.DisableTwoFactorConfirmed(ctx, u.ID, verified.PasswordHash, code, token, policy); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("disable with stale verified password = %v, want invalid credentials", err)
	}
	current, err := s.Authenticate(ctx, u.Email, "latest correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSession(ctx, token); err != nil {
		t.Fatal(err)
	}
	validCode, err := totp.Code(secret, totp.Step(time.Now())+1)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DisableTwoFactorConfirmed(ctx, u.ID, current.PasswordHash, validCode, token, policy); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("disable with revoked session = %v, want invalid credentials", err)
	}
	status, err := s.GetTwoFactor(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Enabled {
		t.Fatal("stale password authorization disabled two-factor authentication")
	}
}

func TestRecoveryCodeReplacementIsAtomic(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := newTestUser(t, s, "atomic-recovery@example.test")
	verified, err := s.Authenticate(ctx, u.Email, "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	policy := SessionPolicy{Lifetime: time.Hour}
	token, _, err := s.CreateSession(ctx, u.ID, policy, "192.0.2.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	secret, err := s.BeginTwoFactor(ctx, u.ID, token, verified.PasswordHash, policy)
	if err != nil {
		t.Fatal(err)
	}
	setupCode, err := totp.Code(secret, totp.Step(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	oldCodes, err := s.EnableTwoFactor(ctx, u.ID, setupCode, token, policy)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER reject_recovery_code_insert
		BEFORE INSERT ON recovery_codes BEGIN SELECT RAISE(ABORT, 'recovery code insert rejected'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResetRecoveryCodesConfirmed(ctx, u.ID, verified.PasswordHash, oldCodes[0], token, policy); err == nil {
		t.Fatal("replacement succeeded despite an insert failure")
	}
	if _, err := s.db.ExecContext(ctx, `DROP TRIGGER reject_recovery_code_insert`); err != nil {
		t.Fatal(err)
	}

	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recovery_codes WHERE user_id = ?`, u.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != len(oldCodes) {
		t.Fatalf("recovery code count after failed replacement = %d, want %d", count, len(oldCodes))
	}
	newCodes, err := s.ResetRecoveryCodesConfirmed(ctx, u.ID, verified.PasswordHash, oldCodes[0], token, policy)
	if err != nil {
		t.Fatalf("retry with the same second factor after rollback: %v", err)
	}
	if len(newCodes) != recoveryCodeCount {
		t.Fatalf("replacement returned %d codes, want %d", len(newCodes), recoveryCodeCount)
	}
	if _, err := s.UseSecondFactor(ctx, u.ID, oldCodes[1]); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old recovery code after replacement = %v, want invalid credentials", err)
	}
	if _, err := s.UseSecondFactor(ctx, u.ID, newCodes[0]); err != nil {
		t.Fatalf("new recovery code after replacement: %v", err)
	}
}

func TestStaleRecoveryCodeResetIsRejected(t *testing.T) {
	setup := func(t *testing.T) (*Store, context.Context, *User, string, string, []string, SessionPolicy) {
		t.Helper()
		s := newTestStore(t)
		ctx := context.Background()
		u := newTestUser(t, s, "stale-recovery@example.test")
		verified, err := s.Authenticate(ctx, u.Email, "correct horse")
		if err != nil {
			t.Fatal(err)
		}
		policy := SessionPolicy{Lifetime: time.Hour}
		token, _, err := s.CreateSession(ctx, u.ID, policy, "192.0.2.1", "test")
		if err != nil {
			t.Fatal(err)
		}
		secret, err := s.BeginTwoFactor(ctx, u.ID, token, verified.PasswordHash, policy)
		if err != nil {
			t.Fatal(err)
		}
		code, err := totp.Code(secret, totp.Step(time.Now()))
		if err != nil {
			t.Fatal(err)
		}
		codes, err := s.EnableTwoFactor(ctx, u.ID, code, token, policy)
		if err != nil {
			t.Fatal(err)
		}
		return s, ctx, u, verified.PasswordHash, token, codes, policy
	}
	snapshotCodes := func(t *testing.T, s *Store, userID int64) string {
		t.Helper()
		rows, err := s.db.QueryContext(context.Background(),
			`SELECT hash FROM recovery_codes WHERE user_id = ? ORDER BY hash`, userID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var hashes []string
		for rows.Next() {
			var hash string
			if err := rows.Scan(&hash); err != nil {
				t.Fatal(err)
			}
			hashes = append(hashes, hash)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return strings.Join(hashes, ",")
	}
	assertCodesUnchanged := func(t *testing.T, s *Store, userID int64, before string) {
		t.Helper()
		if after := snapshotCodes(t, s, userID); after != before {
			t.Fatalf("recovery codes changed after rejected reset")
		}
	}

	t.Run("revoked session", func(t *testing.T) {
		s, ctx, u, passwordHash, token, codes, policy := setup(t)
		before := snapshotCodes(t, s, u.ID)
		if err := s.DeleteSession(ctx, token); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ResetRecoveryCodesConfirmed(ctx, u.ID, passwordHash, codes[0], token, policy); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("reset with revoked session = %v, want invalid credentials", err)
		}
		assertCodesUnchanged(t, s, u.ID, before)
	})

	t.Run("changed password", func(t *testing.T) {
		s, ctx, u, stalePasswordHash, _, codes, policy := setup(t)
		if err := s.SetPassword(ctx, u.ID, "replacement horse"); err != nil {
			t.Fatal(err)
		}
		token, _, err := s.CreateSession(ctx, u.ID, policy, "192.0.2.1", "test")
		if err != nil {
			t.Fatal(err)
		}
		before := snapshotCodes(t, s, u.ID)
		if _, err := s.ResetRecoveryCodesConfirmed(ctx, u.ID, stalePasswordHash, codes[0], token, policy); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("reset with stale password snapshot = %v, want invalid credentials", err)
		}
		assertCodesUnchanged(t, s, u.ID, before)
	})

	t.Run("two-factor re-enrolled", func(t *testing.T) {
		s, ctx, u, passwordHash, token, oldCodes, policy := setup(t)
		if err := s.DisableTwoFactorConfirmed(ctx, u.ID, passwordHash, oldCodes[0], token, policy); err != nil {
			t.Fatal(err)
		}
		secret, err := s.BeginTwoFactor(ctx, u.ID, token, passwordHash, policy)
		if err != nil {
			t.Fatal(err)
		}
		setupCode, err := totp.Code(secret, totp.Step(time.Now()))
		if err != nil {
			t.Fatal(err)
		}
		currentCodes, err := s.EnableTwoFactor(ctx, u.ID, setupCode, token, policy)
		if err != nil {
			t.Fatal(err)
		}
		before := snapshotCodes(t, s, u.ID)
		if _, err := s.ResetRecoveryCodesConfirmed(ctx, u.ID, passwordHash, oldCodes[1], token, policy); !errors.Is(err, ErrWrongCode) {
			t.Fatalf("reset with a recovery code from the prior enrollment = %v, want wrong code", err)
		}
		if len(currentCodes) != recoveryCodeCount {
			t.Fatalf("re-enrollment returned %d recovery codes, want %d", len(currentCodes), recoveryCodeCount)
		}
		assertCodesUnchanged(t, s, u.ID, before)
	})

	t.Run("disabled account", func(t *testing.T) {
		s, ctx, u, passwordHash, token, codes, policy := setup(t)
		before := snapshotCodes(t, s, u.ID)
		if _, err := s.db.ExecContext(ctx, `UPDATE users SET disabled = 1 WHERE id = ?`, u.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ResetRecoveryCodesConfirmed(ctx, u.ID, passwordHash, codes[0], token, policy); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("reset for disabled account = %v, want invalid credentials", err)
		}
		assertCodesUnchanged(t, s, u.ID, before)
	})
}

func TestFailedDisableCodeDoesNotConsumeSecondFactor(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := newTestUser(t, s, "atomic-code@example.test")
	verified, err := s.Authenticate(ctx, u.Email, "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	policy := SessionPolicy{Lifetime: time.Hour}
	token, _, err := s.CreateSession(ctx, u.ID, policy, "192.0.2.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	secret, err := s.BeginTwoFactor(ctx, u.ID, token, verified.PasswordHash, policy)
	if err != nil {
		t.Fatal(err)
	}
	setupCode, err := totp.Code(secret, totp.Step(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.EnableTwoFactor(ctx, u.ID, setupCode, token, policy); err != nil {
		t.Fatal(err)
	}
	code, err := totp.Code(secret, totp.Step(time.Now())+1)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DisableTwoFactorConfirmed(ctx, u.ID, verified.PasswordHash, "wrong", token, policy); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("disable with wrong code = %v, want ErrWrongCode", err)
	}
	if err := s.DisableTwoFactorConfirmed(ctx, u.ID, verified.PasswordHash, code, token, policy); err != nil {
		t.Fatalf("disable with valid code after wrong guess: %v", err)
	}
}
