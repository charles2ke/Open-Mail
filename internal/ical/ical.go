// Package ical reads and writes the parts of iCalendar (RFC 5545) and of
// its e-mail transport iMIP (RFC 5546, RFC 6047) that TitoMail's calendar
// uses: events with time zones, recurrence rules, organizers and attendees.
// It also reads and changes vCards, which use the same content lines.
package ical

import (
	"bytes"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"
)

// MaxSize is the size of the largest iCalendar stream that is parsed.
const MaxSize = 8 << 20

const (
	maxDepth      = 8
	maxComponents = 50000
)

// ErrNotCalendar is returned for data that does not contain a VCALENDAR.
var ErrNotCalendar = errors.New("not an iCalendar file")

// Prop is a property (content line) such as DTSTART;TZID=Europe/Paris:...
type Prop struct {
	Name string
	// Params maps upper-case parameter names to their values.
	Params map[string][]string
	// Value is the raw value; use Text for TEXT values.
	Value string
}

// Param returns the first value of a parameter.
func (p *Prop) Param(name string) string {
	if v := p.Params[strings.ToUpper(name)]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// SetParam sets a parameter to a single value.
func (p *Prop) SetParam(name, value string) *Prop {
	if p.Params == nil {
		p.Params = map[string][]string{}
	}
	p.Params[strings.ToUpper(name)] = []string{value}
	return p
}

// Text returns the value decoded as TEXT.
func (p *Prop) Text() string { return UnescapeText(p.Value) }

// Component is a calendar component such as VCALENDAR, VEVENT or VTIMEZONE.
type Component struct {
	Name     string
	Props    []*Prop
	Children []*Component
}

// Get returns the first property with the given name.
func (c *Component) Get(name string) *Prop {
	for _, p := range c.Props {
		if p.Name == name {
			return p
		}
	}
	return nil
}

// GetAll returns all properties with the given name.
func (c *Component) GetAll(name string) []*Prop {
	var out []*Prop
	for _, p := range c.Props {
		if p.Name == name {
			out = append(out, p)
		}
	}
	return out
}

// Text returns the decoded TEXT value of the first property with the given
// name, or "".
func (c *Component) Text(name string) string {
	if p := c.Get(name); p != nil {
		return p.Text()
	}
	return ""
}

// Add appends a property with a raw value.
func (c *Component) Add(name, value string) *Prop {
	p := &Prop{Name: name, Value: value}
	c.Props = append(c.Props, p)
	return p
}

// AddText appends a property with a TEXT value.
func (c *Component) AddText(name, text string) *Prop {
	return c.Add(name, EscapeText(text))
}

// Encode serializes the component with CRLF line endings and lines folded
// at 75 octets.
func (c *Component) Encode() []byte {
	var b bytes.Buffer
	c.encode(&b)
	return b.Bytes()
}

func (c *Component) encode(b *bytes.Buffer) {
	writeLine(b, "BEGIN:"+c.Name)
	for _, p := range c.Props {
		writeLine(b, p.line())
	}
	for _, ch := range c.Children {
		ch.encode(b)
	}
	writeLine(b, "END:"+c.Name)
}

func (p *Prop) line() string {
	var s strings.Builder
	s.WriteString(p.Name)
	keys := make([]string, 0, len(p.Params))
	for k := range p.Params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		s.WriteByte(';')
		s.WriteString(k)
		s.WriteByte('=')
		for i, v := range p.Params[k] {
			if i > 0 {
				s.WriteByte(',')
			}
			s.WriteString(quoteParam(v))
		}
	}
	s.WriteByte(':')
	s.WriteString(stripControl(p.Value, false))
	return s.String()
}

// paramEscaper encodes carets and double quotes in parameter values as
// RFC 6868 describes, matching unescapeParam.
var paramEscaper = strings.NewReplacer("^", "^^", `"`, "^'")

func quoteParam(v string) string {
	v = paramEscaper.Replace(stripControl(v, true))
	if strings.ContainsAny(v, ";:,") {
		return `"` + v + `"`
	}
	return v
}

