package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func api(t *testing.T, cfg serverConfig) (*httptest.Server, *server) {
	t.Helper()
	if cfg.workers == 0 {
		cfg.workers = 1
	}
	if cfg.timeout == 0 {
		cfg.timeout = time.Minute
	}
	if cfg.jobTTL == 0 {
		cfg.jobTTL = time.Hour
	}
	s := newServer(cfg)
	hs := httptest.NewServer(s.routes())
	t.Cleanup(func() { s.stop(); hs.Close(); s.jobs.Wait() })
	return hs, s
}

func call(t *testing.T, method, url, body string, auth ...string) (int, map[string]any, http.Header) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if len(auth) == 2 {
		req.SetBasicAuth(auth[0], auth[1])
	} else if len(auth) == 1 {
		req.Header.Set("Authorization", "Bearer "+auth[0])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	b, _ := io.ReadAll(resp.Body)
	json.Unmarshal(b, &m)
	return resp.StatusCode, m, resp.Header
}

func orderJSON(t *testing.T, reference string) string {
	t.Helper()
	b, err := os.ReadFile("examples/order.json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	json.Unmarshal(b, &m)
	m["reference"] = reference
	s, _ := os.ReadFile("examples/sender.json")
	var sender map[string]any
	json.Unmarshal(s, &sender)
	m["sender"] = sender
	out, _ := json.Marshal(m)
	return string(out)
}

func TestParseRate(t *testing.T) {
	for in, want := range map[string]time.Duration{"5/day": 24 * time.Hour, "2/hour": time.Hour, "3/90m": 90 * time.Minute} {
		l, err := parseRate(in)
		if err != nil || l.per != want {
			t.Errorf("%s: %v %v", in, l, err)
		}
	}
	if l, err := parseRate("off"); l != nil || err != nil {
		t.Error("off:", l, err)
	}
	for _, in := range []string{"5", "x/day", "0/day", "5/week", "5/-1h"} {
		if _, err := parseRate(in); err == nil {
			t.Error("accepted", in)
		}
	}
}

func TestLimiterWindow(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := &limiter{n: 2, per: time.Hour, now: func() time.Time { return now }}
	l.take()
	now = now.Add(10 * time.Minute)
	l.take()
	if ok, wait := l.take(); ok || wait != 50*time.Minute {
		t.Fatal(ok, wait)
	}
	now = now.Add(50 * time.Minute)
	if ok, _ := l.take(); !ok {
		t.Fatal("the first request should have left the window")
	}
}

func TestServerAuth(t *testing.T) {
	t.Setenv("CYPOST_HOME", t.TempDir())
	hs, _ := api(t, serverConfig{user: "u", password: "p", token: "tok"})
	if code, _, h := call(t, "GET", hs.URL+"/v1/jobs/x", ""); code != 401 || h.Get("WWW-Authenticate") == "" {
		t.Fatal("no credentials:", code)
	}
	if code, _, _ := call(t, "GET", hs.URL+"/v1/jobs/x", "", "u", "wrong"); code != 401 {
		t.Fatal("wrong password:", code)
	}
	if code, _, _ := call(t, "GET", hs.URL+"/v1/jobs/x", "", "nope"); code != 401 {
		t.Fatal("wrong token:", code)
	}
	if code, _, _ := call(t, "GET", hs.URL+"/v1/jobs/x", "", "u", "p"); code != 404 {
		t.Fatal("basic auth:", code)
	}
	if code, _, _ := call(t, "GET", hs.URL+"/v1/jobs/x", "", "tok"); code != 404 {
		t.Fatal("token:", code)
	}
	if code, _, _ := call(t, "GET", hs.URL+"/healthz", ""); code != 200 {
		t.Fatal("health check needs no login:", code)
	}
}

func TestServerRefusesBadInputWithoutUsingTheLimit(t *testing.T) {
	t.Setenv("CYPOST_HOME", t.TempDir())
	l, _ := parseRate("1/day")
	hs, _ := api(t, serverConfig{limit: l})
	order := orderJSON(t, "A-1")
	for _, c := range []struct{ query, body, want string }{
		{"", order, "accept_declarations=true"},
		{"?accept_declarations=true&color=red", order, `"color"`},
		{"?accept_declarations=maybe", order, "true or false"},
		{"?accept_declarations=true", `{"service":"teleport"}`, "not valid"},
		{"?accept_declarations=true", `{"servise":"letter"}`, "unknown field"},
		{"?accept_declarations=true", orderJSON(t, ""), "needs a reference"},
	} {
		code, m, _ := call(t, "POST", hs.URL+"/v1/shipments"+c.query, c.body)
		if code != 400 || m["exit_code"] != float64(exitInput) || !strings.Contains(m["error"].(string)+strings.Join(strs(m["problems"]), " "), c.want) {
			t.Errorf("%s: %d %v", c.query, code, m)
		}
	}
	if !strings.Contains(func() string {
		_, m, _ := call(t, "POST", hs.URL+"/v1/shipments", order)
		b, _ := json.Marshal(m)
		return string(b)
	}(), "declarations") {
		t.Error("the declarations must be listed")
	}
	if ok, _ := l.take(); !ok {
		t.Error("bad input used up the rate limit")
	}
}

func strs(v any) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			out = append(out, x.(string))
		}
	}
	return out
}

