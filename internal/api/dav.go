package api

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/charles2ke/TitoMail/internal/auth"
	"github.com/charles2ke/TitoMail/internal/store"
)

// CalDAV (RFC 4791, RFC 6638) and CardDAV (RFC 6352) for calendar and
// contacts apps. The tree is
//
//	/dav/                               root
//	/dav/<user>/                        principal
//	/dav/<user>/calendars/              calendars, inbox/ and outbox/
//	/dav/<user>/calendars/<id>/<name>   events
//	/dav/<user>/contacts/book/<name>    contact cards
//
// Requests carry the address and an app password (or the account password
// if two-factor authentication is off) as Basic credentials; the cookies of
// the web interface are not used.

const (
	davRoot = "/dav/"

	nsDAV   = "DAV:"
	nsCal   = "urn:ietf:params:xml:ns:caldav"
	nsCard  = "urn:ietf:params:xml:ns:carddav"
	nsCS    = "http://calendarserver.org/ns/"
	nsApple = "http://apple.com/ns/ical/"

	davSyncToken = "urn:x-titomail:sync:"
	davFeatures  = "1, 3, calendar-access, calendar-auto-schedule, addressbook"

	maxDAVXML = 4 << 20
	// maxDAVHrefs bounds the items one multiget report asks for.
	maxDAVHrefs = 5000
)

var davPrefixes = map[string]string{nsDAV: "D", nsCal: "C", nsCard: "A", nsCS: "S", nsApple: "I"}

func (a *API) davRoutes() {
	redirect := func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, davRoot, http.StatusMovedPermanently)
	}
	a.mux.HandleFunc("/.well-known/caldav", redirect)
	a.mux.HandleFunc("/.well-known/carddav", redirect)
	a.mux.HandleFunc(davRoot, a.serveDAV)
}

// davError is a failed request with an optional precondition element.
type davError struct {
	status int
	// cond is the XML of the precondition that failed.
	cond string
	msg  string
}

func (e *davError) Error() string { return e.msg }

func davFail(status int, cond, format string, args ...any) error {
	return &davError{status: status, cond: cond, msg: fmt.Sprintf(format, args...)}
}

type davKind int

const (
	davKindRoot davKind = iota
	davKindPrincipal
	davKindCalendars
	davKindInbox
	davKindOutbox
	davKindCalendar
	davKindEvent
	davKindContacts
	davKindBook
	davKindCard
)

// davRes is a resource. Events and cards have the name in the request even
// if they do not exist; obj is nil then.
type davRes struct {
	kind davKind
	href string
	name string
	cal  *store.Calendar
	obj  *store.DAVObject
	// rev is the latest revision of a calendar or address book.
	rev int64
	// data is the content of an event or card, loaded by davReq.load.
	data []byte
}

// davReq is an authenticated request.
type davReq struct {
	*API
	w http.ResponseWriter
	r *http.Request
	u *store.User
	// addresses caches the user's addresses.
	addresses []string
}

func (a *API) serveDAV(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("DAV", davFeatures)
	h.Set("Cache-Control", "private, no-cache")
	if r.Method == http.MethodOptions {
		h.Set("Allow", "OPTIONS, GET, HEAD, PUT, DELETE, PROPFIND, PROPPATCH, REPORT, POST")
		w.WriteHeader(http.StatusOK)
		return
	}
	if !a.isHTTPS(r) && !a.opts.AllowInsecureAuth {
		http.Error(w, "Calendar and contacts sync needs HTTPS.", http.StatusForbidden)
		return
	}
	u, err := a.davLogin(r)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrInvalidCredentials):
			h.Set("WWW-Authenticate", `Basic realm="TitoMail", charset="UTF-8"`)
			http.Error(w, "Sign in with your email address and an app password.", http.StatusUnauthorized)
		case errors.Is(err, auth.ErrThrottled):
			h.Set("Retry-After", "300")
			http.Error(w, err.Error(), http.StatusTooManyRequests)
		default:
			if r.Context().Err() == nil {
				a.log.Error("dav: sign-in failed", "err", err)
			}
			http.Error(w, "internal server error", http.StatusInternalServerError)
		}
		return
	}
	d := &davReq{API: a, w: w, r: r, u: u}
	if err := d.serve(); err != nil {
		d.fail(err)
	}
}

func (a *API) davLogin(r *http.Request) (*store.User, error) {
	user, pass, ok := r.BasicAuth()
	if !ok || user == "" || pass == "" {
		return nil, store.ErrInvalidCredentials
	}
	return a.auth.Login(r.Context(), store.SourceDAV, a.clientAddr(r), user, pass)
}

