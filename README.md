# AuthDock | Approach B

An educational Go and PostgreSQL starter for independent organization accounts. In the example, chamith@example.com resolves to U001 in ABC Hotels and U002 in the university. The two accounts may use different credentials. U001 has a manager role for reservations and read-only access to reports. T003 is a second hotel using the same API.

## Start on Windows 11

Use Go 1.25 or newer and PostgreSQL 15+ with its command-line tools. These examples use PostgreSQL 18 and Windows PowerShell. Open PowerShell in the project root. The authorization demo and ordinary tests work without a database. The live connectivity test skips until explicitly enabled.

```powershell
go version
go mod download
go test ./...
go run ./cmd/demo
```

Expect `12/12 checks passed`. A PASS followed by false is an expected refusal.

### 1. Create an isolated local PostgreSQL instance once

Use an ordinary, non-administrator PowerShell window. This creates a dedicated development cluster outside the repository on port 55432, separate from any Windows PostgreSQL service. Adjust the PostgreSQL installation path for your version. Use a fresh directory and a free port. Stop if a command fails. Never use an existing deployment for these checks.

```powershell
$env:Path = "C:\Program Files\PostgreSQL\18\bin;$env:Path"
$data = Join-Path $env:LOCALAPPDATA 'AuthDock\pg-dev'
$env:DB_PORT = '55432'
initdb -D $data -U postgres -A scram-sha-256 -W -E UTF8 --no-locale
pg_ctl -D $data -l "$data\server.log" -o "-h 127.0.0.1 -p $env:DB_PORT" -w start
createdb -h 127.0.0.1 -p $env:DB_PORT -U postgres authdock_dev
psql -X -h 127.0.0.1 -p $env:DB_PORT -U postgres -d authdock_dev -v ON_ERROR_STOP=1 -f db/migrations/001_approach_b.sql -f db/check.sql -f db/runtime.sql -c '\password authdock_runtime'
```

Choose the **administrator password** at the `initdb` prompt. Use it for `createdb` and the initial `psql` connection. At the final two prompts choose a **different runtime password** for `authdock_runtime`. The psql password command keeps it out of shell history. Never enter either password directly into a command or commit it.

The migration creates the 14 tables and permission view. The isolation check creates a temporary probe role with broad test grants, prints PASS and rolls back its fixtures and grants. Only `db/check.sql` is repeatable. The separate [runtime script](db/runtime.sql) creates a cluster-wide login and grants CONNECT without application table grants. Use a fresh dedicated cluster with default PostgreSQL 15+ schema permissions. Review any pre-existing PUBLIC privileges separately.

On later runs, set the first three variables above and use the same `pg_ctl ... start` command if the instance is stopped. Skip initialization, database creation, migration and role setup.

### 2. Configure the API and run the live test

[.env.example](.env.example) documents process environment variables. Go reads them from PowerShell and does not load a file automatically. Both listeners in this example use loopback. The API connects to 127.0.0.1 as `authdock_runtime`, requires SCRAM password authentication and uses local TCP without TLS. Keep this setup local.

| Variable | Default | Valid values |
|---|---|---|
| DB_PASSWORD | Required | Nonblank runtime password |
| DB_NAME | authdock_dev | 1–63 ASCII letters, digits or underscores, starting with a letter or underscore |
| DB_PORT | 5432 | 1–65535, use 55432 for the dedicated instance |
| HTTP_PORT | 8080 | 1–65535, different from DB_PORT |
| DB_MAX_CONNS | 5 | 1–100 connections per process |
| DB_CONNECT_TIMEOUT | 3s | Positive duration up to 10s for dialing and separately for the role check |
| DB_PING_TIMEOUT | 2s | Positive duration up to 5s for the entire readiness request's database work |

The pool opens connections on demand, keeps a minimum of zero, retires idle connections after five minutes and limits connection lifetime to one hour. Each new connection checks for elevated role attributes, role memberships, database or public schema creation privileges, ownership of public relations and a preconfigured tenant setting. The health endpoints never read tenant records.

```powershell
$env:DB_NAME = 'authdock_dev'
$env:DB_PORT = '55432'
$env:DB_PASSWORD = [System.Net.NetworkCredential]::new('', (Read-Host 'Runtime password' -AsSecureString)).Password
$env:AUTHDOCK_TEST_POSTGRES = '1'
go test -count=1 -v ./internal/database
Remove-Item Env:AUTHDOCK_TEST_POSTGRES
go run ./cmd/api
```

Expect PASS for `TestPostgresConnectivity` and a JSON startup log. The password is in the current process environment and inherited by child processes. Keep this shell dedicated to the project. Use Ctrl+C to drain HTTP requests before the pool closes, then run `Remove-Item Env:DB_PASSWORD`.

### 3. Check liveness, readiness and recovery

