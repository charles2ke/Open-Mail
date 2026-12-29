package ical

import (
	"bytes"
	"errors"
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

func preferred(p *Prop) bool {
	if p.Param("PREF") != "" {
		return true
	}
	for _, t := range p.Params["TYPE"] {
		for _, v := range strings.Split(t, ",") {
			if strings.EqualFold(v, "pref") {
				return true
			}
		}
	}
	return false
}

// index returns the first line of the property that is not empty, a
// preferred one if there is any, or -1.
func (c *VCard) index(name string) int {
	found := -1
	for i, l := range c.lines {
		if l.name != name || l.prop == nil || strings.TrimSpace(l.prop.Value) == "" {
			continue
		}
		if preferred(l.prop) {
			return i
		}
		if found < 0 {
			found = i
		}
	}
	return found
}

func cleanPhone(v string) string {
	v = strings.TrimSpace(v)
	if len(v) > 4 && strings.EqualFold(v[:4], "tel:") {
		v, _, _ = strings.Cut(v[4:], ";")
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
		p.Phone = cleanPhone(c.lines[i].prop.Text())
	}
	pref := c.index("EMAIL")
	if pref >= 0 {
		p.Emails = append(p.Emails, cleanEmail(c.lines[pref].prop.Text()))
	}
	for i, l := range c.lines {
		if l.name == "EMAIL" && i != pref && l.prop != nil && strings.TrimSpace(l.prop.Value) != "" {
			p.Emails = append(p.Emails, cleanEmail(l.prop.Text()))
		}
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
func (c *VCard) SetEmail(addr string) { c.set(c.index("EMAIL"), "EMAIL", EscapeText(addr)) }

// SetPhone changes the preferred phone number of the card.
func (c *VCard) SetPhone(phone string) {
	i := c.index("TEL")
	value := EscapeText(phone)
	if i >= 0 && strings.EqualFold(c.lines[i].prop.Param("VALUE"), "uri") {
		// Numbers typed here need not be valid URIs.
		delete(c.lines[i].prop.Params, "VALUE")
	}
	c.set(i, "TEL", value)
}

// SetNotes changes the note of the card.
func (c *VCard) SetNotes(notes string) { c.set(c.index("NOTE"), "NOTE", EscapeText(notes)) }
