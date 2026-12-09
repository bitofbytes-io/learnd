# Agent Guidance

- Edit `.templ` and Tailwind source files, then regenerate and commit the corresponding `*_templ.go` output; do not hand-edit generated files.
- Treat `static/styles.css` as generated output from `tailwind/styles.css`.
- Keep Gemini and YouTube integrations optional so the core journal works without either API key.
- Do not add authentication bypass routes. Browser auth state belongs only under the ignored `.auth/` directory and must never be committed.
- Use `make run` for generated Templ/CSS plus `go run ./cmd/learnd`; use `make dev` for the `air` live-reload workflow, whose `.air.toml` `pre_cmd` runs `make templ tail-prod` so it uses the same pinned Templ and Tailwind tooling as CI (no Node/npx).
- Create `bin/` before `make build`; the target regenerates Templ and minified CSS, then writes `bin/learnd` without creating the output directory.
- The app applies pending embedded migrations (`migrations/embed.go`, `internal/migrate`) at startup and exits on failure; keep migrations additive so the previous image still runs during a rollout. Database helpers are `make migrate`, `make migrate-status`, and `make migrate-down`; they require `DATABASE_URL` to be configured locally.
- Run `make test`; regenerate Templ and CSS when UI sources change. To match CI, install the `go.mod`-pinned Templ with `go install github.com/a-h/templ/cmd/templ@$(go list -m -f '{{.Version}}' github.com/a-h/templ)`, run `make templ` before `make test` (which runs `go test -race ./...`, so it needs cgo and a C compiler), then run `go vet ./...` and `go build -o /dev/null ./cmd/learnd`.
- PostgreSQL regression tests require `LEARND_TEST_DATABASE_URL` to reference a disposable database; without it they skip. `make test` already covers worker changes under `-race`.
- Follow `docs/worker-rollout.md` for lease migrations and rollback: never run old and new workers together, keep migration 008 in place, and preserve `summary_force_refresh` until every captured refresh completes.
