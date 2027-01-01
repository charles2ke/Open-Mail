// Package importer copies mailboxes from other mail servers over IMAP.
package importer

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-sasl"

	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/store"
)

const (
	batchSize = 100
	// readTimeout ends imports from servers that stop answering.
	readTimeout = 3 * time.Minute
)

// VirusScanner matches delivery.VirusScanner.
type VirusScanner interface {
	Scan(ctx context.Context, raw []byte) (string, error)
}

// Options describe the account to import.
type Options struct {
	// Addr is the host:port of the IMAP server.
	Addr string
	// TLS is "tls", "starttls" or "none".
	TLS       string
	TLSConfig *tls.Config
	Username  string
	// Password is an OAuth 2.0 access token if OAuth is set.
	Password string
	OAuth    bool
	// MaxMessageBytes skips larger messages. 0 means no limit.
	MaxMessageBytes int64
	// Scanner is optional; infected messages are skipped.
	Scanner VirusScanner
	// Log is called with progress and problems.
	Log func(format string, args ...any)

	// gmail treats the server like Gmail. Tests set it.
	gmail bool
}

// Result counts what an import did.
type Result struct {
	// Added messages are new here. Known ones were imported before, or are
	// further copies of messages in Gmail.
	Added, Known int
	// Skipped messages are too large, infected or could not be read.
	Skipped int
	// FailedFolders could not be opened.
	FailedFolders int
}

type folder struct {
	name string // on the source server
	// target is the mailbox here; special is its special use, if any.
	target, special string
	label           string
	dedup           store.ImportDedup
	order           int
	allMail         bool
}

type importer struct {
	st   *store.Store
	user *store.User
	opts Options
	c    *imapclient.Client
	acct string
	res  Result
}

// Run copies all folders of an account into the mailbox of user. The source
// is not changed. Running it again continues where it stopped and adds only
// messages that are new.
func Run(ctx context.Context, st *store.Store, user *store.User, opts Options) (Result, error) {
	im := &importer{st: st, user: user, opts: opts}
	if im.opts.Log == nil {
		im.opts.Log = func(string, ...any) {}
	}
	host, port, err := net.SplitHostPort(opts.Addr)
	if err != nil {
		return im.res, err
	}
	im.acct = sourceAccount(opts.Username, host, port)
	if im.c, err = connect(ctx, host, opts); err != nil {
		return im.res, fmt.Errorf("connecting to %s: %w", opts.Addr, err)
	}
	defer im.c.Close()
	defer context.AfterFunc(ctx, func() { im.c.Close() })()
	err = im.run(ctx)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return im.res, err
}

func sourceAccount(username, host, port string) string {
	return username + " " + net.JoinHostPort(strings.ToLower(host), port)
}

// timeoutConn fails reads that take too long. It replaces the deadlines of
// imapclient, which waits for answers without a limit.
type timeoutConn struct{ net.Conn }

func (c timeoutConn) Read(b []byte) (int, error) {
	c.Conn.SetReadDeadline(time.Now().Add(readTimeout))
	return c.Conn.Read(b)
}

func (timeoutConn) SetReadDeadline(time.Time) error { return nil }

func connect(ctx context.Context, host string, opts Options) (*imapclient.Client, error) {
	d := net.Dialer{Timeout: 30 * time.Second}
	raw, err := d.DialContext(ctx, "tcp", opts.Addr)
	if err != nil {
		return nil, err
	}
	conn := timeoutConn{raw}
	cfg := opts.TLSConfig.Clone()
	if cfg == nil {
		cfg = &tls.Config{}
	}
	if cfg.ServerName == "" {
		cfg.ServerName = host
	}
	copts := &imapclient.Options{TLSConfig: cfg}
	var c *imapclient.Client
	switch opts.TLS {
	case "tls":
		tc := tls.Client(conn, cfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			raw.Close()
			return nil, err
		}
		c = imapclient.New(tc, copts)
	case "starttls":
		if c, err = imapclient.NewStartTLS(conn, copts); err != nil {
			return nil, err
		}
	case "none":
		c = imapclient.New(conn, copts)
	default:
		raw.Close()
		return nil, fmt.Errorf("unknown TLS mode %q", opts.TLS)
	}
	if err := c.WaitGreeting(); err != nil {
		c.Close()
		return nil, err
	}
	switch {
	case opts.OAuth:
		err = c.Authenticate(&xoauth2{opts.Username, opts.Password})
	case c.Caps().Has(imap.AuthCap("PLAIN")):
		err = c.Authenticate(sasl.NewPlainClient("", opts.Username, opts.Password))
	default:
		err = c.Login(opts.Username, opts.Password).Wait()
	}
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("signing in: %w", err)
	}
	return c, nil
}