Leave the API running. Open a second PowerShell window and run the following commands against **only the dedicated development cluster from step 1**.

```powershell
$env:Path = "C:\Program Files\PostgreSQL\18\bin;$env:Path"
$data = Join-Path $env:LOCALAPPDATA 'AuthDock\pg-dev'
curl.exe -i http://127.0.0.1:8080/healthz
curl.exe -i http://127.0.0.1:8080/readyz
pg_ctl -D $data -m fast -w stop
curl.exe -i http://127.0.0.1:8080/healthz
curl.exe -i http://127.0.0.1:8080/readyz
pg_ctl -D $data -l "$data\server.log" -o "-h 127.0.0.1 -p 55432" -w start
curl.exe -i http://127.0.0.1:8080/readyz
```

| State | GET /healthz | GET /readyz |
|---|---|---|
| PostgreSQL available | 200 `{"status":"ok"}` | 200 `{"status":"ready"}` |
| PostgreSQL unavailable | 200 `{"status":"ok"}` | 503 `{"status":"unavailable"}` |
| PostgreSQL restored | 200 `{"status":"ok"}` | 200 on the next successful ping |

Readiness checks connectivity on every request. It does not check migrations or application data. A missing password or malformed setting stops startup with a safe error. A wrong password, missing role, failed role check or unavailable database produces 503 while the API keeps running. Correcting process environment values requires restarting the API. After testing, stop the dedicated database with `pg_ctl -D $data -m fast -w stop`.

### 4. Run development checks

```powershell
gofmt -l cmd internal
go vet ./...
go build ./...
go test -count=1 -cover ./...
go test -race -cover -ldflags=-linkmode=external ./...
```

Formatting should print no paths. Race checks require cgo and a supported C compiler. External linking worked with the local Windows MinGW setup. Linux CI uses `go test -race -cover ./...` and runs a separate PostgreSQL 16 job with disposable credentials.

### 5. Verify tenant transactions

