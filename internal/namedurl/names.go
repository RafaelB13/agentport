// Package namedurl gives forwarded ports named local addresses, such as
// http://site.vortx.localhost, served by one loopback reverse proxy per machine.
//
// A name is a DNS label: lowercase a-z, 0-9 and hyphens, at most 63 bytes,
// never made only of digits (that form is reserved for <remote_port> routes).
package namedurl

import (
	"errors"
	"strconv"
	"strings"
	"unicode"
)

// MaxLabel is the longest DNS label.
const MaxLabel = 63

// Suffix is the top-level name every address ends with. Browsers resolve
// *.localhost to loopback on their own (RFC 6761).
const Suffix = "localhost"

// Candidate is one forward that needs a name. The sources are tried in order:
// Custom (chosen by the user), Label, Display (a display name hook, such as a
// container name), Process, and finally p<Remote>.
type Candidate struct {
	Remote  int
	Custom  string
	Label   string
	Display string
	Process string
	// Previous is the name the forward had before (persisted). It is kept while
	// it still fits the base and no forward earlier in the order holds it, so
	// names do not shift when another forward closes or the Companion restarts.
	Previous string
}

// Slug turns free text into a DNS label. Latin accents are folded (é → e,
// ß → ss), every other character that is not a-z or 0-9 separates words, and
// the result is cut to MaxLabel bytes without a trailing hyphen. It returns ""
// when nothing usable remains (emoji or non-Latin scripts only).
func Slug(text string) string {
	var b strings.Builder
	pendingHyphen := false
	for _, r := range text {
		folded := fold(unicode.ToLower(r))
		if folded == "" {
			pendingHyphen = b.Len() > 0
			continue
		}
		if pendingHyphen {
			b.WriteByte('-')
			pendingHyphen = false
		}
		b.WriteString(folded)
		if b.Len() >= MaxLabel {
			break
		}
	}
	return trimLabel(b.String())
}

// trimLabel cuts s to MaxLabel bytes and drops hyphens at either end.
func trimLabel(s string) string {
	if len(s) > MaxLabel {
		s = s[:MaxLabel]
	}
	return strings.Trim(s, "-")
}

// fold maps one lower-case rune to its ASCII spelling, or "" when the rune is a
// separator or has no ASCII form.
func fold(r rune) string {
	switch {
	case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		return string(r)
	}
	if spelled, ok := latin[r]; ok {
		return spelled
	}
	return ""
}

// latin folds the accented Latin letters that labels and process names use.
var latin = func() map[rune]string {
	groups := map[string]string{
		"a": "àáâãäåāăą", "c": "çćĉċč", "d": "ďđð", "e": "èéêëēĕėęě", "g": "ĝğġģ",
		"h": "ĥħ", "i": "ìíîïĩīĭįı", "j": "ĵ", "k": "ķ", "l": "ĺļľŀł", "n": "ñńņňŉ",
		"o": "òóôõöøōŏő", "r": "ŕŗř", "s": "śŝşšș", "t": "ţťŧț", "u": "ùúûüũūŭůűų",
		"w": "ŵ", "y": "ýÿŷ", "z": "źżž",
		"ae": "æ", "oe": "œ", "ss": "ß", "th": "þ",
	}
	out := map[rune]string{}
	for ascii, runes := range groups {
		for _, r := range runes {
			out[r] = ascii
		}
	}
	return out
}()

// allDigits reports whether s is a non-empty run of 0-9.
func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// notDigits prefixes a digits-only slug with "p", so it never reads as a port.
func notDigits(slug string) string {
	if allDigits(slug) {
		return trimLabel("p" + slug)
	}
	return slug
}

// sourceBase is the name from the sources other than Custom, or "" when none of
// them gives a usable label.
func sourceBase(c Candidate) string {
	for _, source := range []string{c.Label, c.Display, c.Process} {
		if slug := Slug(source); slug != "" {
			return notDigits(slug)
		}
	}
	return ""
}

func portName(remote int) string { return "p" + strconv.Itoa(remote) }

