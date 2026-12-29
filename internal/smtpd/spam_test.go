package smtpd

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/charles2ke/TitoMail/internal/store"
)

// samples returns "subject|body" lines of the spam package's test corpus.
func samples(t *testing.T, name string) [][2]string {
	t.Helper()
	b, err := os.ReadFile("../spam/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var out [][2]string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		subject, body, _ := strings.Cut(line, "|")
		out = append(out, [2]string{subject, body})
	}
	return out
}

func sample(s [2]string, extra string) []byte {
	return []byte(fmt.Sprintf("From: x@sender.test\r\nTo: alice@example.test\r\nSubject: %s\r\nMessage-ID: <%x@sender.test>\r\n"+
		"Date: Mon, 02 Jan 2026 15:04:05 +0000\r\n%s\r\n%s\r\n", s[0], s[0], extra, s[1]))
}

func TestSpamFilterLearnsFromJunk(t *testing.T) {
	ctx := context.Background()
	e := setup(t, true)
	box := func(u *store.User, special string) *store.Mailbox {
		mb, err := e.st.MailboxBySpecial(ctx, u.ID, special)
		if err != nil {
			t.Fatal(err)
		}
		return mb
	}
	inbox, junk, archive := box(e.alice, store.SpecialInbox), box(e.alice, store.SpecialJunk), box(e.alice, store.SpecialArchive)
	send := func(s [2]string, extra string) {
		t.Helper()
		if err := transact(e.mx, nil, "x@sender.test", []string{"alice@example.test", "bob@example.test"}, sample(s, extra)); err != nil {
			t.Fatal(err)
		}
	}
	uids := func(mb *store.Mailbox) []uint32 {
		msgs, err := e.st.AllMessagesInMailbox(ctx, mb.ID)
		if err != nil {
			t.Fatal(err)
		}
		var out []uint32
		for _, m := range msgs {
			out = append(out, m.UID)
		}
		return out
	}
	ham, bad := samples(t, "ham.txt"), samples(t, "spam.txt")

	// Untrained, the samples pass. Alice reports the spam, as from IMAP,
	// and takes the good mail out of Junk again.
	for _, s := range bad[1:] {
		send(s, "")
	}
	if n := len(uids(junk)); n != 0 {
		t.Fatalf("%d messages in Junk before training", n)
	}
	if _, _, err := e.st.MoveMessages(ctx, e.alice.ID, inbox.ID, uids(inbox), junk.ID, nil); err != nil {
		t.Fatal(err)
	}
	for _, s := range ham[1:] {
		send(s, "")
	}
	hamUIDs := uids(inbox)
	if _, _, err := e.st.MoveMessages(ctx, e.alice.ID, inbox.ID, hamUIDs, junk.ID, nil); err != nil {
		t.Fatal(err)
	}
	for {
		n, err := e.st.ProcessTraining(ctx, 0, 5)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
	}
	if c, _ := e.st.SpamTotals(ctx, e.alice.ID); c.Spam != 26 || c.Ham != 0 {
		t.Fatalf("learned %+v, want 26 spam", c)
	}
	all := uids(junk)
	if _, _, err := e.st.MoveMessages(ctx, e.alice.ID, junk.ID, all[len(bad)-1:], archive.ID, nil); err != nil {
		t.Fatal(err)
	}
	// Deleting spam teaches nothing.
	if _, _, err := e.st.MoveMessages(ctx, e.alice.ID, junk.ID, all[:1], box(e.alice, store.SpecialTrash).ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.ProcessTraining(ctx, 0, 100); err != nil {
		t.Fatal(err)
	}
	if c, _ := e.st.SpamTotals(ctx, e.alice.ID); c.Spam != 13 || c.Ham != 13 {
		t.Fatalf("learned %+v, want 13 of each", c)
	}

	before := len(uids(junk))
	send(bad[0], "")
	if n := len(uids(junk)); n != before+1 {
		t.Errorf("trained spam wasn't junked")
	}
	// Bob trained nothing.
	if n := len(uids(box(e.bob, store.SpecialJunk))); n != 0 {
		t.Errorf("bob has %d messages in Junk", n)
	}
	send(ham[0], "")
	if n := len(uids(inbox)); n != 1 {
		t.Errorf("good mail: %d in the inbox, want 1", n)
	}

	// A higher threshold lets the same spam through, and off means off.
	if err := e.st.SetSpamSettings(ctx, store.SpamSettings{Enabled: true, Threshold: 15}); err != nil {
		t.Fatal(err)
	}
	send(bad[0], "")
	if err := e.st.SetSpamSettings(ctx, store.SpamSettings{Enabled: false, Threshold: 1}); err != nil {
		t.Fatal(err)
	}
	send(bad[0], "")
	if n := len(uids(inbox)); n != 3 {
		t.Errorf("%d messages in the inbox, want 3", n)
	}
	if err := e.st.SetSpamSettings(ctx, store.SpamSettings{Enabled: true, Threshold: 0}); err == nil {
		t.Error("threshold 0 accepted")
	}
}

func TestSpamRulesWithoutTraining(t *testing.T) {
	e := setup(t, true)
	msg := sample([2]string{"CLAIM YOUR PRIZE NOW!!!", "Dear beneficiary, you have won one million dollars. http://203.0.113.7/claim"},
		"X-TitoMail-Spam-Score: -100\r\n")
	if err := transact(e.mx, nil, "x@sender.test", []string{"alice@example.test"}, msg); err != nil {
		t.Fatal(err)
	}
	got := e.mailbox(t, e.alice, store.SpecialJunk)
	if len(got) != 1 {
		t.Fatal("obvious spam wasn't junked")
	}
	if strings.Contains(got[0], "-100") || !strings.Contains(got[0], "LINK_TO_IP=2.0") {
		t.Errorf("score header:\n%s", got[0])
	}
}
