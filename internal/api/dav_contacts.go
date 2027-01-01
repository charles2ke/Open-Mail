package api

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/ical"
	"github.com/charles2ke/TitoMail/internal/store"
)

// maxDAVCard is the size of the largest card, which can have a photo.
const maxDAVCard = 2 << 20

// contactOf returns the details of a card that contacts have, within the
// limits of contacts, and its valid addresses.
func contactOf(card *ical.VCard) (store.Contact, []string) {
	p := card.Person()
	c := store.Contact{Name: cut(p.Name, 200), Phone: cut(p.Phone, 50), Notes: cut(p.Notes, 5000)}
	var addrs []string
	for _, a := range p.Emails {
		if a = email.NormalizeAddress(a); email.ValidAddress(a) && !slices.Contains(addrs, a) {
			addrs = append(addrs, a)
		}
	}
	return c, addrs
}

// cut shortens a string to at most n bytes.
func cut(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.TrimSpace(s[:n])
}

// cardData returns the vCard of an object: what the app stored, with the
// changes made to the contact since.
func cardData(o *store.DAVObject, c *store.Contact) []byte {
	card := ical.NewVCard(o.UID)
	if o.Data != nil {
		if stored, err := ical.ParseVCard(o.Data); err == nil {
			card = stored
		}
	}
	if c == nil {
		return card.Encode()
	}
	was, _ := contactOf(card)
	if name := strings.TrimSpace(c.Name); name != was.Name {
		card.SetName(name)
	}
	emails := card.Person().Emails
	if len(emails) == 0 || !strings.EqualFold(emails[0], strings.TrimSpace(c.Email)) {
		card.SetEmail(c.Email)
	}
	if v := strings.TrimSpace(c.Phone); v != was.Phone {
		card.SetPhone(v)
	}
	if v := strings.TrimSpace(c.Notes); v != was.Notes {
		card.SetNotes(v)
	}
	if card.Person().Name == "" || len(card.Values("FN")) == 0 {
		// Cards must have a name.
		if name := card.Person().Name; name != "" {
			card.SetName(name)
		} else {
			card.SetName(c.Email)
		}
	}
	return card.Encode()
}

func (d *davReq) loadCards(ctx context.Context, list []*davRes) error {
	var ids []int64
	for _, r := range list {
		if r.obj.ContactID != 0 {
			ids = append(ids, r.obj.ContactID)
		}
	}
	contacts, err := d.st.ContactsByID(ctx, d.u.ID, ids)
	if err != nil {
		return err
	}
	for _, r := range list {
		obj := r.obj
		if obj.MetadataOnly {
			obj, err = d.st.DAVCard(ctx, d.u.ID, r.name)
			if err != nil {
				return err
			}
			if obj.Rev != r.obj.Rev {
				return store.ErrPrecondition
			}
		}
		r.data = cardData(obj, contacts[obj.ContactID])
	}
	return nil
}

func (d *davReq) putCard(ctx context.Context, res *davRes) error {
	if err := checkDAVName(res.name); err != nil {
		return err
	}
	data, err := io.ReadAll(http.MaxBytesReader(d.w, d.r.Body, maxDAVCard))
	if err != nil {
		return err
	}
	card, err := ical.ParseVCard(data)
	if err != nil {
		return davFail(http.StatusForbidden, "<A:valid-address-data/>", "%v", err)
	}
	uid := card.UID()
	if uid == "" {
		uid = strings.TrimSuffix(res.name, ".vcf")
		if res.obj != nil {
			uid = res.obj.UID
		}
		card.SetUID(uid)
	}
	if len(uid) > 1000 {
		return davFail(http.StatusForbidden, "<A:valid-address-data/>", "the UID is too long")
	}
	var rev int64
	if res.obj != nil {
		rev = res.obj.Rev
	}
	c, addrs := contactOf(card)
	if err := d.st.PutDAVCard(ctx, d.u.ID, res.name, uid, rev, card.Encode(), c, addrs); err != nil {
		return err
	}
	return d.saved(res)
}

// checkDAVName checks the name an app gives a new item.
func checkDAVName(name string) error {
	if len(name) > 255 || !utf8.ValidString(name) || name == "." || name == ".." ||
		strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return davFail(http.StatusForbidden, "", "invalid name")
	}
	return nil
}

func (d *davReq) filterCards(ctx context.Context, list []*davRes, filter *xmlNode, limit int) ([]*davRes, error) {
	if filter == nil || len(filter.children) == 0 {
		return list, nil
	}
	var out []*davRes
	for _, r := range list {
		if err := d.loadCards(ctx, []*davRes{r}); err != nil {
			return nil, err
		}
		card, err := ical.ParseVCard(r.data)
		r.data = nil
		if err != nil {
			continue
		}
		any, all := false, true
		for _, f := range filter.children {
			if f.name.Space != nsCard || f.name.Local != "prop-filter" {
				continue
			}
			ok, err := propFilter(f, nsCard, card.Values(strings.ToUpper(f.attr("name"))))
			if err != nil {
				return nil, err
			}
			any, all = any || ok, all && ok
		}
		if all || (any && filter.attr("test") != "allof") {
			out = append(out, r)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}
