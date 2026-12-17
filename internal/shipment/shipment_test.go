package shipment

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func load(t *testing.T, name string) Shipment {
	t.Helper()
	b, err := os.ReadFile("../../examples/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var s Shipment
	if err := Decode(b, &s); err != nil {
		t.Fatal(err)
	}
	s.FillSender(Party{FirstName: "A", LastName: "B", Phone: "+357 99 000000", Email: "a@b.cy", PostalCode: "1010", Street: "Ariadnis"})
	s.Normalize()
	return s
}

func TestBothFormatsAreEqual(t *testing.T) {
	if a, b := load(t, "order.json"), load(t, "order.md"); !reflect.DeepEqual(a, b) {
		t.Fatalf("%+v\n%+v", a, b)
	}
}

func TestStrictInput(t *testing.T) {
	for _, in := range []string{`{"servce":"parcel"}`, `{} {}`, "- servce: parcel", "- service: a\n- service: b", "## Buyer", "free text",
		"## Items\n| description | quantity |\n|---|---|\n| x | two |"} {
		if err := Decode([]byte(in), &Shipment{}); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
}

func TestValidate(t *testing.T) {
	ok := load(t, "order.json")
	if e := ok.Validate(); len(e) > 0 {
		t.Fatal(e)
	}
	for want, change := range map[string]func(*Shipment){
		"limit is 35":                func(s *Shipment) { s.Recipient.LastName = strings.Repeat("x", 35) },
		"email or phone is required": func(s *Shipment) { s.Recipient.Email = "" },
		"must be in English":         func(s *Shipment) { s.Items[0].Description = "Подставка" },
		"is less than the items":     func(s *Shipment) { s.GrossWeightG = 100 },
		"at most 2000 g":             func(s *Shipment) { s.GrossWeightG = 2001 },
		"at most 2 decimals":         func(s *Shipment) { s.Items[0].UnitValueEUR = 1.005 },
		"more than the items are":    func(s *Shipment) { s.InsuredValueEUR = 20 },
		"not a known ISO code":       func(s *Shipment) { s.Recipient.Country = "UK" },
		"senders in Cyprus":          func(s *Shipment) { s.Sender.Country = "DE" },
		"at most 50 characters":      func(s *Shipment) { s.Sender.TaxID = strings.Repeat("1", 51) },
	} {
		s := load(t, "order.json")
		change(&s)
		if got := strings.Join(s.Validate(), "; "); !strings.Contains(got, want) {
			t.Errorf("want %q, got %q", want, got)
		}
	}
}
