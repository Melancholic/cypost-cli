// Package shipment defines cypost's own input format. It knows nothing about
// shops or marketplaces: callers translate their orders into this format.
package shipment

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
)

type Party struct {
	FirstName  string `json:"first_name"`
	LastName   string `json:"last_name"`
	Company    string `json:"company,omitempty"`
	TaxID      string `json:"tax_id,omitempty" doc:"Tax code, VAT or IOSS number, at most 50 characters."`
	Email      string `json:"email,omitempty"`
	Phone      string `json:"phone,omitempty" doc:"International format, like +35799123456."`
	Country    string `json:"country,omitempty" doc:"ISO 3166-1 alpha-2 code, see cypost countries."`
	PostalCode string `json:"postal_code"`
	City       string `json:"city,omitempty"`
	Region     string `json:"region,omitempty" doc:"State or district."`
	Street     string `json:"street"`
	Number     string `json:"number,omitempty"`
	Flat       string `json:"flat,omitempty"`
	Building   string `json:"building,omitempty"`
	// Address is the recipient's whole address as text; SplitAddress turns it into the fields above.
	Address string `json:"address,omitempty" doc:"Recipient only: the whole address as text, one item per line, instead of the address fields."`
}

type Item struct {
	Description  string  `json:"description" required:"true" doc:"In English, plain Latin letters."`
	HSCode       string  `json:"hs_code,omitempty" doc:"Customs code. Where the form picks one itself and the first six digits differ, cypost stops."`
	Origin       string  `json:"origin" required:"true" doc:"ISO code of the country of origin."`
	Quantity     int     `json:"quantity" required:"true"`
	UnitValueEUR float64 `json:"unit_value_eur" required:"true"`
	UnitWeightG  int     `json:"unit_weight_g" required:"true"`
}

type Shipment struct {
	// Reference is the caller's own ID. It is never sent to the post office;
	// cypost uses it to refuse creating the same shipment twice.
	Reference    string   `json:"reference,omitempty" required:"true" doc:"Your own ID for the shipment, required to create it. Never sent to the post office; used to refuse creating it twice."`
	Service      string   `json:"service" required:"true" enum:"service"`
	LetterSize   string   `json:"letter_size,omitempty" enum:"letter_size" doc:"For service letter."`
	Nature       string   `json:"nature" required:"true" enum:"nature"`
	NatureOther  string   `json:"nature_other,omitempty" doc:"Explanation when nature is other."`
	GrossWeightG int      `json:"gross_weight_g" required:"true" doc:"Weight with packaging, in grams."`
	Options      []string `json:"options,omitempty" doc:"Postal options by name, like \"Recorded Delivery\"."`
	// InsuredValueEUR switches insurance on. It may not exceed the value of the items.
	InsuredValueEUR float64  `json:"insured_value_eur,omitempty" doc:"Switches insurance on; at most the value of the items."`
	Documents       []string `json:"documents,omitempty" enum:"documents"`
	Sender          Party    `json:"sender" doc:"Fields left out are filled from sender.json in the cypost folder."`
	Recipient       Party    `json:"recipient" required:"true"`
	Items           []Item   `json:"items" required:"true"`
}

// Codes used by the ePost form.
var (
	Services    = map[string]string{"ems": "23", "letter": "1060150", "parcel": "21", "priority": "24"}
	LetterSizes = map[string]string{"small": "1", "large": "2", "irregular": "3"}
	Natures     = map[string]string{"sale": "NSALE", "return": "NRTRN", "gift": "NGIFT", "sample": "NCOMM", "documents": "NDOCS", "other": "NOTHR"}
	Documents   = map[string]string{"certificate": "DCRT", "invoice": "DINV", "label": "LABL", "license": "DLIC"}
)

// DecodeJSON reads strictly: an unknown field is an error, so that a typo is
// never silently dropped from a customs declaration.
func DecodeJSON(r io.Reader, s *Shipment) error {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(s); err != nil {
		return err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after the JSON object")
	}
	return nil
}

// Decode picks the format by content: JSON starts with '{', anything else is Markdown.
func Decode(data []byte, s *Shipment) error {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if t := bytes.TrimSpace(data); len(t) > 0 && t[0] == '{' {
		return DecodeJSON(bytes.NewReader(t), s)
	}
	return DecodeMarkdown(string(data), s)
}

