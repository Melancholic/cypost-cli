package shipment

import (
	"fmt"
	"regexp"
	"strings"
)

// SplitAddress fills the recipient's fields from its address text, as shops print it:
//
//	name (optional when first_name/last_name are given)
//	street lines
//	town, state and postal code (or the postal code on its own line, as in the UK)
//	country (optional when country is given)
//
// Street lines are kept as written: telling a house number or flat apart is
// guesswork across countries, and the form only requires the street.
func (s *Shipment) SplitAddress() []string {
	var errs []string
	if s.Sender.Address != "" {
		errs = append(errs, "sender.address: only the recipient can be given as text; the sender's street must match the Cyprus Post directory")
	}
	r := &s.Recipient
	text := r.Address
	r.Address = ""
	if strings.TrimSpace(text) == "" {
		return errs
	}
	fail := func(format string, a ...any) []string {
		return append(errs, "recipient.address: "+fmt.Sprintf(format, a...))
	}
	if r.PostalCode+r.City+r.Region+r.Street+r.Number+r.Flat+r.Building != "" {
		return fail("give the address either as text or as fields (postal_code, city, street, ...), not both")
	}

	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r", "\n"), "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			lines = append(lines, l)
		}
	}
	given := strings.ToUpper(strings.TrimSpace(r.Country))
	if code, ok := countryByName(lines[len(lines)-1]); ok {
		if given != "" && given != code {
			return fail("the last line is %s, but country is %s", code, given)
		}
		r.Country, lines = code, lines[:len(lines)-1]
	} else if given == "" {
		return fail("the last line is not a country name: add it, or set country")
	}

	name := strings.Join(strings.Fields(r.FirstName+" "+r.LastName), " ")
	if name == "" && len(lines) > 0 {
		f := strings.Fields(lines[0])
		r.FirstName, r.LastName = strings.Join(f[:len(f)-1], " "), f[len(f)-1]
		lines = lines[1:]
	} else if len(lines) > 0 && strings.EqualFold(lines[0], name) {
		lines = lines[1:]
	}

	// The postal code is on the lowest line that has one; at least one street line must be above it.
	re, at, loc := postcode(strings.ToUpper(r.Country)), -1, []int(nil)
	for i := len(lines) - 1; i >= 1; i-- {
		if loc = re.FindStringIndex(lines[i]); loc != nil {
			at = i
			break
		}
	}
	if at < 0 {
		return fail("cannot find the postal code; give the address as fields instead")
	}
	line := lines[at]
	r.PostalCode = line[loc[0]:loc[1]]
	town := strings.Trim(line[:loc[0]]+" "+line[loc[1]:], " ,")
	street := lines[:at]
	if town == "" {
		if at < 2 {
			return fail("cannot find the town above the postal code")
		}
		town, street = lines[at-1], lines[:at-1]
	}
	city, region, ok := strings.Cut(town, ",")
	if !ok && strings.Contains("US CA AU", strings.ToUpper(r.Country)) {
		// "SYDNEY NSW": a trailing state code.
		if i := strings.LastIndexByte(town, ' '); i > 0 && reState.MatchString(town[i+1:]) {
			city, region = town[:i], town[i+1:]
		}
	}
	// Lines below the postal code, such as a Spanish province, are the region.
	parts := []string{strings.TrimSpace(region)}
	parts = append(parts, lines[at+1:]...)
	r.City, r.Region = strings.TrimSpace(city), strings.Trim(strings.Join(parts, ", "), " ,")
	r.Street = strings.Join(street, " ")
	return errs
}

var (
	reState      = regexp.MustCompile(`^[A-Z]{2,3}$`)
	reAnyPostal  = regexp.MustCompile(`\b\d{3,6}(?:[- ]\d{2,4})?\b`)
	postalByCode = map[string]*regexp.Regexp{
		"US": regexp.MustCompile(`\b\d{5}(?:-\d{4})?\b`),
		"CA": regexp.MustCompile(`(?i)\b[A-Z]\d[A-Z] ?\d[A-Z]\d\b`),
		"GB": regexp.MustCompile(`(?i)\b[A-Z]{1,2}\d[A-Z\d]? ?\d[A-Z]{2}\b`),
		"IE": regexp.MustCompile(`(?i)\b[A-Z]\d[\dW] ?[A-Z\d]{4}\b`),
		"NL": regexp.MustCompile(`(?i)\b\d{4} ?[A-Z]{2}\b`),
		"MT": regexp.MustCompile(`(?i)\b[A-Z]{3} ?\d{4}\b`),
		"PL": regexp.MustCompile(`\b\d{2}-\d{3}\b`),
	}
)

func postcode(country string) *regexp.Regexp {
	if re, ok := postalByCode[country]; ok {
		return re
	}
	return reAnyPostal
}

// Names shops use that differ from the form's list.
var countryAliases = map[string]string{
	"usa": "US", "united states": "US", "u s a": "US", "uk": "GB", "great britain": "GB", "england": "GB",
	"scotland": "GB", "wales": "GB", "northern ireland": "GB", "south korea": "KR", "russia": "RU",
	"czech republic": "CZ", "vietnam": "VN", "north macedonia": "MK", "laos": "LA", "syria": "SY",
	"tanzania": "TZ", "turkiye": "TR", "türkiye": "TR", "holland": "NL",
}

var countryNames = func() map[string]string {
	m := map[string]string{}
	seen := map[string]int{}
	for code, c := range Countries {
		for _, n := range []string{normCountry(c.Name), normCountry(reParens.ReplaceAllString(c.Name, ""))} {
			if m[n] != code {
				seen[n]++
			}
			m[n] = code
		}
	}
	for n, k := range seen {
		if k > 1 { // "Korea" alone would be ambiguous
			delete(m, n)
		}
	}
	for n, code := range countryAliases {
		m[n] = code
	}
	return m
}()

var reParens = regexp.MustCompile(`\([^)]*\)`)

func normCountry(s string) string {
	s = strings.ToLower(strings.NewReplacer("(the)", "", ".", " ", ",", " ", "(", " ", ")", " ").Replace(s))
	return strings.TrimPrefix(strings.Join(strings.Fields(s), " "), "the ")
}

func countryByName(line string) (string, bool) {
	c, ok := countryNames[normCountry(line)]
	return c, ok
}
