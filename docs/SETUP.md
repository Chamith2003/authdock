# Windows 11 setup

Use Go 1.25 or newer and PostgreSQL 15+ with its command-line tools. These examples use PostgreSQL 18 and Windows PowerShell. Open PowerShell in the project root. The authorization demo and ordinary tests work without a database. The ten live tests skip until explicitly enabled. Start with a fresh PowerShell session without inherited PG, DB or AUTHDOCK_TEST settings.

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

## 8. Install PostgreSQL client routing

For learning, start with [the automatic isolated test](TESTING.md#postgresql-client-routing-m62). It creates its own instance and requires no existing credentials. The instructions below are for an administrator deliberately installing the capability once on a **separate, verified database**. The minimal probe setup does not need it. Never apply disposable scripts to `authdock_dev`.

### Prepare and pause

1. Use a dedicated PostgreSQL 15+ UTF8 installation. On a fresh database apply [001 through 006](../db/migrations) in order. For an upgrade verify the 006 constraint, existing PKs, foreign keys, 14 forced policies, expected role memberships and ACLs, including defaults. Verify a recoverable backup and record the business and platform audit baseline. Use an offline administrator with complete visibility, ownership and authority to install roles and transfer functions. Keep ordinary logins restricted.
2. Inventory client UUIDs, bindings and earlier retirements. A preliminary scan can miss a concurrent registration or deletion. Stop and drain **all** client writers, imports, administrative jobs and conflicting DDL. Block their reconnection and keep consumers offline through all installation commits and verification. Confirm the final list of retired UUIDs with the trusted issuing system. An empty current table cannot establish that no clients were ever issued.
3. If prior deletions cannot be accounted for, **stop**. Migration 006 has no deletion ledger. Do not generate substitute IDs or infer history from current clients. After restoring an old backup, reconcile all later registrations and reservations against trusted history before allowing any issuance or discovery. Resolve conflicts privately, preserving the union of issued identifiers.

### Run once on the verified installation

The following PowerShell example uses the registered disposable database only. Build `$adminArgs` with the [destination preflight](TESTING.md#install-on-the-registered-disposable-database). Verify the cluster directory, endpoint and persistent marker before continuing. Use the same installer for both transactions. Check that `to_regnamespace('routing')` and the four new cluster roles are absent on the first installation. The four scripts commit separately. If 007 is present, use the [upgrade procedure](#upgrade-an-existing-007-installation) instead.

**Fresh only** means no current or previously issued client IDs. Select this mode only for a genuinely new installation.

```powershell
$inventory = @('-c', "SET authdock.routing_mode='fresh'")
```

**Upgrade from 006** instead requires a reviewed one-column text file containing one retired UUID per line without a header. An empty file is appropriate only for a verified empty history. Keep it outside Git. Use a trusted directory and a fixed filename. Run from the repository root with an absolute Windows path using forward slashes. Change the example path to the approved local file.

```powershell
$inventory = @(
    '-c', "SET authdock.routing_mode='upgrade'"
    '-c', 'CREATE TEMP TABLE routing_retired(client_id uuid PRIMARY KEY)'
    '-c', "\copy pg_temp.routing_retired(client_id) FROM 'C:/AuthDockInventory/retired.txt'"
)
```

Run with **one** of the above settings. The temporary table is session-local. Both invocations load the same reviewed file. Keep it unchanged through verification.

```powershell
psql @adminArgs -f db/test/preflight.sql @inventory -f db/migrations/007_client_routing.sql
if ($LASTEXITCODE) { throw 'Stop at schema installation' }
psql @adminArgs -f db/test/preflight.sql -f db/migrations/008_resolver_row_security.sql
if ($LASTEXITCODE) { throw 'Stop at resolver configuration' }
psql @adminArgs -f db/test/preflight.sql -f db/routing_roles.sql
if ($LASTEXITCODE) { throw 'Stop at cluster role installation' }
psql @adminArgs -f db/test/preflight.sql @inventory -f db/routing.sql
if ($LASTEXITCODE) { throw 'Stop at database privilege installation' }
```

For a non-test installation the SQL order is identical. Independently verify that target, omit all `db/test` files and supply no test credentials. The roles are cluster-wide. If already present, verify their identities, privileges and isolation instead of recreating them. Activation expects unused roles without memberships. Use a dedicated cluster. No production login is created by these scripts.

**What SQL guarantees.** [007](../db/migrations/007_client_routing.sql) takes a SHARE ROW EXCLUSIVE lock on clients before the authoritative READ COMMITTED inventory. A conflicting writer waits or causes a bounded lock failure. [Row security off](https://www.postgresql.org/docs/16/ddl-rowsecurity.html) makes filtering an error and grants no bypass. All clients, including disabled ones and those with inactive parents, are copied. A conflict with a historical key aborts. The installer attaches the triggers and checks both directions by key and tenant. Missing, extra, swapped or overlapping bindings fail. The retired set must match independently.

Locks end at commit. **Operations must maintain the pause between phases.** The invoker triggers are already attached and ordinary writers have no registry rights. [Activation](../db/routing.sql) reacquires the client and registry locks in that order, transfers functions, repeats reconciliation and checks triggers, RLS, ownership, settings and privileges before committing lookup access. Compare clients, app bindings, users, invitations and audit history to the recorded baseline. Use [restricted verification](TESTING.md#postgresql-client-routing-m62) on a disposable database or the non-test checks below before resuming work. A successful lookup never authorizes an operation.

### Upgrade an existing 007 installation

Keep writers, consumers and conflicting DDL paused. Verify the destination and a recoverable backup. Reuse the original trusted installer with authority to alter the restricted owner's function. [008](../db/migrations/008_resolver_row_security.sql) changes one function setting in a single transaction. It preserves function identity, body, owner, execution mode, grants, data and permanent reservations.

| Observed state | Next action |
|---|---|
| 006, no routing schema | Use the inventory procedure above. Apply 007, 008, roles and activation in order. |
| 007, four closed invokers | Apply 008. Create the cluster roles once if absent or verify existing roles. Complete activation with the original history and mode. |
| 007, three activated definers and installer-owned invoker guard | Apply **only 008**. Skip role creation, activation, registration and password setup. |
| Interrupted 008 or lost acknowledgement | Reconnect and inspect the settings below. Retry 008 if the pin is missing. Reapplying the same pin is safe. |
| Unexpected ownership, partial roles, settings or mixed activation | Stop and establish the last committed phase before repairing the discrepancy. |

For a registered disposable database [reconnect and verify](TESTING.md#reuse-a-registered-disposable-cluster) before running this inspection.

```powershell
$inspect = "SELECT oid::regprocedure, proowner::regrole, prosecdef, proconfig FROM pg_proc WHERE pronamespace='routing'::regnamespace ORDER BY 1"
psql @adminArgs -f db/test/preflight.sql -c $inspect
if ($LASTEXITCODE) { throw 'Routing inspection failed' }
```

For verified 007 missing the pin run the following once.

```powershell
psql @adminArgs -f db/test/preflight.sql -f db/migrations/008_resolver_row_security.sql -c $inspect
if ($LASTEXITCODE) { throw 'Inspect committed state before retrying 008' }
```

Expect `search_path=pg_catalog, pg_temp`, an empty `app.tenant_id` and `row_security=on` on the resolver. After activation compare the [four owners and modes](ARCHITECTURE.md#who-can-do-what) and rerun [combined verification](TESTING.md#2-repeatable-verification).

### Non-test verification

Use the verified maintenance connection without any `db/test` file or test account. Run the catalog SELECT above. Compare role memberships, column ACLs, PUBLIC execution revocation, five application triggers, forced policies and schema and registry ownership with [the privilege matrix](ARCHITECTURE.md#who-can-do-what). Compare the registry in both directions with the authoritative live and historical inventories under the writer pause. Verify business and audit baselines. In a read-only transaction an authorized installer can use `SET LOCAL ROLE authdock_router`, confirm a NULL lookup returns zero rows and check that direct registry privileges are absent. Roll back. Verify runtime and platform roles lack lookup execution. Real login authentication needs separate provisioning and verification before use. Keep consumers offline on any discrepancy.

### Failure recovery

Keep writers and consumers stopped. Close the failed session, inspect actual committed objects, trigger state, grants and history on the verified server, and resolve the failure before retrying. A failed 007 rolls back its DDL and backfill. A later failure leaves earlier commits intact. Verify the closed invoker phase and resume only the first failed step with the original history. After a lost commit acknowledgement inspect state before any retry. If verification fails after activation, disconnect consumers, revoke lookup execution from `authdock_router` and drain connections. Preserve all reservations and triggers. Use a reviewed forward repair and repeat locked reconciliation before reopening. Never drop the registry, reset keys or weaken RLS to recover.

## Internal routing configuration

Only a process that needs discovery calls `config.LoadRouting()` and `database.OpenRouting(ctx, cfg)`. This is explicit opt-in. Neither `cmd/api` nor `cmd/demo` creates an unused routing pool. The probe process still needs only its runtime configuration. Never put the router password into the runtime variable.

| Variable | Default | Validation |
|---|---|---|
| `DB_NAME`, `DB_PORT` | Required for routing | Explicit database name and port on IPv4 loopback |
| `ROUTING_DB_USER` | Required | Dedicated login inheriting only `authdock_router` |
| `ROUTING_DB_PASSWORD` | Required | Required, nonblank. Use a distinct password for every role |
| `ROUTING_DB_MAX_CONNS` | 2 | 1–10 |
| `ROUTING_DB_CONNECT_TIMEOUT` | 3s | Positive, at most 10s |
| `ROUTING_DB_ACQUIRE_TIMEOUT` | 1s | Positive, at most 10s |
| `ROUTING_DB_QUERY_TIMEOUT` | 2s | Positive, at most 10s including transaction completion |

Use the existing 008 installation and a separate administrator-provisioned restricted login. No production login is installed here. `authdock_test_router` is reserved for the registered disposable database. The test runner supplies its credential through a hidden prompt. Use a process without any PG-prefixed environment settings, including empty ones. Routing rejects them before pgx parsing. It pins one loopback host, disables fallbacks and TLS certificate loading and suppresses default password-file lookup. The pinned pgx parser can still check for file existence in default TLS locations. The runtime pool remains independent. Local TCP requires SCRAM. Deployment networking and TLS remain separate future work.

The loader rejects a password shared with `DB_PASSWORD` when present. It never requests administrator secrets. The six-role test runner checks all six inputs for uniqueness.

Whole routing configurations, client identifiers, candidates and routes have redacted Go formatting and text/JSON serialization. Accessing and logging a field, an accessor result or SQL parameters directly bypasses this protection. Keep those values out of diagnostics.

The consumer owns the lifetime of the service. Stop accepting new work and drain requests before shutdown. `Close` waits for outstanding connections.

```go
cfg, err := config.LoadRouting()
if err != nil {
    return err
}
router, err := database.OpenRouting(ctx, cfg)
if err != nil {
    return err
}
defer router.Close()
// Inject router into the consumer here. Close after callers drain.
```

Opening a router validates configuration and checks a physical connection before returning. Failure closes any partially opened pool. With default limits, a process using both pools could need 5 runtime plus 2 routing connections. Multiply by replicas and allow room for other credentials and maintenance. The current probe process still uses only its runtime pool. A registered routing test uses one connection.
