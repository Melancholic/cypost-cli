// Command cypost registers a shipment with Cyprus Post and prints the tracking number.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"cypost/internal/epost"
	"cypost/internal/journal"
	"cypost/internal/pdf"
	"cypost/internal/shipment"
)

// version is set from the git tag when a release is built: -ldflags "-X main.version=v1.2.3".
var version = "dev"

// Exit codes are part of the interface: callers decide by them whether to retry.
const (
	exitOK        = 0
	exitInput     = 2 // fix the input; nothing was sent
	exitFailed    = 3 // nothing was created; safe to retry
	exitDuplicate = 4 // this reference was already used
	exitUnknown   = 5 // may have been created: do NOT retry automatically
)

const usage = `cypost - register a shipment with Cyprus Post

  cypost create [-f FILE] [flags] --accept-declarations   create it, print the tracking number
                add --dry-run to stop just before pressing Create
  cypost quote  [-f FILE] [flags]                         fill the form, print the price, create nothing
  cypost check  [-f FILE] [flags]                         check the input offline
  cypost countries                                        list country codes
  cypost version                                          print the version

FILE is JSON or Markdown; "-" reads standard input. Flags override the file.
Results are JSON on standard output, errors are JSON on standard error.
Run "cypost create -h" for all flags.

Exit codes: 0 done, 2 bad input, 3 not created, 4 already created, 5 unknown (do not retry)
`

type failure struct {
	code   int
	msg    string
	fields []string
	extra  any
	decl   bool // list the declarations, so a caller sees what --accept-declarations means
}

func (f *failure) Error() string { return f.msg }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := run(ctx, os.Args[1:], os.Stdin, os.Stdout)
	if err == nil {
		return
	}
	if errors.Is(err, flag.ErrHelp) {
		os.Exit(exitOK)
	}
	f := &failure{code: exitFailed, msg: err.Error()}
	errors.As(err, &f)
	out := map[string]any{"error": f.msg, "exit_code": f.code}
	if len(f.fields) > 0 {
		out["problems"] = f.fields
	}
	if f.extra != nil {
		out["existing"] = f.extra
	}
	if f.decl {
		out["declarations"] = declarations
	}
	print(os.Stderr, out)
	os.Exit(f.code)
}

func print(w io.Writer, v any) error {
	e := json.NewEncoder(w)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	return e.Encode(v)
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(out, usage)
		return nil
	}
	switch args[0] {
	case "create", "quote", "check":
		return ship(ctx, args[0], args[1:], in, out)
	case "countries":
		codes := make([]string, 0, len(shipment.Countries))
		for c := range shipment.Countries {
			codes = append(codes, c)
		}
		sort.Strings(codes)
		for _, c := range codes {
			fmt.Fprintf(out, "%s  %s\n", c, shipment.Countries[c].Name)
		}
		return nil
	case "version", "--version":
		fmt.Fprintln(out, version)
		return nil
	case "help", "-h", "--help":
		fmt.Fprint(out, usage)
		return nil
	}
	return &failure{code: exitInput, msg: fmt.Sprintf("unknown command %q, run: cypost help", args[0])}
}

func home() (string, error) {
	if d := os.Getenv("CYPOST_HOME"); d != "" {
		return d, nil
	}
	d, err := os.UserConfigDir()
	return filepath.Join(d, "cypost"), err
}