func (d *davReq) fail(err error) {
	var de *davError
	var he *httpError
	var ve *store.ValidationError
	var mbe *http.MaxBytesError
	status, cond, msg := http.StatusInternalServerError, "", "internal server error"
	switch {
	case errors.As(err, &de):
		status, cond, msg = de.status, de.cond, de.msg
	case errors.As(err, &he):
		status, msg = he.status, he.msg
	case errors.As(err, &ve):
		status, msg = http.StatusForbidden, ve.Msg
	case errors.As(err, &mbe):
		status, msg = http.StatusRequestEntityTooLarge, "the request is too large"
	case errors.Is(err, store.ErrNotFound):
		status, msg = http.StatusNotFound, "not found"
	case errors.Is(err, store.ErrPrecondition):
		status, msg = http.StatusPreconditionFailed, err.Error()
	case errors.Is(err, store.ErrUIDConflict):
		status, cond, msg = http.StatusConflict, "<C:no-uid-conflict/>", err.Error()
		if strings.Contains(d.r.URL.Path, "/contacts/") {
			cond = "<A:no-uid-conflict/>"
		}
	case errors.Is(err, store.ErrQuotaExceeded):
		status, cond, msg = http.StatusInsufficientStorage, "<D:quota-not-exceeded/>", err.Error()
	default:
		if d.r.Context().Err() == nil {
			d.log.Error("dav: request failed", "method", d.r.Method, "path", d.r.URL.Path, "err", err)
		}
	}
	if cond == "" {
		http.Error(d.w, msg, status)
		return
	}
	d.w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	d.w.WriteHeader(status)
	_, _ = io.WriteString(d.w, xmlOpen("D:error")+cond+"<D:responsedescription>"+xmlText(msg)+"</D:responsedescription></D:error>\n")
}

// --- Resources ---

func (d *davReq) home() string { return davRoot + strconv.FormatInt(d.u.ID, 10) + "/" }

func calendarHref(home string, id int64) string {
	return home + "calendars/" + strconv.FormatInt(id, 10) + "/"
}

// resolve returns the resource at a path.
func (d *davReq) resolve(ctx context.Context, path string) (*davRes, error) {
	rest, ok := strings.CutPrefix(path, davRoot)
	if !ok {
		return nil, store.ErrNotFound
	}
	if rest == "" {
		return &davRes{kind: davKindRoot, href: davRoot}, nil
	}
	parts := strings.Split(strings.TrimSuffix(rest, "/"), "/")
	if parts[0] != strconv.FormatInt(d.u.ID, 10) {
		return nil, store.ErrNotFound
	}
	home := d.home()
	if len(parts) == 1 {
		return &davRes{kind: davKindPrincipal, href: home}, nil
	}
	switch {
	case parts[1] == "calendars" && len(parts) == 2:
		return &davRes{kind: davKindCalendars, href: home + "calendars/"}, nil
	case parts[1] == "calendars" && len(parts) == 3 && parts[2] == "inbox":
		return &davRes{kind: davKindInbox, href: home + "calendars/inbox/"}, nil
	case parts[1] == "calendars" && len(parts) == 3 && parts[2] == "outbox":
		return &davRes{kind: davKindOutbox, href: home + "calendars/outbox/"}, nil
	case parts[1] == "calendars" && len(parts) <= 4:
		id, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil {
			return nil, store.ErrNotFound
		}
		cal, err := d.st.GetCalendar(ctx, d.u.ID, id)
		if err != nil {
			return nil, err
		}
		if !davCalendar(cal) {
			return nil, store.ErrNotFound
		}
		res := &davRes{kind: davKindCalendar, href: calendarHref(home, id), cal: cal}
		if len(parts) == 3 {
			res.rev, err = d.st.DAVCalendarRev(ctx, id)
			return res, err
		}
		return d.item(ctx, res, parts[3])
	case parts[1] == "contacts" && len(parts) == 2:
		return &davRes{kind: davKindContacts, href: home + "contacts/"}, nil
	case parts[1] == "contacts" && parts[2] == "book" && len(parts) <= 4:
		res := &davRes{kind: davKindBook, href: home + "contacts/book/"}
		if len(parts) == 3 {
			var err error
			res.rev, err = d.st.DAVCardsRev(ctx, d.u.ID)
			return res, err
		}
		return d.item(ctx, res, parts[3])
	}
	return nil, store.ErrNotFound
}

// davCalendar reports whether apps can sync the calendar: holiday
// calendars hold no events, and of calendars shared as free/busy only the
// details are secret.
func davCalendar(cal *store.Calendar) bool { return cal.HolidayRegion == "" && cal.CanSeeDetails() }