func TestServerCreate(t *testing.T) {
	creates := site(t, created)
	l, _ := parseRate("2/day")
	var logged []string
	var mu sync.Mutex
	logf := func(format string, a ...any) {
		mu.Lock()
		logged = append(logged, fmt.Sprintf(format, a...))
		mu.Unlock()
	}
	hs, _ := api(t, serverConfig{limit: l, logf: logf})
	code, m, _ := call(t, "POST", hs.URL+"/v1/shipments?accept_declarations=true", orderJSON(t, "A-1"))
	if code != 200 || m["barcode"] != "RR123456789CY" {
		t.Fatal(code, m)
	}
	mu.Lock()
	all := strings.Join(logged, "\n")
	mu.Unlock()
	if url, _ := m["label_url"].(string); url == "" || !strings.Contains(all, "barcode RR123456789CY label "+url) {
		t.Fatalf("the label link must be logged: %q in\n%s", url, all)
	}
	if pdf, _ := m["label_pdf_base64"].(string); pdf != "JVBERi0xLjQgbGFiZWw=" {
		t.Fatalf("label: %q", pdf)
	}
	code, m, _ = call(t, "POST", hs.URL+"/v1/shipments?accept_declarations=true", orderJSON(t, "A-1"))
	if code != 409 || m["exit_code"] != float64(exitDuplicate) || creates.Load() != 1 {
		t.Fatal("a used reference must be refused:", code, m, creates.Load())
	}
	code, m, h := call(t, "POST", hs.URL+"/v1/jobs?accept_declarations=true", orderJSON(t, "A-2"))
	if code != 429 || h.Get("Retry-After") == "" || m["exit_code"] != float64(exitFailed) {
		t.Fatal("the third request must hit the limit:", code, m)
	}
}

func TestServerDryRunReturnsSampleLabel(t *testing.T) {
	creates := site(t, created)
	hs, _ := api(t, serverConfig{})
	for _, q := range []string{"", "&label_portrait=true"} {
		code, m, _ := call(t, "POST", hs.URL+"/v1/shipments?accept_declarations=true&dry_run=true"+q, orderJSON(t, "D-1"))
		if code != 200 || m["dry_run"] != true || creates.Load() != 0 {
			t.Fatal(code, m, creates.Load())
		}
		b, err := base64.StdEncoding.DecodeString(m["label_pdf_base64"].(string))
		if err != nil || !bytes.HasPrefix(b, []byte("%PDF-")) || !bytes.Contains(b, []byte("NOT A SHIPMENT")) {
			t.Fatalf("sample label: %v %q", err, b)
		}
		if a4 := bytes.Contains(b, []byte("/MediaBox[0 0 595.28 841.89]")); a4 != (q != "") {
			t.Fatalf("label_portrait=%v, but A4 page is %v", q != "", a4)
		}
	}
}