func ship(ctx context.Context, cmd string, args []string, in io.Reader, out io.Writer) error {
	bad := func(format string, a ...any) error { return &failure{code: exitInput, msg: fmt.Sprintf(format, a...)} }

	var s shipment.Shipment
	fs := flag.NewFlagSet("cypost "+cmd, flag.ContinueOnError)
	file := fs.String("f", "", "input `FILE`, JSON or Markdown; - is standard input")
	sender := fs.String("sender", "", "sender `FILE` (default: sender.json in the cypost folder)")
	label := fs.String("label", "", "save the label PDF to `FILE`")
	portrait := fs.Bool("label-portrait", false, "put the label at the top of a portrait A4 page, horizontal\n(scaled to about 91% to fit the width)")
	maxPrice := fs.Float64("max-price", 0, "do not create if the price in `EUR` is higher")
	accept := fs.Bool("accept-declarations", false, "confirm that the data is correct, the contents are not prohibited\nand the terms of the service are accepted")
	force := fs.Bool("force", false, "ignore an earlier run with the same reference")
	show := fs.Bool("show", false, "show the browser window")
	timeout := fs.Duration("timeout", 4*time.Minute, "give up after this time")
	dry := new(bool)
	if cmd == "create" {
		fs.BoolVar(dry, "dry-run", false, "do everything except pressing Create; nothing is created or recorded")
	}

	// Each flag is applied after the file has been read, so it always wins.
	var late []func() error
	str := func(name string, p *string, help string) {
		fs.Func(name, help, func(v string) error { late = append(late, func() error { *p = v; return nil }); return nil })
	}
	num := func(name string, p *int, help string) {
		fs.Func(name, help, func(v string) error {
			n, err := strconv.Atoi(v)
			late = append(late, func() error { *p = n; return nil })
			return err
		})
	}
	list := func(name string, p *[]string, help string) {
		fs.Func(name, help, func(v string) error {
			late = append(late, func() error { *p = shipment.SplitList(v); return nil })
			return nil
		})
	}
	str("reference", &s.Reference, "your own `ID`, protects against creating it twice")
	str("service", &s.Service, shipment.Keys(shipment.Services))
	str("letter-size", &s.LetterSize, shipment.Keys(shipment.LetterSizes))
	str("nature", &s.Nature, shipment.Keys(shipment.Natures))
	str("nature-other", &s.NatureOther, "explanation for nature \"other\"")
	num("gross-weight-g", &s.GrossWeightG, "weight with packaging in `GRAMS`")
	list("options", &s.Options, "postal options by name, comma-separated")
	list("documents", &s.Documents, shipment.Keys(shipment.Documents))
	fs.Func("insured-value-eur", "insure for this amount in `EUR`", func(v string) error {
		f, err := strconv.ParseFloat(v, 64)
		late = append(late, func() error { s.InsuredValueEUR = f; return nil })
		return err
	})
	for _, x := range []struct {
		prefix string
		p      *shipment.Party
	}{{"recipient-", &s.Recipient}, {"sender-", &s.Sender}} {
		p := x.p
		str(x.prefix+"first-name", &p.FirstName, "first name")
		str(x.prefix+"last-name", &p.LastName, "last name")
		str(x.prefix+"company", &p.Company, "company")
		str(x.prefix+"tax-id", &p.TaxID, "tax or VAT number")
		str(x.prefix+"email", &p.Email, "email")
		str(x.prefix+"phone", &p.Phone, "phone, like +35799123456")
		str(x.prefix+"country", &p.Country, "ISO country `CODE`")
		str(x.prefix+"postal-code", &p.PostalCode, "postal code")
		str(x.prefix+"city", &p.City, "city")
		str(x.prefix+"region", &p.Region, "state or district")
		str(x.prefix+"street", &p.Street, "street")
		str(x.prefix+"number", &p.Number, "house number")
		str(x.prefix+"flat", &p.Flat, "flat or office")
		str(x.prefix+"building", &p.Building, "building")
	}
	str("recipient-address", &s.Recipient.Address, "the recipient's whole address as text, one item per line;\ncypost splits it into the fields")
	var items []shipment.Item
	fs.Func("item", "repeatable `JSON`, replaces the items of the file:\n{\"description\":\"Phone stand\",\"origin\":\"CY\",\"quantity\":1,\"unit_value_eur\":15,\"unit_weight_g\":200}", func(v string) error {
		var it shipment.Item
		d := json.NewDecoder(strings.NewReader(v))
		d.DisallowUnknownFields()
		if err := d.Decode(&it); err != nil {
			return err
		}
		items = append(items, it)
		return nil
	})
	fs.SetOutput(os.Stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return bad("%v", err)
	}
	if fs.NArg() > 0 {
		return bad("unexpected argument %q", fs.Arg(0))
	}

	if *file != "" {
		var data []byte
		var err error
		if *file == "-" {
			data, err = io.ReadAll(in)
		} else {
			data, err = os.ReadFile(*file)
		}
		if err != nil {
			return bad("%v", err)
		}
		if err := shipment.Decode(data, &s); err != nil {
			return bad("cannot read the input: %v", err)
		}
	}
	for _, f := range late {
		if err := f(); err != nil {
			return err
		}
	}
	if items != nil {
		s.Items = items
	}

	dir, dirErr := home()
	profile := *sender
	if profile == "" && dirErr == nil {
		profile = filepath.Join(dir, "sender.json")
	}
	if b, err := os.ReadFile(profile); err == nil {
		var p shipment.Party
		d := json.NewDecoder(strings.NewReader(string(b)))
		d.DisallowUnknownFields()
		if err := d.Decode(&p); err != nil {
			return bad("cannot read the sender file %s: %v", profile, err)
		}
		s.FillSender(p)
	} else if *sender != "" {
		return bad("%v", err)
	}

	if problems := s.SplitAddress(); len(problems) > 0 {
		return &failure{code: exitInput, msg: "the input is not valid", fields: problems}
	}
	s.Normalize()
	if problems := s.Validate(); len(problems) > 0 {
		return &failure{code: exitInput, msg: "the input is not valid", fields: problems}
	}
	if cmd == "check" {
		return print(out, map[string]any{"valid": true, "shipment": s})
	}

	if cmd == "create" && !*accept {
		// Ask only a person at a terminal: a program calling cypost must not hang on a question.
		f, ok := in.(*os.File)
		if !ok || *file == "-" || !isTerminal(f) || !isTerminal(os.Stderr) {
			return &failure{code: exitInput, decl: true,
				msg: "creating a shipment needs --accept-declarations: by passing it you make the declarations below to Cyprus Post and accept its terms"}
		}
		if !declare(ctx, f, os.Stderr) {
			return bad("the declarations were not accepted; nothing was created")
		}
	}
	cfg := epost.Config{URL: epost.FormURL, Show: *show, Flags: strings.Fields(os.Getenv("CYPOST_BROWSER_FLAGS"))}
	if u := os.Getenv("CYPOST_FORM_URL"); u != "" { // tests only
		cfg.URL = u
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	if cmd == "quote" {
		f, err := epost.Fill(ctx, cfg, &s)
		if err != nil {
			return err
		}
		defer f.Close()
		return print(out, f.Quote)
	}

	if *label != "" {
		if _, err := os.Stat(filepath.Dir(*label)); err != nil {
			return bad("the label folder does not exist: %v", err)
		}
	}
	if s.Reference == "" {
		return bad("creating a shipment needs a reference, your own ID for it, so that it is never created twice")
	}
	if dirErr != nil {
		return dirErr
	}
	dir = filepath.Join(dir, "created")
	var old *journal.Entry
	var err error
	if *dry {
		old, err = journal.Lookup(dir, s.Reference)
	} else {
		old, err = journal.Claim(dir, s.Reference)
	}
	if err != nil {
		return fmt.Errorf("cannot write the journal: %w", err)
	}
	if old != nil && !*force {
		f := &failure{code: exitDuplicate, msg: fmt.Sprintf("reference %q was already created", s.Reference), extra: old}
		if old.Status != journal.Created {
			f.code = exitUnknown
			f.msg = fmt.Sprintf("an earlier run for %q did not finish cleanly, the shipment may exist; check before using --force", s.Reference)
		}
		return f
	}

	// Nothing was created: free the reference, or put back what a forced run replaced.
	release := func(err error) error {
		if old != nil {
			return errors.Join(err, journal.Save(dir, *old))
		}
		return errors.Join(err, journal.Release(dir, s.Reference))
	}
	if *dry {
		release = func(err error) error { return err }
	}
	if old != nil && !*dry {
		if err := journal.Save(dir, journal.Entry{Reference: s.Reference, Status: journal.Running}); err != nil {
			return fmt.Errorf("cannot write the journal: %w", err)
		}
	}
	f, err := epost.Fill(ctx, cfg, &s)
	if err != nil {
		return release(err)
	}
	defer f.Close()
	if *maxPrice > 0 && (f.Quote.Price == nil || *f.Quote.Price > *maxPrice) {
		got := "unknown"
		if f.Quote.Price != nil {
			got = fmt.Sprintf("%.2f EUR", *f.Quote.Price)
		}
		return release(fmt.Errorf("the price is %s, the limit is %.2f EUR", got, *maxPrice))
	}
	if *dry {
		if err := f.Check(ctx); err != nil {
			return err
		}
		return print(out, map[string]any{"dry_run": true, "reference": s.Reference, "quote": f.Quote})
	}
	c, err := f.Create(ctx)
	if errors.Is(err, epost.ErrUnknown) {
		return errors.Join(&failure{code: exitUnknown, msg: err.Error() + "; do not retry before checking"},
			journal.Save(dir, journal.Entry{Reference: s.Reference, Status: journal.Unknown}))
	} else if err != nil {
		return release(err)
	}

	// The shipment exists now: from here on problems are reported, never fatal.
	res := struct {
		Reference string `json:"reference"`
		*epost.Created
		LabelFile string      `json:"label_file,omitempty"`
		Quote     epost.Quote `json:"quote"`
		Warning   string      `json:"warning,omitempty"`
	}{Reference: s.Reference, Created: c, Quote: f.Quote}
	if err := journal.Save(dir, journal.Entry{Reference: s.Reference, Status: journal.Created, Barcode: c.Barcode, Post: c.PostReference}); err != nil {
		res.Warning = "the journal was not updated: " + err.Error()
	}
	if *label != "" && len(c.Label) > 0 {
		if *portrait {
			if b, err := pdf.Portrait(c.Label); err != nil {
				res.Warning = strings.TrimPrefix(res.Warning+"; ", "; ") + "the label was saved as it came, not placed on A4: " + err.Error()
			} else {
				c.Label = b
			}
		}
		if err := os.WriteFile(*label, c.Label, 0o600); err != nil {
			c.LabelError = err.Error()
		} else {
			res.LabelFile = *label
		}
	}
	return print(out, res)
}