// xoauth2 is the SASL mechanism that Gmail and Outlook use for OAuth 2.0.
type xoauth2 struct{ user, token string }

func (x *xoauth2) Start() (string, []byte, error) {
	return "XOAUTH2", []byte("user=" + x.user + "\x01auth=Bearer " + x.token + "\x01\x01"), nil
}

// Next answers the error details of the server, so that it ends the command.
func (x *xoauth2) Next([]byte) ([]byte, error) { return []byte{}, nil }

func (im *importer) run(ctx context.Context) error {
	caps := im.c.Caps()
	var lopts *imap.ListOptions
	if caps.Has(imap.CapSpecialUse) && caps.Has(imap.CapListExtended) {
		lopts = &imap.ListOptions{ReturnSpecialUse: true}
	}
	list, err := im.c.List("", "*", lopts).Collect()
	if err != nil {
		return fmt.Errorf("listing folders: %w", err)
	}
	folders := plan(list, im.opts.gmail || caps.Has("X-GM-EXT-1"))
	if err := im.validateDestinations(ctx, folders); err != nil {
		return err
	}
	for _, f := range folders {
		mb, err := im.mailbox(ctx, f)
		if err != nil {
			return fmt.Errorf("creating the folder %q: %w", f.target, err)
		}
		err = im.folder(ctx, f, mb)
		var ie *imap.Error
		if errors.As(err, &ie) {
			im.res.FailedFolders++
			im.opts.Log("%s: could not be read: %v", f.name, err)
			continue
		} else if err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
	}
	return nil
}

var specialAttrs = map[imap.MailboxAttr]string{
	imap.MailboxAttrDrafts: store.SpecialDrafts, imap.MailboxAttrSent: store.SpecialSent, imap.MailboxAttrArchive: store.SpecialArchive,
	imap.MailboxAttrJunk: store.SpecialJunk, imap.MailboxAttrTrash: store.SpecialTrash,
}

// specialNames are common names of special folders on servers that don't
// say what their folders are for.
var specialNames = map[string]string{
	"drafts": store.SpecialDrafts, "sent": store.SpecialSent, "sent items": store.SpecialSent, "sent mail": store.SpecialSent,
	"sent messages": store.SpecialSent, "archive": store.SpecialArchive, "junk": store.SpecialJunk, "junk email": store.SpecialJunk,
	"junk e-mail": store.SpecialJunk, "spam": store.SpecialJunk, "trash": store.SpecialTrash, "deleted items": store.SpecialTrash,
	"deleted messages": store.SpecialTrash,
}

// plan decides where the messages of each folder go and in which order.
//
// Gmail shows labels as folders, and all messages again in All Mail. There,
// labels become labels here, and messages without a place of their own go
// to the archive.
func plan(list []*imap.ListData, gmail bool) []folder {
	has := func(l *imap.ListData, attr imap.MailboxAttr) bool {
		return slices.ContainsFunc(l.Attrs, func(a imap.MailboxAttr) bool { return strings.EqualFold(string(a), string(attr)) })
	}
	taken := map[string]bool{}
	for _, l := range list {
		for attr, special := range specialAttrs {
			if has(l, attr) {
				taken[special] = true
			}
		}
	}
	var out []folder
	for _, l := range list {
		if has(l, imap.MailboxAttrNoSelect) || has(l, imap.MailboxAttrNonExistent) {
			continue
		}
		f := folder{name: l.Mailbox, target: folderName(l.Mailbox, l.Delim), order: 2}
		if strings.EqualFold(l.Mailbox, "INBOX") {
			f.special = store.SpecialInbox
		}
		for attr, special := range specialAttrs {
			if has(l, attr) {
				f.special = special
			}
		}
		if s := specialNames[strings.ToLower(f.target)]; !gmail && f.special == "" && s != "" && !taken[s] {
			f.special = s
		}
		switch {
		case has(l, imap.MailboxAttrAll):
			f.special, f.dedup, f.order = store.SpecialArchive, store.DedupAccount, 3
			f.allMail = true
		case has(l, imap.MailboxAttrFlagged) || has(l, imap.MailboxAttrImportant):
			// Views of messages in other folders.
			continue
		case f.special == store.SpecialInbox:
			f.order = 0
		case f.special != "":
			f.order = 1
		case gmail:
			f.label, f.special, f.dedup = truncate(f.target, 100), store.SpecialArchive, store.DedupAccount
		}
		out = append(out, f)
	}
	slices.SortStableFunc(out, func(a, b folder) int {
		return cmp.Or(a.order-b.order, strings.Compare(a.name, b.name))
	})
	return out
}

