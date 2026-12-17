package main

import (
	"net/http"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"cypost/internal/journal"
	"cypost/internal/openapi"
	"cypost/internal/shipment"
)

// docs/openapi.json is generated from the route table and the Go types; TestOpenAPISpec fails when it is stale.
//go:generate go test -run ^TestOpenAPISpec$ . -args -update

// route is one endpoint: it registers the handler and describes it in the OpenAPI spec.
type route struct {
	method, path    string
	handle          func(*server, http.ResponseWriter, *http.Request)
	public          bool // no authentication
	summary, about  string
	createsShipment bool // takes the shipment body and the create options
	responses       []response
}

type response struct {
	status  int
	about   string
	bodies  []any    // zero values of the possible body types; more than one means oneOf
	headers []string // names from responseHeaders
}

var responseHeaders = map[string]openapi.Object{
	"Location":    openapi.O("description", "The job's status URL.", "schema", openapi.O("type", "string")),
	"Retry-After": openapi.O("description", "Seconds to wait before asking again.", "schema", openapi.O("type", "integer")),
}

func routeTable() []route {
	result := []any{createResult{}, dryRun{}}
	failed := []response{
		{statusFor[exitInput], "Bad input; nothing was created (exit_code 2).", []any{errorBody{}}, nil},
		{statusFor[exitFailed], "Nothing was created; safe to retry (exit_code 3).", []any{errorBody{}}, nil},
		{statusFor[exitDuplicate], "The reference was already used (exit_code 4).", []any{errorBody{}}, nil},
		{statusFor[exitUnknown], "The shipment may exist: do NOT retry before checking (exit_code 5).", []any{errorBody{}}, nil},
	}
	limited := response{http.StatusTooManyRequests, "The rate limit (CYPOST_RATE_LIMIT) was reached; nothing was created.",
		[]any{rateLimited{}}, []string{"Retry-After"}}
	notFound := response{http.StatusNotFound, "No such job, or it expired or was deleted.", []any{message{}}, nil}

	return []route{
		{method: "POST", path: "/v1/shipments", handle: (*server).createSync, createsShipment: true,
			summary: "Create a shipment and wait for the result",
			about: "Fills in the ePost form in a headless browser, presses Create once and returns the tracking number " +
				"and the label. Can take a minute. If the connection drops, the run still finishes and is recorded; " +
				"a retry with the same reference then gets 409.",
			responses: append([]response{
				{http.StatusOK, "Created, or with dry_run=true checked without creating anything.", result, nil}, limited}, failed...)},
		{method: "POST", path: "/v1/jobs", handle: (*server).createAsync, createsShipment: true,
			summary: "Queue a shipment and return at once",
			about: "Same as POST /v1/shipments, but in the background. The input is checked before queueing, " +
				"so mistakes still come back at once with 400.",
			responses: []response{
				{http.StatusAccepted, "Queued.", []any{job{}}, []string{"Location"}}, failed[0], limited}},
		{method: "GET", path: "/v1/jobs/{id}", handle: (*server).jobStatus,
			summary:   "A job's status",
			responses: []response{{http.StatusOK, "The job.", []any{job{}}, nil}, notFound}},
		{method: "GET", path: "/v1/jobs/{id}/result", handle: (*server).jobResult,
			summary: "A job's result",
			about: "Once the job has finished: exactly the status and body POST /v1/shipments would have answered with. " +
				"Before that: 202 with the job's status.",
			responses: append([]response{
				{http.StatusOK, "Created, or with dry_run=true checked without creating anything.", result, nil},
				{http.StatusAccepted, "Still queued or running.", []any{job{}}, []string{"Retry-After"}}, notFound}, failed...)},
		{method: "DELETE", path: "/v1/jobs/{id}", handle: (*server).jobDelete,
			summary: "Forget a finished job and its label now",
			about:   "Otherwise it is dropped CYPOST_JOB_TTL after it finished. A running job cannot be stopped.",
			responses: []response{{http.StatusNoContent, "Deleted.", nil, nil}, notFound,
				{http.StatusConflict, "The job has not finished.", []any{message{}}, nil}}},
		{method: "GET", path: "/healthz", handle: (*server).health, public: true,
			summary: "Liveness check", responses: []response{{http.StatusOK, "The server is up.", []any{health{}}, nil}}},
		{method: "GET", path: "/openapi.json", handle: (*server).openapi, public: true,
			summary: "This document", responses: []response{{http.StatusOK, "The OpenAPI description.", nil, nil}}},
	}
}

const apiAbout = "The HTTP API of `cypost server`. Every error body carries `exit_code`, the same as the command line: " +
	"2 bad input (fix it), 3 nothing created (safe to retry), 4 the reference was already used (do not retry), " +
	"5 the outcome is unknown (the shipment may exist: do NOT retry before checking). " +
	"Decide on retries by `exit_code`, not by the HTTP status."

var pathParam = regexp.MustCompile(`\{(\w+)\}`)

