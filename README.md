# cypost

Send a parcel or letter abroad with Cyprus Post without filling in their web form by hand.

You describe the shipment in a small file (who sends it, who gets it, what is inside), run one command,
and get back the tracking number and the label PDF. Behind the scenes cypost opens the public guest form at
[epost.cypruspost.gov.cy](https://epost.cypruspost.gov.cy/one-time-customer) in an invisible browser and fills it in for you.
You then pay at the post service counter, as usual.

cypost knows nothing about online shops. If you sell on a shop or marketplace, a small script on your side
turns an order into cypost's format. cypost does the rest.

> **Unofficial client, for personal use only.** cypost is not made, endorsed or supported by Cyprus Post.
> It must not be used to create shipments in bulk, or for any malicious, harmful or abusive purpose.
> Read the [disclaimer and limitation of liability](#disclaimer-and-limitation-of-liability) before using it.

## Contents

- [Quick start](#quick-start)
- [Installing](#installing)
- [Describing a shipment](#describing-a-shipment)
- [Commands](#commands)
- [What you get back](#what-you-get-back)
- [Exit codes: when to retry](#exit-codes-when-to-retry)
- [Rules the post service enforces](#rules-the-post-office-enforces)
- [HTTP server mode](#http-server-mode)
- [Running in Docker](#running-in-docker)
- [Development](#development)
- [Disclaimer and limitation of liability](#disclaimer-and-limitation-of-liability)
- [License](#license)

## Quick start

1. Make sure Chrome or Edge is installed.
2. Save your own address once as `sender.json` in the cypost folder (see [Installing](#installing)):

   ```json
   {
     "first_name": "Maria",
     "last_name": "Georgiou",
     "email": "maria@example.com",
     "phone": "+35799000000",
     "country": "CY",
     "postal_code": "1010",
     "street": "Ariadnis",
     "number": "1"
   }
   ```

3. Write the shipment, for example `order.md`:

   ```markdown
   # Order 1001

   - reference: order-1001
   - service: letter
   - letter_size: irregular
   - nature: sale
   - gross_weight_g: 250
   - options: Recorded Delivery

   ## Recipient

   - first_name: Anna
   - last_name: Example
   - email: anna@example.com
   - country: DE
   - postal_code: 10115
   - city: Berlin
   - street: Musterstrasse 1

   ## Items

   | description         | hs_code | origin | quantity | unit_value_eur | unit_weight_g |
   |---------------------|---------|--------|----------|----------------|---------------|
   | Plastic phone stand | 392610  | CY     | 1        | 15.5           | 200           |
   ```

4. Check it, look at the price, then create it:

   ```
   cypost check  -f order.md
   cypost quote  -f order.md
   cypost create -f order.md --label label.pdf
   ```

5. Print `label.pdf`, stick it on the package and pay at the counter.

## Installing

Ready-made programs for Linux, macOS and Windows, each for Intel/AMD (`amd64`) and ARM (`arm64`), are attached to every
[release](https://github.com/Melancholic/cypost-cli/releases), with a `SHA256SUMS` file to check them.
`cypost version` prints which one you have. To build it yourself you only need Go: `go build -o cypost .`

The programs are not code-signed. On macOS, Gatekeeper blocks a downloaded one ("cannot be opened because the developer
cannot be verified"); after checking it against `SHA256SUMS`, allow it with
`xattr -d com.apple.quarantine cypost-darwin-*`. On Windows, SmartScreen may warn the first time: choose
**More info → Run anyway**.

cypost needs **Chrome**, **Edge**, **Chromium** or `chrome-headless-shell` on the same computer. It finds them on its own.
If it doesn't, set `CYPOST_BROWSER` to the path of the browser.

cypost keeps its data in one folder:

| System | Folder |
|---|---|
| Windows | `%AppData%\cypost` |
| Linux | `~/.config/cypost` |
| macOS | `~/Library/Application Support/cypost` |
| anywhere | set `CYPOST_HOME` to choose your own |

In it:

- `sender.json`: your address. It is used whenever a shipment doesn't name a sender ([example](examples/sender.json)).
  `--sender other.json` uses a different file for one run.
- `created/`: a note for every reference already created, so the same order is never sent twice.
  **Keep this folder.** It holds no names or addresses.

## Describing a shipment

You can write a shipment as JSON ([example](examples/order.json)) or as Markdown ([example](examples/order.md)).
Both have the same fields. In Markdown, plain fields are `- name: value` lines, the sender and recipient
go under `## Sender` and `## Recipient`, items go in a table under `## Items`, and anything under `## Notes` is ignored.

cypost is strict: a misspelled field name is an error, not silently skipped, so a typo can't vanish from a customs declaration.

| Field | What to put |
|---|---|
| `reference` | your own ID for this shipment, e.g. the order number. Never sent to the post service; it stops you from creating the same shipment twice. Required for `create`. |
| `service` | `letter`, `parcel`, `ems` or `priority` |
| `letter_size` | letters only: `small` (P, up to 50 g), `large` (G, up to 500 g) or `irregular` (E, up to 2 kg) |
| `nature` | `sale`, `gift`, `return`, `sample`, `documents` or `other` (then explain in `nature_other`) |
| `gross_weight_g` | total weight in grams, packaging included |
| `options` | extra services by name, as `cypost quote` lists them, e.g. `Recorded Delivery` |
| `insured_value_eur` | insurance amount; required for some parcels, at most the value of the items |
| `documents` | papers attached: `invoice`, `certificate`, `label`, `license` |
| `sender`, `recipient` | `first_name`, `last_name`, `company`, `tax_id`, `email`, `phone`, `country`, `postal_code`, `city`, `region`, `street`, `number`, `flat`, `building` |
| `tax_id` | the form's "Identification Reference (tax code / VAT no / code)", at most 50 characters. For an order where a marketplace collected the import VAT (UK, or the EU with IOSS), put the marketplace's VAT or IOSS number in the **sender's** `tax_id` (`--sender-tax-id`). Not the same as `reference`, which never reaches the post service. |
| `recipient.address` | the whole address as text instead of the fields above, see [Address as text](#address-as-text) |
| `items` | one per kind of goods: `description` (in English), `hs_code`, `origin` (country code), `quantity`, `unit_value_eur`, `unit_weight_g` |

Countries are two-letter ISO codes (`DE`, `GB`, `US`). `cypost countries` lists them all.
Phone numbers are international: `+35799123456`.

### Address as text

Shops often give the buyer's address as a block of text. Pass it as it is in `address` (or `--recipient-address`),
and cypost splits it into the fields:

```
Jane Doe                  name: used only when first_name and last_name are not given
12 Elm Street             street lines: all go into street, as written
Apt 3
SPRINGFIELD, IL 62701     town, state and postal code (in the UK the postcode may have its own line)
United States             country: may be left out when country is given
```

This gives street `12 Elm Street Apt 3`, city `SPRINGFIELD`, region `IL`, postal code `62701`, country `US`.
House number, flat and building stay empty: the form doesn't need them, and splitting them off is guesswork.
To fill them, give the address as fields instead. Use one way or the other: an address given both as text and as fields is an error.
Run `cypost check` to see how an address was split before you use it.

In JSON, write the line breaks as `\n`. In Markdown, indent the lines under `- address:`:

```markdown
## Recipient

- email: jane@example.com
- address:
  Jane Doe
  12 Elm Street
  SPRINGFIELD, IL 62701
  United States
```

Only the recipient's address can be text: the sender's street has to match the Cyprus Post directory.

Every field can also be given as a command-line flag, and a flag wins over the file. The flag is the field's
name with `-` for `_`, after `--sender-` or `--recipient-` for the people. For example
`--recipient-phone +4915112345678` or `--gross-weight-g 300`. Run `cypost create -h` for the full list.
`-f -` reads the shipment from standard input, handy when another program produces it.

## Commands

| Command | What it does | Touches the post service? |
|---|---|---|
| `cypost check -f FILE` | checks the shipment for mistakes | no, works offline |
| `cypost quote -f FILE` | fills in the real form and shows the price and the available options | yes, but creates nothing |
| `cypost create -f FILE --accept-declarations` | creates the shipment and prints the tracking number | yes |
| `cypost countries` | lists the country codes | no |
| `cypost server --port 8080` | serves an HTTP API for `create` (also `cypost --server`), see [HTTP server mode](#http-server-mode) | yes, per request |

Useful flags for `create`:

- `--accept-declarations`: ticks the three boxes of the form for you. **By passing this flag you, the caller,
  make these declarations to Cyprus Post yourself and agree to its terms.** The program only ticks the boxes on your behalf:
  - that the information entered for the shipment is correct;
  - that you have read the [Dangerous and Prohibited Goods Leaflet](https://epost.cypruspost.gov.cy/Content/DangerousProhibitedGoods/upuFlyer2021En.pdf) and the shipment contains none of them;
  - that you have read and accept the [Terms and Conditions](https://epost.cypruspost.gov.cy/Content/TermsOfServicePdf/terms-en.pdf) of the service.

  Read both documents before you use this flag for the first time. Cyprus Post may change them; the versions linked
  from the [ePost form](https://epost.cypruspost.gov.cy/one-time-customer) are the ones that apply.

  Without the flag, cypost asks you about each declaration in turn, with its link, and goes on only if you answer `y`
  to all three. It asks only when you run it yourself in a terminal. When another program runs cypost, or the shipment
  comes from standard input (`-f -`), nothing is asked: cypost stops with exit code 2, and the error lists the
  declarations and their links under `declarations`.
- `--label label.pdf`: save the label to this file.
- `--label-portrait`: the label comes as a 220 × 100 mm landscape page. This puts it, still horizontal, at the top of a
  portrait A4 page, so it prints on A4 without changing the printer settings. A4 is 210 mm wide, so the label is
  scaled to about 91% (5 mm margins). Print at 100% ("Actual size"), not "Fit".
- `--max-price 10`: don't create the shipment if it costs more than 10 EUR.
- `--show`: show the browser window, to watch what happens.
- `--timeout 4m`: give up after this long (default 4 minutes).
- `--force`: create again even though this `reference` was used before. Only use it once you have checked
  that the earlier shipment really does not exist.

## What you get back

Results are printed as JSON, so scripts can read them easily:

```json
{
  "reference": "order-1001",
  "barcode": "RR123456789CY",
  "post_reference": "...",
  "valid_until": "14/01/2027 05:07:39",
  "label_file": "label.pdf",
  "quote": { "product": "...", "price_eur": 6.65 }
}
```

`barcode` is the tracking number. If `label_error` appears, the shipment was created but its PDF could not be saved.

Errors are printed as JSON too, on standard error. If the shipment itself has mistakes, `problems` lists all of them at once:

```json
{
  "error": "the input is not valid",
  "exit_code": 2,
  "problems": ["recipient: email or phone is required"]
}
```

## Exit codes: when to retry

This matters most if a script runs cypost for you.

| Code | Meaning | Retry? |
|---|---|---|
| 0 | done | |
| 2 | the shipment has mistakes, see `problems` | after fixing them |
| 3 | nothing was created (the form refused it, the site was down, the price was above `--max-price`) | yes |
| 4 | this `reference` was already created, see `existing` | no |
| 5 | **unclear: the shipment may have been created** | **no, check first** |

Code 5 means cypost pressed Create but got no clear answer. Look in your ePost records before trying again,
and only then use `--force`; otherwise you may pay for the same shipment twice.

## Rules the post service enforces

cypost checks most of these before opening the form, so you hear about them quickly:

- The sender must be in Cyprus and needs a phone number. EMS, priority and anything to the US also need the sender's email.
- The sender's postal code and street must match the Cyprus Post directory. If they don't, the error lists similar streets.
- The recipient needs an email or a phone (priority needs both). First and last name together: at most 35 characters.
- Item descriptions must be in English, in plain Latin letters.
- For some countries the form picks the HS (customs) code itself from the description. Your `hs_code` is then used as a check:
  if the first six digits differ, cypost stops rather than declare something you didn't intend. Reword the description.
- Payment is always at the post service counter. cypost never uses the online cart.

## HTTP server mode

`cypost server` (or `cypost --server`) runs a small HTTP API, for programs that would rather call a URL than run a process:

```
cypost server --host 127.0.0.1 --port 8080
```

| Flag | Default | |
|---|---|---|
| `--host` | `127.0.0.1` | address to listen on; `0.0.0.0` for all interfaces (needed in Docker) |
| `--port` | `8080` | |
| `--timeout` | `4m` | give up on one shipment after this long |

It prints `{"listening": "http://127.0.0.1:8080", ...}` on standard output, and logs one line per request (method,
path, status, duration; never the body) on standard error. Each shipment it creates adds one more line with its
reference, tracking number and label link (`created reference "A-1" barcode RR123456789CY label https://…`), so a
label can be found again after its job is gone. The link opens the label without a login, so keep the log private. On Ctrl+C or SIGTERM it stops taking requests and waits for
the shipments being created to finish, because cutting one off after Create was pressed would leave its outcome unknown.

### Endpoints

| Method and path | What it does |
|---|---|
| `POST /v1/shipments` | creates the shipment and answers when it is done (can take a minute) |
| `POST /v1/jobs` | queues the same work and answers at once with `202` and a job ID |
| `GET /v1/jobs/{id}` | the job's status |
| `GET /v1/jobs/{id}/result` | the job's result: exactly what `POST /v1/shipments` would have answered, or `202` while it runs |
| `DELETE /v1/jobs/{id}` | forgets a finished job and its label now, instead of after `CYPOST_JOB_TTL` |
| `GET /healthz` | `{"status":"ok"}`; needs no login |
| `GET /openapi.json` | the OpenAPI 3.1 description of this API, for generating clients or loading into Swagger UI / Postman; needs no login |

The request body is the shipment, JSON or Markdown, in the same format as a file (see
[Describing a shipment](#describing-a-shipment)). It must have a `reference`. The sender comes from the body and
from `sender.json` in the server's cypost folder, as on the command line. The options are query parameters:

| Parameter | Same as |
|---|---|
| `accept_declarations=true` | `--accept-declarations`; **required**. By passing it the caller makes the declarations listed under [Commands](#commands) to Cyprus Post. Without it the answer is `400` with the declarations listed. |
| `label_portrait=true` | `--label-portrait` |
| `max_price=10` | `--max-price 10` |
| `dry_run=true` | `--dry-run` |
| `force=true` | `--force` |

Any other parameter is refused, so a typo never goes unnoticed.

The same OpenAPI description is attached to every release as `cypost-openapi.json`, so clients can be generated
without a running server; the latest is always at
`https://github.com/Melancholic/cypost-cli/releases/latest/download/cypost-openapi.json`.

```
curl -u shop:secret -H 'Content-Type: application/json' --data-binary @order.json \
  'http://127.0.0.1:8080/v1/shipments?accept_declarations=true&label_portrait=true'
```

The answer is the same JSON as `cypost create` prints, plus the label PDF in `label_pdf_base64`
(there is no `label_file`). Errors are the same JSON as on standard error, `exit_code` included.
With `dry_run=true`, `label_pdf_base64` holds a sample label of the real size, marked "SAMPLE LABEL - NOT A
SHIPMENT" with your reference, so you can test your label handling (`label_portrait` applies to it too).

**Go by `exit_code`, not the HTTP status**, to decide whether to retry ([Exit codes](#exit-codes-when-to-retry)).
The status follows it: 0 → `200`, 2 → `400`, 3 → `502`, 4 → `409`, 5 → `500`. In particular a `500` with
`exit_code` 5 means the shipment may exist: do not retry it.

If the connection drops during a synchronous call, the shipment is still created and recorded in the journal; a retry
with the same `reference` then gets `409` with the shipment under `existing`, but without its label. The asynchronous
form avoids this.

### Jobs

```
$ curl -s -XPOST --data-binary @order.json 'http://127.0.0.1:8080/v1/jobs?accept_declarations=true'
{
  "id": "3f0c8a52-6b1e-4d2a-9a57-0c3c9b0e1f42",
  "status": "queued",
  "created_at": "2026-12-17T10:00:00Z",
  "status_url": "/v1/jobs/3f0c8a52-6b1e-4d2a-9a57-0c3c9b0e1f42",
  "result_url": "/v1/jobs/3f0c8a52-6b1e-4d2a-9a57-0c3c9b0e1f42/result"
}
```

`status` goes from `queued` to `running` to `done` or `failed`; a finished job also has `exit_code`, `finished_at` and,
if it failed, `error`. The input is checked before the job is queued, so mistakes come back at once with `400`.
Jobs and their results live only in memory: they are lost when the server restarts, and dropped `CYPOST_JOB_TTL` after
they finish. The journal is still on disk, so a restart never lets a reference be created twice.

### Configuration

All optional, from the environment:

| Variable | Default | |
|---|---|---|
| `CYPOST_RATE_LIMIT` | `5/day` | create requests allowed in a sliding window, for the whole server: `N/day`, `N/hour`, `N/minute`, `N/<duration>` such as `10/12h`, or `off`. Requests refused with `400` don't count; `dry_run` ones do. Over the limit: `429` with `Retry-After` and `exit_code` 3. The count starts over when the server restarts. |
| `CYPOST_SERVER_USER`, `CYPOST_SERVER_PASSWORD` | | require HTTP basic auth with these |
| `CYPOST_SERVER_TOKEN` | | require `Authorization: Bearer <token>`. With both set, either one is accepted. |
| `CYPOST_SERVER_WORKERS` | `1` | how many browsers may run at once; other requests wait their turn |
| `CYPOST_JOB_TTL` | `24h` | how long a finished job's result is kept |

Without a user or a token, anyone who can reach the port can create shipments, and the server warns about this when it
listens on anything but localhost. Basic auth and tokens travel in clear text over plain HTTP: put the server behind a
reverse proxy with HTTPS if it is reachable from other machines.

Failed logins are not limited, so use long random secrets rather than ones you make up. To generate them:

```
openssl rand -hex 32        # token: 64 hex characters (256 bits)
openssl rand -base64 24     # password: 32 characters (192 bits)
```

Without OpenSSL, `python3 -c "import secrets; print(secrets.token_hex(32))"` works anywhere, and in PowerShell 7 on
Windows `[Convert]::ToHexString([Security.Cryptography.RandomNumberGenerator]::GetBytes(32))`. The user name is not a
secret, but it must not contain `:`.

Keep the secrets out of your shell history, for example in a file only you can read:

```
mkdir -p ~/.config/cypost
(umask 077; cat > ~/.config/cypost/server.env <<EOF
CYPOST_SERVER_TOKEN=$(openssl rand -hex 32)
CYPOST_SERVER_USER=shop
CYPOST_SERVER_PASSWORD=$(openssl rand -base64 24)
EOF
)

set -a; . ~/.config/cypost/server.env; set +a
cypost server
curl -H "Authorization: Bearer $CYPOST_SERVER_TOKEN" http://127.0.0.1:8080/v1/jobs/<id>
curl -u "shop:$CYPOST_SERVER_PASSWORD" http://127.0.0.1:8080/v1/jobs/<id>
```

With Docker, pass the same file with `--env-file ~/.config/cypost/server.env`.

## Running in Docker

Every release is also published as an image for `linux/amd64` and `linux/arm64`:

```
docker run --rm -i -v cypost-data:/data ghcr.io/melancholic/cypost-cli:1 create -f - --accept-declarations < order.json
```

Tags: the exact version (`1.2.3`), the latest of a minor (`1.2`) or major (`1`) line, and `latest`.
To build the image yourself: `docker build -t cypost .`

The `/data` volume is the cypost folder: put `sender.json` in it (or include `sender` in the shipment), and keep it between
runs so duplicates are still caught. Use `--label /data/label.pdf` to keep the label.

The image turns off Chromium's own sandbox, which usually can't run inside a container. The browser only ever opens the ePost site.

### The server image

For the [HTTP server mode](#http-server-mode) there is a second image, `ghcr.io/melancholic/cypost-server`, with the
same tags. It is the same program and browser, started as `cypost server` on port 8080 of all interfaces:

```
docker run -d --name cypost -p 127.0.0.1:8080:8080 -v cypost-data:/data \
  --env-file ~/.config/cypost/server.env ghcr.io/melancholic/cypost-server:1
```

Configure it with the `CYPOST_*` variables from [Configuration](#configuration), and always set a token or a user and
password (see there for how to make them): inside the container the server listens on every interface, so it can't
tell who reaches it. `-p 127.0.0.1:8080:8080` publishes the port on this computer only; leave out `127.0.0.1:` to
reach it from other machines, ideally through a reverse proxy with HTTPS. `docker stop` waits for a shipment being
created to finish; give it time with `--stop-timeout 300` if one may be running.

Build it yourself with `docker build --target server -t cypost-server .`.

## Development

```
go test ./...
```

The tests drive a real browser against a stand-in copy of the form (`testdata/form.html`) and never contact the post service.
They are skipped if no browser is found. Building needs Go 1.27.5 or later; there are no other Go dependencies.
The logic that fills in the form is in `internal/epost/fill.js`.

`docs/openapi.json` is generated from the server's route table and the Go types: after changing the API or a field,
run `go generate ./...`. The tests fail while the file is out of date.

How cypost is built, and why: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

Commit messages follow [Conventional Commits](https://www.conventionalcommits.org), e.g. `fix: fixed label download`.
Run `git config core.hooksPath .githooks` once after cloning to have this checked on every commit.

Every pull request runs the [CI workflow](.github/workflows/ci.yml) (formatting, generated files up to date, vet, all tests), which must pass
before merging into `main`.

The commits decide the version: `feat` → minor, a breaking change (`!` or `BREAKING CHANGE:`) → major, anything
else → patch. `scripts/next-version -v` prints it, and so does the summary of every CI run. Pull requests are
squash-merged with their title as the commit message, so the title has to follow the same format.

To release, a repository admin presses **Actions → release → Run workflow** on `main`. The
[release workflow](.github/workflows/release.yml) works out the version from the commits, runs the tests, tags the
commit, publishes the GitHub release with the binaries and pushes the image to GHCR. Nobody types a version.

## Disclaimer and limitation of liability

**Unofficial.** cypost is an independent, unofficial client. It is not made, endorsed, supported or approved by
Cyprus Post (ΚΥΠΡΙΑΚΑ ΤΑΧΥΔΡΟΜΕΙΑ) or any government body. "Cyprus Post" and "ePost" are named only to say which
public service cypost works with. cypost uses the same public guest form that anyone can fill in by hand, and Cyprus
Post may change or restrict that form at any time, which can stop cypost from working without notice.

**Personal use only.** cypost is intended for personal use: creating your own shipments, one at a time.
It must not be used for the mass creation of shipments, such as creating shipments in bulk, running it in loops
or at high frequency, or offering it as a service to others. Do not put a load on the ePost service that a person
filling in the form by hand would not.

**No abuse.** Using cypost for malicious purposes, to cause harm, or in any abusive manner is strictly prohibited.
This includes, among other things, false or misleading customs declarations, shipping dangerous or prohibited goods,
using other people's personal data without a lawful reason, fraud, and any attempt to disrupt, overload or get around
the rules or limits of the ePost service.

**Cyprus Post's terms apply.** Every shipment is a contract between you and Cyprus Post. By using
`--accept-declarations` you make the form's declarations yourself and agree to the
[Terms and Conditions](https://epost.cypruspost.gov.cy/Content/TermsOfServicePdf/terms-en.pdf) and the rules in the
[Dangerous and Prohibited Goods Leaflet](https://epost.cypruspost.gov.cy/Content/DangerousProhibitedGoods/upuFlyer2021En.pdf). You alone are responsible for the shipments you create, the
accuracy of their data and customs declarations, the fees and duties, and compliance with the laws of every country
involved, including data protection law for the recipients' personal data.

**No warranty.** cypost is provided "as is", without warranty of any kind, express or implied, including but not
limited to the warranties of merchantability, fitness for a particular purpose, accuracy and non-infringement.
It may contain errors, fill in the form wrongly, or report a result that differs from what Cyprus Post recorded.
Check every shipment, its label and its declaration before you hand it in.

**Limitation of liability.** To the maximum extent permitted by law, the authors and contributors of cypost are not
liable for any claim, damages or other liability, whether in contract, tort or otherwise, arising from or in connection
with cypost or its use. This includes, without limitation, duplicate, lost, delayed, rejected or wrongly declared
shipments, fees, duties, fines or penalties, lost profits, data loss, and any action taken by Cyprus Post, customs
or other authorities. If you do not agree with these terms, do not use cypost.

## License

cypost is released under the [MIT License](LICENSE). The disclaimer above applies in addition to it; where the two
overlap, the MIT License governs the use, copying and distribution of the code.
