# Architecture

How cypost is built, and why. For using cypost, see the [README](../README.md).

## The problem it solves

Cyprus Post has no public API for creating shipments. The only way in is the guest form at
`epost.cypruspost.gov.cy/one-time-customer`: a multi-step wizard built with jQuery and Kendo UI. cypost fills in
that form the way a person would, in a real browser, and gives back the result as JSON.

Three requirements shape most of the design:

1. **Never create a shipment twice.** Each shipment costs money. If cypost can't tell whether a shipment was
   created, it has to say so, not guess.
2. **Callers are programs.** Shops and scripts call cypost, so its output and exit codes are a contract.
3. **Customer data must not stay behind.** cypost handles names and addresses but keeps no copy of them.

## Overview

```mermaid
flowchart LR
    caller["Caller<br/>(person or program)"] -->|"JSON / Markdown<br/>flags"| main
    client["HTTP client"] -->|"POST /v1/shipments<br/>POST /v1/jobs"| server
    subgraph cypost
        main["main.go<br/>commands, flags,<br/>parse + execute,<br/>exit codes"]
        server["server.go<br/>auth, rate limit,<br/>jobs, OpenAPI"]
        server --> main
        shipment["internal/shipment<br/>decode, split address,<br/>normalize, validate"]
        journal["internal/journal<br/>one file per reference"]
        epost["internal/epost<br/>Go + embedded JS"]
        chrome["internal/chrome<br/>DevTools client"]
        pdf["internal/pdf<br/>label on A4"]
        main --> shipment
        main --> journal
        main --> epost
        main --> pdf
        epost --> chrome
    end
    chrome -->|"DevTools protocol<br/>(local WebSocket)"| browser["Chrome / Edge /<br/>headless shell"]
    browser -->|HTTPS| site["ePost guest form"]
    journal --> disk[("CYPOST_HOME/created/")]
    main -->|"stdout: result JSON<br/>stderr: error JSON<br/>exit code"| caller
    server -->|"JSON with exit_code,<br/>label as base64"| client
```

cypost is a single Go binary with **no third-party Go dependencies**. That includes the WebSocket client, the PDF
editing, the terminal detection, the HTTP server and the OpenAPI generator, which are all written on top of the
standard library (job IDs use its `uuid` package, hence Go 1.27). The only thing it needs outside itself is a
Chromium-family browser.

| Package | Responsibility |
|---|---|
| `main.go`, `declare.go`, `term_*.go` | Commands, flags, sender defaults, declaration prompts, mapping errors to exit codes |
| `server.go` | `cypost server`: the HTTP API, jobs, rate limit and authentication on top of the same `parse` and `execute` as the CLI |
| `spec.go` | The route table (handlers plus their description) and the assembly of the OpenAPI document; `go generate` writes it to `docs/openapi.json` |
| `internal/openapi` | Deriving JSON Schemas from Go types through their `json`, `doc`, `enum` and `required` tags |
| `internal/shipment` | The input schema: strict JSON and Markdown decoding, address text splitting, normalization, validation, form codes, countries |
| `internal/journal` | Duplicate protection and the record of created shipments |
| `internal/epost` | Driving the form: the Go side builds a job and runs embedded JavaScript in the page |
| `internal/chrome` | Starting the browser with a throwaway profile, and a minimal DevTools-protocol client |
| `internal/pdf` | Placing the landscape label on a portrait A4 page (`--label-portrait`); the sample label the server returns for a dry run |

## A `create` run, step by step

```mermaid
sequenceDiagram
    autonumber
    participant C as Caller
    participant M as main
    participant S as shipment
    participant J as journal
    participant E as epost
    participant B as Browser + ePost
    C->>M: create -f order.json
    M->>S: Decode (file), apply flags, FillSender
    M->>S: SplitAddress, Normalize, Validate
    S-->>M: problems → exit 2
    M->>M: declarations: flag, or ask at a terminal, else exit 2
    M->>J: Claim(reference)
    J-->>M: already there → exit 4 (or 5 if unfinished)
    M->>E: Fill
    E->>B: open form, run fill.js (all wizard steps)
    B-->>E: quote (product, price, options)
    E-->>M: Session + quote
    M->>M: --max-price check → release claim, exit 3
    M->>E: Create
    E->>B: create.js: tick declarations, press Create once
    loop every 200 ms
        E->>B: read window.__cypost
    end
    B-->>E: Done (barcode, item ID) / Error
    E->>B: label.js: render the label PDF
    E-->>M: Created
    M->>J: Save(created, barcode)
    M->>M: write label (optionally on A4)
    M-->>C: result JSON, exit 0
```

