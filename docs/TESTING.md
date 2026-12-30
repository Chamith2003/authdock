# Verification scope

The policy demo, HTTP tests and SQL checks can run independently. The Go connectivity test requires a migrated disposable database with the runtime role. See the Windows setup in the README.

| Command or check | Evidence | Limitation |
|---|---|---|
| go vet ./... and go build ./... | Static checks and package compilation | No runtime integration |
| go test -race -cover ./... | Policy decisions, configuration, HTTP probes, shutdown and a stalled handshake | Race checks only cover executed paths |
| AUTHDOCK_TEST_POSTGRES=1 with go test -count=1 -v ./internal/database | Real pool ping, restricted role, no whole-table user reads, email or credential reads | Skipped without opt-in |
| AUTHDOCK_TEST_TENANT_TX=1 with TestTenantTransactions | RLS on application records, commits, rollback, cancellation, reuse and concurrency | Requires the disposable fixture below |
| AUTHDOCK_TEST_TENANT_TX=1 with TestApplicationRepository | Generated pgx queries on one reused connection, isolation and rollback | Requires the additional column grants below |
| AUTHDOCK_TEST_AUTHORIZATION=1 or revoked with TestAuthorization | Tenant and application isolation, effective grants, revocation, RLS and role restrictions | Requires the corresponding fixture state |
| AUTHDOCK_TEST_PROVISIONING=1 with TestProvisioning and db/test/verify_provisioning.sql | Restricted creation, slug conflicts, rollback, deadlines, actor and timestamp | Test-only operator decisions and a separate disposable login |
| sqlc compile and sqlc diff | Query analysis against the migration and generated file consistency | No live database or privilege check |
| go run ./cmd/demo | 12 expected decisions | Synthetic, trusted inputs |
| db/check.sql | Two tenant contexts on one connection, scoped reads and writes, no context, cross-app assignment, suspension and duplicate email | No live Go connection pool |
| OpenAPI 3.0.3 structural validation | File parses and follows the schema | No conformance claim for planned routes |
| CI workflow | Linux jobs for Go, sqlc, PostgreSQL 16 and authorization before and after revocation on push and pull requests including dev and main | No hosted run or deployment bundled |

## Check sqlc and repository unit tests

