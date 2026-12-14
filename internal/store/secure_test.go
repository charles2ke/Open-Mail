package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/charles2ke/TitoMail/internal/securemail"
)

func TestSecureMessages(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := newTestUser(t, s, "alice@example.com")
	sealed := securemail.Sealed{Params: securemail.Params{Time: 2, Memory: 1024, Threads: 1},
		Salt: []byte("salt"), Nonce: []byte("nonce"), Data: []byte("data")}
	m := &SecureMessage{ID: "abc", UserID: u.ID, FromAddr: u.Email, Subject: "Hi", Hint: "pet", Sealed: sealed,
		ExpiresAt: time.Now().Add(time.Hour)}
	if err := s.CreateSecureMessage(ctx, m); err != nil {
		t.Fatal(err)
	}

	if err := s.CreateSecureMessage(ctx, m); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate: %v", err)
	}
	if err := s.SetSecureMessageSent(ctx, "abc", 42); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSecureMessage(ctx, "abc")
	if err != nil || got.Subject != "Hi" || got.Hint != "pet" || got.SentMessageID != 42 ||
		string(got.Sealed.Data) != "data" || got.Sealed.Params != sealed.Params || !got.OpenedAt.IsZero() {
		t.Fatalf("get: %+v %v", got, err)
	}
	info, err := s.GetSecureMessageInfo(ctx, "abc")
	if err != nil || info.Subject != "Hi" || info.Hint != "pet" || info.FromAddr != u.Email ||
		len(info.Sealed.Data) != 0 || len(info.Sealed.Salt) != 0 || len(info.Sealed.Nonce) != 0 {
		t.Fatalf("info: %+v %v", info, err)
	}
	if st, err := s.SecureStatusForSent(ctx, u.ID, 42); err != nil || st == nil || st.OpenedAt != nil {
		t.Fatalf("status: %+v %v", st, err)
	}
	if st, err := s.SecureStatusForSent(ctx, u.ID+1, 42); err != nil || st != nil {
		t.Fatalf("other user's status: %+v %v", st, err)
	}
	if left, err := s.SecureMessageFailed(ctx, "abc", 3); err != nil || left != 2 {
		t.Fatalf("failed: %d %v", left, err)
	}
	if err := s.SecureMessageOpened(ctx, "abc"); err != nil {
		t.Fatal(err)
	}
	st, err := s.SecureStatusForSent(ctx, u.ID, 42)
	if err != nil || st.OpenedAt == nil || st.FailedAttempts != 1 {
		t.Fatalf("status after opening: %+v %v", st, err)
	}
	// Too many wrong passwords delete the message.
	if left, err := s.SecureMessageFailed(ctx, "abc", 3); err != nil || left != 1 {
		t.Fatalf("failed: %d %v", left, err)
	}
	if left, err := s.SecureMessageFailed(ctx, "abc", 3); err != nil || left != 0 {
		t.Fatalf("failed: %d %v", left, err)
	}
	if _, err := s.GetSecureMessage(ctx, "abc"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after too many attempts: %v", err)
	}
	if _, err := s.SecureMessageFailed(ctx, "abc", 3); !errors.Is(err, ErrNotFound) {
		t.Fatalf("failed after deletion: %v", err)
	}

	// Revoking.
	m.ID, m.SentMessageID = "def", 43
	if err := s.CreateSecureMessage(ctx, m); err != nil {
		t.Fatal(err)
	}
	if n, err := s.RevokeSecureMessages(ctx, u.ID+1, 43); err != nil || n != 0 {
		t.Fatalf("revoke as other user: %d %v", n, err)
	}
	if n, err := s.RevokeSecureMessages(ctx, u.ID, 43); err != nil || n != 1 {
		t.Fatalf("revoke: %d %v", n, err)
	}
	if _, err := s.GetSecureMessage(ctx, "def"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after revoking: %v", err)
	}

	// Expired messages are not returned and are cleaned up.
	m.ID, m.ExpiresAt = "old", time.Now().Add(-time.Second)
	if err := s.CreateSecureMessage(ctx, m); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSecureMessage(ctx, "old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired: %v", err)
	}
	if _, err := s.GetSecureMessageInfo(ctx, "old"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired info: %v", err)
	}
	if err := s.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM secure_messages`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("after cleanup: %d %v", n, err)
	}
}

func TestSecureMessageQuota(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	u := newTestUser(t, s, "quota@example.com")
	quota := int64(13)
	if err := s.UpdateUser(ctx, u.ID, UserUpdate{QuotaBytes: &quota}); err != nil {
		t.Fatal(err)
	}

	t.Run("atomic send", func(t *testing.T) {
		s := newTestStore(t)
		ctx := context.Background()
		u := newTestUser(t, s, "atomic@example.com")
		sent := mustMailbox(t, s, u.ID, SpecialSent)
		nm := NewMessage{UserID: u.ID, MailboxID: sent.ID,
			Raw: rawMsg(u.Email, "bob@example.com", "secret", "atomic@example.com", "", "body")}
		sm := &SecureMessage{ID: "duplicate", UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour),
			Sealed: securemail.Sealed{Salt: []byte("salt"), Nonce: []byte("nonce"), Data: []byte("data")}}
		if err := s.CreateSecureMessage(ctx, sm); err != nil {
			t.Fatal(err)
		}
		entry := &QueueEntry{UserID: u.ID, MailFrom: u.Email, Data: []byte("notice"), Secure: true}
		if _, err := s.EnqueueSecureSend(ctx, nm, entry, []string{"bob@example.com"}, time.Now(), sm); !errors.Is(err, ErrConflict) {
			t.Fatalf("duplicate secure message: %v", err)
		}
		var messages, queued int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE user_id = ?`, u.ID).Scan(&messages); err != nil {
			t.Fatal(err)
		}
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM queue WHERE user_id = ?`, u.ID).Scan(&queued); err != nil {
			t.Fatal(err)
		}
		if messages != 0 || queued != 0 {
			t.Fatalf("partial send: %d messages, %d queued", messages, queued)
		}
		sm.ID = "new"
		entry = &QueueEntry{UserID: u.ID, MailFrom: u.Email, Data: []byte("notice"), Secure: true}
		m, err := s.EnqueueSecureSend(ctx, nm, entry, []string{"bob@example.com"}, time.Now(), sm)
		if err != nil {
			t.Fatal(err)
		}
		stored, err := s.GetSecureMessage(ctx, "new")
		if err != nil || stored.SentMessageID != m.ID || entry.SentCopyID != m.ID {
			t.Fatalf("association: %+v, %+v, %v", stored, entry, err)
		}
	})
	m := &SecureMessage{ID: "quota", UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour),
		Sealed: securemail.Sealed{Salt: []byte("salt"), Nonce: []byte("nonce"), Data: []byte("data")}}
	if err := s.CreateSecureMessage(ctx, m); err != nil {
		t.Fatal(err)
	}
	if used, err := s.UsedBytes(ctx, u.ID); err != nil || used != quota {
		t.Fatalf("used = %d, %v", used, err)
	}
	users, err := s.ListUsers(ctx)
	if err != nil || len(users) != 1 || users[0].UsedBytes != quota {
		t.Fatalf("users = %+v, %v", users, err)
	}
	m.ID = "over-quota"
	if err := s.CreateSecureMessage(ctx, m); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("create over quota: %v", err)
	}
	if err := s.CheckQuota(ctx, &User{ID: u.ID, QuotaBytes: quota}, 1); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("check over quota: %v", err)
	}
	if err := s.DeleteSecureMessage(ctx, "quota"); err != nil {
		t.Fatal(err)
	}
	if used, err := s.UsedBytes(ctx, u.ID); err != nil || used != 0 {
		t.Fatalf("used after deletion = %d, %v", used, err)
	}
}
