package importer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"github.com/charles2ke/TitoMail/internal/imapd"
	"github.com/charles2ke/TitoMail/internal/store"
	"github.com/charles2ke/TitoMail/internal/virus"
	"github.com/charles2ke/TitoMail/internal/virus/virustest"
)

const password = "correct horse battery"

type account struct {
	st   *store.Store
	user *store.User
}

func newAccount(t *testing.T, addr string, quota int64) *account {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	_, domain, _ := strings.Cut(addr, "@")
	if _, err := st.CreateDomain(ctx, domain); err != nil {
		t.Fatal(err)
	}
	u, err := st.CreateUser(ctx, store.NewUser{Email: addr, Password: password, QuotaBytes: quota})
	if err != nil {
		t.Fatal(err)
	}
	return &account{st, u}
}

func (a *account) mailbox(t *testing.T, name string) *store.Mailbox {
	t.Helper()
	mb, err := a.st.MailboxByName(context.Background(), a.user.ID, name)
	if errors.Is(err, store.ErrNotFound) {
		mb, err = a.st.CreateMailbox(context.Background(), a.user.ID, name)
	}
	if err != nil {
		t.Fatal(err)
	}
	return mb
}

func raw(subject string) []byte {
	return []byte("From: a@old.test\r\nTo: b@old.test\r\nSubject: " + subject + "\r\nDate: Mon, 01 Jan 2024 10:00:00 +0000\r\n\r\nHello " + subject + "\r\n")
}

var day = time.Date(2021, 3, 4, 5, 6, 7, 0, time.UTC)

func (a *account) add(t *testing.T, mailbox string, msg []byte, flags ...string) {
	t.Helper()
	if _, err := a.st.InsertMessage(context.Background(), store.NewMessage{
		UserID: a.user.ID, MailboxID: a.mailbox(t, mailbox).ID, Raw: msg, Flags: flags, ReceivedAt: day,
	}); err != nil {
		t.Fatal(err)
	}
}

func (a *account) messages(t *testing.T, mailboxID int64) []*store.Message {
	t.Helper()
	ctx := context.Background()
	uids, err := a.st.MailboxUIDs(ctx, mailboxID)
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := a.st.MessagesByUID(ctx, mailboxID, uids)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, len(msgs))
	for i, m := range msgs {
		ids[i] = m.ID
	}
	// Unlike MessagesByUID, this includes labels.
	if msgs, err = a.st.GetMessages(ctx, a.user.ID, ids); err != nil {
		t.Fatal(err)
	}
	return msgs
}

type listed struct {
	Subject string
	Flags   string
	Date    time.Time
}

func (a *account) list(t *testing.T, mailbox string) []listed {
	t.Helper()
	var out []listed
	for _, m := range a.messages(t, a.mailbox(t, mailbox).ID) {
		out = append(out, listed{m.Subject, strings.Join(m.Flags(), " "), m.ReceivedAt.UTC()})
	}
	return out
}

// serve runs an IMAP server with the mail of a and returns import options.
func (a *account) serve(t *testing.T) Options {
	t.Helper()
	srv := imapd.New(a.st, imapd.Options{AllowInsecureAuth: true})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return Options{Addr: ln.Addr().String(), TLS: "none", Username: a.user.Email, Password: password, Log: t.Logf}
}

func (a *account) run(t *testing.T, opts Options, want Result) {
	t.Helper()
	got, err := Run(context.Background(), a.st, a.user, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("result = %+v, want %+v", got, want)
	}
}

