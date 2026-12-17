# Status

Handoff notes for the next session: what works, what is only partly verified, and what is still open.
Read this at the start of a session and update it before you finish. Last updated: 2026-12-17.

## State of the repo

- GitHub: `Melancholic/cypost-cli`, public. Only the initial commit is on `origin/main` (`LICENSE` + a header-only
  `README.md`).
- All the work is committed on the local branch `initial-version`, 12 commits ahead of `main`, **not pushed**.
  Uncommitted on top of it: the server Docker image (`Dockerfile` target `server`, the `cypost-server` push in
  `release.yml`, README "The server image") and the notes on required reviews in `CLAUDE.md` and this file.
  Proposed commit: `build(docker): publish a server image to ghcr`.
- The remote uses HTTPS with a repo-local credential helper (`gh auth git-credential`); the SSH key is not on the account.
- `dist/` holds old local Linux and Windows builds plus a stray Chrome `.deb` (151 MB). It is git-ignored and can
  be deleted: releases are built by the release workflow (see CLAUDE.md, "Versions and releases").
- Repo hygiene files: `.gitignore`, `.gitattributes`, `.editorconfig`, and a Conventional Commits hook in
  `.githooks/commit-msg` (enabled locally with `core.hooksPath`).
- Go 1.27.5 (`go.mod`; needed for the stdlib `uuid` package). CI and the release read the version from `go.mod`;
  the Docker builder is `golang:1.27.5-bookworm`.

### GitHub settings (already live)

- "protect main" ruleset (id 29835051): no deletion or force-push, changes through a PR, CI job `test` required,
  1 approval from a code owner with stale approvals dismissed on push (set 2026-12-17). Repository admins may bypass.
- `.github/CODEOWNERS` (`* @Melancholic`) is committed on `initial-version`; review requests and the code-owner
  requirement only start once it is on `main`.
- GitHub never lets an author approve their own PR, so the owner merges their own PRs with the admin bypass.
- Squash merges only (PR title → commit message, branches deleted after merge). No tag ruleset: GitHub doesn't let
  Actions bypass rulesets on a personal account, so admin-only releases are checked inside the release workflow.

## Done

- Core commands (`create`, `quote`, `check`, `countries`), journal, exit codes, `--dry-run`.
- One real shipment was created end to end on the live site.
- Label download: the live label page is a Telerik Reporting viewer, so `label.js` renders the PDF through its
  REST service (`/api/reports`, no login needed). `valid_until` no longer carries the "Valid Until:" prefix.
- Recipient address as text (`recipient.address`, `--recipient-address`), split in `internal/shipment/address.go`.
  Street lines are kept whole on purpose: number, flat and building stay empty.
- Flags renamed to `--sender-*` / `--recipient-*` (breaking, no aliases).
- `tax_id` is the form's "Identification Reference (tax code / VAT no / code)", max 50 characters. Marketplace VAT
  or IOSS numbers go in the sender's `tax_id`.
- `--label-portrait`: puts the 220 × 100 mm label, still horizontal, at the top of a portrait A4 page, scaled to
  about 91% (`internal/pdf`).
- Declarations: without `--accept-declarations`, `create` asks about each declaration with its link, but only at a
  terminal. Otherwise it exits 2 and lists them under `declarations`.
- README: disclaimer, limitation of liability, links to Cyprus Post's Terms and the prohibited goods leaflet. MIT license.
- **HTTP server mode** (`cypost server` / `cypost --server`, added 2026-12-17): sync `POST /v1/shipments`
  (result + `label_pdf_base64`; with `dry_run=true` a sample label from `pdf.Sample`, added 2026-12-18), async `POST /v1/jobs` with status, result and delete, `GET /healthz`. Error
  bodies keep `exit_code`; statuses follow it (2→400, 3→502, 4→409, 5→500). Started runs are never cancelled. Rate limit `CYPOST_RATE_LIMIT` (default 5/day, global, bad input is free),
  optional bearer token and/or basic auth, `CYPOST_SERVER_WORKERS`, `CYPOST_JOB_TTL`. The CLI also stops cleanly
  on SIGTERM now. README explains how to generate secrets and keep them in `~/.config/cypost/server.env`.
- **OpenAPI**: `GET /openapi.json`, generated from `routeTable()` (`spec.go`) and the Go types (`internal/openapi`,
  `doc`/`enum`/`required` tags). `go generate ./...` writes `docs/openapi.json`; `TestOpenAPISpec` and a CI step
  fail when it is stale. Releases attach it as `cypost-openapi.json` with the tag as its version.
- **Release artifacts**: binaries for linux, darwin and windows on amd64 and arm64, `cypost-openapi.json`,
  `SHA256SUMS` (MD5 was added and removed again at the user's request). README notes that binaries are unsigned
  (Gatekeeper / SmartScreen). Images: `ghcr.io/melancholic/cypost-cli` and, uncommitted, `…/cypost-server`.

## Not yet verified

- Neither CI (`ci.yml`) nor the release workflow (`release.yml`) has ever run on GitHub. Checked locally: the YAML
  parses, the tag check, both Docker targets build, the server image runs (health, auth, input check, clean
  `docker stop`), the `jq` step for the spec, and that Debian ships the arm64 browser packages.
- The first GHCR images will probably be private; `cypost-cli` and `cypost-server` may each need to be made public
  once in their package settings.
- Server mode has only run against the test stand-in (`server_test.go`) and local smoke tests. No live `quote`,
  dry run or `create` has gone through it.
- The Telerik path in `label.js` has only run against the test stand-in. The same REST flow worked with curl on
  the live site, but no live `create` has used the new code yet.
- `--label-portrait`: the PDF structure is checked, but nobody has confirmed the printed result.
- The interactive declaration prompt has unit tests only. It hasn't been tried in a real terminal.
- Address splitting was checked against one real US address (it matched Etsy's own fields). Other countries have
  only been tested with made-up addresses.

## Open decisions and next steps

- Next: commit the server image changes, push `initial-version`, open the PR into `main` (its title decides the
  version: `feat` → minor), let CI run for the first time, merge with the admin bypass, then release when the user asks.
- Server mode: the rate limit is global, not per client; jobs and the rate-limit window live in memory only. The
  `Bearer` scheme is matched case-sensitively (offered to relax it). The server image has no `HEALTHCHECK` (no curl
  in the image); orchestrators can probe `/healthz` themselves.
- The initial commit shows the user's global git email. The user hasn't decided whether to switch to a GitHub
  noreply address and rewrite the commit.
- The README says "personal use only", but its intro also talks about selling on a shop. Ask the user which one they mean.
- MIT allows any use, so the README's usage rules are requests, not license terms. The user has been told this.
- The copyright holder is "the cypost authors". The user may want their own name there.
- Offered but not done: a script that turns an Etsy receipt into a cypost shipment.

## Working rules learned in this project

- Never print customer personal data from receipts, labels or addresses. To inspect it, mask it (letters become
  `a`, digits become `9`), or compare it with other fields without printing values.
- Every live `create` is a real shipment that costs money. Use `quote` or `create --dry-run` (or `dry_run=true` on
  the server) for live checks, and only when the user asks. Test data lives in a `CYPOST_HOME` outside the repo.
- Changes to GitHub settings (rulesets etc.) are made with `gh api` only when the user asks; read the current
  object first and change only the fields asked for.
