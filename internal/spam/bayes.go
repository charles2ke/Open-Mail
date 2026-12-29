// Package spam scores messages with a trainable word filter, content rules
// and DNS blocklists. The points of all three are added up; a message whose
// total reaches the administrator's threshold goes to Junk.
package spam

import (
	"hash/fnv"
	"math"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charles2ke/TitoMail/internal/email"
)

const (
	// MinTrained is how many spam and how many good messages must be learned
	// before the word filter gives points.
	MinTrained = 10

	maxTokens    = 2000
	maxTextBytes = 256 << 10
	// maxClues is the number of most telling words that decide the score.
	maxClues = 150
)

// Counts says how many spam and good messages contained a token, or how many
// were learned in total.
type Counts struct {
	Spam int64 `json:"spam"`
	Ham  int64 `json:"ham"`
}

// Ready reports whether enough messages were learned to judge others.
func (c Counts) Ready() bool { return c.Spam >= MinTrained && c.Ham >= MinTrained }

var urlRE = regexp.MustCompile(`(?i)\bhttps?://([^\s/"'<>?#\\]+)`)

// Tokens returns the distinct features of a message, hashed so that the
// database doesn't hold readable words. The same message always has the same
// tokens, which allows unlearning it.
func Tokens(m *email.Message) []int64 {
	seen := map[int64]bool{}
	var out []int64
	add := func(s string) {
		if len(out) >= maxTokens {
			return
		}
		h := fnv.New64a()
		h.Write([]byte(s))
		if t := int64(h.Sum64()); !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	from := m.PrimaryFrom()
	if from.Address != "" {
		add("from:" + strings.ToLower(from.Address))
		add("domain:" + strings.ToLower(email.DomainOf(from.Address)))
	}
	words(from.Name, func(w string) { add("name:" + w) })
	words(m.Subject, func(w string) { add("subject:" + w) })
	for _, a := range m.Attachments {
		if ext := strings.ToLower(path.Ext(a.Filename)); ext != "" {
			add("attachment:" + ext)
		}
	}
	for _, src := range []string{m.HTML, m.Text} {
		for _, u := range urlRE.FindAllStringSubmatch(clip(src), 200) {
			add("link:" + linkHost(u[1]))
		}
	}
	words(clip(m.BodyText()), add)
	return out
}

func clip(s string) string {
	if len(s) <= maxTextBytes {
		return s
	}
	return strings.ToValidUTF8(s[:maxTextBytes], "")
}

// words calls f with each lower-case word of s. Scripts written without
// spaces are split into pairs of characters.
func words(s string, f func(string)) {
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) && !strings.ContainsRune("'$€£", r)
	}) {
		w = strings.Trim(w, "'")
		if strings.ContainsFunc(w, unspaced) {
			rs := []rune(w)
			for i := 0; i+1 < len(rs); i++ {
				f(string(rs[i : i+2]))
			}
			continue
		}
		if n := utf8.RuneCountInString(w); n >= 3 && n <= 30 {
			f(w)
		}
	}
}

func unspaced(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar)
}

// Probability estimates from 0 (good) to 1 (spam) what the tokens of a
// message suggest, combining the most telling ones with Fisher's method as
// proposed by Gary Robinson. It returns 0.5 when nothing is known.
func Probability(tokens map[int64]Counts, total Counts) float64 {
	if total.Spam == 0 || total.Ham == 0 {
		return 0.5
	}
	var probs []float64
	for _, c := range tokens {
		s, h := float64(c.Spam)/float64(total.Spam), float64(c.Ham)/float64(total.Ham)
		if s+h == 0 {
			continue
		}
		// Rarely seen words count less.
		const strength = 0.45
		n := float64(c.Spam + c.Ham)
		p := (strength*0.5 + n*(s/(s+h))) / (strength + n)
		if math.Abs(p-0.5) >= 0.1 {
			probs = append(probs, p)
		}
	}
	if len(probs) == 0 {
		return 0.5
	}
	sort.Slice(probs, func(i, j int) bool {
		a, b := math.Abs(probs[i]-0.5), math.Abs(probs[j]-0.5)
		if a != b {
			return a > b
		}
		return probs[i] < probs[j]
	})
	probs = probs[:min(len(probs), maxClues)]
	var spamSum, hamSum float64
	for _, p := range probs {
		spamSum += math.Log(1 - p)
		hamSum += math.Log(p)
	}
	s := 1 - chi2Q(-2*spamSum, 2*len(probs))
	h := 1 - chi2Q(-2*hamSum, 2*len(probs))
	return (s - h + 1) / 2
}

// chi2Q returns the probability that a chi-squared value with v (even)
// degrees of freedom is at least x.
func chi2Q(x float64, v int) float64 {
	m := x / 2
	logTerm := -m
	sum := math.Exp(logTerm)
	for i := 1; i < v/2; i++ {
		logTerm += math.Log(m / float64(i))
		sum += math.Exp(logTerm)
	}
	return min(sum, 1)
}

// BayesPoints converts a probability to points. A confident verdict alone
// reaches the default threshold, and a confident all-clear offsets rules.
func BayesPoints(p float64) float64 {
	switch {
	case p >= 0.99:
		return 5.5
	case p >= 0.95:
		return 4
	case p >= 0.8:
		return 2
	case p <= 0.05:
		return -3
	case p <= 0.2:
		return -1.5
	}
	return 0
}