func TestImportKeepsFoldersFlagsAndDates(t *testing.T) {
	src, dst := newAccount(t, "me@old.test", 0), newAccount(t, "me@new.test", 0)
	src.add(t, "INBOX", raw("unread"))
	src.add(t, "INBOX", raw("starred"), store.FlagSeen, store.FlagFlagged)
	src.add(t, "Work/Projects", raw("project"), store.FlagSeen, store.FlagAnswered)
	sent, err := src.st.MailboxBySpecial(context.Background(), src.user.ID, store.SpecialSent)
	if err != nil {
		t.Fatal(err)
	}
	src.add(t, sent.Name, raw("sent"), store.FlagSeen)
	opts := src.serve(t)

	dst.run(t, opts, Result{Added: 4})
	want := map[string][]listed{
		"INBOX":         {{"unread", "", day}, {"starred", store.FlagFlagged + " " + store.FlagSeen, day}},
		"Work/Projects": {{"project", store.FlagAnswered + " " + store.FlagSeen, day}},
		sent.Name:       {{"sent", store.FlagSeen, day}},
	}
	check := func() {
		t.Helper()
		for name, w := range want {
			got := dst.list(t, name)
			if len(got) != len(w) {
				t.Fatalf("%s = %v, want %v", name, got, w)
			}
			for i := range w {
				gf, wf := strings.Fields(got[i].Flags), strings.Fields(w[i].Flags)
				for _, f := range wf {
					if !strings.Contains(got[i].Flags, f) {
						t.Errorf("%s: %q lacks %s", name, got[i].Subject, f)
					}
				}
				if got[i].Subject != w[i].Subject || !got[i].Date.Equal(w[i].Date) || len(gf) != len(wf) {
					t.Errorf("%s[%d] = %v, want %v", name, i, got[i], w[i])
				}
			}
		}
	}
	check()

	// A second run adds nothing, and the source stays unread.
	dst.run(t, opts, Result{Known: 4})
	check()
	if got := src.list(t, "INBOX"); got[0].Flags != "" {
		t.Errorf("the import changed the source: %v", got)
	}

	// Later runs add only new mail.
	src.add(t, "INBOX", raw("later"))
	want["INBOX"] = append(want["INBOX"], listed{"later", "", day})
	dst.run(t, opts, Result{Added: 1, Known: 4})
	check()
}

type failingScanner struct{ left int }

func (f *failingScanner) Scan(context.Context, []byte) (string, error) {
	if f.left == 0 {
		return "", errors.New("connection lost")
	}
	f.left--
	return "", nil
}

func TestImportResumesAfterInterruption(t *testing.T) {
	src, dst := newAccount(t, "me@old.test", 0), newAccount(t, "me@new.test", 0)
	const total = 250
	for i := range total {
		src.add(t, "INBOX", raw(fmt.Sprintf("message %03d", i)))
	}
	opts := src.serve(t)
	opts.Scanner = &failingScanner{left: 130}
	res, err := Run(context.Background(), dst.st, dst.user, opts)
	if err == nil || res.Added != 130 {
		t.Fatalf("interrupted run = %+v, %v", res, err)
	}
	opts.Scanner = nil
	dst.run(t, opts, Result{Added: total - 130, Known: 130})
	seen := map[string]bool{}
	for _, m := range dst.list(t, "INBOX") {
		seen[m.Subject] = true
	}
	if n := len(dst.list(t, "INBOX")); n != total || len(seen) != total {
		t.Errorf("%d messages, %d different, want %d", n, len(seen), total)
	}
}

func TestImportSourceIdentityPreservesUsernameCase(t *testing.T) {
	upper := sourceAccount("User", "IMAP.Example.test", "993")
	lower := sourceAccount("user", "imap.example.test", "993")
	if upper == lower {
		t.Fatal("case-distinct IMAP usernames share an import source identity")
	}
	if got := sourceAccount("User", "imap.example.test", "993"); got != upper {
		t.Errorf("case-insensitive host identity = %q, want %q", got, upper)
	}
}

func TestImportResumeIdentityIncludesPort(t *testing.T) {
	first, second := newAccount(t, "me@old.test", 0), newAccount(t, "me@old.test", 0)
	dst := newAccount(t, "me@new.test", 0)
	first.add(t, "INBOX", raw("first server"))
	second.add(t, "INBOX", raw("second server"))

	dst.run(t, first.serve(t), Result{Added: 1})
	dst.run(t, second.serve(t), Result{Added: 1})

	got := dst.list(t, "INBOX")
	if len(got) != 2 || got[0].Subject != "first server" || got[1].Subject != "second server" {
		t.Fatalf("INBOX = %+v, want messages from both source servers", got)
	}
}

func TestImportStopsWhenQuotaIsReached(t *testing.T) {
	src, dst := newAccount(t, "me@old.test", 0), newAccount(t, "me@new.test", 400)
	for i := range 5 {
		src.add(t, "INBOX", raw(fmt.Sprint(i)))
	}
	res, err := Run(context.Background(), dst.st, dst.user, src.serve(t))
	if !errors.Is(err, store.ErrQuotaExceeded) || res.Added == 0 || res.Added == 5 {
		t.Fatalf("run = %+v, %v", res, err)
	}
}