// Base is the name a candidate gets when nothing collides with it.
func Base(c Candidate) string {
	if c.Custom != "" {
		return c.Custom
	}
	if base := sourceBase(c); base != "" {
		return base
	}
	return portName(c.Remote)
}

// fitsBase reports whether name is base or base-N (N ≥ 2), with base possibly
// cut to make room for the suffix.
func fitsBase(name, base string) bool {
	if name == base {
		return true
	}
	cut := strings.LastIndexByte(name, '-')
	if cut <= 0 {
		return false
	}
	number, err := strconv.Atoi(name[cut+1:])
	if err != nil || number < 2 || name[cut+1] == '0' {
		return false
	}
	return name[:cut] == withSuffix(base, number)[:cut]
}

// withSuffix returns base-N, cutting base so the result fits in MaxLabel.
func withSuffix(base string, number int) string {
	suffix := "-" + strconv.Itoa(number)
	if len(base)+len(suffix) > MaxLabel {
		base = strings.TrimRight(base[:MaxLabel-len(suffix)], "-")
	}
	return base + suffix
}

// Assign gives every candidate a unique name within one profile. Custom names
// are placed first, then names kept from Previous, then the rest in order, each
// taking its base or the first free base-2, base-3, ... The result depends only
// on the input, so the same forwards always get the same names.
func Assign(candidates []Candidate) map[int]string {
	names := make(map[int]string, len(candidates))
	taken := map[string]bool{}
	take := func(remote int, name string) {
		names[remote] = name
		taken[name] = true
	}
	for _, c := range candidates {
		if c.Custom != "" && !taken[c.Custom] {
			take(c.Remote, c.Custom)
		}
	}
	for _, c := range candidates {
		if _, done := names[c.Remote]; done || c.Previous == "" || taken[c.Previous] || c.Custom != "" {
			continue
		}
		base := sourceBase(c)
		// An unknown source (a restored forward before the server was scanned)
		// keeps its name rather than flapping to p<port> and back.
		if base == "" && ValidateName(c.Previous) == nil {
			take(c.Remote, c.Previous)
			continue
		}
		if base == "" {
			base = portName(c.Remote)
		}
		if fitsBase(c.Previous, base) {
			take(c.Remote, c.Previous)
		}
	}
	for _, c := range candidates {
		if _, done := names[c.Remote]; done {
			continue
		}
		base := Base(c)
		name := base
		for number := 2; taken[name]; number++ {
			name = withSuffix(base, number)
		}
		take(c.Remote, name)
	}
	return names
}

// ValidateName checks a name the user typed: a DNS label of a-z, 0-9 and
// hyphens, at most 63 characters, not starting or ending with a hyphen and not
// made only of digits.
func ValidateName(name string) error {
	if name == "" {
		return errors.New("the name is empty")
	}
	if len(name) > MaxLabel {
		return errors.New("the name must be at most 63 characters")
	}
	if !validLabel(name) {
		return errors.New("the name may use only lowercase letters a-z, digits and hyphens, and cannot start or end with a hyphen")
	}
	if allDigits(name) {
		return errors.New("the name needs a letter: digits alone are the port address")
	}
	return nil
}

// validLabel reports whether s is a DNS label: 1-63 bytes of a-z, 0-9 and
// hyphens, not starting or ending with a hyphen.
func validLabel(s string) bool {
	if s == "" || len(s) > MaxLabel || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// ProfileLabel is the DNS label of a Companion profile: its name lowercased,
// with underscores and other separators turned into hyphens.
func ProfileLabel(profile string) string {
	slug := Slug(profile)
	if slug == "" {
		return "profile"
	}
	return notDigits(slug)
}

// URL is the named address of a forward: http://<name>.<profile>.localhost,
// with :port unless the proxy has port 80, and the forward's path. It returns
// "" when the proxy has no port.
func URL(name, profile string, port int, path string) string {
	if port <= 0 || name == "" {
		return ""
	}
	host := name + "." + ProfileLabel(profile) + "." + Suffix
	if port != 80 {
		host += ":" + strconv.Itoa(port)
	}
	return "http://" + host + path
}