// FillSender copies profile values into the sender fields that are still empty.
func (s *Shipment) FillSender(p Party) {
	for _, f := range [][2]*string{
		{&s.Sender.FirstName, &p.FirstName}, {&s.Sender.LastName, &p.LastName},
		{&s.Sender.Company, &p.Company}, {&s.Sender.TaxID, &p.TaxID},
		{&s.Sender.Email, &p.Email}, {&s.Sender.Phone, &p.Phone},
		{&s.Sender.Country, &p.Country},
	} {
		if *f[0] == "" {
			*f[0] = *f[1]
		}
	}
	// An address is one unit: never mix a street from one source with a postcode from another.
	a := &s.Sender
	if a.PostalCode == "" && a.Street == "" && a.Number == "" && a.Flat == "" && a.Building == "" && a.City == "" && a.Region == "" {
		a.PostalCode, a.Street, a.Number, a.Flat, a.Building, a.City, a.Region =
			p.PostalCode, p.Street, p.Number, p.Flat, p.Building, p.City, p.Region
	}
}

func (s *Shipment) Normalize() {
	trim := func(ps ...*string) {
		for _, p := range ps {
			*p = strings.TrimSpace(*p)
		}
	}
	for _, p := range []*Party{&s.Sender, &s.Recipient} {
		trim(&p.FirstName, &p.LastName, &p.Company, &p.TaxID, &p.Email, &p.Phone, &p.Country,
			&p.PostalCode, &p.City, &p.Region, &p.Street, &p.Number, &p.Flat, &p.Building)
		p.Country = strings.ToUpper(p.Country)
		p.Phone = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(p.Phone)
	}
	if s.Sender.Country == "" {
		s.Sender.Country = "CY"
	}
	trim(&s.Reference, &s.Service, &s.Nature, &s.NatureOther, &s.LetterSize)
	s.Service, s.Nature, s.LetterSize = strings.ToLower(s.Service), strings.ToLower(s.Nature), strings.ToLower(s.LetterSize)
	for i := range s.Documents {
		s.Documents[i] = strings.ToLower(strings.TrimSpace(s.Documents[i]))
	}
	for i := range s.Items {
		it := &s.Items[i]
		trim(&it.Description, &it.HSCode, &it.Origin)
		it.Origin = strings.ToUpper(it.Origin)
		it.HSCode = strings.NewReplacer(".", "", " ", "").Replace(it.HSCode)
	}
}

var (
	rePhone = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)
	reEmail = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	reHS    = regexp.MustCompile(`^[0-9]{6,10}$`)
)

// validDescription mirrors the form's own rule: printable ASCII without a
// backtick, at least two characters, and not only digits and punctuation.
func validDescription(d string) bool {
	if len(d) < 2 {
		return false
	}
	letter := false
	for _, r := range d {
		if r < ' ' || r > '~' || r == '`' {
			return false
		}
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' {
			letter = true
		}
	}
	return letter
}