func TestImportSkipsLargeAndInfectedMessages(t *testing.T) {
	src, dst := newAccount(t, "me@old.test", 0), newAccount(t, "me@new.test", 0)
	src.add(t, "INBOX", raw("fine"))
	src.add(t, "INBOX", raw(strings.Repeat("x", 3000)))
	src.add(t, "INBOX", append(raw("infected"), virustest.EICAR()...))
	opts := src.serve(t)
	opts.MaxMessageBytes = 2000
	var err error
	if opts.Scanner, err = virus.NewClamd(virustest.Start(t, 1<<20)); err != nil {
		t.Fatal(err)
	}
	dst.run(t, opts, Result{Added: 1, Skipped: 2})
	// A higher limit brings in what was skipped before.
	opts.MaxMessageBytes = 0
	dst.run(t, opts, Result{Added: 1, Known: 1, Skipped: 1})
}

func TestImportTurnsGmailFoldersIntoLabels(t *testing.T) {
	src, dst := newAccount(t, "me@old.test", 0), newAccount(t, "me@new.test", 0)
	src.add(t, "INBOX", raw("both"))
	src.add(t, "Travel", raw("both"))
	src.add(t, "Travel", raw("archived"))
	opts := src.serve(t)
	opts.gmail = true
	dst.run(t, opts, Result{Added: 2, Known: 1})
	ctx := context.Background()
	labels, err := dst.st.ListLabels(ctx, dst.user.ID)
	if err != nil || len(labels) != 1 || labels[0].Name != "Travel" {
		t.Fatalf("labels = %+v, %v", labels, err)
	}
	archive, err := dst.st.MailboxBySpecial(ctx, dst.user.ID, store.SpecialArchive)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{dst.mailbox(t, "INBOX").ID, archive.ID} {
		if msgs := dst.messages(t, id); len(msgs) != 1 || len(msgs[0].Labels) != 1 {
			t.Errorf("mailbox %d = %+v", id, msgs)
		}
	}
	dst.run(t, opts, Result{Known: 3})
}

func TestImportReportsWrongPassword(t *testing.T) {
	src, dst := newAccount(t, "me@old.test", 0), newAccount(t, "me@new.test", 0)
	opts := src.serve(t)
	opts.Password = "wrong"
	if _, err := Run(context.Background(), dst.st, dst.user, opts); err == nil || !strings.Contains(err.Error(), "signing in") {
		t.Fatalf("err = %v", err)
	}
}

func TestPlan(t *testing.T) {
	l := func(name string, attrs ...imap.MailboxAttr) *imap.ListData {
		return &imap.ListData{Mailbox: name, Delim: '/', Attrs: attrs}
	}
	short := func(fs []folder) (out []string) {
		for _, f := range fs {
			out = append(out, f.name+"="+f.special+"|"+f.label)
		}
		return out
	}
	gmail := plan([]*imap.ListData{
		l("[Gmail]", imap.MailboxAttrNoSelect), l("[Gmail]/All Mail", imap.MailboxAttrAll), l("[Gmail]/Sent Mail", imap.MailboxAttrSent),
		l("[Gmail]/Starred", imap.MailboxAttrFlagged), l("[Gmail]/Important", imap.MailboxAttrImportant), l("Travel"), l("INBOX"),
	}, true)
	want := []string{"INBOX=inbox|", "[Gmail]/Sent Mail=sent|", "Travel=archive|Travel", "[Gmail]/All Mail=archive|"}
	if got := short(gmail); !reflect.DeepEqual(got, want) {
		t.Errorf("gmail = %q, want %q", got, want)
	}
	gmailLabels := plan([]*imap.ListData{l("Sent"), l("Archive"), l("Spam")}, true)
	want = []string{
		"Archive=archive|Archive",
		"Sent=archive|Sent",
		"Spam=archive|Spam",
	}
	if got := short(gmailLabels); !reflect.DeepEqual(got, want) {
		t.Errorf("Gmail labels = %q, want %q", got, want)
	}
	// Names are used only if no folder is marked as special.
	other := plan([]*imap.ListData{l("Sent Items"), l("Sent"), l("Sent Mail", imap.MailboxAttrSent), l("Junk Email"), l("INBOX")}, false)
	want = []string{"INBOX=inbox|", "Junk Email=junk|", "Sent Mail=sent|", "Sent=|", "Sent Items=|"}
	if got := short(other); !reflect.DeepEqual(got, want) {
		t.Errorf("other = %q, want %q", got, want)
	}
}

