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
	"syscall"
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
  cypost server [--host H] [--port P]                     serve the HTTP API (see README)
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
	extra  *journal.Entry
	decl   bool // list the declarations, so a caller sees what --accept-declarations means
}

func (f *failure) Error() string { return f.msg }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, os.Args[1:], os.Stdin, os.Stdout)
	if err == nil {
		return
	}
	if errors.Is(err, flag.ErrHelp) {
		os.Exit(exitOK)
	}
	code, out := report(err)
	print(os.Stderr, out)
	os.Exit(code)
}

// errorBody is how every failure is reported: on standard error, and as the body of an HTTP error.
type errorBody struct {
	Error        string         `json:"error" required:"true"`
	ExitCode     int            `json:"exit_code" required:"true" enum:"error_exit_code" doc:"2 fix the input, 3 nothing was created (safe to retry), 4 the reference was already used, 5 the shipment may exist (do NOT retry before checking)."`
	Problems     []string       `json:"problems,omitempty" doc:"Every mistake in the input."`
	Existing     *journal.Entry `json:"existing,omitempty" doc:"The earlier run for this reference (exit codes 4 and 5)."`
	Declarations []declaration  `json:"declarations,omitempty" doc:"What accepting the declarations declares."`
}

// report turns an error into its exit code and the body that describes it.
func report(err error) (int, *errorBody) {
	f := &failure{code: exitFailed, msg: err.Error()}
	errors.As(err, &f)
	out := &errorBody{Error: f.msg, ExitCode: f.code, Problems: f.fields, Existing: f.extra}
	if f.decl {
		out.Declarations = declarations
	}
	return f.code, out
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
	case "server", "--server":
		return serve(ctx, args[1:], out)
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

// request is a parsed and validated command line.
type request struct {
	cmd                                string
	s                                  shipment.Shipment
	stdin                              bool // the shipment was read from standard input
	label                              string
	portrait, accept, force, show, dry bool
	maxPrice                           float64
	timeout                            time.Duration
}

func ship(ctx context.Context, cmd string, args []string, in io.Reader, out io.Writer) error {
	r, err := parse(cmd, args, in)
	if err != nil {
		return err
	}
	if cmd == "check" {
		return print(out, map[string]any{"valid": true, "shipment": r.s})
	}
	if cmd == "create" && !r.accept {
		// Ask only a person at a terminal: a program calling cypost must not hang on a question.
		f, ok := in.(*os.File)
		if !ok || r.stdin || !isTerminal(f) || !isTerminal(os.Stderr) {
			return needDeclarations()
		}
		if !declare(ctx, f, os.Stderr) {
			return &failure{code: exitInput, msg: "the declarations were not accepted; nothing was created"}
		}
		r.accept = true
	}
	if cmd == "create" && r.label != "" {
		if _, err := os.Stat(filepath.Dir(r.label)); err != nil {
			return &failure{code: exitInput, msg: fmt.Sprintf("the label folder does not exist: %v", err)}
		}
	}
	res, err := execute(ctx, r)
	if err != nil {
		return err
	}
	if c, ok := res.(*createResult); ok && r.label != "" && len(c.Label) > 0 {
		if err := os.WriteFile(r.label, c.Label, 0o600); err != nil {
			c.LabelError = err.Error()
		} else {
			c.LabelFile = r.label
		}
	}
	return print(out, res)
}

func needDeclarations() error {
	return &failure{code: exitInput, decl: true,
		msg: "creating a shipment needs --accept-declarations: by passing it you make the declarations below to Cyprus Post and accept its terms"}
}

// parse reads the flags and the input file, and checks the shipment offline.
func parse(cmd string, args []string, in io.Reader) (*request, error) {
	bad := func(format string, a ...any) error { return &failure{code: exitInput, msg: fmt.Sprintf(format, a...)} }

	r := &request{cmd: cmd}
	s := &r.s
	fs := flag.NewFlagSet("cypost "+cmd, flag.ContinueOnError)
	file := fs.String("f", "", "input `FILE`, JSON or Markdown; - is standard input")
	sender := fs.String("sender", "", "sender `FILE` (default: sender.json in the cypost folder)")
	fs.StringVar(&r.label, "label", "", "save the label PDF to `FILE`")
	fs.BoolVar(&r.portrait, "label-portrait", false, "put the label at the top of a portrait A4 page, horizontal\n(scaled to about 91% to fit the width)")
	fs.Float64Var(&r.maxPrice, "max-price", 0, "do not create if the price in `EUR` is higher")
	fs.BoolVar(&r.accept, "accept-declarations", false, "confirm that the data is correct, the contents are not prohibited\nand the terms of the service are accepted")
	fs.BoolVar(&r.force, "force", false, "ignore an earlier run with the same reference")
	fs.BoolVar(&r.show, "show", false, "show the browser window")
	fs.DurationVar(&r.timeout, "timeout", 4*time.Minute, "give up after this time")
	if cmd == "create" {
		fs.BoolVar(&r.dry, "dry-run", false, "do everything except pressing Create; nothing is created or recorded")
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
			return nil, err
		}
		return nil, bad("%v", err)
	}
	if fs.NArg() > 0 {
		return nil, bad("unexpected argument %q", fs.Arg(0))
	}

	if *file != "" {
		var data []byte
		var err error
		if r.stdin = *file == "-"; r.stdin {
			data, err = io.ReadAll(in)
		} else {
			data, err = os.ReadFile(*file)
		}
		if err != nil {
			return nil, bad("%v", err)
		}
		if err := shipment.Decode(data, s); err != nil {
			return nil, bad("cannot read the input: %v", err)
		}
	}
	for _, f := range late {
		if err := f(); err != nil {
			return nil, err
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
			return nil, bad("cannot read the sender file %s: %v", profile, err)
		}
		s.FillSender(p)
	} else if *sender != "" {
		return nil, bad("%v", err)
	}

	if problems := s.SplitAddress(); len(problems) > 0 {
		return nil, &failure{code: exitInput, msg: "the input is not valid", fields: problems}
	}
	s.Normalize()
	if problems := s.Validate(); len(problems) > 0 {
		return nil, &failure{code: exitInput, msg: "the input is not valid", fields: problems}
	}
	return r, nil
}