// Validate returns every problem at once, with the field it belongs to.
func (s *Shipment) Validate() []string {
	var errs []string
	bad := func(field, format string, a ...any) { errs = append(errs, field+": "+fmt.Sprintf(format, a...)) }
	need := func(field, v string) {
		if v == "" {
			bad(field, "is required")
		}
	}
	oneOf := func(field, v string, m map[string]string) {
		if _, ok := m[v]; !ok {
			bad(field, "%q is not one of %s", v, Keys(m))
		}
	}

	oneOf("service", s.Service, Services)
	oneOf("nature", s.Nature, Natures)
	if s.Service == "letter" {
		oneOf("letter_size", s.LetterSize, LetterSizes)
		if s.GrossWeightG > 2000 {
			bad("gross_weight_g", "a letter can weigh at most 2000 g")
		}
	} else if s.LetterSize != "" {
		bad("letter_size", "is only used with service \"letter\"")
	}
	if s.Nature == "other" {
		need("nature_other", s.NatureOther)
	} else if s.NatureOther != "" {
		bad("nature_other", "is only used with nature \"other\"")
	}
	for i, d := range s.Documents {
		oneOf(fmt.Sprintf("documents[%d]", i), d, Documents)
	}
	if s.GrossWeightG <= 0 {
		bad("gross_weight_g", "must be greater than 0")
	} else if s.GrossWeightG > 30000 {
		bad("gross_weight_g", "must be at most 30000 g")
	}

	toUS := s.Recipient.Country == "US"
	for _, x := range []struct {
		name string
		p    *Party
	}{{"sender", &s.Sender}, {"recipient", &s.Recipient}} {
		p, n := x.p, x.name
		need(n+".first_name", p.FirstName)
		need(n+".last_name", p.LastName)
		need(n+".postal_code", p.PostalCode)
		need(n+".street", p.Street)
		if p.Phone != "" && !rePhone.MatchString(p.Phone) {
			bad(n+".phone", "%q must be international, like +35799123456", p.Phone)
		}
		if len([]rune(p.TaxID)) > 50 {
			bad(n+".tax_id", "can be at most 50 characters")
		}
		if p.Email != "" && !reEmail.MatchString(p.Email) {
			bad(n+".email", "%q is not an email address", p.Email)
		}
	}
	if s.Sender.Country != "CY" {
		bad("sender.country", "the form only accepts senders in Cyprus (CY)")
	}
	need("sender.phone", s.Sender.Phone)
	if s.Service == "ems" || s.Service == "priority" || toUS {
		if s.Sender.Email == "" {
			bad("sender.email", "is required for EMS, priority and shipments to the US")
		}
	}

	r := &s.Recipient
	need("recipient.city", r.City)
	if _, ok := Countries[r.Country]; !ok {
		bad("recipient.country", "%q is not a known ISO code (see: cypost countries)", r.Country)
	}
	if n := len([]rune(strings.TrimSpace(r.FirstName + " " + r.LastName))); n > 35 {
		bad("recipient", "first and last name together are %d characters, the limit is 35", n)
	}
	if len([]rune(r.PostalCode)) > 10 {
		bad("recipient.postal_code", "can be at most 10 characters")
	}
	if s.Service == "priority" {
		if r.Email == "" || r.Phone == "" {
			bad("recipient", "priority needs both email and phone")
		}
	} else if r.Email == "" && r.Phone == "" {
		bad("recipient", "email or phone is required")
	}

	if len(s.Items) == 0 && !(s.Service == "letter" && s.Nature == "documents" && !toUS) {
		bad("items", "at least one item is required")
	}
	net, value := 0, 0.0
	for i, it := range s.Items {
		n := fmt.Sprintf("items[%d].", i)
		if !validDescription(it.Description) {
			bad(n+"description", "must be in English (plain Latin characters) and contain letters")
		}
		if len(it.Description) > 256 {
			bad(n+"description", "can be at most 256 characters")
		}
		if it.HSCode != "" && !reHS.MatchString(it.HSCode) {
			bad(n+"hs_code", "%q must be 6 to 10 digits", it.HSCode)
		}
		if _, ok := Countries[it.Origin]; !ok {
			bad(n+"origin", "%q is not a known ISO code", it.Origin)
		}
		if it.Quantity <= 0 {
			bad(n+"quantity", "must be greater than 0")
		}
		if !(it.UnitValueEUR > 0) || math.IsInf(it.UnitValueEUR, 0) {
			bad(n+"unit_value_eur", "must be greater than 0")
		} else if c := it.UnitValueEUR * 100; math.Abs(c-math.Round(c)) > 1e-6 {
			bad(n+"unit_value_eur", "can have at most 2 decimals")
		}
		if it.UnitWeightG <= 0 {
			bad(n+"unit_weight_g", "must be greater than 0")
		}
		net += it.UnitWeightG * it.Quantity
		value += it.UnitValueEUR * float64(it.Quantity)
	}
	if s.GrossWeightG > 0 && net > s.GrossWeightG {
		bad("gross_weight_g", "%d g is less than the items weigh together (%d g)", s.GrossWeightG, net)
	}
	if v := s.InsuredValueEUR; v < 0 || math.Abs(v*100-math.Round(v*100)) > 1e-6 {
		bad("insured_value_eur", "must be a positive amount with at most 2 decimals")
	} else if v > value+1e-6 {
		bad("insured_value_eur", "%.2f is more than the items are worth (%.2f)", v, value)
	}
	return errs
}
