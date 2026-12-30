# Verification scope

The policy demo, HTTP tests and SQL checks can run independently. The Go connectivity test requires a migrated disposable database with the runtime role. See the Windows setup in the README.

| Command or check | Evidence | Limitation |
|---|---|---|
| go vet ./... and go build ./... | Static checks and package compilation | No runtime integration |
| go test -race -cover ./... | Policy decisions, configuration, HTTP probes, shutdown and a stalled handshake | Race checks only cover executed paths |
| AUTHDOCK_TEST_POSTGRES=1 with go test -count=1 -v ./internal/database | Real pool ping, role verification and absence of user and credential grants | Skipped without opt-in |
| AUTHDOCK_TEST_TENANT_TX=1 with TestTenantTransactions | RLS on application records, commits, rollback, cancellation, reuse and concurrency | Requires the disposable fixture below |
| go run ./cmd/demo | 12 expected decisions | Synthetic, trusted inputs |
| db/check.sql | Two tenant contexts on one connection, scoped reads and writes, no context, cross-app assignment, suspension and duplicate email | No live Go connection pool |
| OpenAPI 3.0.3 structural validation | File parses and follows the schema | No conformance claim for planned routes |
| CI workflow | Linux jobs for Go, SQL, runtime connectivity and tenant transactions on push and pull requests including dev and main | No hosted run or deployment bundled |

## Tenant transactions on Windows 11

Use a separate PowerShell window in the project root. These commands assume the [local cluster from the README](../README.md#1-create-an-isolated-local-postgresql-instance-once) and its existing `authdock_runtime` login. PostgreSQL roles are cluster-wide, so do not rerun `db/runtime.sql` for the second database. Start the dedicated instance if it is stopped.

```powershell
$env:Path = "C:\Program Files\PostgreSQL\18\bin;$env:Path"
$data = Join-Path $env:LOCALAPPDATA 'AuthDock\pg-dev'
$env:DB_PORT = '55432'
pg_ctl -D $data status
# Run the next command only if that instance is stopped.
# pg_ctl -D $data -l "$data\server.log" -o "-h 127.0.0.1 -p $env:DB_PORT" -w start
```

Create the disposable test database once. Enter the administrator password at the prompts. Stop on any setup error. If this database already contains the fixture, skip creation and proceed to the test commands.

```powershell
createdb -h 127.0.0.1 -p $env:DB_PORT -U postgres authdock_tx_test
if ($LASTEXITCODE -ne 0) { throw 'Database creation failed' }
psql -X -h 127.0.0.1 -p $env:DB_PORT -U postgres -d authdock_tx_test -v ON_ERROR_STOP=1 -f db/migrations/001_approach_b.sql -f db/check.sql -f db/test/tenant_transactions.sql
if ($LASTEXITCODE -ne 0) { throw 'Database setup failed' }
```

The [fixture](../db/test/tenant_transactions.sql) refuses other database names. It creates two synthetic tenants with one application each and the same audience. Only in this database, it grants the existing runtime role SELECT on `applications.tenant_id` and `applications.name`, plus UPDATE on `applications.name`. The original migration, role flags and forced row policies remain in effect. The Go tests use only the runtime password. Keep this database disposable and run one copy of the suite at a time.

```powershell
$env:DB_NAME = 'authdock_tx_test'
$env:DB_PORT = '55432'
$env:DB_PASSWORD = [System.Net.NetworkCredential]::new('', (Read-Host 'Runtime password' -AsSecureString)).Password
$env:AUTHDOCK_TEST_POSTGRES = '1'
$env:AUTHDOCK_TEST_TENANT_TX = '1'
try {
    go test -count=1 -v -race -cover -ldflags=-linkmode=external ./...
    if ($LASTEXITCODE -ne 0) { throw 'Test suite failed' }
    go test -count=3 -v -run '^TestTenantTransactions$' ./internal/database
    if ($LASTEXITCODE -ne 0) { throw 'Repeat test failed' }
} finally {
    Remove-Item Env:DB_PASSWORD, Env:AUTHDOCK_TEST_POSTGRES, Env:AUTHDOCK_TEST_TENANT_TX, Env:DB_NAME
}
```

The Windows race command requires cgo and a supported C compiler. Without that toolchain use `go test -count=1 -v -cover ./...` for the first command and record that race detection was skipped. Without the two opt-in variables, ordinary tests skip live PostgreSQL checks.

### Reading the results

- Look for PASS on both `TestPostgresConnectivity` and `TestTenantTransactions`. The latter sets pool size internally. Its single-connection checks compare `pg_backend_pid()` across tenants, commits and rollbacks. The PID must stay the same while each unscoped query sees zero rows and updates zero rows.
- The commit test toggles tenant A's fixture name between `A` and `A2`. Tenant B stays `B` after callback failure, an aborted commit, panic, cancellation and deadline expiry. Tests deliberately omit filters in RLS probes so an application predicate cannot hide a broken policy.
- A deadline during an active query can cause pgx to discard the connection. The test verifies a clean subsequent connection and unchanged data in this case. A separate test checks that the pool rejects a tenant supplied through a startup session default.
- The concurrent test holds two transactions open together. Expect two distinct backend PIDs, with each transaction seeing exactly its own row.
- These tests verify the database boundary for a tenant chosen by trusted code. They do not authenticate the caller or authorize a tenant selection.

## Before the first live demonstration

Keep the pooled transaction checks in CI. Once authentication exists, use synthetic tenant A and B accounts and test an actual login and reset per tenant. Confirm that blocked requests leave no state changes or data leaks. Validate registered redirects, tenant-specific SSO behavior, expiry, logout and admin permission removal against the chosen provider. Document the exact environment and reproduce the same checks after restoring a backup.
