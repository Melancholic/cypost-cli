// Package epost creates one shipment through the public guest form of Cyprus Post.
package epost

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"cypost/internal/chrome"
	"cypost/internal/shipment"
)

const FormURL = "https://epost.cypruspost.gov.cy/one-time-customer"

var (
	//go:embed fill.js
	fillJS string
	//go:embed create.js
	createJS string
	//go:embed label.js
	labelJS string
)

// ErrUnknown means Create was pressed but no clear answer came back: the
// shipment may exist. Retrying could create a duplicate.
var ErrUnknown = errors.New("the outcome is unknown")

type Quote struct {
	Product string   `json:"product"`
	Price   *float64 `json:"price_eur"`
	Options []string `json:"options"`
	Offered []struct {
		Name  string   `json:"name"`
		Price *float64 `json:"price_eur"`
	} `json:"offered_options"`
	Items []struct {
		Description string `json:"description"`
		HSCode      string `json:"hs_code"`
	} `json:"items"`
}

type Created struct {
	Barcode       string `json:"barcode" required:"true" doc:"The tracking number."`
	PostReference string `json:"post_reference" required:"true"`
	ValidUntil    string `json:"valid_until" required:"true"`
	LabelURL      string `json:"label_url,omitempty"`
	LabelError    string `json:"label_error,omitempty" doc:"The shipment exists, but its label could not be fetched."`
	Label         []byte `json:"-"`
}

type Config struct {
	URL   string
	Show  bool
	Flags []string
}

type place struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

func at(code string) place {
	c := shipment.Countries[code]
	return place{c.ID, c.Name}
}

func job(s *shipment.Shipment) map[string]any {
	docs := []string{}
	for _, d := range s.Documents {
		docs = append(docs, shipment.Documents[d])
	}
	items := []map[string]any{}
	for _, it := range s.Items {
		items = append(items, map[string]any{"description": it.Description, "hs_code": it.HSCode, "origin": at(it.Origin),
			"quantity": it.Quantity, "unit_value_eur": it.UnitValueEUR, "unit_weight_kg": float64(it.UnitWeightG) / 1000})
	}
	return map[string]any{
		"destination": at(s.Recipient.Country), "nature": shipment.Natures[s.Nature], "nature_other": s.NatureOther,
		"documents": docs, "gross_weight_kg": float64(s.GrossWeightG) / 1000,
		"service": shipment.Services[s.Service], "service_name": s.Service, "letter_size": shipment.LetterSizes[s.LetterSize],
		"options": append([]string{}, s.Options...), "insured_value_eur": s.InsuredValueEUR,
		"sender": s.Sender, "recipient": s.Recipient, "items": items,
	}
}

// Session is a filled form that has not been submitted.
type Session struct {
	tab   *chrome.Tab
	Quote Quote
}

func (s *Session) Close() { s.tab.Close() }

// Fill opens the form, enters everything and stops before Create.
func Fill(ctx context.Context, cfg Config, s *shipment.Shipment) (*Session, error) {
	tab, err := chrome.Open(ctx, cfg.Show, cfg.Flags...)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*Session, error) { tab.Close(); return nil, err }
	if err := tab.Navigate(ctx, cfg.URL); err != nil {
		return fail(err)
	}
	arg, err := json.Marshal(job(s))
	if err != nil {
		return fail(err)
	}
	var r struct {
		OK          bool
		Step, Error string
		Quote
	}
	if err := tab.Eval(ctx, fillJS+"("+string(arg)+")", &r); err != nil {
		return fail(err)
	}
	if !r.OK {
		return fail(fmt.Errorf("%s: %s", r.Step, r.Error))
	}
	return &Session{tab, r.Quote}, nil
}

// Check accepts the declarations and confirms the form would be sent, without pressing Create.
func (s *Session) Check(ctx context.Context) error {
	var problem string
	if err := s.tab.Eval(ctx, createJS+"(false)", &problem); err != nil {
		return err
	}
	if problem != "" {
		return errors.New(problem)
	}
	return nil
}

// Create accepts the declarations, presses Create once and waits for the answer.
func (s *Session) Create(ctx context.Context) (*Created, error) {
	var problem string
	if err := s.tab.Eval(ctx, createJS+"(true)", &problem); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnknown, err)
	}
	if problem != "" {
		return nil, errors.New(problem)
	}
	type state struct {
		Sent, Done bool
		Error      string
		Item       string
		Created
	}
	start := time.Now()
	for {
		var st state
		if err := s.tab.Eval(ctx, "window.__cypost", &st); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnknown, err)
		}
		switch {
		case st.Done:
			if st.Barcode == "" && st.PostReference == "" {
				return nil, fmt.Errorf("%w: the post office confirmed the shipment but sent no number", ErrUnknown)
			}
			s.label(ctx, st.Item, &st.Created)
			return &st.Created, nil
		case st.Error != "" && st.Sent:
			return nil, fmt.Errorf("%w: %s", ErrUnknown, st.Error)
		case st.Error != "":
			return nil, fmt.Errorf("the post office refused the shipment: %s", st.Error)
		case !st.Sent && time.Since(start) > 20*time.Second:
			return nil, errors.New("the form did not send the shipment")
		case time.Since(start) > 90*time.Second:
			return nil, fmt.Errorf("%w: no answer from the post office", ErrUnknown)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %v", ErrUnknown, ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// label never fails the run: the shipment already exists.
func (s *Session) label(ctx context.Context, item string, c *Created) {
	if item == "" {
		c.LabelError = "the post office sent no label ID"
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	arg, _ := json.Marshal(item)
	var r struct{ URL, PDF, Error string }
	if err := s.tab.Eval(ctx, labelJS+"("+string(arg)+")", &r); err != nil {
		c.LabelError = err.Error()
		return
	}
	c.LabelURL, c.LabelError = r.URL, r.Error
	if r.PDF != "" {
		b, err := base64.StdEncoding.DecodeString(r.PDF)
		if err != nil {
			c.LabelError = err.Error()
			return
		}
		c.Label = b
	}
}