func (im *importer) validateDestinations(ctx context.Context, folders []folder) error {
	mailboxNames := map[string]string{}
	mailboxes := map[string]folder{}
	labels := map[string]folder{}
	for _, f := range folders {
		if f.label != "" {
			key := strings.Map(func(r rune) rune {
				if r >= 'A' && r <= 'Z' {
					return r + ('a' - 'A')
				}
				return r
			}, f.label)
			if previous, ok := labels[key]; ok {
				return fmt.Errorf("source folders %q and %q map to the same Gmail label %q", previous.name, f.name, f.label)
			}
			labels[key] = f
			continue
		}
		if f.allMail {
			// All Mail is a deduplicated view, not a separate source folder.
			continue
		}

		name := f.target
		if f.special != "" {
			var ok bool
			if name, ok = mailboxNames[f.special]; !ok {
				mb, err := im.st.MailboxBySpecial(ctx, im.user.ID, f.special)
				if err != nil {
					return fmt.Errorf("resolving destination for %q: %w", f.name, err)
				}
				name = mb.Name
				mailboxNames[f.special] = name
			}
		}
		if previous, ok := mailboxes[name]; ok {
			return fmt.Errorf("source folders %q and %q map to the same destination folder %q", previous.name, f.name, name)
		}
		mailboxes[name] = f
	}
	return nil
}

// folderName turns the name of a folder on another server into one that is
// valid here.
func folderName(name string, delim rune) string {
	segs := []string{name}
	if delim != 0 {
		segs = strings.Split(name, string(delim))
	}
	// Some servers keep all folders below INBOX.
	if len(segs) > 1 && strings.EqualFold(segs[0], "INBOX") {
		segs = segs[1:]
	}
	var out []string
	for _, s := range segs {
		s = strings.TrimSpace(strings.Map(func(r rune) rune {
			switch {
			case r == '/':
				return '-'
			case r == '*' || r == '%' || unicode.IsControl(r):
				return '_'
			}
			return r
		}, strings.ToValidUTF8(s, "_")))
		if s != "" {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return "Imported"
	}
	n := strings.TrimRight(truncate(strings.Join(out, "/"), 200), "/ ")
	if strings.EqualFold(n, "INBOX") && len(segs) > 0 && len(name) > len("INBOX") {
		return "Imported"
	}
	return n
}

func truncate(s string, n int) string {
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "")
	}
	return strings.TrimSpace(s)
}

func (im *importer) mailbox(ctx context.Context, f folder) (*store.Mailbox, error) {
	if f.special != "" {
		return im.st.MailboxBySpecial(ctx, im.user.ID, f.special)
	}
	mb, err := im.st.MailboxByName(ctx, im.user.ID, f.target)
	if errors.Is(err, store.ErrNotFound) {
		return im.st.CreateMailbox(ctx, im.user.ID, f.target)
	}
	return mb, err
}

