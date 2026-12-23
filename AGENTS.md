# Agent Guidance

- Edit and commit `.templ` and Tailwind sources. Regenerate with `make templ tail-prod`. Git ignores `*_templ.go` and `static/styles.css`. Do not hand-edit or commit these outputs.
- Run `make templ` before direct Go commands such as `go build` and `go mod tidy` on a fresh checkout or after template changes. Keep both generated outputs in the Docker build context.
- Keep Gemini and YouTube integrations optional so the core journal works without either API key.
- Do not add authentication bypass routes. Browser auth state belongs only under the ignored `.auth/` directory and must never be committed.
- Use `make run` for generated Templ/CSS plus `go run ./cmd/learnd`; use `make dev` for the `air` live-reload workflow, whose `.air.toml` `pre_cmd` runs `make templ tail-prod` so it uses the same pinned Templ and Tailwind tooling as CI (no Node/npx).
- `make build` regenerates Templ and minified CSS, creates `bin/` if needed, and writes `bin/learnd`.
- The app applies pending embedded migrations (`migrations/embed.go`, `internal/migrate`) at startup and exits on failure; keep migrations additive so the previous image still runs during a rollout. Database helpers are `make migrate`, `make migrate-status`, and `make migrate-down`; they require `DATABASE_URL` to be configured locally.
- Run `make test` for all changes. To reproduce CI, run `bash test-support/check-staged-templ-update_test.sh`, `make templ lint vuln tail-prod test`, then `go build ./cmd/learnd`. `make lint` runs `govet` through golangci-lint, including on generated `*_templ.go` files. `make test` generates templates and uses the race detector, which requires cgo and a C compiler.
- PostgreSQL regression tests require `LEARND_TEST_DATABASE_URL` to reference a disposable database; without it they skip. `make test` already covers worker changes under `-race`.
- Follow `docs/worker-rollout.md` for lease migrations and rollback: never run old and new workers together, keep migration 008 in place, and preserve `summary_force_refresh` until every captured refresh completes.