// createResult is the result of a create run. Label holds the PDF; the CLI saves it to a file,
// the server returns it base64-encoded in LabelPDF.
type createResult struct {
	Reference string `json:"reference" required:"true"`
	*epost.Created
	LabelFile string      `json:"label_file,omitempty" doc:"Command line only: where the label was saved."`
	LabelPDF  []byte      `json:"label_pdf_base64,omitempty" doc:"HTTP only: the label PDF."`
	Quote     epost.Quote `json:"quote" required:"true"`
	Warning   string      `json:"warning,omitempty" doc:"The shipment exists; something after it went wrong (journal, A4 placement)."`
}

type dryRun struct {
	DryRun    bool        `json:"dry_run" required:"true"`
	Reference string      `json:"reference" required:"true"`
	Quote     epost.Quote `json:"quote" required:"true"`
	LabelPDF  []byte      `json:"label_pdf_base64,omitempty" doc:"HTTP only: a sample label marked as not a shipment, for testing label handling."`
}

func (c *createResult) warn(msg string) { c.Warning = strings.TrimPrefix(c.Warning+"; ", "; ") + msg }

// execute runs a quote or create in the browser and returns what should be printed.
func execute(ctx context.Context, r *request) (any, error) {
	s := &r.s
	if r.cmd == "create" && !r.accept {
		return nil, needDeclarations()
	}
	bad := func(format string, a ...any) error { return &failure{code: exitInput, msg: fmt.Sprintf(format, a...)} }
	dir, dirErr := home()
	cfg := epost.Config{URL: epost.FormURL, Show: r.show, Flags: strings.Fields(os.Getenv("CYPOST_BROWSER_FLAGS"))}
	if u := os.Getenv("CYPOST_FORM_URL"); u != "" { // tests only
		cfg.URL = u
	}
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	if r.cmd == "quote" {
		f, err := epost.Fill(ctx, cfg, s)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return f.Quote, nil
	}

	if s.Reference == "" {
		return nil, bad("creating a shipment needs a reference, your own ID for it, so that it is never created twice")
	}
	if dirErr != nil {
		return nil, dirErr
	}
	dir = filepath.Join(dir, "created")
	var old *journal.Entry
	var err error
	if r.dry {
		old, err = journal.Lookup(dir, s.Reference)
	} else {
		old, err = journal.Claim(dir, s.Reference)
	}
	if err != nil {
		return nil, fmt.Errorf("cannot write the journal: %w", err)
	}
	if old != nil && !r.force {
		f := &failure{code: exitDuplicate, msg: fmt.Sprintf("reference %q was already created", s.Reference), extra: old}
		if old.Status != journal.Created {
			f.code = exitUnknown
			f.msg = fmt.Sprintf("an earlier run for %q did not finish cleanly, the shipment may exist; check before using --force", s.Reference)
		}
		return nil, f
	}

	// Nothing was created: free the reference, or put back what a forced run replaced.
	release := func(err error) error {
		if old != nil {
			return errors.Join(err, journal.Save(dir, *old))
		}
		return errors.Join(err, journal.Release(dir, s.Reference))
	}
	if r.dry {
		release = func(err error) error { return err }
	}
	if old != nil && !r.dry {
		if err := journal.Save(dir, journal.Entry{Reference: s.Reference, Status: journal.Running}); err != nil {
			return nil, fmt.Errorf("cannot write the journal: %w", err)
		}
	}
	f, err := epost.Fill(ctx, cfg, s)
	if err != nil {
		return nil, release(err)
	}
	defer f.Close()
	if r.maxPrice > 0 && (f.Quote.Price == nil || *f.Quote.Price > r.maxPrice) {
		got := "unknown"
		if f.Quote.Price != nil {
			got = fmt.Sprintf("%.2f EUR", *f.Quote.Price)
		}
		return nil, release(fmt.Errorf("the price is %s, the limit is %.2f EUR", got, r.maxPrice))
	}
	if r.dry {
		if err := f.Check(ctx); err != nil {
			return nil, err
		}
		return &dryRun{DryRun: true, Reference: s.Reference, Quote: f.Quote}, nil
	}
	c, err := f.Create(ctx)
	if errors.Is(err, epost.ErrUnknown) {
		return nil, errors.Join(&failure{code: exitUnknown, msg: err.Error() + "; do not retry before checking"},
			journal.Save(dir, journal.Entry{Reference: s.Reference, Status: journal.Unknown}))
	} else if err != nil {
		return nil, release(err)
	}

	// The shipment exists now: from here on problems are reported, never fatal.
	res := &createResult{Reference: s.Reference, Created: c, Quote: f.Quote}
	if err := journal.Save(dir, journal.Entry{Reference: s.Reference, Status: journal.Created, Barcode: c.Barcode, Post: c.PostReference}); err != nil {
		res.warn("the journal was not updated: " + err.Error())
	}
	if r.portrait && len(c.Label) > 0 {
		if b, err := pdf.Portrait(c.Label); err != nil {
			res.warn("the label is as it came, not placed on A4: " + err.Error())
		} else {
			c.Label = b
		}
	}
	return res, nil
}