func (im *importer) folder(ctx context.Context, f folder, mb *store.Mailbox) error {
	sel, err := im.c.Select(f.name, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return err
	}
	src := store.ImportSource{Account: im.acct, Folder: f.name, UIDValidity: sel.UIDValidity}
	done, renumbered, err := im.st.ImportedUIDs(ctx, im.user.ID, src)
	if err != nil {
		return err
	}
	if renumbered && f.dedup == store.DedupNone {
		f.dedup = store.DedupMailbox
	}
	var uids []imap.UID
	if sel.NumMessages > 0 {
		found, err := im.c.UIDSearch(&imap.SearchCriteria{NotFlag: []imap.Flag{imap.FlagDeleted}}, nil).Wait()
		if err != nil {
			return err
		}
		uids = found.AllUIDs()
	}
	before := im.res
	total := len(uids)
	uids = slices.DeleteFunc(uids, func(u imap.UID) bool { return done[uint32(u)] })
	im.res.Known += total - len(uids)
	n := 0
	for batch := range slices.Chunk(uids, batchSize) {
		if err := im.batch(ctx, f, mb, src, batch); err != nil {
			return err
		}
		if n += len(batch); n%1000 == 0 && n < len(uids) {
			im.opts.Log("%s: %d of %d messages", f.name, n, len(uids))
		}
	}
	to := mb.Name
	if f.label != "" {
		to = "label " + f.label
	}
	im.opts.Log("%s -> %s: %d added, %d already here, %d skipped", f.name, to,
		im.res.Added-before.Added, im.res.Known-before.Known, im.res.Skipped-before.Skipped)
	return nil
}

func (im *importer) batch(ctx context.Context, f folder, mb *store.Mailbox, src store.ImportSource, uids []imap.UID) error {
	if im.opts.MaxMessageBytes > 0 {
		infos, err := im.c.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{UID: true, RFC822Size: true}).Collect()
		if err != nil {
			return err
		}
		for _, m := range infos {
			if m.RFC822Size > im.opts.MaxMessageBytes {
				im.skip(f, m.UID, fmt.Sprintf("it is larger than %d MB", im.opts.MaxMessageBytes>>20))
				uids = slices.DeleteFunc(uids, func(u imap.UID) bool { return u == m.UID })
			}
		}
	}
	if len(uids) == 0 {
		return nil
	}
	section := &imap.FetchItemBodySection{Peek: true}
	cmd := im.c.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{UID: true, Flags: true, InternalDate: true, BodySection: []*imap.FetchItemBodySection{section}})
	left := map[imap.UID]bool{}
	for _, u := range uids {
		left[u] = true
	}
	for {
		data := cmd.Next()
		if data == nil {
			break
		}
		m, err := data.Collect()
		if err == nil && left[m.UID] {
			if raw := m.FindBodySection(section); len(raw) > 0 {
				delete(left, m.UID)
				err = im.message(ctx, f, mb, src, m, raw)
			}
		}
		if err != nil {
			// Close waits until the rest of the answer is read, which the
			// connection being closed cuts short.
			go im.c.Close()
			cmd.Close()
			return err
		}
	}
	if err := cmd.Close(); err != nil {
		return err
	}
	for u := range left {
		im.skip(f, u, "the server didn't send it")
	}
	return nil
}

func (im *importer) skip(f folder, uid imap.UID, why string) {
	im.res.Skipped++
	im.opts.Log("%s: message %d skipped: %s", f.name, uid, why)
}

func (im *importer) message(ctx context.Context, f folder, mb *store.Mailbox, src store.ImportSource, m *imapclient.FetchMessageBuffer, raw []byte) error {
	if im.opts.Scanner != nil {
		virus, err := im.opts.Scanner.Scan(ctx, raw)
		if err != nil {
			return fmt.Errorf("scanning for viruses: %w", err)
		}
		if virus != "" {
			im.skip(f, m.UID, "it contains malware ("+virus+")")
			return nil
		}
	}
	nm := store.NewMessage{UserID: im.user.ID, MailboxID: mb.ID, Raw: raw, Parsed: email.Parse(raw), ReceivedAt: m.InternalDate}
	if nm.ReceivedAt.IsZero() {
		nm.ReceivedAt = nm.Parsed.Date
	}
	for _, fl := range m.Flags {
		for _, keep := range []string{store.FlagSeen, store.FlagFlagged, store.FlagAnswered, "$Forwarded"} {
			if strings.EqualFold(string(fl), keep) {
				nm.Flags = append(nm.Flags, keep)
			}
		}
	}
	if f.special == store.SpecialDrafts {
		nm.Flags = append(nm.Flags, store.FlagDraft)
	}
	added, err := im.st.ImportMessage(ctx, nm, src, uint32(m.UID), f.label, f.dedup)
	if err != nil {
		return err
	}
	if added {
		im.res.Added++
	} else {
		im.res.Known++
	}
	return nil
}