func TestServerJob(t *testing.T) {
	creates := site(t, created)
	hs, _ := api(t, serverConfig{})
	code, m, h := call(t, "POST", hs.URL+"/v1/jobs?accept_declarations=true&label_portrait=true", orderJSON(t, "J-1"))
	if code != 202 || m["status"] != "queued" || h.Get("Location") != m["status_url"] {
		t.Fatal(code, m)
	}
	status, result := hs.URL+m["status_url"].(string), hs.URL+m["result_url"].(string)
	deadline := time.Now().Add(time.Minute)
	for m["status"] == "queued" || m["status"] == "running" {
		if time.Now().After(deadline) {
			t.Fatal("the job did not finish:", m)
		}
		time.Sleep(200 * time.Millisecond)
		_, m, _ = call(t, "GET", status, "")
	}
	if m["status"] != "done" || m["exit_code"] != float64(0) || creates.Load() != 1 {
		t.Fatal(m, creates.Load())
	}
	code, m, _ = call(t, "GET", result, "")
	if code != 200 || m["barcode"] != "RR123456789CY" || m["label_pdf_base64"] == nil {
		t.Fatal(code, m)
	}
	if code, _, _ = call(t, "DELETE", status, ""); code != 204 {
		t.Fatal("delete:", code)
	}
	if code, _, _ = call(t, "GET", result, ""); code != 404 {
		t.Fatal("a deleted job must be gone:", code)
	}
}

func TestServerJobFailure(t *testing.T) {
	site(t, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "oops", 500) })
	hs, _ := api(t, serverConfig{})
	_, m, _ := call(t, "POST", hs.URL+"/v1/jobs?accept_declarations=true", orderJSON(t, "J-2"))
	status := hs.URL + m["status_url"].(string)
	for m["status"] == "queued" || m["status"] == "running" {
		time.Sleep(200 * time.Millisecond)
		_, m, _ = call(t, "GET", status, "")
	}
	if m["status"] != "failed" || m["exit_code"] != float64(exitUnknown) {
		t.Fatal(m)
	}
	if code, r, _ := call(t, "GET", status+"/result", ""); code != 500 || r["exit_code"] != float64(exitUnknown) {
		t.Fatal(code, r)
	}
}

var update = flag.Bool("update", false, "rewrite docs/openapi.json (go generate does this)")

func specJSON(t *testing.T, version string) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := print(&b, openapiSpec(version)); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestOpenAPISpec keeps the committed spec in step with the code; with -update it writes it.
func TestOpenAPISpec(t *testing.T) {
	got := specJSON(t, "dev")
	if *update {
		if err := os.WriteFile("docs/openapi.json", got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if want, _ := os.ReadFile("docs/openapi.json"); !bytes.Equal(got, want) {
		t.Fatal("docs/openapi.json is out of date: run go generate")
	}

	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatal(err)
	}
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)
	for _, ref := range regexp.MustCompile(`"\$ref":"#/components/schemas/(\w+)"`).FindAllSubmatch(compact(got), -1) {
		if schemas[string(ref[1])] == nil {
			t.Errorf("dangling $ref %s", ref[1])
		}
	}
	for path, ops := range doc["paths"].(map[string]any) {
		for method := range ops.(map[string]any) {
			found := false
			for _, rt := range routeTable() {
				found = found || rt.path == path && strings.EqualFold(rt.method, method)
			}
			if !found {
				t.Errorf("%s %s is documented but not served", method, path)
			}
		}
	}
}

func compact(b []byte) []byte {
	var c bytes.Buffer
	json.Compact(&c, b)
	return c.Bytes()
}

func TestServedSpec(t *testing.T) {
	t.Setenv("CYPOST_HOME", t.TempDir())
	hs, _ := api(t, serverConfig{user: "u", password: "p"})
	resp, err := http.Get(hs.URL + "/openapi.json")
	if err != nil || resp.StatusCode != 200 {
		t.Fatal("the spec must need no login:", err, resp.StatusCode)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if !bytes.Equal(b, specJSON(t, version)) {
		t.Fatal("the served spec differs from the generated one")
	}
}
