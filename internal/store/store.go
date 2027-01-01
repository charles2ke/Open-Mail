// Package store persists all TitoMail data in a single SQLite database.
//
// All write transactions are serialized through a mutex. Change
// notifications are dispatched synchronously while that mutex is held, so
// listeners (such as the IMAP server's mailbox trackers) observe changes in
// exactly the order they were committed. Listeners must therefore be fast and
// must never call back into the store's write methods.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// ErrNotFound is returned when a requested record does not exist.
var ErrNotFound = errors.New("not found")

// ErrConflict is returned when a record would violate a uniqueness rule.
var ErrConflict = errors.New("already exists")

// ErrTwoFactorRequired means the account password was correct but no second
// factor code was supplied.
var ErrTwoFactorRequired = errors.New("enter the code from your authenticator app")

// ErrWrongCode means the supplied second factor was wrong or already used.
var ErrWrongCode = errors.New("that code is not correct or was already used")

// ValidationError describes invalid user input.
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

func invalid(format string, args ...any) error {
	return &ValidationError{Msg: fmt.Sprintf(format, args...)}
}

// ChangeKind identifies the type of a Change.
type ChangeKind int

const (
	// MessagesAdded: UIDs were appended to MailboxID (ascending order).
	MessagesAdded ChangeKind = iota + 1
	// MessagesRemoved: UIDs were removed from MailboxID.
	MessagesRemoved
	// FlagsChanged: Flags holds the complete new flag list for each UID.
	FlagsChanged
	// MessagesUpdated: web-only metadata (labels, threads) changed.
	MessagesUpdated
	// MailboxesChanged: mailboxes were created, renamed, deleted or (un)subscribed.
	MailboxesChanged
	// UserChanged: the user was deleted, disabled or enabled, or their
	// password changed. Logged-in connections must call RecheckUser.
	UserChanged
	// CalendarChanged: calendars or events visible to the user changed.
	CalendarChanged
)

// Change describes a committed modification of a user's mail data.
type Change struct {
	Kind      ChangeKind
	UserID    int64
	MailboxID int64
	UIDs      []uint32
	Flags     map[uint32][]string
	// Source identifies the originator (e.g. an IMAP session tracker) so it
	// can skip echoing its own updates. May be nil.
	Source any
}

// Store is the TitoMail database.
type Store struct {
	db  *sql.DB
	wmu sync.Mutex

	lmu       sync.RWMutex
	listeners map[int]func(Change)
	nextID    int
}

// Open opens (and creates or migrates) the database at path. The database
// holds password hashes, DKIM private keys and all mail, so it is made
// accessible to its owner only.
func Open(path string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	if err := restrictFiles(path); err != nil {
		return nil, err
	}
	dsn := "file:" + path +
		"?_pragma=journal_mode(WAL)" +
		"&_pragma=busy_timeout(15000)" +
		"&_pragma=foreign_keys(1)" +
		"&_pragma=synchronous(NORMAL)" +
		"&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	db.SetConnMaxIdleTime(5 * time.Minute)
	s := &Store{db: db, listeners: map[int]func(Change){}}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// restrictFiles creates the database file with owner-only permissions and
// removes group and other permissions from an existing database and its
// WAL files. SQLite gives new WAL files the permissions of the database.
func restrictFiles(path string) error {
	return restrictFilesWith(path, os.Chmod)
}

func restrictFilesWith(path string, chmod func(string, fs.FileMode) error) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		if err := f.Close(); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return err
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		fi, err := os.Stat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("stat database file %s: %w", p, err)
		}
		if perm := fi.Mode().Perm(); perm&0o077 != 0 {
			if err := chmod(p, perm&0o700); err != nil {
				return fmt.Errorf("make database file private %s: %w", p, err)
			}
			fi, err = os.Stat(p)
			if err != nil {
				return fmt.Errorf("verify database file permissions %s: %w", p, err)
			}
			if fi.Mode().Perm()&0o077 != 0 {
				return fmt.Errorf("database file %s remains accessible to group or others", p)
			}
		}
	}
	return nil
}

// Ping checks that the database can be read.
func (s *Store) Ping(ctx context.Context) error {
	var v string
	return s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&v)
}

// Backup writes a consistent copy of the database to path, which must not
// exist yet. It is safe to run while the server is using the database. The
// copy is readable by its owner only.
func (s *Store) Backup(ctx context.Context, path string) error {
	// VACUUM INTO accepts an empty file, so create it first with the
	// permissions the copy should have.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		os.Remove(path)
		return err
	}
	return nil
}

// DB exposes the underlying database for read-only diagnostics.
func (s *Store) DB() *sql.DB { return s.db }

// Subscribe registers a change listener. It returns a function that removes
// the listener.
func (s *Store) Subscribe(fn func(Change)) func() {
	s.lmu.Lock()
	id := s.nextID
	s.nextID++
	s.listeners[id] = fn
	s.lmu.Unlock()
	return func() {
		s.lmu.Lock()
		delete(s.listeners, id)
		s.lmu.Unlock()
	}
}

func (s *Store) dispatch(c Change) {
	s.lmu.RLock()
	fns := make([]func(Change), 0, len(s.listeners))
	for _, fn := range s.listeners {
		fns = append(fns, fn)
	}
	s.lmu.RUnlock()
	for _, fn := range fns {
		fn(c)
	}
}

// Locked runs fn while holding the write lock. fn may read from the store
// but must not write. It is used to take consistent snapshots that line up
// exactly with the change notification stream.
func (s *Store) Locked(fn func() error) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return fn()
}

type emitFunc func(Change)

// write runs fn in a serialized write transaction and dispatches the
// collected changes after a successful commit.
func (s *Store) write(ctx context.Context, fn func(tx *sql.Tx, emit emitFunc) error) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	var changes []Change
	if err := fn(tx, func(c Change) { changes = append(changes, c) }); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, c := range changes {
		s.dispatch(c)
	}
	return nil
}

func nowUnix() int64 { return time.Now().Unix() }

func fromUnix(sec int64) time.Time {
	if sec == 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0).UTC()
}

func fromUnixMilli(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// placeholders returns "?,?,?" for n parameters.
func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	b := make([]byte, 0, n*2)
	for i := 0; i < n; i++ {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, '?')
	}
	return string(b)
}

func int64Args(ids []int64) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

func uint32Args(ids []uint32) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = int64(id)
	}
	return out
}

// queryer is satisfied by *sql.DB and *sql.Tx.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}