Use [the pinned Windows generator](../README.md#6-install-sqlc-on-windows-11-x64) from the project root. To check a pull request, run the consistency check before regenerating anything.

```powershell
$sqlc = ".\bin\sqlc-$((Get-Content -Raw .sqlc-version).Trim())\sqlc.exe"
& $sqlc version
& $sqlc compile
if ($LASTEXITCODE) { throw 'SQL compilation failed' }
& $sqlc diff
if ($LASTEXITCODE) { throw 'Generated files differ from the SQL' }
go test -count=1 -v -run '^TestApplication(GetByAudience|RejectsMissingTenant)$' ./internal/database
go test -count=1 '-coverpkg=./internal/database/internal/dbgen' -run '^TestApplicationGetByAudience$' ./internal/database
```

The unit tests inject a small DBTX stand-in and execute the generated method. They verify UUID and audience binding, result scanning, error mapping and exactly one query per lookup. A missing tenant ID must fail before SQL runs. Go's default per-package coverage can show 0% for the generated package because the tests live in its parent. The explicit `-coverpkg` command measures that code from the repository tests.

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

Create the disposable test database once. Enter the administrator password at the prompts. Stop on any setup error. If you already have the Milestone 2 fixture, skip the creation block and proceed to the repository grant below.

```powershell
createdb -h 127.0.0.1 -p $env:DB_PORT -U postgres authdock_tx_test
if ($LASTEXITCODE -ne 0) { throw 'Database creation failed' }
psql -X -h 127.0.0.1 -p $env:DB_PORT -U postgres -d authdock_tx_test -v ON_ERROR_STOP=1 -f db/migrations/001_approach_b.sql -f db/check.sql -f db/test/tenant_transactions.sql
if ($LASTEXITCODE -ne 0) { throw 'Database setup failed' }
```

**Milestone 3 repository grant for both new and existing fixtures.** Run as administrator. This step is repeatable.

```powershell
psql -X -h 127.0.0.1 -p $env:DB_PORT -U postgres -d authdock_tx_test -v ON_ERROR_STOP=1 -f db/test/application_repository.sql
if ($LASTEXITCODE) { throw 'Repository grant failed' }
```

The [original fixture](../db/test/tenant_transactions.sql) creates two synthetic tenants with one application each and the same audience. It grants the runtime role SELECT on `applications.tenant_id` and `applications.name`, plus UPDATE on `applications.name`. The [repository grant](../db/test/application_repository.sql) adds SELECT on `id` for the result and `audience` for the filter. Both scripts reject database names other than `authdock_tx_test`. The separate authorization read needs `enabled` as described below. The migration, role flags, development grants and forced row policies remain unchanged. Use the runtime password below and run one copy of the suite at a time.

```powershell
$env:DB_NAME = 'authdock_tx_test'
$env:DB_PORT = '55432'
$env:DB_PASSWORD = [System.Net.NetworkCredential]::new('', (Read-Host 'Runtime password' -AsSecureString)).Password
$env:AUTHDOCK_TEST_POSTGRES = '1'
$env:AUTHDOCK_TEST_TENANT_TX = '1'
try {
    go test -count=1 -v -race -cover -ldflags=-linkmode=external ./...
    if ($LASTEXITCODE -ne 0) { throw 'Test suite failed' }
    go test -count=3 -v -run '^Test(ApplicationRepository|TenantTransactions)$' ./internal/database
    if ($LASTEXITCODE -ne 0) { throw 'Repeat test failed' }
} finally {
    Remove-Item Env:DB_PASSWORD, Env:AUTHDOCK_TEST_POSTGRES, Env:AUTHDOCK_TEST_TENANT_TX, Env:DB_NAME
}
```

The Windows race command requires cgo and a supported C compiler. Without that toolchain use `go test -count=1 -v -cover ./...` for the first command and record that race detection was skipped. Without the two opt-in variables, ordinary tests skip live PostgreSQL checks.

### Reading the results

- Look for PASS on `TestPostgresConnectivity`, `TestTenantTransactions` and `TestApplicationRepository`. The single-connection checks compare `pg_backend_pid()` across tenants, commits and rollbacks. The PID must stay the same while each unscoped query sees zero rows and updates zero rows.
- The repository must resolve each tenant's own `shared-api` record. Passing B's ID inside A's transaction must yield the same missing result as an unknown audience. Repeat in reverse. A transaction without a tenant setting must also see no application.
- The repository reads a pending name change through the transaction handle. An intentional callback error rolls it back and a subsequent read verifies the original name. Canceled and expired query contexts must propagate their original Go errors.
- The commit test toggles tenant A's fixture name between `A` and `A2`. Tenant B stays `B` after callback failure, an aborted commit, panic, cancellation and deadline expiry. Tests deliberately omit filters in RLS probes so an application predicate cannot hide a broken policy.
- A deadline during an active query can cause pgx to discard the connection. The test verifies a clean subsequent connection and unchanged data in this case. A separate test checks that the pool rejects a tenant supplied through a startup session default.
- The concurrent test holds two transactions open together. Expect two distinct backend PIDs, with each transaction seeing exactly its own row.
- These tests verify the database boundary for a tenant chosen by trusted code. They do not authenticate the caller or authorize a tenant selection.

## Authorization on Windows 11

Start with the existing Milestone 3 `authdock_tx_test` database on the dedicated local cluster. For a fresh setup follow [the tenant transaction instructions](#tenant-transactions-on-windows-11) through the repository grant first. Run from the project root in a dedicated PowerShell window. Use only disposable test data. Do not run simultaneous copies of this fixture.

### 1. Check the generator and run offline tests

```powershell
$sqlc = ".\bin\sqlc-$((Get-Content -Raw .sqlc-version).Trim())\sqlc.exe"
& $sqlc compile
if ($LASTEXITCODE) { throw 'SQL compilation failed' }
& $sqlc diff
if ($LASTEXITCODE) { throw 'Generated files differ from SQL' }
gofmt -l cmd internal
go vet ./...
go build ./...
go test -count=1 -v ./internal/access
go run ./cmd/demo
```

### 2. Prepare the test data as the local administrator

The [fixture](../db/test/authorization.sql) adds tenants C, D and E alongside the earlier A/B tests. It checks the database name before writing. The [read grants](../db/authorization_read.sql) are a separate, reusable administrator script. Apply them to the test database only for this exercise. Both steps are repeatable.

```powershell
$env:Path = "C:\Program Files\PostgreSQL\18\bin;$env:Path"
$env:DB_PORT = '55432'
$env:DB_NAME = 'authdock_tx_test'
$adminArgs = @('-X', '-h', '127.0.0.1', '-p', $env:DB_PORT, '-U', 'postgres', '-d', $env:DB_NAME, '-v', 'ON_ERROR_STOP=1')
psql @adminArgs -f db/test/authorization.sql -f db/authorization_read.sql
if ($LASTEXITCODE) { throw 'Authorization setup failed' }
```

### 3. Run the complete suite and remove one permission

Enter the restricted password at the PowerShell prompt. The later `psql` commands prompt separately for the local administrator password. Only the administrator changes grant links. The script restores the fixture even when the second test fails.

```powershell
$env:DB_PASSWORD = [System.Net.NetworkCredential]::new('', (Read-Host 'Runtime password' -AsSecureString)).Password
$env:AUTHDOCK_TEST_POSTGRES = '1'
$env:AUTHDOCK_TEST_TENANT_TX = '1'
$env:AUTHDOCK_TEST_AUTHORIZATION = '1'
try {
    go test -count=1 -v -race -cover -ldflags=-linkmode=external ./...
    if ($LASTEXITCODE) { throw 'Full suite failed' }
    go test -count=1 '-coverpkg=./internal/database/internal/dbgen' ./internal/database
    if ($LASTEXITCODE) { throw 'Generated query coverage failed' }
    psql @adminArgs -v revoke_cancel=1 -f db/test/authorization.sql
    if ($LASTEXITCODE) { throw 'Permission removal failed' }
    try {
        $env:AUTHDOCK_TEST_AUTHORIZATION = 'revoked'
        go test -count=1 -v -race -ldflags=-linkmode=external -run '^TestAuthorization$' ./internal/database
        if ($LASTEXITCODE) { throw 'Revocation check failed' }
    } finally {
        psql @adminArgs -f db/test/authorization.sql
        if ($LASTEXITCODE) { throw 'Repeat step 2 to restore the test fixture' }
    }
} finally {
    Remove-Item Env:DB_PASSWORD, Env:AUTHDOCK_TEST_POSTGRES, Env:AUTHDOCK_TEST_TENANT_TX, Env:AUTHDOCK_TEST_AUTHORIZATION, Env:DB_NAME
}
```

Expect `TestAuthorization` to pass in both modes. The second pass expects the cancellation grant to be absent. A service unit test also changes grants between reads on one service instance. Without the authorization flag the live authorization test skips. The test uses one pooled connection, checks its backend PID across tenants and verifies unscoped access yields no records. A deadline while waiting for the only connection and a closed pool must deny access with an operational error.

### 4. Inspect the effective permissions manually

Connect with the restricted runtime password after restoring the fixture.

```powershell
psql -X -h 127.0.0.1 -p 55432 -U authdock_runtime -d authdock_tx_test
```

In psql run the following statements. The unfiltered counts deliberately test the view's row policies. The tenant setting is supplied manually only for this isolated exercise.

```sql
SELECT count(*) FROM public.effective_permissions;
BEGIN;
SELECT set_config('app.tenant_id', 'cccccccc-cccc-4ccc-8ccc-cccccccccccc', true);
SELECT audience, code FROM public.effective_permissions ORDER BY audience, code;
ROLLBACK;
SELECT count(*) FROM public.effective_permissions;
\q
```

Both counts should be zero. Inside the transaction expect three hotel grants (`reservation:cancel:any`, `reservation:read`, `reservation:update`) and only `report:read` for reports. Two roles share the hotel read grant. It appears once. Tenant D reuses the same hotel audience and application UUID but has only `other:read`. Tenant E is suspended. The dedicated authorization tests also check inactive accounts, disabled applications and memberships, missing records, an empty role, a membership without roles and the absence of sensitive column privileges.

## Tenant provisioning on Windows 11

Use the disposable `authdock_tx_test` database on the README's **dedicated local cluster**. Start from the completed M4 fixture with the cancellation grant restored. For a fresh setup, follow [tenant transactions](#tenant-transactions-on-windows-11) through the repository grant and [authorization](#authorization-on-windows-11) through fixture step 2. Keep all fixture scripts away from development and production databases. Roles are cluster-wide. Never install the test login on a cluster with real provisioning access.

### 1. Check local sources

Use a new PowerShell window at the repository root. Install the [pinned generator](../README.md#6-install-sqlc-on-windows-11-x64) if needed. Expect v1.32.0 and no formatting or generator differences.

```powershell
git status --short --branch
$sqlc = ".\bin\sqlc-$((Get-Content -Raw .sqlc-version).Trim())\sqlc.exe"
& $sqlc version
& $sqlc compile
if ($LASTEXITCODE) { throw 'sqlc compile failed' }
& $sqlc diff
if ($LASTEXITCODE) { throw 'generated files differ' }
gofmt -l cmd internal
go vet ./...
go build ./...
go test -count=1 -v -cover ./...
go run ./cmd/demo
```

Without opt-in flags, expect five skipped live tests and 12/12 demo checks. Platform unit tests use injected decisions. They cover audience confusion, a missing or malformed operator, absent permission, an unavailable authorizer, input boundaries, normalization and cancellation. The route test expects HTTP 404 for `POST /v1/tenants`.

### 2. Apply the upgrade once

Run the first block whenever you open a new terminal. Adjust the PostgreSQL tools path for your installed version.

```powershell
$env:Path = "C:\Program Files\PostgreSQL\18\bin;$env:Path"
$env:DB_PORT = '55432'
$env:DB_NAME = 'authdock_tx_test'
$adminArgs = @('-X', '-h', '127.0.0.1', '-p', $env:DB_PORT, '-U', 'postgres', '-d', $env:DB_NAME, '-v', 'ON_ERROR_STOP=1')
```

Run the following block only for the first upgrade from M4. Each file commits separately. If setup stops, resume at the first unapplied file. The two NOLOGIN roles are created once per cluster. The fixture creates a cluster-wide test login and a database-local failing audit check for one synthetic actor. Use a new password distinct from the administrator and runtime passwords. The final command uses psql's interactive password prompt.

```powershell
psql @adminArgs -f db/migrations/002_tenant_provisioning.sql -f db/check.sql
if ($LASTEXITCODE) { throw 'Migration or isolation check failed' }
psql @adminArgs -f db/platform_roles.sql -f db/provisioning.sql -f db/test/provisioning.sql
if ($LASTEXITCODE) { throw 'Provisioning setup failed' }
psql @adminArgs -c '\password authdock_test_provisioner'
if ($LASTEXITCODE) { throw 'Test role password setup failed' }
```

### 3. Exercise the internal service and verify committed data

Run this block again without repeating setup. Tests use random slugs and leave successful rows in the disposable database for inspection. Use a supported C compiler for the Windows race detector. Without one, remove `-race -ldflags=-linkmode=external` and record the race check as skipped.

```powershell
$env:DB_PASSWORD = [System.Net.NetworkCredential]::new('', (Read-Host 'Runtime password' -AsSecureString)).Password
$env:AUTHDOCK_TEST_PROVISIONER_PASSWORD = [System.Net.NetworkCredential]::new('', (Read-Host 'Test provisioner password' -AsSecureString)).Password
$env:AUTHDOCK_TEST_POSTGRES = '1'
$env:AUTHDOCK_TEST_TENANT_TX = '1'
$env:AUTHDOCK_TEST_AUTHORIZATION = '1'
$env:AUTHDOCK_TEST_PROVISIONING = '1'
try {
    go test -count=1 -v -race -ldflags=-linkmode=external -cover ./...
    if ($LASTEXITCODE) { throw 'Full race suite failed' }
    go test -count=3 -v -run '^TestProvisioning$' ./internal/database
    if ($LASTEXITCODE) { throw 'Repeated provisioning tests failed' }
    go test -count=1 '-coverpkg=./internal/database/internal/dbgen' ./internal/database
    if ($LASTEXITCODE) { throw 'Generated query coverage failed' }
} finally {
    Remove-Item Env:DB_PASSWORD, Env:AUTHDOCK_TEST_PROVISIONER_PASSWORD, Env:AUTHDOCK_TEST_POSTGRES, Env:AUTHDOCK_TEST_TENANT_TX, Env:AUTHDOCK_TEST_AUTHORIZATION, Env:AUTHDOCK_TEST_PROVISIONING, Env:DB_NAME
}
psql @adminArgs -f db/test/verify_provisioning.sql
if ($LASTEXITCODE) { throw 'Committed state or audit verification failed' }
```

Expect all five PostgreSQL tests to run. Eight calls contest one slug, with one success and seven conflicts. An audit constraint rejects the first attempt at the retry slug. The next call with a different operator must succeed. A held unique index entry makes another request time out. The [administrator check](../db/test/verify_provisioning.sql) verifies persisted state after Go exits, including the absence of timed-out tenants. CI also reruns the M4 authorization check after revocation.

### 4. Inspect results and privileges manually

Use the same PowerShell window, where `$adminArgs` still points at the disposable database. No test password remains in the environment.

```powershell
psql @adminArgs
```

Run these commands in psql as the local test administrator.

```sql
SELECT t.slug, t.status, e.tenant_id, e.operator_id, e.action, e.occurred_at
FROM public.tenants AS t
LEFT JOIN platform.audit_events AS e ON e.tenant_id = t.id
WHERE t.slug LIKE 'm51-%'
ORDER BY t.created_at DESC LIMIT 12;
SELECT rolname, rolcanlogin, rolsuper, rolbypassrls,
       has_function_privilege(oid, 'platform.create_tenant(uuid,text,text)', 'EXECUTE') AS can_create,
       has_any_column_privilege(oid, 'public.tenants', 'INSERT') AS direct_insert
FROM pg_roles
WHERE rolname IN ('authdock_runtime', 'authdock_tenant_creator',
                  'authdock_provisioner', 'authdock_test_provisioner');
\q
```

Each full provisioning run adds three active tenants (`ok`, `race`, `retry`) with one `tenant.created` event each. The actor UUID ends in `0001`. No role listed should have superuser or RLS bypass. Only the NOLOGIN function owner has direct tenant insert rights. The runtime has neither execution nor insert rights. The owner, execute group and test login can execute the function.

With the normal API running against `authdock_dev`, run `curl.exe -i -X POST http://127.0.0.1:8080/v1/tenants` and expect 404. Only the probes run. The internal service has no public operator authentication flow.

## Before the first live demonstration

Keep the pooled transaction checks in CI. Once authentication exists, use synthetic tenant A and B accounts and test an actual login and reset per tenant. Confirm that blocked requests leave no state changes or data leaks. Validate registered redirects, tenant-specific SSO behavior, expiry, logout and admin permission removal against the chosen provider. Document the exact environment and reproduce the same checks after restoring a backup.
