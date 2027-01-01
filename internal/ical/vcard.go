package ical

import (
	"bytes"
	"errors"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ErrNotVCard is returned for data that is not one vCard 3.0 or 4.0.
var ErrNotVCard = errors.New("not a vCard 3.0 or 4.0")

// VCard is a contact card (RFC 2426, RFC 6350). It keeps the lines it does
// not understand, so that changing a card loses nothing.
type VCard struct {
	lines []cardLine
}

type cardLine struct {
	// name is the property name without its group, such as EMAIL.
	name string
	raw  string
	// prop is nil for lines that cannot be parsed.
	prop *Prop
}

// Person holds the details of a card that TitoMail's contacts have.
type Person struct {
	Name, Phone, Notes string
	// Emails are the addresses, preferred ones first.
	Emails []string
}

func newCardLine(raw string) cardLine {
	l := cardLine{raw: raw}
	name, _, _ := strings.Cut(raw, ":")
	name, _, _ = strings.Cut(name, ";")
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:]
	}
	l.name = strings.ToUpper(strings.TrimSpace(name))
	l.prop, _ = parseLine(raw)
	return l
}

// ParseVCard reads a single vCard.
func ParseVCard(data []byte) (*VCard, error) {
	if !utf8.Valid(data) {
		return nil, ErrNotVCard
	}
	lines := unfold(data)
	if len(lines) < 3 {
		return nil, ErrNotVCard
	}
	c := &VCard{}
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			c.lines = append(c.lines, newCardLine(l))
		}
	}
	version := false
	for i, l := range c.lines {
		value := ""
		if l.prop != nil {
			value = strings.ToUpper(strings.TrimSpace(l.prop.Value))
		}
		switch {
		case (l.name == "BEGIN") != (i == 0), (l.name == "END") != (i == len(c.lines)-1):
			return nil, ErrNotVCard
		case (l.name == "BEGIN" || l.name == "END") && value != "VCARD":
			return nil, ErrNotVCard
		case l.name == "VERSION":
			version = value == "3.0" || value == "4.0"
		}
	}
	if !version {
		return nil, ErrNotVCard
	}
	return c, nil
}

// NewVCard returns a vCard 3.0 with a UID.
func NewVCard(uid string) *VCard {
	return &VCard{lines: []cardLine{newCardLine("BEGIN:VCARD"), newCardLine("VERSION:3.0"),
		newCardLine("PRODID:-//TitoMail//Contacts//EN"), newCardLine("UID:" + EscapeText(uid)), newCardLine("END:VCARD")}}
}

// Encode serializes the card.
func (c *VCard) Encode() []byte {
	var b bytes.Buffer
	for _, l := range c.lines {
		writeLine(&b, stripControl(l.raw, false))
	}
	return b.Bytes()
}

// Values returns the decoded values of the properties with the name.
func (c *VCard) Values(name string) []string {
	var out []string
	for _, l := range c.lines {
		if l.name == name && l.prop != nil {
			out = append(out, l.prop.Text())
		}
	}
	return out
}

