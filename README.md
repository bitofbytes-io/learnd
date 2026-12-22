# Learnd

Learnd is a self-hosted learning journal for saving articles, videos, podcasts, and other resources. It can enrich YouTube links and optionally generate short summaries with Gemini.

## Requirements

- Docker 24+
- PostgreSQL 15+
- Go matching `go.mod` for local development and CI
- `curl` and `sha256sum` (or macOS `shasum`) for the pinned Tailwind CLI
- Goose for database migrations
- Optional Google API keys for the [Gemini API](https://ai.google.dev/gemini-api/docs/api-key) and [YouTube Data API v3](https://developers.google.com/youtube/v3/getting-started)

## Build the image

```bash
make tail-prod
docker build -t learnd:local .
```

## Configure the application

Generate a strong shared login token:

```bash
openssl rand -base64 32
```

Create an untracked `learnd.env` file:

```dotenv
DATABASE_URL=postgres://learnd:change-me@db:5432/learnd?sslmode=disable
API_TOKEN=replace-with-generated-token
PORT=4500
SECURE_COOKIES=false
LOG_LEVEL=info
GEMINI_API_KEY=
GEMINI_MODEL=gemini-3.1-flash-lite
YOUTUBE_API_KEY=
```

Do not commit this file.

| Setting | Required | Purpose |
| --- | --- | --- |
| `DATABASE_URL` | Yes | PostgreSQL connection string |
| `API_TOKEN` | Yes | Shared login credential |
| `PORT` | No | HTTP port; defaults to `4500` |
| `SECURE_COOKIES` | No | Set `false` for local HTTP; defaults to `true` |
| `LOG_LEVEL` | No | Application log level; defaults to `info` |
| `METRICS_ADDR` | No | Address of the internal Prometheus listener; defaults to `:9464`, and `off` disables it. See [Metrics](#metrics) |
| `APP_TIMEZONE` | No | IANA time zone for entering and displaying activity times and for report/CSV calendar days; defaults to `America/New_York`. Time zone data is built into the binary |
| `GEMINI_API_KEY` | No | Enables AI-generated summaries |
| `GEMINI_MODEL` | No | Gemini model name; defaults to `gemini-3.1-flash-lite` |
| `YOUTUBE_API_KEY` | No | Enables YouTube title, description, and duration enrichment |
| `YOUTUBE_BACKFILL_INTERVAL` | No | Minimum time between background YouTube backfill steps across all replicas. Defaults to `20s`. Use a longer duration such as `1m` for a smaller quota. |

Secrets support corresponding `*_FILE` variables. The application also checks default files under `/run/secrets/learnd_*` for the database, login token, Gemini key, and YouTube key.

## Activity dates and YouTube history

Entries use the date you saved them by default. Choose **Set activity date** on Capture or Edit to enter a different date and time in the app’s time zone. To change it, select the date beside **Activity** on Edit. **Use saved date** clears it. If the clocks go back and a time occurs twice, choose the first or second occurrence.

The dashboard, reports and CSV date filters use the activity time when present and otherwise fall back to the saved date. CSV exports include the explicit activity timestamp (when provided) and the creation timestamp. Editing other fields preserves the original timestamp, including seconds.

With YouTube enrichment enabled, direct YouTube video links use the Data API. A link to another website that contains a YouTube URL in its query is still a link to that website. The web enricher fetches the submitted public page, including its query string, without the YouTube API key.

To bring in YouTube history, select **Import YouTube watch history** on Capture:

1. Unzip your Google Takeout export and select its English-language `watch-history.html` (up to 32 MiB and 50,000 rows).
2. Choose **Preview** to see how many entries are ready to add, repeated, or skipped. Preview does not write any entries.
3. Choose **Import entries** to save the previewed file. If JavaScript is off, reselect that same file first.

Learnd treats zone labels in the archive as written (for example, EST is UTC−05:00) and preserves seconds. Repeated imports skip the same YouTube video at the same instant but keep rewatches at different instants. An existing manual entry is only matched if it has an explicit watch time. Entries without a supported video link or valid timestamp are reported as skipped. Learnd doesn't retain the uploaded HTML or queue enrichment/summaries automatically for imported entries. Importing records when each watch was logged, not how much of the video you watched; time spent stays blank unless you enter it.

## Fill missing YouTube details

On Capture, open **Fill missing YouTube details** to see how many lookups and summaries are eligible across the journal. Choose **Fill missing details** to start. You can close the page and return to check progress, pause or resume. A run covers the entries saved when you start it. Later imports stay private until you start another run.

- With `YOUTUBE_API_KEY`, Learnd sends video IDs to YouTube for missing descriptions and metadata needed before summarization. It saves video duration separately from time spent watching.
- With Gemini enabled, Learnd fills blank summaries after enrichment succeeds. It reuses a cached summary for the same video when available. Otherwise it sends the title, description and tag to Gemini. API usage may incur charges.
- Existing text, watch times, active jobs and explicit summary refreshes are preserved. Deleted or private videos can fail, and some videos have no description. Check **Show failed** on Capture for errors.

The backfill starts at most one step every 20 seconds by default, shared by all replicas. A lookup and a summary are separate steps. Set `YOUTUBE_BACKFILL_INTERVAL` consistently on all replicas to slow it down. Regular captures and manual retries run independently and can use the same provider quotas. A backfill HTTP 429 or 403 pauses the run with the entry still queued. Check your quota or API access before choosing **Resume**. The worker retries saving a pause during a temporary database outage. If the database stays unavailable through lease expiry or worker shutdown, the pause may be lost.

If a provider becomes unavailable, work that needs it stays queued. Restore the provider to finish the run before starting another one.

For deployment and rollback, follow the [worker rollout guide](docs/worker-rollout.md).

## Retrying failed jobs

When a provider call fails, the entry shows a failed icon. The dashboard banner counts entries with retryable failures. **Show failed** (`/?status=failed`) lists all failures, including summary failures while Gemini is disabled. **Retry all failed** requeues failed enrichments and, when Gemini is enabled, failed summaries. A requeued summary keeps its displayed text and bypasses the cache.

To generate a summary for just one imported entry, use **Re-fetch** first. Once enrichment succeeds, reload the editor. **Re-summarize** requires Gemini and a saved title or description. You can always write a summary by hand.

The requeue touches only entries whose status is `failed`, so in-flight jobs and their leases are left alone, and running it again finds nothing new. Each click requeues at most 50 failed enrichments and 50 failed summaries, oldest first; click again for the rest. It needs no extra configuration.

## Database and migrations

```bash
docker network create learnd

docker run -d --name db --network learnd \
  -e POSTGRES_DB=learnd \
  -e POSTGRES_USER=learnd \
  -e POSTGRES_PASSWORD=change-me \
  -p 5432:5432 \
  -v learnd-postgres:/var/lib/postgresql/data \
  postgres:17

until docker exec db pg_isready -U learnd -d learnd >/dev/null 2>&1; do sleep 1; done
```

Learnd embeds the SQL migrations in its binary and applies any pending ones at startup, before the HTTP server and background worker start. It records them in the same `goose_db_version` table the Goose CLI uses, so versions already applied by hand are skipped. If a migration fails, Learnd exits non-zero and never serves traffic, which stops a rolling deploy. Replicas that start together take a PostgreSQL advisory lock, so only one applies migrations while the others wait. No extra configuration is needed.


Startup allows 10 seconds to connect, then 60 seconds total for migrations,
including advisory-lock waiting. Lock acquisition makes an initial attempt, then up to 30
one-second retries (about 30 seconds of waiting when queries respond promptly);
releasing it makes an initial attempt, then up to 5 one-second retries, and
cleanup is capped at 5 seconds. Configure
the deployment healthcheck `start_period` to at least **90 seconds** in both
Dined and Learnd before deploying these limits. SIGTERM or SIGINT cancels startup;
a canceled or timed-out migration exits non-zero and logs the reason without
connection details. Transactional migrations roll back the interrupted migration;
previously completed migrations remain applied.

Migrations run as the runtime role from `DATABASE_URL`. It needs schema CREATE
and DDL/ownership rights for the app tables and `goose_db_version`, in addition
to normal application DML privileges. Learnd currently uses PostgreSQL's built-in UUID function and does not install
`pgcrypto`. If an extension is required by a future migration, provision it first
or grant its required privileges; fresh Dined databases require `pgcrypto`.
Do not assume a DML-only runtime role can migrate the database.

Table-rewriting DDL can hold ACCESS EXCLUSIVE locks while old replicas still
serve traffic. Schedule a maintenance window, stop/drain old replicas, apply the
migration explicitly, then start the new image for these changes. In particular,
Learnd migration 009 adds a stored generated search column and can rewrite
`entries`. Keep rollout migrations additive and compatible with the previous
image; use the manual migration path during maintenance for work that exceeds
the startup budget.

You can still inspect or apply migrations with the Goose CLI:

```bash
go install github.com/pressly/goose/v3/cmd/goose@latest
export DATABASE_URL='postgres://learnd:change-me@localhost:5432/learnd?sslmode=disable'
goose -dir migrations postgres "$DATABASE_URL" status
```

## Run with Docker

```bash
docker run --rm --name learnd --network learnd \
  --env-file learnd.env \
  -p 4500:4500 \
  learnd:local
```

Open <http://localhost:4500> and sign in with the configured `API_TOKEN`. Neither probe needs auth: <http://localhost:4500/health> returns `ok` while the process is up, and <http://localhost:4500/ready> pings the database (2 s timeout, one ping at a time, result reused for 1 s) and returns `{"status":"ok","db":"ok"}`, or HTTP 503 with `{"status":"degraded","db":"error"}` when the database is unreachable.

The optional Google keys are independent: omit the Gemini key to disable summaries, or omit the YouTube key to disable YouTube-specific enrichment. For production, restrict enabled keys to their intended APIs and load them from a secret manager.

## Metrics

`METRICS_ADDR` is trimmed and `off` is case-insensitive. Other values must be `host:port` with a numeric port from 0 to 65535 (IPv6 addresses need brackets). A malformed `host:port` or port stops startup; the host itself is not validated or resolved at startup, so a bad host fails when the listener binds and is logged without stopping the app. Keep the metrics port private and never publish it through Docker or the public proxy.

Learnd serves Prometheus metrics at `GET /metrics` on a separate internal listener, `METRICS_ADDR` (default `:9464`). The public router on `PORT` never serves `/metrics`, so a public Traefik route cannot expose it. Scrape the listener over the internal overlay network, and do not publish the port. When running Learnd directly on a host, as `make run` does, set `METRICS_ADDR=127.0.0.1:9464` unless Prometheus must scrape it remotely, and restrict remote access to the monitoring network. Set `METRICS_ADDR=off` to disable the listener. If the address cannot be bound, Learnd logs the error and keeps serving. The listener shuts down gracefully with the app.

| Metric | Labels | Meaning |
| --- | --- | --- |
| `http_requests_total`, `http_request_duration_seconds` | `method`, `route`, `code` | Requests and latency on the public router. `route` is the chi route pattern, such as `/entries/{id}/edit`, or `unmatched`. `/health`, `/ready` and `/metrics` are not recorded |
| `pgxpool_*` | none | Database pool stats: acquired, idle, total and max connections, acquire counts and wait time |
| `learnd_login_failures_total` | `reason` | Rejected credentials: `invalid_key`, `missing_key` and `invalid_request` from the login form, `invalid_bearer_token` for API clients, and `invalid_cookie` for stale browser sessions |
| `learnd_jobs_total` | `job`, `result` | Background jobs by `job` (`enrichment` or `summary`) and `result` (`success`, `failure` once the job is marked failed, or `skipped` for a summary with nothing to summarize). Jobs returned to pending at shutdown, discarded after a refresh, or left leased for retry by a database error are not counted |

Go runtime (`go_*`) and process (`process_*`) metrics are also exported.

## Development

```bash
cp local.mk.example local.mk
make run
make test
```

`make test` runs every package under the Go race detector (`go test -race ./...`), which requires cgo and a C compiler (`gcc`). CI uses the same target.

`TestEditPageSummaryRequest` submits the edit form in headless Chrome against a local test server using the bundled HTMX script. It skips locally if `google-chrome` is missing from `PATH`. GitHub Actions requires Chrome for this test.

`make templ` runs the exact Templ version from `go.mod`. Commit its generated `*_templ.go` files with source changes; `make check-templ` rejects tracked changes and untracked generated files after regeneration. CI runs both before testing. `make lint` checks formatting of every handwritten Go file, including files excluded from the current OS or build tags, and runs the pinned golangci-lint version from the Makefile with errcheck, staticcheck, govet, ineffassign, and gosec.

`make vuln` runs the govulncheck version pinned in the Makefile (`GOVULNCHECK_VERSION`, tracked by Renovate) against `./...` and fails when a known vulnerability is reachable from the code. It needs network access to fetch the tool and the vulnerability database, but no API keys. CI runs it on every pull request and push to `main`.

`make tail-prod` and `make tail-watch` download the standalone Tailwind v4 release pinned in [`tools/tailwind.env`](tools/tailwind.env). The same wrapper is used in CI and local builds on macOS or glibc Linux (arm64/x86_64). Downloads go to a temporary file, are SHA-256 verified before installation or execution, and are cached under ignored `bin/tools/`; cached binaries are verified on every run. A download or checksum failure stops the build and cleans up the temporary file. No system-wide install is needed.

Renovate discovers both tool versions. A Tailwind update must change the version **and every platform checksum** in `tools/tailwind.env` together, after checking the release’s `sha256sums.txt` against its published asset digests. Version-only updates intentionally fail verification until the matching hashes are reviewed. Keep Tailwind on v4 unless a separate compatibility change is approved, then run `make tail-prod` and smoke-test the UI.

Use `make migrate`, `make migrate-status`, and `make migrate-down` for database maintenance. Set `SECURE_COOKIES=true` when serving the application over production HTTPS.

## Browser security headers

Every public-router response includes `nosniff`, `Referrer-Policy: same-origin`, and clickjacking protection (`X-Frame-Options: DENY` and CSP `frame-ancestors 'none'`). The starter CSP defaults to same-origin resources, blocks objects, and limits forms and base URLs to the application origin. Google Fonts CSS/font hosts are allowed explicitly; htmx and the production Umami proxy remain same-origin. Local HTTP development does not force an HTTPS upgrade.

The existing inline templ scripts (toasts, filters, edit/report controls and bookmarklet setup) require `script-src 'unsafe-inline'`; htmx `hx-on` form-reset handlers require `'unsafe-eval'`. Existing inline styles and htmx indicators require `style-src 'unsafe-inline'`. These are compatibility allowances confined to their respective directives, not permission for arbitrary external script hosts. Moving handlers to external scripts and replacing eval-dependent htmx behavior is a separate prerequisite to tightening them. The bookmarklet opens the normal authenticated capture URL; no auth bypass is added.

## License

Learnd is available under the [MIT License](LICENSE).
