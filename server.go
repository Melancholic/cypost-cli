package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"uuid"

	"cypost/internal/pdf"
)

const maxBody = 1 << 20

// serverConfig comes from flags (where to listen) and the environment (limits and secrets).
type serverConfig struct {
	timeout        time.Duration
	workers        int
	limit          *limiter // nil: no rate limit
	user, password string
	token          string
	jobTTL         time.Duration
	logf           func(format string, a ...any)
}

func serve(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("cypost server", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	host := fs.String("host", "127.0.0.1", "listen on this `ADDRESS`; 0.0.0.0 for all interfaces")
	port := fs.Int("port", 8080, "listen on this `PORT`")
	timeout := fs.Duration("timeout", 4*time.Minute, "give up on one shipment after this time")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return &failure{code: exitInput, msg: err.Error()}
	}
	if fs.NArg() > 0 {
		return &failure{code: exitInput, msg: fmt.Sprintf("unexpected argument %q", fs.Arg(0))}
	}
	cfg, err := configFromEnv()
	if err != nil {
		return &failure{code: exitInput, msg: err.Error()}
	}
	cfg.timeout = *timeout
	if _, err := home(); err != nil {
		return err
	}

	ln, err := net.Listen("tcp", net.JoinHostPort(*host, strconv.Itoa(*port)))
	if err != nil {
		return err
	}
	srv := newServer(cfg)
	if cfg.user == "" && cfg.token == "" && !isLoopback(*host) {
		cfg.logf("warning: no authentication is configured and the server listens on %s; anyone who can reach it can create shipments", *host)
	}
	hs := &http.Server{Handler: srv.routes(), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- hs.Serve(ln) }()
	print(out, map[string]any{"listening": "http://" + ln.Addr().String(), "version": version})

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	// Stop taking requests, let running shipments finish: cutting one off mid-create leaves its outcome unknown.
	cfg.logf("stopping: waiting for running shipments")
	srv.stop()
	sctx, cancel := context.WithTimeout(context.Background(), cfg.timeout+30*time.Second)
	defer cancel()
	err = hs.Shutdown(sctx)
	srv.jobs.Wait()
	return err
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func configFromEnv() (serverConfig, error) {
	cfg := serverConfig{workers: 1, jobTTL: 24 * time.Hour, logf: log.New(os.Stderr, "", log.LstdFlags).Printf}
	rate := os.Getenv("CYPOST_RATE_LIMIT")
	if rate == "" {
		rate = "5/day"
	}
	var err error
	if cfg.limit, err = parseRate(rate); err != nil {
		return cfg, err
	}
	if v := os.Getenv("CYPOST_SERVER_WORKERS"); v != "" {
		if cfg.workers, err = strconv.Atoi(v); err != nil || cfg.workers < 1 {
			return cfg, fmt.Errorf("CYPOST_SERVER_WORKERS must be a whole number above 0, not %q", v)
		}
	}
	if v := os.Getenv("CYPOST_JOB_TTL"); v != "" {
		if cfg.jobTTL, err = time.ParseDuration(v); err != nil || cfg.jobTTL <= 0 {
			return cfg, fmt.Errorf("CYPOST_JOB_TTL must be a duration like 24h, not %q", v)
		}
	}
	cfg.user, cfg.password = os.Getenv("CYPOST_SERVER_USER"), os.Getenv("CYPOST_SERVER_PASSWORD")
	if (cfg.user == "") != (cfg.password == "") {
		return cfg, errors.New("set both CYPOST_SERVER_USER and CYPOST_SERVER_PASSWORD, or neither")
	}
	cfg.token = os.Getenv("CYPOST_SERVER_TOKEN")
	return cfg, nil
}

// parseRate reads "N/PERIOD", where PERIOD is day, hour, minute or a Go duration like 12h; "off" disables the limit.
func parseRate(v string) (*limiter, error) {
	if v == "off" || v == "0" {
		return nil, nil
	}
	n, period, ok := strings.Cut(v, "/")
	count, err := strconv.Atoi(n)
	if !ok || err != nil || count < 1 {
		return nil, fmt.Errorf("CYPOST_RATE_LIMIT must look like 5/day, 20/hour or 10/12h, or be off; not %q", v)
	}
	per, ok := map[string]time.Duration{"day": 24 * time.Hour, "hour": time.Hour, "minute": time.Minute}[period]
	if !ok {
		if per, err = time.ParseDuration(period); err != nil || per <= 0 {
			return nil, fmt.Errorf("CYPOST_RATE_LIMIT must look like 5/day, 20/hour or 10/12h, or be off; not %q", v)
		}
	}
	return &limiter{n: count, per: per, now: time.Now}, nil
}

// limiter allows n requests in any window of length per, for the whole server.
type limiter struct {
	mu   sync.Mutex
	n    int
	per  time.Duration
	hits []time.Time
	now  func() time.Time
}

// take uses up one request, or says how long to wait for the next one.
func (l *limiter) take() (ok bool, wait time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	i := 0
	for i < len(l.hits) && !l.hits[i].After(now.Add(-l.per)) {
		i++
	}
	l.hits = l.hits[i:]
	if len(l.hits) >= l.n {
		return false, l.hits[0].Add(l.per).Sub(now)
	}
	l.hits = append(l.hits, now)
	return true, 0
}

type server struct {
	cfg     serverConfig
	slots   chan struct{} // one per browser allowed to run at a time
	quit    chan struct{}
	quitOne sync.Once
	jobs    sync.WaitGroup

	mu   sync.Mutex
	byID map[string]*job
	spec []byte
}

type job struct {
	ID         string     `json:"id" required:"true"`
	Status     string     `json:"status" required:"true" enum:"job_status"`
	ExitCode   *int       `json:"exit_code,omitempty" enum:"exit_code" doc:"Once finished."`
	Error      string     `json:"error,omitempty" doc:"Why it failed."`
	CreatedAt  time.Time  `json:"created_at" required:"true"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	StatusURL  string     `json:"status_url" required:"true"`
	ResultURL  string     `json:"result_url" required:"true"`

	code int // the HTTP status the synchronous call would have answered with
	body any
}

func newServer(cfg serverConfig) *server {
	if cfg.logf == nil {
		cfg.logf = func(string, ...any) {}
	}
	var spec bytes.Buffer
	print(&spec, openapiSpec(version))
	return &server{cfg: cfg, slots: make(chan struct{}, cfg.workers), quit: make(chan struct{}), byID: map[string]*job{}, spec: spec.Bytes()}
}

func (s *server) stop() { s.quitOne.Do(func() { close(s.quit) }) }

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	for _, rt := range routeTable() {
		var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { rt.handle(s, w, r) })
		if !rt.public {
			h = s.auth(h)
		}
		mux.Handle(rt.method+" "+rt.path, h)
	}
	return s.logged(mux)
}

type health struct {
	Status  string `json:"status" required:"true"`
	Version string `json:"version" required:"true"`
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	reply(w, http.StatusOK, health{"ok", version})
}

func (s *server) openapi(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Write(s.spec)
}

func (s *server) logged(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &recorder{ResponseWriter: w, code: http.StatusOK}
		h.ServeHTTP(rec, r)
		// Only the method, path and status: bodies carry names and addresses.
		s.cfg.logf("%s %s %d %s", r.Method, r.URL.Path, rec.code, time.Since(start).Round(time.Millisecond))
	})
}

type recorder struct {
	http.ResponseWriter
	code int
}

func (r *recorder) WriteHeader(code int) { r.code = code; r.ResponseWriter.WriteHeader(code) }

// auth accepts a bearer token or basic auth, whichever is configured; with neither, it lets everyone in.
func (s *server) auth(h http.Handler) http.Handler {
	if s.cfg.user == "" && s.cfg.token == "" {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok := false
		if s.cfg.token != "" {
			if t, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); found {
				ok = same(t, s.cfg.token)
			}
		}
		if s.cfg.user != "" {
			if u, p, found := r.BasicAuth(); found {
				ok = ok || same(u, s.cfg.user) && same(p, s.cfg.password)
			}
			w.Header().Set("WWW-Authenticate", `Basic realm="cypost", charset="UTF-8"`)
		}
		if !ok {
			reply(w, http.StatusUnauthorized, message{"authentication required"})
			return
		}
		h.ServeHTTP(w, r)
	})
}

// same compares in constant time; hashing first hides the length too.
func same(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

// HTTP status for each exit code; the body always carries exit_code, which is what callers should go by.
var statusFor = map[int]int{
	exitOK:        http.StatusOK,
	exitInput:     http.StatusBadRequest,
	exitFailed:    http.StatusBadGateway,
	exitDuplicate: http.StatusConflict,
	exitUnknown:   http.StatusInternalServerError,
}

func fail(w http.ResponseWriter, err error) {
	code, body := report(err)
	reply(w, statusFor[code], body)
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	print(w, v)
}

// The bodies of the server's own answers; errorBody (main.go) carries everything else that goes wrong.
type (
	message struct {
		Error string `json:"error" required:"true"`
	}
	rateLimited struct {
		Error             string `json:"error" required:"true"`
		ExitCode          int    `json:"exit_code" required:"true" enum:"rate_exit_code" doc:"Always 3: nothing was created."`
		RetryAfterSeconds int    `json:"retry_after_seconds" required:"true"`
	}
)

// option is a query parameter of the create endpoints; it becomes the command-line flag of the same name.
type option struct {
	name, kind string // kind: boolean or number
	required   bool
	about      string
}

var createOptions = []option{
	{"accept_declarations", "boolean", true, "Must be true. By passing it the caller makes these declarations to Cyprus Post: " +
		declarationText() + " Without it the answer is 400, listing the declarations."},
	{"label_portrait", "boolean", false, "Put the landscape label, still horizontal, at the top of a portrait A4 page (scaled to about 91%)."},
	{"max_price", "number", false, "Do not create if the price in EUR is higher (exit code 3)."},
	{"dry_run", "boolean", false, "Do everything except pressing Create. Nothing is created or recorded, but it counts against the rate limit."},
	{"force", "boolean", false, "Create again although this reference was used before. Only once you have checked that the earlier shipment does not exist."},
}

func declarationText() string {
	var b strings.Builder
	for i, d := range declarations {
		fmt.Fprintf(&b, "(%d) %s", i+1, d.Text)
		if d.Link != "" {
			fmt.Fprintf(&b, " <%s>", d.Link)
		}
		if i < len(declarations)-1 {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// accept parses and checks a create request offline, then uses up one request of the rate limit.
// Bad input never counts against the limit.
func (s *server) accept(w http.ResponseWriter, r *http.Request) (*request, bool) {
	args := []string{"-f", "-", "--timeout", s.cfg.timeout.String()}
	q := r.URL.Query()
next:
	for name, vals := range q {
		v := vals[len(vals)-1]
		for _, o := range createOptions {
			if o.name != name {
				continue
			}
			var bad bool
			if o.kind == "boolean" {
				_, err := strconv.ParseBool(v)
				bad = err != nil
			} else {
				f, err := strconv.ParseFloat(v, 64)
				bad = err != nil || f < 0
			}
			if bad {
				fail(w, &failure{code: exitInput, msg: fmt.Sprintf("%s must be a %s, not %q", name, map[string]string{
					"boolean": "true or false", "number": "number of 0 or more"}[o.kind], v)})
				return nil, false
			}
			args = append(args, "--"+strings.ReplaceAll(name, "_", "-")+"="+v)
			continue next
		}
		fail(w, &failure{code: exitInput, msg: fmt.Sprintf("unknown query parameter %q", name)})
		return nil, false
	}
	req, err := parse("create", args, http.MaxBytesReader(w, r.Body, maxBody))
	if err == nil && !req.accept {
		err = &failure{code: exitInput, decl: true,
			msg: "creating a shipment needs accept_declarations=true: by passing it you make the declarations below to Cyprus Post and accept its terms"}
	}
	if err == nil && req.s.Reference == "" {
		err = &failure{code: exitInput, msg: "creating a shipment needs a reference, your own ID for it, so that it is never created twice"}
	}
	if err != nil {
		fail(w, err)
		return nil, false
	}
	if s.cfg.limit != nil {
		if ok, wait := s.cfg.limit.take(); !ok {
			secs := int(wait.Seconds()) + 1
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			reply(w, http.StatusTooManyRequests, rateLimited{"rate limit reached; nothing was created", exitFailed, secs})
			return nil, false
		}
	}
	return req, true
}

// run drives the browser for one request, at most cfg.workers at a time. It returns the
// HTTP status and body. ctx only bounds the wait for a free slot: once the browser starts,
// the run is not cancelled, because stopping after Create was pressed leaves the outcome unknown.
func (s *server) run(ctx context.Context, req *request, started func()) (int, any) {
	select {
	case s.slots <- struct{}{}:
	case <-ctx.Done():
		return statusFor[exitFailed], &errorBody{Error: "cancelled before it started; nothing was created", ExitCode: exitFailed}
	case <-s.quit:
		return statusFor[exitFailed], &errorBody{Error: "the server is stopping; nothing was created", ExitCode: exitFailed}
	}
	defer func() { <-s.slots }()
	if started != nil {
		started()
	}
	res, err := execute(context.WithoutCancel(ctx), req)
	if err != nil {
		code, body := report(err)
		return statusFor[code], body
	}
	switch c := res.(type) {
	case *createResult:
		c.LabelPDF = c.Label
		s.logCreated(c)
	case *dryRun:
		c.LabelPDF = pdf.Sample(c.Reference)
		if req.portrait {
			if b, err := pdf.Portrait(c.LabelPDF); err == nil {
				c.LabelPDF = b
			}
		}
	}
	return http.StatusOK, res
}

// logCreated records where the label of a new shipment is, so it can be found again from the log.
func (s *server) logCreated(c *createResult) {
	label := c.LabelURL
	if label == "" {
		label = "none (" + c.LabelError + ")"
	}
	s.cfg.logf("created reference %q barcode %s label %s", c.Reference, c.Barcode, label)
}

func (s *server) createSync(w http.ResponseWriter, r *http.Request) {
	req, ok := s.accept(w, r)
	if !ok {
		return
	}
	code, body := s.run(r.Context(), req, nil)
	reply(w, code, body)
}

func (s *server) createAsync(w http.ResponseWriter, r *http.Request) {
	req, ok := s.accept(w, r)
	if !ok {
		return
	}
	id := uuid.New().String()
	j := &job{ID: id, Status: "queued", CreatedAt: time.Now().UTC(),
		StatusURL: "/v1/jobs/" + id, ResultURL: "/v1/jobs/" + id + "/result"}
	s.mu.Lock()
	s.byID[id] = j
	s.mu.Unlock()
	s.jobs.Add(1)
	go func() {
		defer s.jobs.Done()
		code, body := s.run(context.Background(), req, func() {
			now := time.Now().UTC()
			s.mu.Lock()
			j.Status, j.StartedAt = "running", &now
			s.mu.Unlock()
		})
		s.finish(j, code, body)
	}()
	w.Header().Set("Location", j.StatusURL)
	reply(w, http.StatusAccepted, s.snapshot(j))
}

func (s *server) finish(j *job, code int, body any) {
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	j.FinishedAt, j.code, j.body = &now, code, body
	exit := exitOK
	if e, ok := body.(*errorBody); ok {
		exit, j.Error = e.ExitCode, e.Error
	}
	j.ExitCode = &exit
	j.Status = "done"
	if exit != exitOK {
		j.Status = "failed"
	}
	time.AfterFunc(s.cfg.jobTTL, func() {
		s.mu.Lock()
		delete(s.byID, j.ID)
		s.mu.Unlock()
	})
}

func (s *server) snapshot(j *job) job {
	s.mu.Lock()
	defer s.mu.Unlock()
	return *j
}

func (s *server) lookup(w http.ResponseWriter, r *http.Request) (*job, bool) {
	s.mu.Lock()
	j, ok := s.byID[r.PathValue("id")]
	s.mu.Unlock()
	if !ok {
		reply(w, http.StatusNotFound, message{"no such job; results are kept for " + s.cfg.jobTTL.String()})
	}
	return j, ok
}

func (s *server) jobStatus(w http.ResponseWriter, r *http.Request) {
	if j, ok := s.lookup(w, r); ok {
		reply(w, http.StatusOK, s.snapshot(j))
	}
}

// jobResult answers exactly as POST /v1/shipments would have, or 202 with the status while the job runs.
func (s *server) jobResult(w http.ResponseWriter, r *http.Request) {
	j, ok := s.lookup(w, r)
	if !ok {
		return
	}
	snap := s.snapshot(j)
	if snap.FinishedAt == nil {
		w.Header().Set("Retry-After", "5")
		reply(w, http.StatusAccepted, snap)
		return
	}
	reply(w, snap.code, snap.body)
}

// jobDelete forgets a finished job early, with its label and personal data.
func (s *server) jobDelete(w http.ResponseWriter, r *http.Request) {
	j, ok := s.lookup(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if j.FinishedAt == nil {
		reply(w, http.StatusConflict, message{"the job is still " + j.Status + "; it cannot be stopped"})
		return
	}
	delete(s.byID, j.ID)
	w.WriteHeader(http.StatusNoContent)
}