func (c *VCard) first(name string) string {
	for _, v := range c.Values(name) {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// UID returns the card's UID, "" if it has none.
func (c *VCard) UID() string { return c.first("UID") }

// SetUID sets the card's UID.
func (c *VCard) SetUID(uid string) { c.set(c.index("UID"), "UID", EscapeText(uid)) }

func preferenceRank(p *Prop) int {
	rank := 101
	for _, v := range p.Params["PREF"] {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 1 && n <= 100 && n < rank {
			rank = n
		}
	}
	for _, t := range p.Params["TYPE"] {
		for _, v := range strings.Split(t, ",") {
			if strings.EqualFold(v, "pref") {
				rank = min(rank, 1)
			}
		}
	}
	return rank
}

// index returns the first line of the property that is not empty, a
// most preferred one if there is any, or -1.
func (c *VCard) index(name string) int {
	found := -1
	foundRank := 102
	for i, l := range c.lines {
		if l.name != name || l.prop == nil || strings.TrimSpace(l.prop.Value) == "" {
			continue
		}
		rank := preferenceRank(l.prop)
		if found < 0 || rank < foundRank {
			found, foundRank = i, rank
		}
	}
	return found
}

func cleanPhone(v string, preserveURIParams bool) string {
	v = strings.TrimSpace(v)
	if len(v) > 4 && strings.EqualFold(v[:4], "tel:") {
		v = v[4:]
		if !preserveURIParams {
			v, _, _ = strings.Cut(v, ";")
		}
	}
	return v
}

func cleanEmail(v string) string {
	v = strings.TrimSpace(v)
	if len(v) > 7 && strings.EqualFold(v[:7], "mailto:") {
		v = v[7:]
	}
	return v
}

// Person returns the details of the card.
func (c *VCard) Person() Person {
	p := Person{Name: c.first("FN"), Notes: c.first("NOTE")}
	if p.Name == "" {
		if n := c.index("N"); n >= 0 {
			// Family;Given;Middle;Prefix;Suffix
			parts := splitComponents(c.lines[n].prop.Value)
			var words []string
			for _, i := range []int{3, 1, 2, 0, 4} {
				if i < len(parts) && parts[i] != "" {
					words = append(words, parts[i])
				}
			}
			p.Name = strings.Join(words, " ")
		}
	}
	if p.Name == "" {
		if n := c.index("ORG"); n >= 0 {
			p.Name = splitComponents(c.lines[n].prop.Value)[0]
		}
	}
	if i := c.index("TEL"); i >= 0 {
		tel := c.lines[i].prop
		v4URI := strings.EqualFold(c.first("VERSION"), "4.0") && !strings.EqualFold(tel.Param("VALUE"), "text")
		p.Phone = cleanPhone(tel.Text(), v4URI)
	}
	type emailValue struct {
		value string
		rank  int
	}
	var emails []emailValue
	for _, l := range c.lines {
		if l.name == "EMAIL" && l.prop != nil && strings.TrimSpace(l.prop.Value) != "" {
			emails = append(emails, emailValue{value: cleanEmail(l.prop.Text()), rank: preferenceRank(l.prop)})
		}
	}
	sort.SliceStable(emails, func(i, j int) bool { return emails[i].rank < emails[j].rank })
	for _, e := range emails {
		p.Emails = append(p.Emails, e.value)
	}
	return p
}

// splitComponents splits a structured value at its unescaped semicolons.
func splitComponents(v string) []string {
	var out []string
	start := 0
	for i := 0; i < len(v); i++ {
		switch v[i] {
		case '\\':
			i++
		case ';':
			out = append(out, strings.TrimSpace(UnescapeText(v[start:i])))
			start = i + 1
		}
	}
	return append(out, strings.TrimSpace(UnescapeText(v[start:])))
}

// set replaces the raw value of line i, keeping its group and parameters,
// or adds a line if i is negative. An empty value removes the line.
func (c *VCard) set(i int, name, value string) {
	switch {
	case i < 0 && value == "":
	case i < 0:
		end := len(c.lines) - 1
		c.lines = append(c.lines[:end:end], newCardLine(name+":"+value), c.lines[end])
	case value == "":
		c.lines = append(c.lines[:i:i], c.lines[i+1:]...)
	default:
		p := *c.lines[i].prop
		p.Value = value
		c.lines[i] = newCardLine(p.line())
	}
}

// SetName changes the name of the card.
func (c *VCard) SetName(name string) {
	c.set(c.index("FN"), "FN", EscapeText(name))
	given, family := name, ""
	if i := strings.LastIndexByte(name, ' '); i > 0 {
		given, family = name[:i], name[i+1:]
	}
	n := -1
	for i, l := range c.lines {
		if l.name == "N" && l.prop != nil {
			n = i
			break
		}
	}
	c.set(n, "N", EscapeText(family)+";"+EscapeText(given)+";;;")
}

// SetEmail changes the preferred address of the card.
func (c *VCard) SetEmail(addr string) {
	target := -1
	for i, l := range c.lines {
		if l.name == "EMAIL" && l.prop != nil && strings.EqualFold(cleanEmail(l.prop.Text()), addr) {
			target = i
			break
		}
	}
	if target < 0 {
		c.set(c.index("EMAIL"), "EMAIL", EscapeText(addr))
		return
	}

	v4 := strings.EqualFold(c.first("VERSION"), "4.0")
	if v4 {
		c.setV4EmailPreference(target)
		return
	}
	for i, l := range c.lines {
		if l.name != "EMAIL" || l.prop == nil {
			continue
		}
		p := *l.prop
		removeTypePreference(&p)
		delete(p.Params, "PREF")
		if i == target {
			if p.Params == nil {
				p.Params = map[string][]string{}
			}
			p.Params["TYPE"] = append(p.Params["TYPE"], "PREF")
		}
		c.lines[i] = newCardLine(p.line())
	}
}

func (c *VCard) setV4EmailPreference(target int) {
	var ranks []int
	seen := map[int]bool{}
	for i, l := range c.lines {
		if i == target || l.name != "EMAIL" || l.prop == nil {
			continue
		}
		rank := preferenceRank(l.prop)
		if rank <= 100 && !seen[rank] {
			ranks = append(ranks, rank)
			seen[rank] = true
		}
	}
	sort.Ints(ranks)
	newRanks := make(map[int]int, len(ranks))
	for i, rank := range ranks {
		newRanks[rank] = min(i+2, 100)
	}
	var overflowIndices []int
	var overflowLines []cardLine
	for i, l := range c.lines {
		if i != target && l.name == "EMAIL" && l.prop != nil && newRanks[preferenceRank(l.prop)] == 100 {
			overflowIndices = append(overflowIndices, i)
			overflowLines = append(overflowLines, l)
		}
	}
	// Saturated ranks tie at 100, so their source order must keep the old order.
	sort.SliceStable(overflowLines, func(i, j int) bool {
		return preferenceRank(overflowLines[i].prop) < preferenceRank(overflowLines[j].prop)
	})
	for i, line := range overflowLines {
		c.lines[overflowIndices[i]] = line
	}

	for i, l := range c.lines {
		if l.name != "EMAIL" || l.prop == nil {
			continue
		}
		p := *l.prop
		oldRank := preferenceRank(l.prop)
		removeTypePreference(&p)
		if i == target {
			p.SetParam("PREF", "1")
		} else if rank, ok := newRanks[oldRank]; ok {
			p.SetParam("PREF", strconv.Itoa(rank))
		}
		c.lines[i] = newCardLine(p.line())
	}
}

func removeTypePreference(p *Prop) {
	var types []string
	for _, value := range p.Params["TYPE"] {
		for _, kind := range strings.Split(value, ",") {
			if kind = strings.TrimSpace(kind); kind != "" && !strings.EqualFold(kind, "pref") {
				types = append(types, kind)
			}
		}
	}
	if len(types) == 0 {
		delete(p.Params, "TYPE")
	} else {
		p.Params["TYPE"] = types
	}
}

// SetPhone changes the preferred phone number of the card.
func (c *VCard) SetPhone(phone string) {
	i := c.index("TEL")
	value := EscapeText(phone)
	if value == "" {
		c.set(i, "TEL", value)
		return
	}
	if strings.EqualFold(c.first("VERSION"), "4.0") {
		if i >= 0 {
			p := *c.lines[i].prop
			p.SetParam("VALUE", "text")
			p.Value = value
			c.lines[i] = newCardLine(p.line())
		} else {
			end := len(c.lines) - 1
			c.lines = append(c.lines[:end:end], newCardLine("TEL;VALUE=text:"+value), c.lines[end])
		}
		return
	}
	if i >= 0 && strings.EqualFold(c.lines[i].prop.Param("VALUE"), "uri") {
		delete(c.lines[i].prop.Params, "VALUE")
	}
	c.set(i, "TEL", value)
}

// SetNotes changes the note of the card.
func (c *VCard) SetNotes(notes string) { c.set(c.index("NOTE"), "NOTE", EscapeText(notes)) }
