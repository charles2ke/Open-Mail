package spam

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/publicsuffix"

	"github.com/charles2ke/TitoMail/internal/email"
)

// DefaultThreshold is the total from which mail goes to Junk.
const DefaultThreshold = 5.0

// HeaderName is the field that carries the points of rules and blocklists.
const HeaderName = "X-TitoMail-Spam-Score"

// Hit is a matching rule.
type Hit struct {
	Name   string
	Points float64
}

// Sum adds up the points of hits.
func Sum(hits []Hit) float64 {
	var n float64
	for _, h := range hits {
		n += h.Points
	}
	return math.Round(n*10) / 10
}

// HeaderParts returns the value of the score field, such as
// "2.5 LINK_TO_IP=2.0 NO_DATE=0.5", split where it may be folded.
func HeaderParts(hits []Hit) []string {
	parts := []string{fmt.Sprintf("%.1f", Sum(hits))}
	for _, h := range hits {
		parts = append(parts, fmt.Sprintf("%s=%.1f", h.Name, h.Points))
	}
	return parts
}

// HeaderScore reads the points from a message that went through the rules.
func HeaderScore(m *email.Message) (float64, bool) {
	f := strings.Fields(m.Header.Get(HeaderName))
	if len(f) == 0 {
		return 0, false
	}
	n, err := strconv.ParseFloat(f[0], 64)
	return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
}

var phrases = []string{
	"act now", "claim your prize", "you have won", "you've won", "lottery winner", "risk-free", "100% free", "no obligation",
	"make money fast", "earn extra cash", "work from home and earn", "double your", "guaranteed income", "miracle cure", "lose weight fast",
	"cheap meds", "no prescription", "viagra", "cialis", "online casino", "wire transfer of", "next of kin", "beneficiary of",
	"million dollars", "million usd", "inheritance fund", "bitcoin wallet", "your account has been suspended", "your account will be closed",
	"verify your account immediately", "unusual activity in your account", "dear beneficiary", "dear friend,", "i recorded you", "hacked your device",
}

var dangerousExt = map[string]bool{
	".exe": true, ".scr": true, ".com": true, ".pif": true, ".bat": true, ".cmd": true, ".vbs": true, ".vbe": true, ".js": true, ".jse": true,
	".wsf": true, ".hta": true, ".lnk": true, ".cpl": true, ".msi": true, ".ps1": true, ".jar": true, ".iso": true, ".img": true, ".vhd": true,
}

var freemail = map[string]bool{
	"gmail.com": true, "googlemail.com": true, "outlook.com": true, "hotmail.com": true, "live.com": true, "yahoo.com": true, "aol.com": true,
	"gmx.com": true, "gmx.de": true, "mail.com": true, "mail.ru": true, "yandex.com": true, "yandex.ru": true, "proton.me": true, "protonmail.com": true,
}