func openapiSpec(version string) openapi.Object {
	g := &openapi.Generator{
		Enums: map[string][]any{
			"service":         keys(shipment.Services),
			"letter_size":     keys(shipment.LetterSizes),
			"nature":          keys(shipment.Natures),
			"documents":       keys(shipment.Documents),
			"journal_status":  {journal.Running, journal.Created, journal.Unknown},
			"job_status":      {"queued", "running", "done", "failed"},
			"exit_code":       {exitOK, exitInput, exitFailed, exitDuplicate, exitUnknown},
			"error_exit_code": {exitInput, exitFailed, exitDuplicate, exitUnknown},
			"rate_exit_code":  {exitFailed},
		},
		Closed: map[reflect.Type]bool{
			reflect.TypeFor[shipment.Shipment](): true, reflect.TypeFor[shipment.Party](): true, reflect.TypeFor[shipment.Item](): true,
		},
		Names: map[reflect.Type]string{reflect.TypeFor[journal.Entry](): "JournalEntry", reflect.TypeFor[errorBody](): "Error"},
	}

	var params []any
	for _, o := range createOptions {
		params = append(params, openapi.O("name", o.name, "in", "query", "required", o.required,
			"description", o.about, "schema", openapi.O("type", o.kind)))
	}
	shipmentBody := openapi.O("required", true,
		"description", "The shipment, as JSON or in cypost's Markdown format (chosen by whether the body starts with `{`). "+
			"Unknown fields are refused. At most "+strconv.Itoa(maxBody>>20)+" MiB.",
		"content", openapi.O(
			"application/json", openapi.O("schema", g.Schema(shipment.Shipment{})),
			"text/markdown", openapi.O("schema", openapi.O("type", "string"))))

	paths := openapi.Object{}
	for _, rt := range routeTable() {
		op := openapi.O("operationId", operationID(rt), "summary", rt.summary)
		if rt.about != "" {
			op = op.Set("description", rt.about)
		}
		if rt.public {
			op = op.Set("security", []any{})
		}
		var ps []any
		for _, m := range pathParam.FindAllStringSubmatch(rt.path, -1) {
			ps = append(ps, openapi.O("name", m[1], "in", "path", "required", true, "schema", openapi.O("type", "string", "format", "uuid")))
		}
		if rt.createsShipment {
			ps = append(ps, params...)
			op = op.Set("requestBody", shipmentBody)
		}
		if ps != nil {
			op = op.Set("parameters", ps)
		}
		responses := rt.responses
		if !rt.public {
			responses = append(responses, response{http.StatusUnauthorized, "Missing or wrong credentials.", []any{message{}}, nil})
		}
		sort.SliceStable(responses, func(i, j int) bool { return responses[i].status < responses[j].status })
		rs := openapi.Object{}
		for _, r := range responses {
			o := openapi.O("description", r.about)
			if len(r.headers) > 0 {
				hs := openapi.Object{}
				for _, h := range r.headers {
					hs = hs.Set(h, responseHeaders[h])
				}
				o = o.Set("headers", hs)
			}
			switch {
			case len(r.bodies) == 1:
				o = o.Set("content", openapi.O("application/json", openapi.O("schema", g.Schema(r.bodies[0]))))
			case len(r.bodies) > 1:
				var one []any
				for _, b := range r.bodies {
					one = append(one, g.Schema(b))
				}
				o = o.Set("content", openapi.O("application/json", openapi.O("schema", openapi.O("oneOf", one))))
			case r.status == http.StatusOK:
				o = o.Set("content", openapi.O("application/json", openapi.O()))
			}
			rs = rs.Set(strconv.Itoa(r.status), o)
		}
		op = op.Set("responses", rs)
		item, _ := paths.Get(rt.path).(openapi.Object)
		paths = paths.Set(rt.path, item.Set(strings.ToLower(rt.method), op))
	}

	defs := g.Definitions()
	names := make([]string, 0, len(defs))
	for n := range defs {
		names = append(names, n)
	}
	sort.Strings(names)
	schemas := openapi.Object{}
	for _, n := range names {
		schemas = schemas.Set(n, defs[n])
	}
	return openapi.O(
		"openapi", "3.1.0",
		"info", openapi.O("title", "cypost", "version", version,
			"summary", "Register shipments with Cyprus Post through its public guest form.",
			"description", apiAbout, "license", openapi.O("name", "MIT", "identifier", "MIT")),
		"security", []any{openapi.O(), openapi.O("basic", []any{}), openapi.O("bearer", []any{})},
		"paths", paths,
		"components", openapi.O(
			"securitySchemes", openapi.O(
				"basic", openapi.O("type", "http", "scheme", "basic", "description", "When CYPOST_SERVER_USER and CYPOST_SERVER_PASSWORD are set."),
				"bearer", openapi.O("type", "http", "scheme", "bearer", "description", "When CYPOST_SERVER_TOKEN is set.")),
			"schemas", schemas),
	)
}

// operationID names an operation after its handler, e.g. createSync.
func operationID(rt route) string {
	name := runtime.FuncForPC(reflect.ValueOf(rt.handle).Pointer()).Name()
	return name[strings.LastIndex(name, ".")+1:]
}

func keys(m map[string]string) []any {
	k := make([]string, 0, len(m))
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	out := make([]any, len(k))
	for i, x := range k {
		out[i] = x
	}
	return out
}
