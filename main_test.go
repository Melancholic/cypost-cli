package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"cypost/internal/chrome"
)

// site plays the post office. answer decides what pressing Create returns.
func site(t *testing.T, answer http.HandlerFunc) *atomic.Int32 {
	t.Helper()
	if _, err := chrome.Find(); err != nil {
		t.Skip(err)
	}
	var creates atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			io.WriteString(w, "{}")
			return
		}
		http.ServeFile(w, r, "testdata/form.html")
	})
	mux.HandleFunc("/jquery.js", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "testdata/jquery-3.7.1.min.js")
	})
	mux.HandleFunc("/OneTimeCustomer/CreateCustomsDeclaration", func(w http.ResponseWriter, r *http.Request) {
		creates.Add(1)
		r.ParseForm()
		if r.Form.Get("AC_ADDRESSEE_LAST_NAME") != "Example" || r.Form.Get("TERMS") != "true" || r.Form.Get("BL_ADD_ITEM_TO_CART") != "" {
			t.Errorf("unexpected form: %v", r.Form)
		}
		answer(w, r)
	})
	mux.HandleFunc("/ReportViewer/BuildReportURL", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"redirectUrl":"/viewer"}`)
	})
	mux.HandleFunc("/viewer", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<script>jQuery('#reportViewer').telerik_ReportViewer({"serviceUrl":"/api/reports","reportSource":{"report":"{\"ReportName\":\"Label\",\"Parameters\":{\"item\":\"g-1\"}}"}});</script>`)
	})
	// A stand-in for the Telerik Reporting REST service behind the real label viewer.
	mux.HandleFunc("POST /api/reports/clients", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"clientId":"c1"}`)
	})
	mux.HandleFunc("POST /api/reports/clients/c1/instances", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Report string }
		json.NewDecoder(r.Body).Decode(&b)
		if !strings.Contains(b.Report, `"item":"g-1"`) {
			t.Errorf("label report: %q", b.Report)
		}
		io.WriteString(w, `{"instanceId":"i1"}`)
	})
	mux.HandleFunc("POST /api/reports/clients/c1/instances/i1/documents", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Format string }
		json.NewDecoder(r.Body).Decode(&b)
		if b.Format != "PDF" {
			t.Errorf("label format: %q", b.Format)
		}
		io.WriteString(w, `{"documentId":"d1"}`)
	})
	mux.HandleFunc("GET /api/reports/clients/c1/instances/i1/documents/d1/info", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"documentReady":true}`)
	})
	mux.HandleFunc("GET /api/reports/clients/c1/instances/i1/documents/d1", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "%PDF-1.4 label")
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("CYPOST_FORM_URL", srv.URL+"/one-time-customer")
	t.Setenv("CYPOST_HOME", t.TempDir())
	if os.Geteuid() == 0 {
		t.Setenv("CYPOST_BROWSER_FLAGS", "--no-sandbox")
	}
	return &creates
}

func cypost(args ...string) (string, int, error) {
	var out bytes.Buffer
	err := run(context.Background(), args, strings.NewReader(""), &out)
	if err == nil {
		return out.String(), 0, nil
	}
	code := exitFailed
	var f *failure
	if errors.As(err, &f) {
		code = f.code
	}
	return out.String(), code, err
}

func created(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, `{"success":true,"referenceNumber":"777","generatedBarcode":"RR123456789CY","dateUntil":"Valid Until: 14/01/2027 05:07:39","ItemGuid":"g-1"}`)
}

var order = []string{"-f", "examples/order.json", "--sender", "examples/sender.json"}

func with(cmd string, extra ...string) []string {
	return append(append([]string{cmd}, order...), extra...)
}

func TestCreate(t *testing.T) {
	creates := site(t, created)
	pdf := filepath.Join(t.TempDir(), "label.pdf")
	out, code, err := cypost(with("create", "--accept-declarations", "--label", pdf)...)
	if code != 0 || !strings.Contains(out, `"barcode": "RR123456789CY"`) || !strings.Contains(out, `"price_eur": 6.65`) || !strings.Contains(out, `"valid_until": "14/01/2027 05:07:39"`) {
		t.Fatal(code, err, out)
	}
	if b, _ := os.ReadFile(pdf); string(b) != "%PDF-1.4 label" {
		t.Fatalf("label: %q\n%s", b, out)
	}
	if _, code, _ = cypost(with("create", "--accept-declarations")...); code != exitDuplicate || creates.Load() != 1 {
		t.Fatal("the second run must be refused:", code, creates.Load())
	}
}

func TestQuoteCreatesNothing(t *testing.T) {
	creates := site(t, created)
	if out, code, err := cypost(with("quote")...); code != 0 || creates.Load() != 0 || !strings.Contains(out, "6.65") {
		t.Fatal(code, err, out, creates.Load())
	}
}