var (
	addressRE = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+`)
	hostRE    = regexp.MustCompile(`^(?i)(?:https?://)?((?:[a-z0-9-]+\.)+[a-z]{2,})(?:[/:?#]\S*)?$`)
)

// Rules checks a message for common marks of spam. Ordinary mail may match
// one or two; no rule reaches the default threshold alone.
func Rules(m *email.Message) []Hit {
	var hits []Hit
	hit := func(name string, points float64) { hits = append(hits, Hit{name, points}) }

	from := m.PrimaryFrom()
	if from.Address == "" {
		hit("NO_FROM", 1.5)
	}
	if m.Date.IsZero() {
		hit("NO_DATE", 0.5)
	}
	if m.MessageID == "" {
		hit("NO_MESSAGE_ID", 0.5)
	}
	if a := addressRE.FindString(from.Name); a != "" && from.Address != "" && orgDomain(email.DomainOf(a)) != orgDomain(email.DomainOf(from.Address)) {
		hit("FROM_NAME_OTHER_ADDRESS", 2.5)
	}
	if len(m.ReplyTo) > 0 && from.Address != "" {
		reply, sender := strings.ToLower(email.DomainOf(m.ReplyTo[0].Address)), strings.ToLower(email.DomainOf(from.Address))
		if freemail[reply] && reply != sender {
			hit("REPLY_TO_FREEMAIL", 1)
		}
	}
	if shouting(m.Subject) {
		hit("SUBJECT_ALL_CAPS", 1)
	}
	if strings.Count(m.Subject, "!") >= 3 || strings.Contains(m.Subject, "$$") {
		hit("SUBJECT_EXCITED", 1)
	}
	text := strings.Join(strings.Fields(strings.ToLower(m.Subject+" "+clip(m.BodyText()))), " ")
	n := 0
	for _, p := range phrases {
		if strings.Contains(text, p) {
			n++
		}
	}
	if n > 0 {
		hit("SPAM_PHRASES", min(float64(n), 4))
	}
	for _, a := range m.Attachments {
		name := strings.ToLower(a.Filename)
		if ext := path.Ext(name); dangerousExt[ext] {
			if inner := path.Ext(strings.TrimSuffix(name, ext)); len(inner) >= 4 && len(inner) <= 5 {
				hit("ATTACHMENT_DISGUISED_PROGRAM", 4)
			} else {
				hit("ATTACHMENT_PROGRAM", 3)
			}
			break
		}
	}
	toIP, mismatch := links(m)
	if toIP {
		hit("LINK_TO_IP", 2)
	}
	if mismatch {
		hit("LINK_TEXT_OTHER_SITE", 1.5)
	}
	return hits
}

func shouting(s string) bool {
	upper := 0
	for _, r := range s {
		if unicode.IsLower(r) {
			return false
		}
		if unicode.IsUpper(r) {
			upper++
		}
	}
	return upper >= 10
}

func orgDomain(d string) string {
	d = strings.ToLower(strings.TrimSuffix(d, "."))
	if o, err := publicsuffix.EffectiveTLDPlusOne(d); err == nil {
		return o
	}
	return d
}

// linkHost returns the host of the authority part of a URL.
func linkHost(authority string) string {
	if i := strings.LastIndexByte(authority, '@'); i >= 0 {
		authority = authority[i+1:]
	}
	if h, _, err := net.SplitHostPort(authority); err == nil {
		authority = h
	}
	return strings.ToLower(strings.Trim(authority, "[].,;:)"))
}

// links reports links to a bare IP address, and links whose text shows the
// address of a different site.
func links(m *email.Message) (toIP, mismatch bool) {
	for _, src := range []string{m.HTML, m.Text} {
		for _, u := range urlRE.FindAllStringSubmatch(clip(src), 200) {
			if net.ParseIP(linkHost(u[1])) != nil {
				toIP = true
			}
		}
	}
	z := html.NewTokenizer(strings.NewReader(clip(m.HTML)))
	href, text := "", ""
	for {
		switch z.Next() {
		case html.ErrorToken:
			return toIP, mismatch
		case html.TextToken:
			if href != "" && len(text) < 1000 {
				text += string(z.Text())
			}
		case html.StartTagToken:
			if t := z.Token(); t.Data == "a" {
				href, text = "", ""
				for _, a := range t.Attr {
					if a.Key == "href" {
						href = a.Val
					}
				}
			}
		case html.EndTagToken:
			if name, _ := z.TagName(); string(name) != "a" || href == "" {
				continue
			}
			shown := hostRE.FindStringSubmatch(strings.TrimSpace(text))
			if u, err := url.Parse(strings.TrimSpace(href)); err == nil && shown != nil && publicTopLevelDomain(shown[1]) && (u.Scheme == "http" || u.Scheme == "https") &&
				orgDomain(shown[1]) != orgDomain(u.Hostname()) {
				mismatch = true
			}
			href, text = "", ""
		}
	}
}

func publicTopLevelDomain(host string) bool {
	i := strings.LastIndexByte(host, '.')
	if i < 0 {
		return false
	}
	_, icann := publicsuffix.PublicSuffix(strings.ToLower(host[i+1:]))
	return icann
}

// Resolver looks up addresses, like net.Resolver.
type Resolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// blocklistPoints is given for each blocklist that lists the sender.
const blocklistPoints = 3.0

// Blocklists checks a sending server against DNS blocklists (RFC 5782).
// Lists that can't be reached are skipped.
func Blocklists(ctx context.Context, res Resolver, ip net.IP, zones []string) []Hit {
	if len(zones) == 0 || ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	name := reverse(ip)
	listed := make([]bool, len(zones))
	var wg sync.WaitGroup
	for i, zone := range zones {
		wg.Go(func() {
			addrs, err := res.LookupIPAddr(ctx, name+"."+zone)
			if err != nil {
				return
			}
			for _, a := range addrs {
				// 127.255.255.x are error codes, for example for
				// queries through a public resolver.
				if v4 := a.IP.To4(); v4 != nil && v4[0] == 127 && !(v4[1] == 255 && v4[2] == 255) {
					listed[i] = true
				}
			}
		})
	}
	wg.Wait()
	var hits []Hit
	for i, zone := range zones {
		if listed[i] {
			hits = append(hits, Hit{"BLOCKLIST_" + strings.ToUpper(zone), blocklistPoints})
		}
	}
	return hits
}

func reverse(ip net.IP) string {
	var parts []string
	if v4 := ip.To4(); v4 != nil {
		for i := 3; i >= 0; i-- {
			parts = append(parts, strconv.Itoa(int(v4[i])))
		}
		return strings.Join(parts, ".")
	}
	const hex = "0123456789abcdef"
	v6 := ip.To16()
	for i := 15; i >= 0; i-- {
		parts = append(parts, string(hex[v6[i]&15]), string(hex[v6[i]>>4]))
	}
	return strings.Join(parts, ".")
}
