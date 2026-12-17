# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

`cypost` is a Go CLI that registers a shipment with Cyprus Post by driving the public guest form at
`epost.cypruspost.gov.cy/one-time-customer` in a headless Chrome/Edge, then prints the tracking number as JSON.
It is deliberately shop-agnostic: callers translate their orders into cypost's own input format (JSON or Markdown, see `examples/`).
The README is the user-facing spec (fields, exit codes, setup); keep it in sync with behaviour changes.

## Commit messages

Use [Conventional Commits](https://www.conventionalcommits.org): `<type>[(scope)][!]: <summary>`, for example
`fix: fixed label download` or `feat(label): add --label-portrait`.

- Types: `feat` (new feature), `fix` (bug fix), `docs`, `refactor`, `test`, `perf`, `build`, `ci`, `chore`, `style`, `revert`.
- Optional scope in parentheses: the area touched, e.g. `label`, `address`, `journal`, `epost`, `readme`.
- `!` before the colon marks a breaking change (e.g. renamed flags or a changed exit code); explain it in the body.
- Summary in lower case, no full stop at the end, at most 72 characters for the whole first line.
- `.githooks/commit-msg` enforces this (`git config core.hooksPath .githooks` once per clone).

## CI and branch protection

- `.github/workflows/ci.yml` (job `test`: gofmt, `go generate` leaves no changes, vet, all tests, a build for every release target) runs on pull requests
  and pushes to `main`. The release workflow reuses it.
- The "protect main" ruleset: no deletion, no force-push, changes through a PR, and `test` must pass.
  A PR also needs one approval from a code owner (`.github/CODEOWNERS`: `@Melancholic`, for every file); approvals
  are dismissed when new commits are pushed. Repository admins (the owner) may bypass it, which is how the owner
  merges their own PRs: GitHub never lets an author approve their own PR. If the job is renamed, update the ruleset's required check too.

## Versions and releases

- The version comes only from the git tag. It is never written in the code: `main.version` is `dev` and the release
  build sets it with `-ldflags "-X main.version=<tag>"` (Docker: `--build-arg VERSION=<tag>`).
- Tags follow SemVer with a `v`: `v1.2.3`, or `v1.2.3-rc.1` for a pre-release. Tag only commits that are on `main`.
  The commits decide the version: `scripts/next-version -v` prints it. A breaking change (`type!:` or a
  `BREAKING CHANGE:` footer) bumps the major version (the minor while at `v0.x`), `feat` the minor, anything else the patch.
  The script exits 1 when nothing was committed since the last release. CI shows the next version in each run's summary.
- PRs are squash-merged only, with the PR title as the commit message, so CI checks that the title is a Conventional
  Commit. A breaking change is marked with `!` in the title or a `BREAKING CHANGE:` line in the PR description.
- To release, the user presses "Run workflow" on Actions → release (branch `main`). `.github/workflows/release.yml`
  checks that whoever started it is a repository admin, computes the version with `scripts/next-version`, runs the
  tests (`ci.yml`), creates the tag on the tested commit, publishes the GitHub release (binaries for linux/amd64,
  linux/arm64, darwin/amd64, darwin/arm64, windows/amd64, windows/arm64, `cypost-openapi.json` (the committed spec with the tag as its version)
  + `SHA256SUMS`, generated notes) and then pushes
  `ghcr.io/melancholic/cypost-cli` (Dockerfile target `cli`, the default) and `ghcr.io/melancholic/cypost-server`
  (target `server`: the same image started as `cypost server --host 0.0.0.0`) for amd64 and arm64.
- Fallback: an admin may push a `vX.Y.Z` tag by hand; the same workflow then checks that the tag is on `main` and
  matches the commits. Admin-only is enforced by that check in the workflow, not by a ruleset: GitHub doesn't let
  Actions bypass rulesets on a personal account.
- Never create a release or push an image by hand, and never move or delete a published tag: publish a new version instead.
- Starting the release workflow or pushing a tag publishes a release: do it only when the user asks.

## Session handoff

`STATUS.md` records the current state: what's done, what is only partly verified, and open decisions.
Read it at the start of a session and update it before you finish.

## Commands

```
go build -o cypost .                       # build (Go 1.27.5+, no third-party Go dependencies; module name is `cypost`)
go test ./...                              # all tests
go generate ./...                          # regenerate docs/openapi.json after API or type changes
go test -run TestCreate .                  # one end-to-end test
go test ./internal/shipment -run TestValidate
go run . check -f examples/order.json --sender examples/sender.json   # offline validation, no browser
docker build -t cypost .
```

The end-to-end tests in `main_test.go` need a Chromium-family browser (found via `chrome.Find`, or `CYPOST_BROWSER`);
they are skipped if none is found. They never contact the post office: `site()` serves `testdata/form.html`,
a stand-in that mimics the real page's field IDs, Kendo widget calls and rules (without Kendo), and
`CYPOST_FORM_URL` points the CLI at it. When `fill.js` starts relying on new page behaviour, the stand-in must be extended to match.

## Architecture

The full description, with diagrams and the reasons behind each decision, is in `docs/ARCHITECTURE.md`. Keep it
in sync when the flow, a package's role or a decision changes.

Flow: `main.go` (or `server.go`) → `shipment` (decode/normalize/validate) → `journal` (claim reference) → `epost` (fill + create via JS) → `chrome` (DevTools protocol).

- **`main.go`**: subcommands `create`, `quote`, `check`, `countries`. Every field has a flag; flags are collected in `late`
  closures and applied *after* the file is decoded so they always win. Sender defaults come from `sender.json` in
  `CYPOST_HOME` (or `os.UserConfigDir()/cypost`). Results go to stdout as JSON, errors to stderr as JSON via `failure`.
- **`server.go`**: `cypost server` / `cypost --server`. `ship` is split into `parse` (offline) and `execute` (journal + browser);
  the server maps query parameters to the same flags, the body to `-f -`, and exit codes to HTTP statuses (`statusFor`),
  keeping `exit_code` in every error body. `execute` runs on a detached context so a dropped connection or shutdown
  never cuts off a started create. Rate limit, auth, workers and job TTL come from `CYPOST_RATE_LIMIT`,
  `CYPOST_SERVER_USER`/`_PASSWORD`/`_TOKEN`, `CYPOST_SERVER_WORKERS`, `CYPOST_JOB_TTL`. Jobs live in memory only.
  The OpenAPI spec is generated: `spec.go` (`routeTable`, `openapiSpec`) + `internal/openapi` (reflection over `json`,
  `doc`, `enum`, `required` tags). Add routes to `routeTable`, describe fields with tags, then run `go generate ./...`
  to refresh `docs/openapi.json`; `TestOpenAPISpec` fails while it is stale. Never edit that file by hand.
- **Declarations**: without `--accept-declarations`, `create` asks about each one (`declare.go`) only when stdin and stderr
  are terminals (`term_*.go`, stdlib syscalls) and the shipment is not on stdin; otherwise exit 2 with `declarations` listed.
  A program calling cypost must never hang on a question.
- **Exit codes are a public contract** (callers decide whether to retry): 2 bad input, 3 nothing created (safe to retry),
  4 duplicate reference, 5 outcome unknown (must not retry). Any error after Create was pressed must map to 5 / `epost.ErrUnknown`,
  never 3. Once a shipment exists, later problems (journal write, label PDF) become `warning`/`label_error` fields, not failures.
- **`internal/journal`**: one file per reference (sha256-named, no personal data) in `CYPOST_HOME/created/`.
  `Claim` uses `O_EXCL` as both duplicate guard and cross-process lock. States: `running` → `created` | `unknown`;
  `Release` only when it is certain nothing was created. `--force` saves the old entry back if the new run creates nothing.
- **`internal/shipment`**: the input schema. JSON is decoded with `DisallowUnknownFields` (a typo must never silently drop a
  customs field). Markdown is converted to the same map and then decoded strictly through JSON, so both formats share one schema.
  `Decode` picks the format by whether the content starts with `{`. Maps like `Services`/`Natures` translate friendly names to
  ePost form codes; `countries.go` maps ISO codes to ePost country IDs/names.
  `address.go` splits a recipient's address text (`address` / `--recipient-address`) into fields before `Normalize`;
  street lines are kept whole on purpose (number/flat/building stay empty).
- **`internal/epost`**: Go side builds a `job` map and evaluates embedded JS (`//go:embed`) in the page:
  - `fill.js` fills the multi-step Kendo wizard and returns the quote; it never ticks declarations or presses Create.
  - `create.js` ticks the declarations and presses Create once; Go then polls `window.__cypost` for `Sent`/`Done`/`Error`.
    `Error` with `Sent` set means unknown outcome.
  - `label.js` fetches the label PDF through the report viewer and returns it base64-encoded.
- **`internal/pdf`**: `Portrait` puts landscape pages, still horizontal, at the top of a portrait A4 page: an incremental
  update swaps the MediaBox and wraps `/Contents` in `q … cm` / `Q` streams (original bytes untouched; classic xref tables only). Used by `--label-portrait`; a failure is a `warning`, never fatal.
- **`internal/chrome`**: a minimal DevTools-protocol client with a hand-written WebSocket (`ws.go`), no external deps.
  Each run uses a fresh temp profile that is deleted on `Close` (privacy: no customer data left behind).
  `CYPOST_BROWSER_FLAGS` adds flags (the Docker image uses `--no-sandbox`).

## Constraints to preserve

- cypost never adds items to the online cart (payment is at the counter); tests assert `BL_ADD_ITEM_TO_CART` is empty.
- If the form auto-assigns an HS code that differs in the first six digits from the given `hs_code`, stop rather than declare something else.
- Never press Create more than once per run.
