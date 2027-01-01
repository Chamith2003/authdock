# Windows 11 setup

Use Go 1.25 or newer and PostgreSQL 15+ with its command-line tools. These examples use PostgreSQL 18 and Windows PowerShell. Open PowerShell in the project root. The authorization demo and ordinary tests work without a database. The nine live tests skip until explicitly enabled. Start with a fresh PowerShell session without inherited PG, DB or AUTHDOCK_TEST settings.

```powershell
go version
go mod download
go test ./...
go run ./cmd/demo
```

Expect `12/12 checks passed`. A PASS followed by false is an expected refusal.

## 1. Create an isolated local PostgreSQL instance once

Use an ordinary, non-administrator PowerShell window. This creates a dedicated development cluster outside the repository on port 55432, separate from any Windows PostgreSQL service. Adjust the PostgreSQL installation path for your version. Use a fresh directory and a free port. Stop if a command fails. Never use an existing deployment for these checks.

```powershell
$env:Path = "C:\Program Files\PostgreSQL\18\bin;$env:Path"
$data = Join-Path $env:LOCALAPPDATA 'AuthDock\pg-dev'
$env:DB_PORT = '55432'
if (Test-Path -LiteralPath $data) { throw 'Choose a fresh directory or use the existing cluster instructions below.' }
initdb -D $data -U postgres -A scram-sha-256 -W -E UTF8 --no-locale
if ($LASTEXITCODE) { throw 'Cluster initialization failed' }
pg_ctl -D $data -l "$data\server.log" -o "-h 127.0.0.1 -p $env:DB_PORT" -w start
if ($LASTEXITCODE) { throw 'Cluster startup failed' }
createdb -h 127.0.0.1 -p $env:DB_PORT -U postgres authdock_dev
if ($LASTEXITCODE) { throw 'Database creation failed' }
psql -X -h 127.0.0.1 -p $env:DB_PORT -U postgres -d authdock_dev -v ON_ERROR_STOP=1 -f db/migrations/001_approach_b.sql -f db/check.sql -f db/runtime.sql -c '\password authdock_runtime'
if ($LASTEXITCODE) { throw 'Check the last completed setup step before continuing' }
```

Choose the **administrator password** at the `initdb` prompt. Use it for `createdb` and the initial `psql` connection. At the final two prompts choose a **different runtime password** for `authdock_runtime`. The psql password command keeps it out of shell history. Never enter either password directly into a command or commit it.

The migration creates the 14 tables and permission view. The isolation check creates a temporary probe role with broad test grants, prints PASS and rolls back its fixtures and grants. Of these SQL files, only `db/check.sql` is repeatable. The separate [runtime script](../db/runtime.sql) creates a cluster-wide login and grants CONNECT without application table grants. Use a fresh dedicated cluster with default PostgreSQL 15+ schema permissions. Review any pre-existing PUBLIC privileges separately.

On later runs, set the first three variables above and check `pg_ctl -D $data status`. Use the same `pg_ctl ... start` command if your dedicated instance is stopped. Skip initialization, database creation, migration and role setup.

## 2. Configure the API and run the live test

[.env.example](../.env.example) documents process environment variables. Go reads them from PowerShell and does not load a file automatically. Both listeners in this example use loopback. The API connects to 127.0.0.1 as `authdock_runtime`, requires SCRAM password authentication and uses local TCP without TLS. Keep this setup local.

| Variable | Default | Valid values |
|---|---|---|
| DB_PASSWORD | Required | Nonblank runtime password |
| DB_NAME | authdock_dev | 1–63 ASCII letters, digits or underscores, starting with a letter or underscore |
| DB_PORT | 5432 | 1–65535, use 55432 for the dedicated instance |
| HTTP_PORT | 8080 | 1–65535, different from DB_PORT |
| DB_MAX_CONNS | 5 | 1–100 connections per process |
| DB_CONNECT_TIMEOUT | 3s | Positive duration up to 10s for dialing and separately for the role check |
| DB_PING_TIMEOUT | 2s | Positive duration up to 5s for the entire readiness request's database work |
| OWNER_INVITATION_TTL | 24h | Whole seconds from 1s to 168h. Use Go durations such as 30m. |

The pool opens connections on demand, keeps a minimum of zero, retires idle connections after five minutes and limits connection lifetime to one hour. Each new connection checks for elevated role attributes, role memberships, database or public schema creation privileges, ownership of public relations and a preconfigured tenant setting. The health endpoints never read tenant records.

```powershell
$env:DB_NAME = 'authdock_dev'
$env:DB_PORT = '55432'
$env:DB_PASSWORD = [System.Net.NetworkCredential]::new('', (Read-Host 'Runtime password' -AsSecureString)).Password
$env:AUTHDOCK_TEST_POSTGRES = '1'
try {
    go test -count=1 -v -run '^TestPostgresConnectivity$' ./internal/database
    if ($LASTEXITCODE) { throw 'Connectivity check failed' }
} finally {
    Remove-Item Env:AUTHDOCK_TEST_POSTGRES
}
go run ./cmd/api
```

Expect PASS for `TestPostgresConnectivity` and a JSON startup log. The password is in the current process environment and inherited by child processes. Keep this shell dedicated to the project. Use Ctrl+C to drain HTTP requests before the pool closes, then run `Remove-Item Env:DB_PASSWORD`.

## 3. Check liveness, readiness and recovery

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

## 4. Run development checks

```powershell
gofmt -l cmd internal
go vet ./...
go build ./...
go test -count=1 -cover ./...
go test -race -cover -ldflags=-linkmode=external ./...
```

Formatting should print no paths. Race checks require cgo and a supported C compiler. External linking worked with the local Windows MinGW setup. Linux CI uses `go test -race -cover ./...` and runs a separate PostgreSQL 16 job with disposable credentials.

## 5. Verify tenant transactions

Use the [Milestone 2 PowerShell instructions](TESTING.md#tenant-transactions-on-windows-11) to create a separate disposable database called `authdock_tx_test`. It uses the same cluster-wide runtime login from step 1. The fixture grants column access only in that database. Keep the API pointed at `authdock_dev`.

## 6. Install sqlc on Windows 11 x64

The repository includes generated Go source, so ordinary Go builds do not require the generator. For SQL work, run these commands from the project root. The [version pin](../.sqlc-version) selects the [official sqlc release](https://github.com/sqlc-dev/sqlc/releases/tag/v1.32.0). The archive and executable stay in the ignored `bin` directory.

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

## 7. Edit and generate queries

1. Add named statements under [db/queries](../db/queries). Use `-- name: GetApplicationByAudience :one` for the existing single-row lookup. Bind parameters with `sqlc.arg(...)` and include an explicit tenant predicate. Select only the columns the operation needs.
2. [sqlc.yaml](../sqlc.yaml) analyzes the PostgreSQL migration files and produces pgx/v5 code in [dbgen](../internal/database/internal/dbgen). It excludes runtime and test setup scripts. No database credentials are needed for generation.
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

See the [repository boundary](ARCHITECTURE.md#repository-boundary) for an example of using a transaction-bound query and the [verification guide](TESTING.md) for the full disposable database suite.
