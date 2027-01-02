# Contributing to AuthDock

Keep changes small enough to explain and verify in one pull request. For a security concern, follow [SECURITY.md](SECURITY.md) before opening an issue.

## Start from dev

Use Git and Go 1.25 or newer. A fresh PowerShell session is enough for the offline tests. Windows race detection needs cgo and a supported C compiler. Database work needs PostgreSQL 15+ with command-line tools and the [pinned sqlc generator](docs/SETUP.md#6-install-sqlc-on-windows-11-x64).

```powershell
git clone https://github.com/Chamith2003/authdock.git
Set-Location authdock
git switch dev
git pull --ff-only origin dev
go mod download
go test ./...
```

The module path is `github.com/Chamith2003/authdock`. Keep it unchanged in a fork. Generated query files are tracked so Go builds can run without the generator.

## Workflow

1. Link the work to an issue. State the behavior to change, what stays out of scope and how to verify it.
2. Keep `main` release-ready. Use `dev` for integration and testing. Branch from current `dev` with a clean working tree. Keep one active feature branch at a time.
3. Use `feature/<issue>-<description>` for short-lived features and `chore/<issue>-<description>` for maintenance. For example, `git switch -c chore/17-alpha-release-preparation` creates a new maintenance branch.
4. Use Conventional Commits such as `feat(platform): support tenant suspension`, `fix(database): restore tenant scope on rollback` or `docs: clarify local setup`. Group related code, tests and documentation.
5. Open a pull request into `dev`. Link the issue, describe the evidence, list skipped checks and wait for CI. Use a separate `dev` → `main` pull request when a release is ready. Retire the short-lived branch after merge.

## Local checks

Run from the repository root in a dedicated shell without integration flags. Stop on failures. For documentation-only changes, check links, examples and whitespace and describe any checks omitted.

```powershell
git status --short --branch
git diff --check
gofmt -l cmd internal
go mod verify
go vet ./...
go build ./...
go test -count=1 -race '-ldflags=-linkmode=external' -cover ./...
go run ./cmd/demo
powershell.exe -NoProfile -File .\db\test\check_lifecycle_credentials.ps1
```

`gofmt -l` should print no paths. Run `gofmt -w` on changed handwritten Go files that need formatting. Expect 12 demo decisions and ten opt-in skips offline. Linux CI uses `go test -race -cover ./...`. If your machine cannot run the race detector, run `go test -count=1 -cover ./...` and report the missing race check.

## SQL and integration tests

- Add a new numbered migration in [db/migrations](db/migrations) for a schema change. Preserve applied migrations. Document order, required roles, effects on existing data and how to resume after failure. Check fresh installation and upgrades on isolated synthetic data.
- Keep role creation, database privileges and test fixtures separate. Preserve forced RLS, least privilege, transaction-local scope and atomic auditing. Never grant extra privileges to make a test pass.
- Put named queries in [db/queries](db/queries). Keep tenant filters explicit. Check `sqlc compile` and `sqlc diff` before editing. After intentional SQL changes, [regenerate with the pinned version](docs/SETUP.md#7-edit-and-generate-queries), review the diff and include generated changes with their source. Never hand-edit `internal/database/internal/dbgen`.
- For changes affecting persistence, authorization, privileges or the integration runner, follow [the disposable setup](docs/TESTING.md#tenant-transactions-on-windows-11) through M6.2 and run the [isolated Go routing checks](docs/TESTING.md#go-client-routing-m63). Use [repeatable verification](docs/TESTING.md#2-repeatable-verification) on the registered test instance. Check all ten suites, seven invitation scenarios and the three audit checks. No live test may skip in that run.
- Keep credentials out of command lines, Git, logs and review material. Use the runner's hidden prompts with distinct passwords. Test data belongs only in an isolated disposable database.

Update the [README](README.md) and affected [architecture](docs/ARCHITECTURE.md), [testing](docs/TESTING.md), [setup](docs/SETUP.md) or [route](docs/ROUTES.md) guides when behavior changes. Keep route status aligned with [OpenAPI](api/authdock.openapi.yaml). Record release-relevant changes under [Unreleased](CHANGELOG.md#unreleased).