// item returns the event or card with the name in a collection.
func (d *davReq) item(ctx context.Context, coll *davRes, name string) (*davRes, error) {
	var obj *store.DAVObject
	var err error
	if coll.kind == davKindCalendar {
		obj, err = d.st.DAVEventMetadataByName(ctx, coll.cal.ID, name)
	} else {
		obj, err = d.st.DAVCardMetadataByName(ctx, d.u.ID, name)
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return coll.child(name, obj), nil
}

func (coll *davRes) child(name string, obj *store.DAVObject) *davRes {
	res := &davRes{kind: davKindEvent, href: coll.href + url.PathEscape(name), name: name, cal: coll.cal, obj: obj}
	if coll.kind == davKindBook {
		res.kind = davKindCard
	}
	return res
}

// objects returns the items of a collection changed after revision since.
func (d *davReq) objects(ctx context.Context, coll *davRes, since int64, limit int) ([]*davRes, error) {
	var list []*store.DAVObject
	var err error
	if coll.kind == davKindCalendar {
		list, err = d.st.DAVEventMetadata(ctx, coll.cal.ID, since, limit)
	} else {
		list, err = d.st.DAVCardMetadata(ctx, d.u.ID, since, limit)
	}
	if err != nil {
		return nil, err
	}
	out := make([]*davRes, len(list))
	for i, o := range list {
		out[i] = coll.child(o.Name, o)
	}
	return out, nil
}

// children returns the resources in a collection.
func (d *davReq) children(ctx context.Context, res *davRes) ([]*davRes, error) {
	var paths []string
	switch res.kind {
	case davKindRoot:
		paths = []string{d.home()}
	case davKindPrincipal:
		paths = []string{d.home() + "calendars/", d.home() + "contacts/"}
	case davKindContacts:
		paths = []string{d.home() + "contacts/book/"}
	case davKindCalendars:
		if _, err := d.st.DefaultCalendarID(ctx, d.u.ID); err != nil {
			return nil, err
		}
		cals, err := d.st.ListCalendars(ctx, d.u.ID)
		if err != nil {
			return nil, err
		}
		for _, cal := range cals {
			if davCalendar(cal) {
				paths = append(paths, calendarHref(d.home(), cal.ID))
			}
		}
		paths = append(paths, res.href+"inbox/", res.href+"outbox/")
	case davKindCalendar, davKindBook:
		return d.objects(ctx, res, 0, 0)
	}
	var out []*davRes
	for _, p := range paths {
		c, err := d.resolve(ctx, p)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// load reads the content of the events or cards.
func (d *davReq) load(ctx context.Context, list []*davRes) error {
	if len(list) == 0 {
		return nil
	}
	if list[0].kind == davKindCard {
		return d.loadCards(ctx, list)
	}
	for _, r := range list {
		if !r.obj.MetadataOnly {
			if err := d.loadEvents(ctx, []*davRes{r}); err != nil {
				return err
			}
			continue
		}
		obj, err := d.eventWithData(ctx, r)
		if err != nil {
			return err
		}
		metadata := r.obj
		r.obj = obj
		err = d.loadEvents(ctx, []*davRes{r})
		r.obj = metadata
		if err != nil {
			return err
		}
	}
	return nil
}

func (d *davReq) eventWithData(ctx context.Context, r *davRes) (*store.DAVObject, error) {
	obj, err := d.st.DAVEvent(ctx, r.cal.ID, r.name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, store.ErrPrecondition
	}
	if err != nil {
		return nil, err
	}
	if obj.Rev != r.obj.Rev {
		return nil, store.ErrPrecondition
	}
	return obj, nil
}

func etag(o *store.DAVObject) string { return `"` + strconv.FormatInt(o.Rev, 10) + `"` }

// --- Methods ---

func (d *davReq) serve() error {
	ctx := d.r.Context()
	if d.r.Method == "MKCALENDAR" || d.r.Method == "MKCOL" {
		return davFail(http.StatusForbidden, "", "calendars are created in the web interface")
	}
	res, err := d.resolve(ctx, d.r.URL.Path)
	if err != nil {
		return err
	}
	item := res.kind == davKindEvent || res.kind == davKindCard
	if item && res.obj == nil && d.r.Method != http.MethodPut {
		return store.ErrNotFound
	}
	switch d.r.Method {
	case http.MethodGet, http.MethodHead:
		if item {
			return d.get(ctx, res)
		}
		d.w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(d.w, "This address is for calendar and contacts apps.\n")
		return nil
	case http.MethodPut, http.MethodDelete:
		if !item {
			return davFail(http.StatusForbidden, "", "calendars are created and deleted in the web interface")
		}
		if err := d.checkMatch(res); err != nil {
			return err
		}
		switch {
		case d.r.Method == http.MethodPut && res.kind == davKindEvent:
			if res.obj != nil && res.obj.MetadataOnly {
				if res.obj, err = d.eventWithData(ctx, res); err != nil {
					return err
				}
			}
			return d.putEvent(ctx, res)
		case d.r.Method == http.MethodPut:
			return d.putCard(ctx, res)
		case res.kind == davKindEvent:
			return d.deleteEvent(ctx, res)
		}
		if err := d.st.DeleteDAVCard(ctx, d.u.ID, res.name, res.obj.Rev); err != nil {
			return err
		}
		d.w.WriteHeader(http.StatusNoContent)
		return nil
	case "PROPFIND":
		return d.propfind(ctx, res)
	case "PROPPATCH":
		return d.proppatch(ctx, res)
	case "REPORT":
		return d.report(ctx, res)
	case http.MethodPost:
		if res.kind == davKindOutbox {
			return d.freeBusy()
		}
	}
	return davFail(http.StatusMethodNotAllowed, "", "method not allowed")
}

// checkMatch checks the If-Match and If-None-Match headers of a change.
func (d *davReq) checkMatch(res *davRes) error {
	h := d.r.Header
	for _, name := range []string{"If-Match", "If-Schedule-Tag-Match"} {
		if v := h.Get(name); v != "" && (res.obj == nil || !matchETag(v, etag(res.obj))) {
			return store.ErrPrecondition
		}
	}
	if v := h.Get("If-None-Match"); v != "" && res.obj != nil && matchETag(v, etag(res.obj)) {
		return store.ErrPrecondition
	}
	return nil
}

func matchETag(header, tag string) bool {
	for _, v := range strings.Split(header, ",") {
		if v = strings.TrimPrefix(strings.TrimSpace(v), "W/"); v == "*" || v == tag {
			return true
		}
	}
	return false
}

func (d *davReq) get(ctx context.Context, res *davRes) error {
	if err := d.load(ctx, []*davRes{res}); err != nil {
		return err
	}
	if res.data == nil {
		return store.ErrNotFound
	}
	h := d.w.Header()
	h.Set("ETag", etag(res.obj))
	h.Set("Content-Type", contentTypeOf(res))
	if v := d.r.Header.Get("If-None-Match"); v != "" && matchETag(v, etag(res.obj)) {
		d.w.WriteHeader(http.StatusNotModified)
		return nil
	}
	h.Set("Content-Length", strconv.Itoa(len(res.data)))
	_, _ = d.w.Write(res.data)
	return nil
}

func contentTypeOf(res *davRes) string {
	if res.kind == davKindCard {
		return "text/vcard; charset=utf-8"
	}
	return "text/calendar; charset=utf-8; component=vevent"
}

// saved answers a PUT. The ETag is left out: what is stored can differ from
// what the app sent, so it has to read the item again (RFC 4791, 5.3.4).
func (d *davReq) saved(res *davRes) error {
	if res.obj == nil {
		d.w.WriteHeader(http.StatusCreated)
	} else {
		d.w.WriteHeader(http.StatusNoContent)
	}
	return nil
}

// --- XML ---

// xmlNode is an element of a request.
type xmlNode struct {
	name     xml.Name
	attrs    []xml.Attr
	text     strings.Builder
	children []*xmlNode
}

func (n *xmlNode) child(space, local string) *xmlNode {
	if n == nil {
		return nil
	}
	for _, c := range n.children {
		if c.name.Space == space && c.name.Local == local {
			return c
		}
	}
	return nil
}

func (n *xmlNode) attr(name string) string {
	for _, a := range n.attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// readXML parses the request body; it returns nil if there is none.
func (d *davReq) readXML() (*xmlNode, error) {
	dec := xml.NewDecoder(http.MaxBytesReader(d.w, d.r.Body, maxDAVXML))
	var stack []*xmlNode
	var root *xmlNode
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return root, nil
		}
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				return nil, err
			}
			return nil, davFail(http.StatusBadRequest, "", "invalid XML")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &xmlNode{name: t.Name, attrs: slices.Clone(t.Attr)}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.children = append(p.children, n)
			} else {
				root = n
			}
			if len(stack) >= 32 {
				return nil, davFail(http.StatusBadRequest, "", "the XML is nested too deeply")
			}
			stack = append(stack, n)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text.Write(t)
			}
		}
	}
}