Use the [Milestone 2 PowerShell instructions](docs/TESTING.md#tenant-transactions-on-windows-11) to create a separate disposable database called `authdock_tx_test`. It uses the same cluster-wide runtime login from step 1. The fixture grants column access only in that database. Keep the API pointed at `authdock_dev`.

Construct the [transaction runner](internal/database/tenant.go) once with `database.NewTenantTx(pool)` and inject it into the service that owns a unit of work. Only trusted application code may select the tenant. Parsing a UUID verifies its shape. The application must independently establish the caller's authority before starting the transaction.

```go
// The caller already verified this tenant and set a deadline on ctx.
func lookup(ctx context.Context, transactions *database.TenantTx, id database.TenantID, audience string) (database.ApplicationSummary, error) {
    var result database.ApplicationSummary
    err := transactions.Run(ctx, id, func(ctx context.Context, q database.DBTX) error {
        repo := database.NewApplicationRepository(q)
        app, err := repo.GetByAudience(ctx, id, audience)
        result = app
        return err
    })
    if err != nil {
        return database.ApplicationSummary{}, err
    }
    return result, nil
}
```

Use the callback's query handle for every statement, keep explicit tenant predicates and close any result rows before returning. Never use a pool query inside the callback, retain its handle or issue session settings or transaction commands from a repository. The runner binds the tenant on a single connection with `set_config('app.tenant_id', $1, true)`. PostgreSQL restores the prior setting at commit or rollback. The existing RLS policies treat a missing or empty setting as out of scope.

Pass a context with a deadline appropriate to the operation. The runner checks cancellation before beginning and before committing. Callback errors and panics trigger deferred rollback with an independent five-second cleanup deadline. A failed commit is returned to the caller. If the network fails during commit, the outcome can be uncertain. Reconcile the operation before retrying a write.

### 6. Install sqlc on Windows 11 x64

The repository includes generated Go source, so ordinary Go builds do not require the generator. For SQL work, run these commands from the project root. The [version pin](.sqlc-version) selects the [official sqlc release](https://github.com/sqlc-dev/sqlc/releases/tag/v1.32.0). The archive and executable stay in the ignored `bin` directory.

```powershell
$version = (Get-Content -Raw .sqlc-version).Trim()
$dir = ".\bin\sqlc-$version"
New-Item -ItemType Directory -Force -Path $dir | Out-Null
$archive = "$dir\sqlc.zip"
curl.exe -fLsS --retry 2 "https://github.com/sqlc-dev/sqlc/releases/download/v$version/sqlc_${version}_windows_amd64.zip" -o $archive
if ($LASTEXITCODE -ne 0) { throw 'sqlc download failed' }
if ((Get-FileHash $archive -Algorithm SHA256).Hash -ne '18cd7fc354f8c46fd0a2d1c66c13747793237c3788984706394a2233696bfc57') { throw 'sqlc checksum mismatch' }
Expand-Archive -LiteralPath $archive -DestinationPath $dir -Force
$sqlc = "$dir\sqlc.exe"
& $sqlc version
```

On a new terminal, set `$sqlc` as shown below. When upgrading, update the pin and both archive checksums (Windows here and Linux in CI), regenerate and review the diff.

### 7. Edit and generate queries

1. Add named statements under [db/queries](db/queries). Use `-- name: GetApplicationByAudience :one` for the existing single-row lookup. Bind parameters with `sqlc.arg(...)` and include an explicit tenant predicate. Select only the columns the operation needs.
2. [sqlc.yaml](sqlc.yaml) analyzes the PostgreSQL migration files and produces pgx/v5 code in [dbgen](internal/database/internal/dbgen). It excludes runtime and test setup scripts. No database credentials are needed for generation.
3. Run the following commands, review the generated changes and include them with the SQL in source control. Never edit generated files manually.

```powershell
$sqlc = ".\bin\sqlc-$((Get-Content -Raw .sqlc-version).Trim())\sqlc.exe"
& $sqlc compile
if ($LASTEXITCODE) { throw 'SQL compilation failed' }
& $sqlc generate
if ($LASTEXITCODE) { throw 'SQL generation failed' }
& $sqlc diff
if ($LASTEXITCODE) { throw 'Generated Go files are out of date' }
go test -count=1 ./internal/database/...
```

Use [sqlc diff](https://docs.sqlc.dev/en/latest/howto/ci-cd.html) **before** generation to check an existing checkout for drift. CI runs compile and diff without regenerating the working tree.

### Repository boundary

The [application repository](internal/database/application.go) translates between Go application types and the [generated query](internal/database/internal/dbgen/applications.sql.go). Its constructor receives the transaction-bound `DBTX` and passes it to `dbgen.New`. Go accepts the handle because it implements the generated interface's methods. Keep generated types inside the adapter. A future repository used in the same unit of work should receive the same callback handle.

The [lookup](db/queries/applications.sql) uses the unique pair `(tenant_id, audience)`. PostgreSQL evaluates both the explicit filter and its existing row policy. The repository returns ID and name only, including for disabled applications. This metadata cannot authorize access. Both missing and hidden rows produce `database.ErrApplicationNotFound`. Check errors with `errors.Is`. Other query errors retain their cause, including cancellation and deadlines. Use results only after `Run` returns successfully.

The normal development login retains connectivity-only permissions. Follow [the disposable database instructions](docs/TESTING.md#tenant-transactions-on-windows-11) for the two extra test-only column grants. An existing Milestone 2 test database needs only the repeatable repository grant script.

## What works

- The [policy demo](internal/access/policy_test.go) uses trusted fixtures. The Go API uses PostgreSQL only for readiness.
- [OpenAPI](api/authdock.openapi.yaml) and the [route index](docs/ROUTES.md) cover the two probes and 32 planned operations. The [original guide](docs/AuthDock_Approach_B.pdf) describes the earlier starter and long-term design.
- Tenant transactions and the sqlc-backed application metadata lookup are exercised in PostgreSQL integration tests. Authentication, management endpoints, cloud resources and deployment remain future work.

## Design invariants

- Resolve the registered client through an operator-controlled registry. Authenticate the user inside its tenant. Bind every later action to the authenticated subject, target API, session, tenant and current membership. Verify the tenant again on the business object. A path, header, client ID or email match alone proves no access.
- Use a separate, non-owner, least-privilege application role without superuser or BYPASSRLS rights. For each transaction bind the verified tenant UUID with parameterized set_config('app.tenant_id', $1, true) before any query. Use that transaction, not a second pool connection. The custom setting is trusted application state, not a credential. Keep explicit tenant filters. The schema does not create runtime roles or grants.
- One trusted issuer, globally unique UUID subjects and one tenant per subject. The demo labels T001 and U001 are readable aliases. An audience can recur in different tenants. Membership roles match both tenant and app. Tenant administrators are a separate relation. An app's manager role cannot grant tenant or operator authority.
- Registration grants no application access by default. Bootstrap the first owner through a verified one-use invite generated by a separate operator. An authenticated admin must still grant membership and roles. Recheck effective permissions, account and session status for high-impact changes.
- The external control plane, operator registry, OIDC transactions, refresh rotation, client credentials for confidential clients, recovery email delivery and deployment are future work. Use a maintained provider implementation and review storage semantics before integrating. No production-readiness or security audit is claimed.

## Transition from the shared account plan

This is a new baseline, not an upgrade script. For a new project start in a separate folder and database. For an existing installation, retain a verified backup, map applications to organizations, resolve ambiguous ownership, issue fresh per-tenant subjects and enroll users again, map bookings to the right new subject, revoke prior sessions and verify counts and access in staging. Never auto-merge users by email or copy old password hashes to independent tenants. See the guide for the cutover checklist.