// stripControl removes control characters, which are not allowed in
// content lines. Tabs are kept unless tab is true.
func stripControl(s string, tab bool) string {
	return strings.Map(func(r rune) rune {
		if (r < 0x20 && (r != '\t' || tab)) || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// writeLine folds a content line so that no physical line is longer than
// 75 octets, without splitting UTF-8 sequences.
func writeLine(b *bytes.Buffer, line string) {
	limit := 75
	for len(line) > limit {
		n := limit
		for n > 0 && !utf8.RuneStart(line[n]) {
			n--
		}
		b.WriteString(line[:n])
		b.WriteString("\r\n ")
		line = line[n:]
		limit = 74
	}
	b.WriteString(line)
	b.WriteString("\r\n")
}

// Parse reads an iCalendar stream and returns its first VCALENDAR. It is
// lenient: malformed content lines are skipped.
func Parse(data []byte) (*Component, error) {
	if len(data) > MaxSize {
		return nil, errors.New("calendar file is too large")
	}
	var stack []*Component
	count := 0
	for _, line := range unfold(data) {
		p, ok := parseLine(line)
		if !ok {
			continue
		}
		switch p.Name {
		case "BEGIN":
			c := &Component{Name: strings.ToUpper(strings.TrimSpace(p.Value))}
			if len(stack) == 0 && c.Name != "VCALENDAR" {
				continue
			}
			count++
			if count > maxComponents || len(stack) >= maxDepth {
				return nil, errors.New("calendar file is too complex")
			}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.Children = append(parent.Children, c)
			}
			stack = append(stack, c)
		case "END":
			if len(stack) == 0 {
				continue
			}
			name := strings.ToUpper(strings.TrimSpace(p.Value))
			// Tolerate missing END lines of nested components.
			for len(stack) > 1 && stack[len(stack)-1].Name != name {
				stack = stack[:len(stack)-1]
			}
			if len(stack) == 1 {
				if name == "VCALENDAR" {
					return stack[0], nil
				}
				continue
			}
			stack = stack[:len(stack)-1]
		default:
			if len(stack) > 0 {
				c := stack[len(stack)-1]
				c.Props = append(c.Props, p)
			}
		}
	}
	if len(stack) > 0 {
		return stack[0], nil
	}
	return nil, ErrNotCalendar
}

// unfold splits data into logical content lines.
func unfold(data []byte) []string {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	raw := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	out := make([]string, 0, len(raw))
	var line strings.Builder
	hasLine := false
	for _, l := range raw {
		l = strings.TrimSuffix(l, "\r")
		if len(l) > 0 && (l[0] == ' ' || l[0] == '\t') {
			if hasLine {
				line.WriteString(l[1:])
			}
			continue
		}
		if l != "" {
			if hasLine {
				out = append(out, line.String())
				line.Reset()
			}
			line.WriteString(l)
			hasLine = true
		}
	}
	if hasLine {
		out = append(out, line.String())
	}
	return out
}

func parseLine(line string) (*Prop, bool) {
	i := strings.IndexAny(line, ";:")
	if i <= 0 {
		return nil, false
	}
	p := &Prop{Name: strings.ToUpper(strings.TrimSpace(line[:i]))}
	rest := line[i:]
	for strings.HasPrefix(rest, ";") {
		rest = rest[1:]
		eq := strings.IndexByte(rest, '=')
		if eq <= 0 {
			return nil, false
		}
		name := strings.ToUpper(strings.TrimSpace(rest[:eq]))
		rest = rest[eq+1:]
		for {
			var v string
			if strings.HasPrefix(rest, `"`) {
				end := strings.IndexByte(rest[1:], '"')
				if end < 0 {
					return nil, false
				}
				v, rest = rest[1:1+end], rest[2+end:]
			} else {
				end := strings.IndexAny(rest, ",;:")
				if end < 0 {
					return nil, false
				}
				v, rest = rest[:end], rest[end:]
			}
			if p.Params == nil {
				p.Params = map[string][]string{}
			}
			p.Params[name] = append(p.Params[name], unescapeParam(v))
			if !strings.HasPrefix(rest, ",") {
				break
			}
			rest = rest[1:]
		}
	}
	if !strings.HasPrefix(rest, ":") {
		return nil, false
	}
	p.Value = rest[1:]
	return p, true
}

// unescapeParam decodes RFC 6868 caret escapes in parameter values.
func unescapeParam(v string) string {
	if !strings.Contains(v, "^") {
		return v
	}
	return strings.NewReplacer("^n", "\n", "^N", "\n", "^^", "^", "^'", `"`).Replace(v)
}

var textEscaper = strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\n", `\n`)

// EscapeText encodes s as an iCalendar TEXT value.
func EscapeText(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	s = strings.Map(func(r rune) rune {
		if (r < 0x20 && r != '\t' && r != '\n') || r == 0x7f {
			return -1
		}
		return r
	}, s)
	return textEscaper.Replace(s)
}

// UnescapeText decodes an iCalendar TEXT value.
func UnescapeText(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			i++
			if s[i] == 'n' || s[i] == 'N' {
				b.WriteByte('\n')
			} else {
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}