func xmlText(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// xmlOpen starts a document with the root element, declaring all prefixes.
func xmlOpen(root string) string {
	return xml.Header + "<" + root + ` xmlns:D="` + nsDAV + `" xmlns:C="` + nsCal + `" xmlns:A="` + nsCard +
		`" xmlns:S="` + nsCS + `" xmlns:I="` + nsApple + `">`
}

// xmlElement returns the element with the content.
func xmlElement(name xml.Name, inner string) string {
	tag, decl := name.Local, ""
	if p, ok := davPrefixes[name.Space]; ok {
		tag = p + ":" + tag
	} else {
		decl = ` xmlns="` + xmlText(name.Space) + `"`
	}
	if inner == "" {
		return "<" + tag + decl + "/>"
	}
	return "<" + tag + decl + ">" + inner + "</" + tag + ">"
}

func davHref(href string) string { return "<D:href>" + xmlText(href) + "</D:href>" }

func davStatus(code int) string {
	return "<D:status>HTTP/1.1 " + strconv.Itoa(code) + " " + http.StatusText(code) + "</D:status>"
}

// multistatus writes a 207 response with the responses and what follows.
func (d *davReq) multistatus(responses []string, tail string) error {
	h := d.w.Header()
	h.Set("Content-Type", "application/xml; charset=utf-8")
	d.w.WriteHeader(http.StatusMultiStatus)
	var b strings.Builder
	b.WriteString(xmlOpen("D:multistatus"))
	for _, r := range responses {
		b.WriteString(r)
	}
	b.WriteString(tail + "</D:multistatus>\n")
	_, _ = io.WriteString(d.w, b.String())
	return nil
}

// itemMultistatus writes item bodies one at a time rather than retaining the
// entire collection in memory. An error after headers aborts the response,
// so clients cannot mistake a partial sync for a complete one.
func (d *davReq) itemMultistatus(ctx context.Context, list []*davRes, props []xml.Name, extra []string, tail string) error {
	started := false
	for _, r := range list {
		if (r.kind == davKindCard && slices.Contains(props, xml.Name{Space: nsCard, Local: "address-data"})) ||
			(r.kind == davKindEvent && slices.Contains(props, xml.Name{Space: nsCal, Local: "calendar-data"})) {
			if err := d.load(ctx, []*davRes{r}); err != nil {
				if started {
					panic(http.ErrAbortHandler)
				}
				return err
			}
		}
		response, err := d.respond(ctx, r, props, false)
		r.data = nil
		if err != nil {
			if started {
				panic(http.ErrAbortHandler)
			}
			return err
		}
		if !started {
			d.w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			d.w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(d.w, xmlOpen("D:multistatus"))
			started = true
		}
		_, _ = io.WriteString(d.w, response)
	}
	if !started {
		d.w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		d.w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(d.w, xmlOpen("D:multistatus"))
	}
	for _, response := range extra {
		_, _ = io.WriteString(d.w, response)
	}
	_, _ = io.WriteString(d.w, tail+"</D:multistatus>\n")
	return nil
}

// --- Properties ---

func isDataProp(n xml.Name) bool {
	return (n.Space == nsCal && n.Local == "calendar-data") || (n.Space == nsCard && n.Local == "address-data")
}

// respond returns the response element with the properties of a resource.
func (d *davReq) respond(ctx context.Context, res *davRes, props []xml.Name, namesOnly bool) (string, error) {
	var found, missing strings.Builder
	for _, p := range props {
		v, ok, err := d.prop(ctx, res, p)
		switch {
		case err != nil:
			return "", err
		case ok && namesOnly:
			found.WriteString(xmlElement(p, ""))
		case ok:
			found.WriteString(xmlElement(p, v))
		case !namesOnly:
			missing.WriteString(xmlElement(p, ""))
		}
	}
	out := "<D:response>" + davHref(res.href)
	if found.Len() > 0 || missing.Len() == 0 {
		out += "<D:propstat><D:prop>" + found.String() + "</D:prop>" + davStatus(http.StatusOK) + "</D:propstat>"
	}
	if missing.Len() > 0 {
		out += "<D:propstat><D:prop>" + missing.String() + "</D:prop>" + davStatus(http.StatusNotFound) + "</D:propstat>"
	}
	return out + "</D:response>", nil
}

func names(space string, locals ...string) []xml.Name {
	out := make([]xml.Name, len(locals))
	for i, l := range locals {
		out[i] = xml.Name{Space: space, Local: l}
	}
	return out
}

// allProps are the properties an allprop request returns.
var allProps = slices.Concat(names(nsDAV, "resourcetype", "displayname", "getetag", "getcontenttype", "current-user-principal"),
	names(nsCS, "getctag"))

// namedProps are the properties a propname request lists.
var namedProps = slices.Concat(allProps, names(nsDAV, "owner", "principal-URL", "supported-report-set", "sync-token",
	"current-user-privilege-set", "principal-collection-set"),
	names(nsCal, "calendar-home-set", "calendar-user-address-set", "schedule-inbox-URL", "schedule-outbox-URL",
		"calendar-description", "supported-calendar-component-set", "supported-calendar-data", "max-resource-size",
		"schedule-calendar-transp", "schedule-default-calendar-URL", "schedule-tag"),
	names(nsCard, "addressbook-home-set", "supported-address-data", "max-resource-size"), names(nsApple, "calendar-color"))

// prop returns the inner XML of a property and whether the resource has it.
func (d *davReq) prop(ctx context.Context, res *davRes, n xml.Name) (string, bool, error) {
	yes := func(v string) (string, bool, error) { return v, true, nil }
	coll := res.kind == davKindCalendar || res.kind == davKindBook
	item := res.kind == davKindEvent || res.kind == davKindCard
	if n.Space == nsDAV {
		switch n.Local {
		case "current-user-principal", "principal-URL":
			if n.Local == "principal-URL" && res.kind != davKindPrincipal {
				break
			}
			return yes(davHref(d.home()))
		case "owner":
			if res.kind != davKindRoot {
				return yes(davHref(d.home()))
			}
		case "principal-collection-set":
			return yes(davHref(davRoot))
		case "resourcetype":
			return yes(davResourceType(res.kind))
		case "displayname":
			switch res.kind {
			case davKindPrincipal:
				if d.u.DisplayName != "" {
					return yes(xmlText(d.u.DisplayName))
				}
				return yes(xmlText(d.u.Email))
			case davKindCalendar:
				name := res.cal.Name
				if res.cal.IsDefault && res.cal.Role != store.RoleOwner {
					name = res.cal.OwnerName
					if name == "" {
						name = res.cal.OwnerEmail
					}
				}
				return yes(xmlText(name))
			case davKindBook:
				return yes("Contacts")
			}
		case "getetag":
			if item {
				return yes(xmlText(etag(res.obj)))
			}
		case "getcontenttype":
			if item {
				return yes(xmlText(contentTypeOf(res)))
			}
		case "sync-token":
			if coll {
				return yes(davSyncToken + strconv.FormatInt(res.rev, 10))
			}
		case "supported-report-set":
			var b strings.Builder
			for _, r := range davReports(res.kind) {
				b.WriteString("<D:supported-report><D:report>" + r + "</D:report></D:supported-report>")
			}
			return yes(b.String())
		case "current-user-privilege-set":
			return yes(davPrivileges(res))
		}
		return "", false, nil
	}
	switch n.Space + " " + n.Local {
	case nsCS + " getctag":
		if coll {
			return yes(strconv.FormatInt(res.rev, 10))
		}
	case nsCal + " calendar-home-set":
		if res.kind == davKindPrincipal {
			return yes(davHref(d.home() + "calendars/"))
		}
	case nsCard + " addressbook-home-set":
		if res.kind == davKindPrincipal {
			return yes(davHref(d.home() + "contacts/"))
		}
	case nsCal + " calendar-user-address-set":
		if res.kind == davKindPrincipal {
			if d.addresses == nil {
				var err error
				if d.addresses, err = d.st.SenderAddresses(ctx, d.u); err != nil {
					return "", false, err
				}
			}
			var b strings.Builder
			for _, addr := range d.addresses {
				b.WriteString(davHref("mailto:" + addr))
			}
			return yes(b.String())
		}
	case nsCal + " calendar-user-type":
		if res.kind == davKindPrincipal {
			return yes("INDIVIDUAL")
		}
	case nsCal + " schedule-inbox-URL":
		if res.kind == davKindPrincipal {
			return yes(davHref(d.home() + "calendars/inbox/"))
		}
	case nsCal + " schedule-outbox-URL":
		if res.kind == davKindPrincipal {
			return yes(davHref(d.home() + "calendars/outbox/"))
		}
	case nsCal + " schedule-default-calendar-URL":
		if res.kind == davKindInbox {
			id, err := d.st.DefaultCalendarID(ctx, d.u.ID)
			if err != nil {
				return "", false, err
			}
			return yes(davHref(calendarHref(d.home(), id)))
		}
	case nsCal + " calendar-description":
		if res.kind == davKindCalendar {
			return yes(xmlText(res.cal.Description))
		}
	case nsApple + " calendar-color":
		if res.kind == davKindCalendar {
			return yes(xmlText(res.cal.Color))
		}
	case nsCal + " supported-calendar-component-set":
		if res.kind == davKindCalendar {
			return yes(`<C:comp name="VEVENT"/>`)
		}
	case nsCal + " supported-calendar-data":
		if res.kind == davKindCalendar {
			return yes(`<C:calendar-data content-type="text/calendar" version="2.0"/>`)
		}
	case nsCal + " max-resource-size":
		if res.kind == davKindCalendar {
			return yes(strconv.Itoa(maxDAVEvent))
		}
	case nsCal + " schedule-calendar-transp":
		if res.kind == davKindCalendar {
			if res.cal.Role == store.RoleOwner {
				return yes("<C:opaque/>")
			}
			return yes("<C:transparent/>")
		}
	case nsCal + " schedule-tag":
		if res.kind == davKindEvent {
			return yes(xmlText(etag(res.obj)))
		}
	case nsCard + " supported-address-data":
		if res.kind == davKindBook {
			return yes(`<A:address-data-type content-type="text/vcard" version="3.0"/><A:address-data-type content-type="text/vcard" version="4.0"/>`)
		}
	case nsCard + " max-resource-size":
		if res.kind == davKindBook {
			return yes(strconv.Itoa(maxDAVCard))
		}
	case nsCal + " calendar-data", nsCard + " address-data":
		if item && res.data != nil && (n.Space == nsCard) == (res.kind == davKindCard) {
			return yes(xmlText(string(res.data)))
		}
	}
	return "", false, nil
}

func davResourceType(k davKind) string {
	switch k {
	case davKindEvent, davKindCard:
		return ""
	case davKindPrincipal:
		return "<D:collection/><D:principal/>"
	case davKindCalendar:
		return "<D:collection/><C:calendar/>"
	case davKindInbox:
		return "<D:collection/><C:schedule-inbox/>"
	case davKindOutbox:
		return "<D:collection/><C:schedule-outbox/>"
	case davKindBook:
		return "<D:collection/><A:addressbook/>"
	}
	return "<D:collection/>"
}

func davReports(k davKind) []string {
	switch k {
	case davKindCalendar:
		return []string{"<C:calendar-multiget/>", "<C:calendar-query/>", "<D:sync-collection/>"}
	case davKindBook:
		return []string{"<A:addressbook-multiget/>", "<A:addressbook-query/>", "<D:sync-collection/>"}
	}
	return nil
}

func davPrivileges(res *davRes) string {
	list := []string{"D:read", "D:read-current-user-privilege-set"}
	write := []string{"D:write", "D:write-content", "D:bind", "D:unbind"}
	switch res.kind {
	case davKindCalendar, davKindEvent:
		if res.cal.CanEdit() {
			list = append(list, write...)
		}
		if res.cal.Role == store.RoleOwner {
			list = append(list, "D:write-properties")
		}
	case davKindBook, davKindCard:
		list = append(list, write...)
	case davKindInbox:
		list = append(list, "C:schedule-deliver")
	case davKindOutbox:
		list = append(list, "C:schedule-send")
	}
	var b strings.Builder
	for _, p := range list {
		b.WriteString("<D:privilege><" + p + "/></D:privilege>")
	}
	return b.String()
}

// wanted returns the properties a request asks for.
func wanted(req *xmlNode) (props []xml.Name, namesOnly bool) {
	if p := req.child(nsDAV, "prop"); p != nil {
		for _, c := range p.children {
			if !slices.Contains(props, c.name) {
				props = append(props, c.name)
			}
		}
		return props, false
	}
	if req.child(nsDAV, "propname") != nil {
		return namedProps, true
	}
	return allProps, false
}

func (d *davReq) propfind(ctx context.Context, res *davRes) error {
	req, err := d.readXML()
	if err != nil {
		return err
	}
	if req != nil && req.name != (xml.Name{Space: nsDAV, Local: "propfind"}) {
		return davFail(http.StatusBadRequest, "", "not a propfind request")
	}
	list := []*davRes{res}
	switch d.r.Header.Get("Depth") {
	case "0":
	case "1":
		children, err := d.children(ctx, res)
		if err != nil {
			return err
		}
		list = append(list, children...)
	default:
		return davFail(http.StatusForbidden, "<D:propfind-finite-depth/>", "only depths 0 and 1 are supported")
	}
	props, namesOnly := wanted(req)
	if !namesOnly && req.child(nsDAV, "prop") == nil {
		// allprop leaves out what resources do not have.
		return d.allprop(ctx, list)
	}
	if (res.kind == davKindBook || res.kind == davKindCalendar || res.kind == davKindCard || res.kind == davKindEvent) &&
		!namesOnly && slices.ContainsFunc(props, isDataProp) {
		return d.itemMultistatus(ctx, list, props, nil, "")
	}
	out := make([]string, len(list))
	for i, r := range list {
		if out[i], err = d.respond(ctx, r, props, namesOnly); err != nil {
			return err
		}
	}
	return d.multistatus(out, "")
}

func (d *davReq) allprop(ctx context.Context, list []*davRes) error {
	out := make([]string, len(list))
	for i, r := range list {
		var has []xml.Name
		for _, p := range allProps {
			_, ok, err := d.prop(ctx, r, p)
			if err != nil {
				return err
			}
			if ok {
				has = append(has, p)
			}
		}
		var err error
		if out[i], err = d.respond(ctx, r, has, false); err != nil {
			return err
		}
	}
	return d.multistatus(out, "")
}

// proppatch changes the name, description and color of a calendar; users
// it is shared with can pick their color. All changes are made or none.
func (d *davReq) proppatch(ctx context.Context, res *davRes) error {
	req, err := d.readXML()
	if err != nil {
		return err
	}
	if req == nil || req.name != (xml.Name{Space: nsDAV, Local: "propertyupdate"}) {
		return davFail(http.StatusBadRequest, "", "not a propertyupdate request")
	}
	var in store.CalendarInput
	if res.cal != nil {
		in = store.CalendarInput{Name: res.cal.Name, Color: res.cal.Color, Description: res.cal.Description}
	}
	owner := res.kind == davKindCalendar && res.cal.Role == store.RoleOwner
	var good, bad []xml.Name
	for _, op := range req.children {
		if op.name.Space != nsDAV || (op.name.Local != "set" && op.name.Local != "remove") {
			continue
		}
		prop := op.child(nsDAV, "prop")
		if prop == nil {
			continue
		}
		for _, p := range prop.children {
			v := strings.TrimSpace(p.text.String())
			set := op.name.Local == "set"
			switch {
			case set && owner && p.name == (xml.Name{Space: nsDAV, Local: "displayname"}):
				in.Name = v
			case owner && p.name == (xml.Name{Space: nsCal, Local: "calendar-description"}):
				in.Description = v
			case set && res.kind == davKindCalendar && p.name == (xml.Name{Space: nsApple, Local: "calendar-color"}):
				if len(v) == 9 {
					v = v[:7] // Apple adds an alpha channel.
				}
				in.Color = v
			default:
				bad = append(bad, p.name)
				continue
			}
			good = append(good, p.name)
		}
	}
	status := http.StatusOK
	if len(bad) > 0 {
		status = http.StatusFailedDependency
	} else if len(good) > 0 {
		var ve *store.ValidationError
		if err := d.st.UpdateCalendar(ctx, d.u.ID, res.cal.ID, in); errors.As(err, &ve) {
			good, bad = nil, good
		} else if err != nil {
			return err
		}
	}
	out := "<D:response>" + davHref(res.href)
	for _, g := range []struct {
		names  []xml.Name
		status int
	}{{good, status}, {bad, http.StatusForbidden}} {
		if len(g.names) == 0 {
			continue
		}
		out += "<D:propstat><D:prop>"
		for _, n := range g.names {
			out += xmlElement(n, "")
		}
		out += "</D:prop>" + davStatus(g.status) + "</D:propstat>"
	}
	return d.multistatus([]string{out + "</D:response>"}, "")
}

// --- Reports ---

func (d *davReq) report(ctx context.Context, res *davRes) error {
	req, err := d.readXML()
	if err != nil {
		return err
	}
	if req == nil {
		return davFail(http.StatusBadRequest, "", "the request has no report")
	}
	space, name := nsCal, "calendar"
	if res.kind == davKindBook {
		space, name = nsCard, "addressbook"
	}
	if res.kind == davKindCalendar || res.kind == davKindBook {
		switch {
		case req.name.Space == nsDAV && req.name.Local == "sync-collection":
			return d.syncCollection(ctx, res, req)
		case req.name.Space == space && req.name.Local == name+"-multiget":
			return d.multiget(ctx, res, req)
		case req.name.Space == space && req.name.Local == name+"-query":
			return d.query(ctx, res, req)
		}
	}
	return davFail(http.StatusForbidden, "<D:supported-report/>", "this report is not supported here")
}

func davGone(href string) string {
	return "<D:response>" + davHref(href) + davStatus(http.StatusNotFound) + "</D:response>"
}

func (d *davReq) multiget(ctx context.Context, coll *davRes, req *xmlNode) error {
	var hrefs []string
	for _, c := range req.children {
		if c.name == (xml.Name{Space: nsDAV, Local: "href"}) {
			hrefs = append(hrefs, strings.TrimSpace(c.text.String()))
		}
	}
	if len(hrefs) > maxDAVHrefs {
		return davFail(http.StatusForbidden, "", "ask for at most %d items at once", maxDAVHrefs)
	}
	var list []*davRes
	var missing []string
	for _, h := range hrefs {
		name, ok := "", false
		if u, err := url.Parse(h); err == nil {
			name, ok = strings.CutPrefix(u.Path, coll.href)
		}
		if !ok || name == "" {
			missing = append(missing, davGone(h))
			continue
		}
		r, err := d.item(ctx, coll, name)
		if err != nil {
			return err
		}
		if r.obj == nil {
			missing = append(missing, davGone(h))
			continue
		}
		list = append(list, r)
	}
	props, _ := wanted(req)
	return d.itemMultistatus(ctx, list, props, missing, "")
}

// syncCollection reports what changed since a sync token (RFC 6578).
func (d *davReq) syncCollection(ctx context.Context, coll *davRes, req *xmlNode) error {
	since := int64(0)
	if t := req.child(nsDAV, "sync-token"); t != nil && strings.TrimSpace(t.text.String()) != "" {
		v, ok := strings.CutPrefix(strings.TrimSpace(t.text.String()), davSyncToken)
		n, err := strconv.ParseInt(v, 10, 64)
		if !ok || err != nil || n < 1 || n > coll.rev {
			return davFail(http.StatusForbidden, "<D:valid-sync-token/>", "unknown sync token")
		}
		since = n
	}
	n, parseErr := strconv.Atoi(strings.TrimSpace(req.child(nsDAV, "limit").child(nsDAV, "nresults").content()))
	limit := 0
	if parseErr == nil && n > 0 && n < int(^uint(0)>>1) {
		limit = n + 1
	}
	list, err := d.objects(ctx, coll, since, limit)
	if err != nil {
		return err
	}
	// Changes made since coll.rev was read are reported again next time.
	token, truncated := coll.rev, false
	if parseErr == nil && n > 0 && len(list) > n {
		list, truncated = list[:n], true
		token = list[n-1].obj.Rev
	}
	var live []*davRes
	var gone []string
	for _, r := range list {
		if r.obj.Deleted {
			gone = append(gone, davGone(r.href))
		} else {
			live = append(live, r)
		}
	}
	props, _ := wanted(req)
	if truncated {
		gone = append(gone, "<D:response>"+davHref(coll.href)+davStatus(http.StatusInsufficientStorage)+
			"<D:error><D:number-of-matches-within-limits/></D:error></D:response>")
	}
	tail := "<D:sync-token>" + davSyncToken + strconv.FormatInt(token, 10) + "</D:sync-token>"
	return d.itemMultistatus(ctx, live, props, gone, tail)
}

func (n *xmlNode) content() string {
	if n == nil {
		return ""
	}
	return n.text.String()
}

// query answers calendar-query and addressbook-query reports.
func (d *davReq) query(ctx context.Context, coll *davRes, req *xmlNode) error {
	n, parseErr := strconv.Atoi(strings.TrimSpace(req.child(nsCard, "limit").child(nsCard, "nresults").content()))
	if parseErr != nil {
		n = 0
	}
	limit := 0
	filter := req.child(nsCard, "filter")
	if coll.kind == davKindBook && (filter == nil || len(filter.children) == 0) && parseErr == nil && n > 0 && n < int(^uint(0)>>1) {
		limit = n + 1
	}
	list, err := d.objects(ctx, coll, 0, limit)
	if err != nil {
		return err
	}
	if coll.kind == davKindCalendar {
		list, err = d.filterEvents(ctx, coll, list, req.child(nsCal, "filter"))
	} else {
		matchLimit := 0
		if parseErr == nil && n > 0 && n < int(^uint(0)>>1) {
			matchLimit = n + 1
		}
		list, err = d.filterCards(ctx, list, filter, matchLimit)
	}
	if err != nil {
		return err
	}
	var extra []string
	if parseErr == nil && n > 0 && len(list) > n {
		list = list[:n]
		extra = append(extra, "<D:response>"+davHref(coll.href)+davStatus(http.StatusInsufficientStorage)+
			"<D:error><D:number-of-matches-within-limits/></D:error></D:response>")
	}
	props, _ := wanted(req)
	return d.itemMultistatus(ctx, list, props, extra, "")
}

// textMatch applies a text-match element to the values of a property.
func textMatch(m *xmlNode, values []string) bool {
	want := strings.ToLower(m.text.String())
	found := slices.ContainsFunc(values, func(v string) bool {
		v = strings.ToLower(v)
		switch m.attr("match-type") {
		case "equals":
			return v == want
		case "starts-with":
			return strings.HasPrefix(v, want)
		case "ends-with":
			return strings.HasSuffix(v, want)
		}
		return strings.Contains(v, want)
	})
	return found != (m.attr("negate-condition") == "yes")
}

// propFilter applies a prop-filter to the values of its property.
func propFilter(f *xmlNode, space string, values []string) (bool, error) {
	if f.child(space, "is-not-defined") != nil {
		return len(values) == 0, nil
	}
	if f.child(space, "param-filter") != nil || f.child(space, "time-range") != nil {
		return false, davFail(http.StatusForbidden, xmlElement(xml.Name{Space: space, Local: "supported-filter"}, ""), "this filter is not supported")
	}
	if len(values) == 0 {
		return false, nil
	}
	any, all, n := false, true, 0
	for _, m := range f.children {
		if m.name == (xml.Name{Space: space, Local: "text-match"}) {
			ok := textMatch(m, values)
			any, all, n = any || ok, all && ok, n+1
		}
	}
	return n == 0 || all || (any && f.attr("test") != "allof" && space == nsCard), nil
}
