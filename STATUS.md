# Status

Handoff notes for the next session: what works, what is only partly verified, and what is still open.
Read this at the start of a session and update it before you finish. Last updated: 2026-12-17.

## State of the repo

- GitHub: `Melancholic/cypost-cli`, public. Only the initial commit is pushed (`LICENSE` + a header-only `README.md`).
  Everything else, including the full README, is uncommitted in the working tree.
- The remote uses HTTPS with a repo-local credential helper (`gh auth git-credential`); the SSH key is not on the account.
- `dist/` holds local Linux and Windows builds plus a stray Chrome `.deb` (151 MB). It is git-ignored: releases
  are built by CI from tags (see CLAUDE.md, "Versions and releases").
- Repo hygiene files exist: `.gitignore`, `.gitattributes`, `.editorconfig`, and a Conventional Commits hook in
  `.githooks/commit-msg` (enabled locally with `core.hooksPath`).

Rebuild `dist/`:

```
CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/cypost-linux-amd64 .
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/cypost.exe .
```

## Done

- Core commands (`create`, `quote`, `check`, `countries`), journal, exit codes, `--dry-run`.
- One real shipment was created end to end on the live site.
- Label download: the live label page is a Telerik Reporting viewer, so `label.js` now renders the PDF through its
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

## Not yet verified

- Server mode has only run against the test stand-in (`server_test.go`) and a local smoke test; no live `quote`
  or `create` has gone through it, and the Docker image has not been tried in server mode.

- The new Telerik path in `label.js` has only run against the test stand-in. The same REST flow worked with curl on
  the live site, but no live `create` has used the new code yet.
- `--label-portrait`: the PDF structure is checked, but nobody has confirmed the printed result.
- `main` is protected by the "protect main" ruleset (no deletion or force-push, PR required, CI job `test` required;
  admins may bypass). The CI workflow (`.github/workflows/ci.yml`) has never run on GitHub yet.
- Releases are made with Actions → release → "Run workflow": the version comes from the commits, and the workflow
  creates the tag itself. Admin-only is checked inside the workflow; the tag ruleset was removed because GitHub
  doesn't let Actions bypass rulesets on a personal account.
- The version comes from the commits: `scripts/next-version`, shown in CI summaries and enforced by the release
  check. The repo is set to squash merges only (PR title → commit message, branches deleted after merge), and CI
  checks PR titles.
- The release workflow (`.github/workflows/release.yml`) has never run on GitHub. Checked locally: the YAML parses,
  the tag check, the amd64 Docker image (with the version built in), and that Debian ships the arm64 browser packages.
  The first GHCR image may be private by default; it may need to be made public once in the package settings.
- The interactive declaration prompt has unit tests only. It hasn't been tried in a real terminal.
- Address splitting was checked against one real US address (it matched Etsy's own fields). Other countries have
  only been tested with made-up addresses.

## Open decisions and next steps

- No release yet. The project files still need to be committed and pushed (through a PR) first.
- The initial commit shows the user's global git email. The user hasn't decided whether to switch to a GitHub
  noreply address and rewrite the commit.
- The README says "personal use only", but its intro also talks about selling on a shop. Ask the user which one they mean.
- MIT allows any use, so the README's usage rules are requests, not license terms. The user has been told this.
- The copyright holder is "the cypost authors". The user may want their own name there.
- Offered but not done: a script that turns an Etsy receipt into a cypost shipment.
- HTTP server mode (`cypost server`) was first decided against, then requested by the user on 2026-12-17 and built:
  sync `POST /v1/shipments`, async `/v1/jobs`, rate limit (default 5/day, global), optional basic auth / bearer token.
  `GET /openapi.json` serves an OpenAPI spec generated from the route table and Go types (`spec.go`,
  `internal/openapi`); `go generate` refreshes the copy in `docs/openapi.json`. Job IDs use the stdlib `uuid`
  package, so the module needs Go 1.27; it pins the latest release, 1.27.5 (also the Docker builder, `golang:1.27.5-bookworm`).
  CI fails when `go generate` changes anything; releases attach `cypost-openapi.json` (with the tag as version).
  Open questions: the rate limit is global, not per client; jobs and the limit window are in memory only.

## Working rules learned in this project

- Never print customer personal data from receipts, labels or addresses. To inspect it, mask it (letters become
  `a`, digits become `9`), or compare it with other fields without printing values.
- Every live `create` is a real shipment that costs money. Use `quote` or `create --dry-run` for live checks, and
  only when the user asks. Test data lives in a `CYPOST_HOME` outside the repo.
