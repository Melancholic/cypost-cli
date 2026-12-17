package shipment

import (
	"strings"
	"testing"
)

func TestSplitAddress(t *testing.T) {
	for _, c := range []struct {
		name, text, country, first string
		want                       Party
	}{
		{name: "US as Etsy prints it", text: "Jane Q Doe\n12 Elm Street\nApt 3\nSPRINGFIELD, IL 62701\nUnited States",
			want: Party{FirstName: "Jane Q", LastName: "Doe", Country: "US", Street: "12 Elm Street Apt 3", City: "SPRINGFIELD", Region: "IL", PostalCode: "62701"}},
		{name: "UK postcode on its own line", text: "Tom Smith\nFlat 2\n10 High Road\nLONDON\nE1 6AN\nUnited Kingdom",
			want: Party{FirstName: "Tom", LastName: "Smith", Country: "GB", Street: "Flat 2 10 High Road", City: "LONDON", PostalCode: "E1 6AN"}},
		{name: "German order", text: "Anna Beispiel\nMusterstr. 5\n10115 Berlin\nGermany",
			want: Party{FirstName: "Anna", LastName: "Beispiel", Country: "DE", Street: "Musterstr. 5", City: "Berlin", PostalCode: "10115"}},
		{name: "province below the town", text: "Ana Ruiz\nCalle Mayor 1\n28013 Madrid\nMadrid\nSpain",
			want: Party{FirstName: "Ana", LastName: "Ruiz", Country: "ES", Street: "Calle Mayor 1", City: "Madrid", Region: "Madrid", PostalCode: "28013"}},
		{name: "Australian state without comma", text: "Sam Lee\n1 George St\nSYDNEY NSW 2000\nAustralia",
			want: Party{FirstName: "Sam", LastName: "Lee", Country: "AU", Street: "1 George St", City: "SYDNEY", Region: "NSW", PostalCode: "2000"}},
		{name: "no name or country lines when both are given", text: "12 Elm Street\nSPRINGFIELD, IL 62701", country: "us", first: "Jane",
			want: Party{FirstName: "Jane", LastName: "Doe", Country: "us", Street: "12 Elm Street", City: "SPRINGFIELD", Region: "IL", PostalCode: "62701"}},
		{name: "the given name line is dropped", text: "jane doe\n12 Elm Street\nSPRINGFIELD, IL 62701\nUSA", first: "Jane",
			want: Party{FirstName: "Jane", LastName: "Doe", Country: "US", Street: "12 Elm Street", City: "SPRINGFIELD", Region: "IL", PostalCode: "62701"}},
	} {
		s := Shipment{Recipient: Party{Address: c.text, Country: c.country}}
		if c.first != "" {
			s.Recipient.FirstName, s.Recipient.LastName = c.first, "Doe"
		}
		if e := s.SplitAddress(); len(e) > 0 {
			t.Errorf("%s: %v", c.name, e)
		} else if s.Recipient != c.want {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, s.Recipient, c.want)
		}
	}
}

func TestSplitAddressRefuses(t *testing.T) {
	for want, s := range map[string]Shipment{
		"not both":                {Recipient: Party{Address: "A B\n1 Elm St\nX, IL 62701\nUSA", Flat: "3"}},
		"not a country name":      {Recipient: Party{Address: "A B\n1 Elm St\nX, IL 62701"}},
		"but country is DE":       {Recipient: Party{Address: "A B\n1 Elm St\nX, IL 62701\nUSA", Country: "DE"}},
		"cannot find the postal":  {Recipient: Party{Address: "A B\n1 Elm St\nSpringfield\nUSA"}},
		"only the recipient":      {Sender: Party{Address: "x"}},
		"town above the postal c": {Recipient: Party{Address: "A B\n1 Elm St\nE1 6AN\nUK"}},
	} {
		if got := strings.Join(s.SplitAddress(), "; "); !strings.Contains(got, want) {
			t.Errorf("want %q, got %q", want, got)
		}
	}
}

func TestMarkdownAddress(t *testing.T) {
	var s Shipment
	md := "- service: parcel\n## Recipient\n- address:\n  Jane Doe\n  12 Elm Street\n\n  SPRINGFIELD, IL 62701\n- email: j@d.us\n"
	if err := Decode([]byte(md), &s); err == nil {
		t.Fatal("a blank line must end the address block, leaving an unindented-looking line behind")
	}
	md = "- service: parcel\n## Recipient\n- address:\n  Jane Doe\n  12 Elm Street\n  SPRINGFIELD, IL 62701\n  United States\n- email: j@d.us\n"
	if err := Decode([]byte(md), &s); err != nil {
		t.Fatal(err)
	}
	if want := "Jane Doe\n12 Elm Street\nSPRINGFIELD, IL 62701\nUnited States"; s.Recipient.Address != want || s.Recipient.Email != "j@d.us" {
		t.Fatalf("%q %q", s.Recipient.Address, s.Recipient.Email)
	}
}