func TestPlanRejectsDestinationCollisions(t *testing.T) {
	dst := newAccount(t, "me@new.test", 0)
	im := &importer{st: dst.st, user: dst.user}
	l := func(name string, delim rune) *imap.ListData {
		return &imap.ListData{Mailbox: name, Delim: delim}
	}
	tests := []struct {
		name  string
		list  []*imap.ListData
		gmail bool
		want  string
	}{
		{
			name: "normalized source folders",
			list: []*imap.ListData{l("A/B", '.'), l("A-B", '.')},
			want: "same destination folder",
		},
		{
			name: "special folder aliases",
			list: []*imap.ListData{l("Sent Items", '/'), l("Sent", '/')},
			want: "same destination folder",
		},
		{
			name:  "case-insensitive Gmail labels",
			list:  []*imap.ListData{l("Travel", '/'), l("travel", '/')},
			gmail: true,
			want:  "same Gmail label",
		},
		{
			name: "truncated Gmail labels",
			list: []*imap.ListData{
				l(strings.Repeat("x", 100)+"a", '/'),
				l(strings.Repeat("x", 100)+"b", '/'),
			},
			gmail: true,
			want:  "same Gmail label",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := im.validateDestinations(context.Background(), plan(tt.list, tt.gmail))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("validateDestinations() error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestPlanUsesRenamedSpecialDestination(t *testing.T) {
	ctx := context.Background()
	dst := newAccount(t, "me@new.test", 0)
	sent, err := dst.st.MailboxBySpecial(ctx, dst.user.ID, store.SpecialSent)
	if err != nil {
		t.Fatal(err)
	}
	if err := dst.st.RenameMailbox(ctx, dst.user.ID, sent.ID, "Old Sent"); err != nil {
		t.Fatal(err)
	}
	im := &importer{st: dst.st, user: dst.user}
	special := &imap.ListData{Mailbox: "Sent Mail", Delim: '/', Attrs: []imap.MailboxAttr{imap.MailboxAttrSent}}
	ordinary := func(name string) *imap.ListData {
		return &imap.ListData{Mailbox: name, Delim: '/'}
	}
	if err := im.validateDestinations(ctx, plan([]*imap.ListData{special, ordinary("Old Sent")}, false)); err == nil || !strings.Contains(err.Error(), "same destination folder") {
		t.Fatalf("renamed special destination collision: %v", err)
	}
	if err := im.validateDestinations(ctx, plan([]*imap.ListData{special, ordinary("Sent")}, false)); err != nil {
		t.Fatalf("old default name should be available: %v", err)
	}
}

func TestPlanAllowsAllMailAndLabelsToShareArchive(t *testing.T) {
	dst := newAccount(t, "me@new.test", 0)
	im := &importer{st: dst.st, user: dst.user}
	folders := plan([]*imap.ListData{
		{Mailbox: "[Gmail]/All Mail", Delim: '/', Attrs: []imap.MailboxAttr{imap.MailboxAttrAll}},
		{Mailbox: "[Gmail]/Archive", Delim: '/', Attrs: []imap.MailboxAttr{imap.MailboxAttrArchive}},
		{Mailbox: "Travel", Delim: '/'},
	}, true)
	if err := im.validateDestinations(context.Background(), folders); err != nil {
		t.Fatalf("shared archive destination: %v", err)
	}
}

func TestFolderName(t *testing.T) {
	for _, tt := range []struct {
		name  string
		delim rune
		want  string
	}{
		{"INBOX.Work.2024", '.', "Work/2024"},
		{"Work/2024", '/', "Work/2024"},
		{"A/B.C", '.', "A-B/C"},
		{"100% *new*", '/', "100_ _new_"},
		{" a / /b ", '/', "a/b"},
		{"INBOX.", '.', "Imported"},
		{"INBOX/inbox", '/', "Imported"},
		{"INBOX", '/', "INBOX"},
		{strings.Repeat("é", 150), '/', strings.Repeat("é", 100)},
	} {
		got := folderName(tt.name, tt.delim)
		if got != tt.want {
			t.Errorf("folderName(%q) = %q, want %q", tt.name, got, tt.want)
		}
		if tt.want != "INBOX" {
			if _, err := store.ValidateMailboxName(got); err != nil {
				t.Errorf("folderName(%q) = %q: %v", tt.name, got, err)
			}
		}
	}
}