func TestDeclarationsAreRequired(t *testing.T) {
	creates := site(t, created)
	_, code, err := cypost(with("create")...)
	var f *failure
	if code != exitInput || creates.Load() != 0 || !errors.As(err, &f) || !f.decl {
		t.Fatal(code, creates.Load(), err)
	}
}

func TestRefusalCanBeRetried(t *testing.T) {
	n := 0
	site(t, func(w http.ResponseWriter, r *http.Request) {
		if n++; n == 1 {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"success":false,"message":"Bad postcode"}`)
			return
		}
		created(w, r)
	})
	if _, code, err := cypost(with("create", "--accept-declarations")...); code != exitFailed || !strings.Contains(err.Error(), "Bad postcode") {
		t.Fatal(code, err)
	}
	if _, code, err := cypost(with("create", "--accept-declarations")...); code != 0 {
		t.Fatal(code, err)
	}
}

func TestBrokenAnswerIsNotRetried(t *testing.T) {
	creates := site(t, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "oops", 500) })
	for i := 0; i < 2; i++ {
		if _, code, err := cypost(with("create", "--accept-declarations")...); code != exitUnknown {
			t.Fatal(code, err)
		}
	}
	if creates.Load() != 1 {
		t.Fatal("sent", creates.Load(), "times")
	}
}

func TestLimitsAndMandatoryInsurance(t *testing.T) {
	creates := site(t, created)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--max-price", "5"}, "the limit is 5.00"},
		{[]string{"--sender-street", "Nowhere", "--sender-postal-code", "1010"}, "is not listed for 1010"},
		{[]string{"--options", "Teleport"}, `"Recorded Delivery"`},
	} {
		if _, code, err := cypost(with("create", append(c.args, "--accept-declarations")...)...); code != exitFailed || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %d %v", c.args, code, err)
		}
	}
	parcel := strings.NewReplacer(`"service": "letter",`, `"service": "parcel",`, "\n  \"letter_size\": \"irregular\",", "")
	b, _ := os.ReadFile("examples/order.json")
	p := filepath.Join(t.TempDir(), "p.json")
	os.WriteFile(p, []byte(parcel.Replace(string(b))), 0o600)
	args := []string{"quote", "-f", p, "--sender", "examples/sender.json"}
	if _, code, err := cypost(args...); code != exitFailed || !strings.Contains(err.Error(), "insurance is mandatory") {
		t.Error(code, err)
	}
	if _, code, err := cypost(append(args, "--insured-value-eur", "15.5")...); code != 0 {
		t.Error(code, err)
	}
	if creates.Load() != 0 {
		t.Error("something was created")
	}
}

func TestDryRunCreatesNothing(t *testing.T) {
	creates := site(t, created)
	for i := 0; i < 2; i++ {
		out, code, err := cypost(with("create", "--accept-declarations", "--dry-run")...)
		if code != 0 || creates.Load() != 0 || !strings.Contains(out, `"dry_run": true`) || !strings.Contains(out, "6.65") {
			t.Fatal(code, err, out, creates.Load())
		}
	}
	if _, code, err := cypost(with("create", "--accept-declarations")...); code != 0 || creates.Load() != 1 {
		t.Fatal("a dry run must not reserve the reference:", code, err)
	}
	if _, code, _ := cypost(with("create", "--accept-declarations", "--dry-run")...); code != exitDuplicate {
		t.Fatal("a dry run must report a used reference:", code)
	}
	if _, code, _ := cypost(with("quote", "--dry-run")...); code != exitInput {
		t.Fatal("--dry-run belongs to create only:", code)
	}
}

func TestAddressText(t *testing.T) {
	t.Setenv("CYPOST_HOME", t.TempDir())
	md := filepath.Join(t.TempDir(), "order.md")
	os.WriteFile(md, []byte("- service: letter\n- letter_size: small\n- nature: documents\n- gross_weight_g: 20\n## Recipient\n- email: j@d.us\n"), 0o600)
	out, code, err := cypost("check", "-f", md, "--sender", "examples/sender.json",
		"--recipient-address", "Anna Beispiel\nMusterstr. 5\nHinterhaus\n10115 Berlin\nGermany")
	if code != 0 || !strings.Contains(out, `"street": "Musterstr. 5 Hinterhaus"`) || !strings.Contains(out, `"postal_code": "10115"`) || strings.Contains(out, `"address"`) {
		t.Fatal(code, err, out)
	}
	if _, code, _ := cypost(with("check", "--recipient-address", "Jane Doe\n12 Elm Street\nSPRINGFIELD, IL 62701\nUSA")...); code != exitInput {
		t.Fatal("an address both as text and as fields must be refused:", code)
	}
}

func TestVersion(t *testing.T) {
	if out, code, _ := cypost("version"); code != 0 || out != "dev\n" {
		t.Fatalf("%d %q", code, out)
	}
}