`quote` stops after `Fill`. `create --dry-run` also runs the declaration check (`create.js` without pressing
Create), only looks the reference up instead of claiming it, and records nothing.

### Input: one schema, two formats

- **JSON** is decoded with `DisallowUnknownFields`. A misspelled customs field is an error, not something silently
  dropped.
- **Markdown** is turned into the same map and then decoded **through JSON**, so both formats share one strict schema.
  `Decode` picks the format by whether the content starts with `{`.
- **Flags** are collected as closures and applied after the file is decoded, so a flag always wins over the file.
- **Sender defaults** come from `sender.json` in `CYPOST_HOME`. The sender's address is all or nothing: it is never
  assembled from two sources.
- **Recipient address text** (`address`) is split into fields before normalizing. Street lines are kept as written;
  house number, flat and building stay empty on purpose (see [Decisions](#decisions)).
- **Validation** reports every problem at once, mirroring the form's rules (lengths, Latin-only descriptions, phone
  format, US and priority requirements, weights, insurance), so mistakes surface before a browser is started.

### Driving the form

The Go side (`epost.go`) turns the shipment into a **job**: plain JSON with form codes, country IDs and weights in kg.
It then evaluates embedded JavaScript (`//go:embed`) in the page:

| Script | Does | Never does |
|---|---|---|
| `fill.js` | Walks the wizard: item details, options, content pieces, sender (street must match the Cyprus Post directory), addressee, summary. Returns the quote. Installs jQuery hooks that record what happens to the create request in `window.__cypost`. | Tick declarations, press Create, add to the cart |
| `create.js` | Ticks the three declarations, checks that the cart box is off and the form is valid, then presses Create **once** (or only checks, for `--dry-run`) | Press Create twice |
| `label.js` | Gets the label PDF through the site's report viewer (Telerik Reporting REST API) and returns it base64-encoded | Fail the run |

Working inside the page, through the site's own widgets (Kendo), keeps cypost close to what a person does and makes
the form's own validation apply. When the page changes, `fill.js` reports the wizard step that failed.

### The browser

`internal/chrome` starts the browser with `--remote-debugging-port=0` and a **fresh temporary profile**, reads the
port from `DevToolsActivePort`, and speaks the DevTools protocol over a small hand-written WebSocket client
(`ws.go`). The profile is deleted on `Close`, so no cookies, cache or form data stay behind.
`CYPOST_BROWSER` picks the binary, and `CYPOST_BROWSER_FLAGS` adds flags (the Docker image adds `--no-sandbox`).

## Not creating anything twice

This is the core of the design. Three mechanisms work together.

**1. The journal** (`internal/journal`): one small JSON file per reference in `CYPOST_HOME/created/`, named after the
SHA-256 hash of the reference (its first 16 bytes, in hex). It holds the reference, status, barcode and time: no names or addresses.
`Claim` creates the file with `O_EXCL`, which is both the duplicate check and a lock across processes.

```mermaid
stateDiagram-v2
    [*] --> running: Claim (O_EXCL)
    running --> [*]: Release (certain nothing was created)
    running --> created: Done with barcode
    running --> unknown: Create pressed, no clear answer
    created --> [*]: later runs → exit 4
    unknown --> [*]: later runs → exit 5 until checked
```

A file left in `running` (for example after a crash) counts as unknown. `--force` overrides an existing entry and,
if the new run creates nothing, puts the old entry back.

**2. Knowing whether Create was sent.** `fill.js` hooks the page's jQuery AJAX events and records whether the create
request was **sent**, whether it **succeeded**, or whether it **failed**. Go polls that state. Any error after the
request was sent is reported as `epost.ErrUnknown`, never as "nothing created".

**3. Exit codes as a contract.**

| Code | Meaning | Caller should |
|---|---|---|
| 0 | Created | Store barcode and label |
| 2 | Bad input or declarations not accepted; nothing was sent | Fix the input |
| 3 | Nothing was created (refused, site down, over `--max-price`) | Retry |
| 4 | This reference was already created | Not retry; see `existing` |
| 5 | Create was pressed but the outcome is unknown | Check ePost before anything else |

Once a shipment exists, later problems never turn into failures. A journal write error becomes `warning`, and a label
problem becomes `label_error` or a `warning`, because a non-zero exit code would invite a retry.

## The label

The label page is a Telerik Reporting viewer. `label.js` reads the viewer's settings from the page and uses its REST
service: register a client, create a report instance, render a PDF document, wait until it is ready, download it.

`--label-portrait` (`internal/pdf`) puts the 220 × 100 mm landscape label on a portrait A4 page. It appends a PDF
**incremental update**: a new version of the page object with an A4 MediaBox, and its content wrapped in a
`q … cm` / `Q` pair that scales the label (to about 91%, since A4 is narrower than the label) and moves it to the top.
The original bytes stay untouched. Only classic cross-reference tables are supported; anything else keeps the
original label and adds a `warning`.

## Interfaces

- **Input**: a JSON or Markdown file, or standard input with `-f -`, plus flags. Flags follow the fields:
  `--sender-<field>`, `--recipient-<field>`, `--<field>`.
- **Output**: result JSON on stdout, error JSON on stderr (`error`, `exit_code`, and as needed `problems`,
  `existing`, `declarations`), and the exit code.
- **Declarations**: `--accept-declarations` ticks the form's three declarations on the caller's behalf. Without it,
  cypost asks at a terminal, and fails with exit 2 anywhere else, so a calling program never hangs on a question.
- **Integration**: other programs run cypost as a process, or call `cypost server` over HTTP.

### Server mode

`ship` in `main.go` is split in two: `parse` (flags, file, sender, offline validation) and `execute` (journal,
browser, result). The CLI adds the terminal prompt and writes the label file; `server.go` translates query
parameters into the same flags, feeds the request body in as `-f -`, and returns the label base64-encoded. So both
front ends share one code path for validation, duplicates and the exit-code contract, and every HTTP error body
carries the same `exit_code` as the CLI would exit with.

```mermaid
sequenceDiagram
    participant C as Caller
    participant S as server.go
    participant X as execute
    C->>S: POST /v1/jobs?accept_declarations=true
    S->>S: auth, parse + validate (400, free)
    S->>S: rate limit (429)
    S-->>C: 202 {id, status_url, result_url}
    S->>S: wait for a worker slot
    S->>X: execute (detached context)
    X-->>S: result or failure
    C->>S: GET /v1/jobs/{id}/result
    S-->>C: same status and body as the synchronous call
```

- **No run is cut off once the browser starts.** `execute` gets a context without cancellation (only the
  `--timeout` applies), so a dropped HTTP connection or a shutdown cannot interrupt a create after Create was
  pressed. Shutdown waits for running work; a request still waiting for a worker slot ends with exit 3.
- **Bad input is free.** Parsing and validation happen before the rate limiter takes a slot, so a typo never uses
  up the daily allowance.
- **One worker by default** (`CYPOST_SERVER_WORKERS`): each run starts its own browser. The journal's `O_EXCL`
  claim still guards against two concurrent requests with the same reference.
- **The OpenAPI spec is generated, not written.** `routeTable()` in `spec.go` both registers each handler and
  describes it (summary, responses, which body types), so an endpoint cannot exist undocumented. Schemas come from
  the Go types through `internal/openapi`, a small reflection generator that reads `json` tags plus `doc`, `enum`
  and `required`; enum values come from the `shipment` maps, and the create query parameters from `createOptions`,
  the same table `accept` uses. The server builds the spec at start and serves it at `/openapi.json` with its
  version. `go generate` writes the same document to `docs/openapi.json` (version `dev`) for readers;
  `TestOpenAPISpec` fails in CI when that file is stale.
- **State is in memory.** Jobs and the rate-limit window are lost on restart; the journal on disk is not.

## Testing

- **Unit tests** cover the schema, the Markdown format, validation, address splitting, PDF placement and the
  declaration prompt.
- **End-to-end tests** (`main_test.go`) drive a real browser against `testdata/form.html`, a stand-in for the ePost
  form. It mimics the real field IDs, the Kendo widget calls, the form's rules, the create endpoint and the Telerik
  label service, without Kendo itself. The tests check the exit-code contract, duplicate refusal, that the cart is
  never used, and that Create is pressed at most once. They never contact the post office, and they are skipped if
  no browser is found.
- **Server tests** (`server_test.go`): without a browser, the rate-limit parser and window, authentication, and that
  bad input is refused before it uses up the rate limit; with the stand-in form, a synchronous create with its
  label, duplicate refusal (409), the rate limit (429), a job from queued to done, and a job whose outcome is
  unknown (exit 5, never retried).
- **The OpenAPI spec**: `TestOpenAPISpec` fails when `docs/openapi.json` differs from what the code generates, or
  a `$ref` dangles; `TestServedSpec` checks that the server serves the same document with its version.
- When `fill.js` starts relying on new page behaviour, the stand-in has to be extended to match.

## Build and release

- Every pull request to `main` runs `.github/workflows/ci.yml` (gofmt, a check that `go generate` changes
  nothing, vet, all tests including the browser tests, and a build for every release target). Its `test` job is a
  required check in the ruleset protecting `main`, which also requires one approval from a code owner
  (`.github/CODEOWNERS`). Admins may bypass it, which is how the owner merges their own PRs.
- Versions come only from git tags (`vX.Y.Z` on `main`). `main.version` is `dev` and is set at build time with
  `-ldflags "-X main.version=<tag>"`.
- The commits decide the version (`scripts/next-version`): breaking → major (minor at `v0.x`), `feat` → minor,
  else patch. PRs are squash-merged with a checked Conventional Commit title, so every commit on `main` counts.
  CI reports the next version in every run's summary.
- An admin releases with the "Run workflow" button of `.github/workflows/release.yml`. It checks that the person
  who started it is an admin, computes the version, runs all tests, tags the tested commit, publishes the release
  with binaries for linux/amd64, linux/arm64, darwin/amd64, darwin/arm64, windows/amd64 and windows/arm64, the
  OpenAPI spec (`cypost-openapi.json`, version set to the tag) and `SHA256SUMS`, and then pushes multi-arch images
  to `ghcr.io/melancholic/cypost-cli` and `ghcr.io/melancholic/cypost-server`. A tag pushed by hand runs the same
  steps after checking that it is on `main` and matches the commits.
- The Docker image is Debian slim with `chromium-headless-shell` and `tini`. It runs as a non-root user, keeps
  `CYPOST_HOME` in a `/data` volume, and cross-compiles Go in the build stage instead of emulating it.
  Its `server` target is the same image started as `cypost server --host 0.0.0.0` with port 8080 exposed;
  the default target stays the command line.

## Decisions

| Decision | Why |
|---|---|
| Drive the public form in a real browser | There is no API. A real browser runs the site's own scripts and validation, so cypost stays close to manual use. |
| No third-party Go dependencies | A small, auditable binary that is easy to build, and fewer supply-chain risks for a tool that handles personal data and money. |
| Command line and HTTP server share one contract | Exit codes carry the retry contract, so the server reuses them in every error body rather than inventing its own. The "connection dropped mid-create" risk is handled by never cancelling a started run and by the async job API. Authentication is opt-in and the rate limit (5 a day) is on by default, both set through the environment. |
| A journal on disk, not a database | One file per reference with `O_EXCL` is atomic, works across processes and needs no setup. |
| Strict input | A typo in a customs declaration must fail loudly. |
| Keep address street lines whole | Splitting off house numbers and flats is guesswork across countries, and the form only requires the street. |
| Never use the online cart | Payment happens at the counter, and the cart would change what gets created. Tests check this. |
| Stop when the form picks a different HS code | If the first six digits differ from the given `hs_code`, cypost stops rather than declare something else. |
| Incremental PDF update for the A4 label | Leaves the post office's PDF intact and needs no PDF library. |
| Generate the OpenAPI spec with our own reflection code | Libraries (swag, huma) would add dependencies or their own hand-written annotations. One route table serves and documents each endpoint, tags on the Go types describe the fields, and the generated file is checked in so the API can be read and diffed. |
| Go 1.27 | Its standard library has `uuid`, so job IDs need no hand-written generator. |

## Limits and risks

- **The site can change at any time.** cypost depends on field IDs, Kendo widgets, response formats and the label
  viewer. When the form changes, `fill.js`, `create.js` or `label.js` and the stand-in form have to be updated.
- **Duplicate protection is local.** It only works within one `CYPOST_HOME`. Two machines with different folders
  can create the same order twice.
- **Address splitting is heuristic.** It works for common layouts (US, UK, much of Europe, Australia). Unusual
  formats are refused rather than guessed, and the caller can give fields instead.
- **`--label-portrait` supports one PDF layout**, the one the post office produces today.
- **Server state is in memory.** Jobs, their results and the rate-limit window are lost on restart (the journal is
  not). The rate limit is one counter for the whole server, not per client.
- **Server authentication is one shared secret** (a token and/or one user and password), with no lockout after
  failed attempts, sent in clear text unless a reverse proxy adds HTTPS.
- **Personal use only.** cypost is an unofficial client of a public form, meant for creating shipments one at a time
  (see the README's disclaimer).
