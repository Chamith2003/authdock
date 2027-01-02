# Verification scope

The policy demo, HTTP tests and SQL checks can run independently. The Go connectivity test requires a migrated disposable database with the runtime role. See [Windows setup](SETUP.md).

**Choose the right starting point.** Run the [offline checks](../CONTRIBUTING.md#local-checks) for a quick review. For a fresh disposable test installation, follow [tenant transactions](#tenant-transactions-on-windows-11), [authorization](#authorization-on-windows-11), [provisioning](#tenant-provisioning-on-windows-11), [lifecycle](#tenant-lifecycle-on-windows-11), [invitations](#initial-owner-invitations-m53) and [routing](#postgresql-client-routing-m62) in order. Complete installation through 008 before running the combined suite.

For a fully installed instance, [verify the existing destination](#reuse-a-registered-disposable-cluster), then run [repeatable verification](#2-repeatable-verification). It writes synthetic fixtures. Use the registered **instance UUID** for the runner, then the new **run UUID** from each successful execution for [independent audit checks](#run-and-inspect).

| Command or check | Evidence | Limitation |
|---|---|---|
| go vet ./... and go build ./... | Static checks and package compilation | No runtime integration |
| go test -race -cover ./... | Policy decisions, configuration, HTTP probes, shutdown and a stalled handshake | Race checks only cover executed paths |
| AUTHDOCK_TEST_POSTGRES=1 with go test -count=1 -v ./internal/database | Real pool ping, restricted role, no whole-table user reads, email or credential reads | Skipped without opt-in |
| AUTHDOCK_TEST_TENANT_TX=1 with TestTenantTransactions | RLS on application records, commits, rollback, cancellation, reuse and concurrency | Requires the disposable fixture below |
| AUTHDOCK_TEST_TENANT_TX=1 with TestApplicationRepository | Generated pgx queries on one reused connection, isolation and rollback | Requires the additional column grants below |
| AUTHDOCK_TEST_AUTHORIZATION=1 or revoked with TestAuthorization | Tenant and application isolation, effective grants, revocation, RLS and role restrictions | Requires the corresponding fixture state |
| AUTHDOCK_TEST_PROVISIONING=1 with TestProvisioning and db/test/verify_provisioning.sql | Restricted creation, slug conflicts, rollback, deadlines, actor and timestamp | Test-only operator decisions and a separate disposable login |
| run_lifecycle.ps1 with a registered instance UUID | TestLifecycleDestination, TestLifecycle and both TestLifecycleRevocation phases, fresh M4 decisions, locking, rollback and audit counts | Requires 008, invitation and routing test setup and explicit disposable registration |
| AUTHDOCK_TEST_INVITATIONS=1 with the combined runner | TestOwnerInvitations, synthetic delivery, contention and run-specific SQL checks | Requires 006 and the registered test inviter |
| sqlc compile and sqlc diff | Query analysis against the migration and generated file consistency | No live database or privilege check |
| go run ./cmd/demo | 12 expected decisions | Synthetic, trusted inputs |
| db/check.sql | Two tenant contexts on one connection, scoped reads and writes, no context, cross-app assignment, suspension and duplicate email | No live Go connection pool |
| OpenAPI 3.0.3 structural validation | File parses and follows the schema | No conformance claim for planned routes |
| CI workflow | Linux jobs for Go, sqlc, PostgreSQL 16 and authorization before and after revocation on push and pull requests including dev and main | No hosted run or deployment bundled |

## Check sqlc and repository unit tests

Use [the pinned Windows generator](SETUP.md#6-install-sqlc-on-windows-11-x64) from the project root. To check a pull request, run the consistency check before regenerating anything.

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

Use a separate PowerShell window in the project root. Use an independent disposable cluster and its existing `authdock_runtime` login. For a new one adapt the [local setup](SETUP.md#1-create-an-isolated-local-postgresql-instance-once) with a new empty directory, a free test port and independent test credentials. Use that directory and port consistently throughout setup. Never initialize over an existing directory. PostgreSQL roles are cluster-wide, so do not rerun `db/runtime.sql` for the second database. Start the dedicated instance if it is stopped.

```powershell
$env:Path = "C:\Program Files\PostgreSQL\18\bin;$env:Path"
$data = (Resolve-Path -LiteralPath (Read-Host 'Existing disposable data directory')).Path
$port = [int](Read-Host 'Verified disposable PostgreSQL port')
if ($port -lt 1 -or $port -gt 65535) { throw 'Invalid port' }
$env:DB_PORT = "$port"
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
$port = [int](Read-Host 'Verified disposable PostgreSQL port')
if ($port -lt 1 -or $port -gt 65535) { throw 'Invalid port' }
$env:DB_PORT = "$port"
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
$port = [int](Read-Host 'Verified disposable PostgreSQL port')
if ($port -lt 1 -or $port -gt 65535) { throw 'Invalid port' }
$env:DB_PORT = "$port"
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
psql -X -h 127.0.0.1 -p $env:DB_PORT -U authdock_runtime -d authdock_tx_test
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

Use the disposable `authdock_tx_test` database on the [dedicated local cluster](SETUP.md). Start from the completed M4 fixture with the cancellation grant restored. For a fresh setup, follow [tenant transactions](#tenant-transactions-on-windows-11) through the repository grant and [authorization](#authorization-on-windows-11) through fixture step 2. Keep all fixture scripts away from development and production databases. Roles are cluster-wide. Never install the test login on a cluster with real provisioning access.

### 1. Check local sources

Use a new PowerShell window at the repository root. Install the [pinned generator](SETUP.md#6-install-sqlc-on-windows-11-x64) if needed. Expect v1.32.0 and no formatting or generator differences.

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

Without opt-in flags, expect ten skipped live tests and 12/12 demo checks. Platform unit tests use injected decisions. They cover audience confusion, a missing or malformed operator, absent permission, an unavailable authorizer, input boundaries, normalization and cancellation. The route test expects HTTP 404 for `POST /v1/tenants`.

### 2. Apply the upgrade once

Run the first block whenever you open a new terminal. Adjust the PostgreSQL tools path for your installed version.

```powershell
$env:Path = "C:\Program Files\PostgreSQL\18\bin;$env:Path"
$port = [int](Read-Host 'Verified disposable PostgreSQL port')
if ($port -lt 1 -or $port -gt 65535) { throw 'Invalid port' }
$env:DB_PORT = "$port"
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
$runID = [guid]::NewGuid().ToString()
$env:AUTHDOCK_TEST_RUN_ID = $runID
try {
    go test -count=1 -v -race -ldflags=-linkmode=external -cover ./...
    if ($LASTEXITCODE) { throw 'Full race suite failed' }
    Remove-Item Env:AUTHDOCK_TEST_RUN_ID
    go test -count=3 -v -run '^TestProvisioning$' ./internal/database
    if ($LASTEXITCODE) { throw 'Repeated provisioning tests failed' }
    go test -count=1 '-coverpkg=./internal/database/internal/dbgen' ./internal/database
    if ($LASTEXITCODE) { throw 'Generated query coverage failed' }
} finally {
    Remove-Item Env:DB_PASSWORD, Env:AUTHDOCK_TEST_PROVISIONER_PASSWORD, Env:AUTHDOCK_TEST_POSTGRES, Env:AUTHDOCK_TEST_TENANT_TX, Env:AUTHDOCK_TEST_AUTHORIZATION, Env:AUTHDOCK_TEST_PROVISIONING, Env:DB_NAME, Env:AUTHDOCK_TEST_RUN_ID -ErrorAction SilentlyContinue
}
psql @adminArgs -v "run_id=$runID" -f db/test/verify_provisioning.sql
if ($LASTEXITCODE) { throw 'Committed state or audit verification failed' }
```

Expect the five M1–M5.1 PostgreSQL tests to run. The three lifecycle checks and the invitation suite skip until the combined setup below. The administrator check requires the run ID of the first execution. The repeats generate fresh suffixes internally. Eight calls contest one slug, with one success and seven conflicts. An audit constraint rejects the first attempt at the retry slug. The next call with a different operator must succeed. A held unique index entry makes another request time out. The [administrator check](../db/test/verify_provisioning.sql) verifies persisted state after Go exits, including the absence of timed-out tenants. CI also reruns the M4 authorization check after revocation.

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

## Tenant lifecycle on Windows 11

Use the repository root in PowerShell and the dedicated local cluster with disposable `authdock_tx_test` data. Do not apply test fixtures or migrations to `authdock_dev`. PostgreSQL roles are cluster-wide. Never install these test logins on a cluster with real platform grants.

### 1. Identify the disposable database before installation

Open a fresh PowerShell window in the repository root. Use your dedicated loopback cluster. Compare the data directory and port with the cluster you created. An administrator can also compare the system identifier with `pg_controldata`. Stop on any mismatch. The administrator must explicitly register a known disposable instance.

```powershell
$env:Path = "C:\Program Files\PostgreSQL\18\bin;$env:Path"
Get-ChildItem Env: | Where-Object { $_.Name -like 'PG*' } | ForEach-Object { Remove-Item -LiteralPath "Env:$($_.Name)" }
$port = [int](Read-Host 'Verified disposable PostgreSQL port')
$adminArgs = @('-X','-d',"host=127.0.0.1 hostaddr=127.0.0.1 port=$port dbname=authdock_tx_test user=postgres connect_timeout=5",
    '-v','ON_ERROR_STOP=1','-v',"expected_port=$port",'-v','expected_host=127.0.0.1')
psql @adminArgs -c "SELECT current_database(), inet_server_addr(), inet_server_port(), current_setting('data_directory'), system_identifier FROM pg_control_system()" -c "SELECT to_regclass('platform.one_creation_per_tenant') AS migration_003, EXISTS (SELECT FROM pg_constraint WHERE conrelid='public.tenants'::regclass AND conname='tenants_name_content_check' AND convalidated) AS migration_004, to_regclass('authdock_test.instance') AS marker"
if ($LASTEXITCODE) { throw 'Inspect the disposable database before proceeding' }
```

**Existing M5.2 database** — if 003 and the lifecycle login are already installed, skip the M5.1 block. Keep all existing test passwords and fixtures. Apply 004 once if the constraint is missing, then register the disposable database once if the marker is absent. Each file has its own transaction. Resume at the first unapplied step after a failure.

**Fresh database or M5.1 upgrade** — for a fresh database follow the [cluster setup](SETUP.md), the tenant transaction and application grant instructions above, authorization through step 2 and tenant provisioning through step 2. Return here and re-create `$adminArgs` as shown above. For an M5.1 database start with these commands if 003 and the lifecycle role setup are absent. Restore the M4 cancellation grant first if you removed it manually.

```powershell
psql @adminArgs -f db/migrations/003_tenant_lifecycle.sql -f db/check.sql
if ($LASTEXITCODE) { throw 'Migration 003 or isolation check failed' }
psql @adminArgs -f db/lifecycle_roles.sql -f db/lifecycle.sql -f db/test/lifecycle.sql
if ($LASTEXITCODE) { throw 'Lifecycle role or grant setup failed' }
psql @adminArgs -c '\password authdock_test_lifecycle'
if ($LASTEXITCODE) { throw 'Check the lifecycle test password' }
```

**Apply 004 once** on the verified UTF8 database. It validates all existing names in a single transaction. Schedule the table scan and lock when other writers are idle. A validation failure leaves the original rows and schema intact. Review the affected records privately, correct only approved data and rerun 004. Never edit 001–003 in place.

```powershell
psql @adminArgs -f db/migrations/004_tenant_name_validation.sql
if ($LASTEXITCODE) { throw 'Migration 004 failed. Review existing tenant names before retrying.' }
```

**Register once** after verifying the cluster, database, permissions and migration. This is an explicit opt-in. The normal runner never creates a marker. Save the instance UUID printed after commit separately from the per-execution run ID. When a marker exists, skip registration. Use the independently saved registration record. If it is missing, stop and recover the trusted record before any fixture run. Never use a value read from the target as its own expected UUID.

```powershell
psql @adminArgs -f db/test/mark_disposable.sql
if ($LASTEXITCODE) { throw 'Disposable instance registration failed' }
```

### Reuse a registered disposable cluster

Use a dedicated PowerShell window in the repository root. Use the port and directory recorded when this disposable server was created. Stop if the directory, port or registered marker differs. Do not initialize a new cluster or register a second marker to recover a lost PowerShell variable.

```powershell
$ErrorActionPreference = 'Stop'
$env:Path = "C:\Program Files\PostgreSQL\18\bin;$env:Path"
Get-ChildItem Env: | Where-Object { $_.Name -match '^(PG|DB_|ROUTING_DB_|AUTHDOCK_TEST_)' } |
    ForEach-Object { Remove-Item -LiteralPath "Env:$($_.Name)" }
$port = [int](Read-Host 'Verified disposable PostgreSQL port')
if ($port -lt 1 -or $port -gt 65535) { throw 'Invalid port' }
$data = (Resolve-Path -LiteralPath (Read-Host 'Existing disposable data directory')).Path
$instance = [guid]::Empty
if (![guid]::TryParseExact((Read-Host 'Independently recorded M6.2 instance UUID'), 'D', [ref]$instance) -or
    $instance -eq [guid]::Empty) { throw 'Missing or invalid registered instance UUID' }
pg_ctl -D $data status
$status = $LASTEXITCODE
if ($status -eq 3) {
    pg_ctl -D $data -l "$data\server.log" -o "-h 127.0.0.1 -p $port" -w start
    if ($LASTEXITCODE) { throw 'Startup failed' }
} elseif ($status -ne 0) { throw 'Unknown cluster state' }
$adminArgs = @('-X','-d',"host=127.0.0.1 hostaddr=127.0.0.1 port=$port dbname=authdock_tx_test user=postgres connect_timeout=5",
    '-v','ON_ERROR_STOP=1','-v',"expected_port=$port",'-v','expected_host=127.0.0.1')
$directory = psql @adminArgs -qAt -c 'SHOW data_directory'
if ($LASTEXITCODE -or [IO.Path]::GetFullPath($directory) -ne $data) { throw 'Unexpected server directory' }
$adminArgs += @('-v',"instance_id=$instance")
psql @adminArgs -f db/test/preflight.sql
if ($LASTEXITCODE) { throw 'Wrong disposable destination' }
```

The persistent marker identifies this registered database. The runner generates a separate UUID on every invocation. Copy its final `Verified run ID` for audit queries. If 007 was previously activated, [upgrade only the resolver](SETUP.md#upgrade-an-existing-007-installation) before testing.

### 2. Repeatable verification

**Complete the [M5.3 upgrade](#initial-owner-invitations-m53) and [M6.2 setup](#postgresql-client-routing-m62) before running this combined suite.** Use the same window as [destination verification](#reuse-a-registered-disposable-cluster), with no inherited integration flags. Install [sqlc v1.32.0](SETUP.md#6-install-sqlc-on-windows-11-x64) and a supported C compiler for Windows race detection. Use a child process because the runner clears inherited PostgreSQL, database and test environment variables.

```powershell
$env:Path = "C:\Program Files\PostgreSQL\18\bin;$env:Path"
psql @adminArgs -f db/test/preflight.sql
if ($LASTEXITCODE) { throw 'Recheck the registered disposable destination' }
$sqlc = ".\bin\sqlc-$((Get-Content -Raw .sqlc-version).Trim())\sqlc.exe"
& $sqlc compile
if ($LASTEXITCODE) { throw 'SQL compilation failed' }
& $sqlc diff
if ($LASTEXITCODE) { throw 'Generated files differ' }
$unformatted = gofmt -l cmd internal
if ($LASTEXITCODE -or $unformatted) { throw "Check formatting $unformatted" }
go mod verify
if ($LASTEXITCODE) { throw 'Module verification failed' }
go vet ./...
if ($LASTEXITCODE) { throw 'Static analysis failed' }
go build ./...
if ($LASTEXITCODE) { throw 'Build failed' }
go test -count=1 -race '-ldflags=-linkmode=external' -cover ./...
if ($LASTEXITCODE) { throw 'Offline tests failed' }
go run ./cmd/demo
if ($LASTEXITCODE) { throw 'Authorization demo failed' }
powershell.exe -NoProfile -File .\db\test\check_lifecycle_credentials.ps1
if ($LASTEXITCODE) { throw 'Credential checks failed' }
$env:OWNER_INVITATION_TTL = '24h'
powershell.exe -NoProfile -File .\db\test\run_lifecycle.ps1 -Port $port -InstanceId $instance
if ($LASTEXITCODE) { throw 'Full verification failed' }
go tool cover '-func=coverage.out'
if ($LASTEXITCODE) { throw 'Coverage report failed' }
powershell.exe -NoProfile -File .\db\test\run_lifecycle.ps1 -Port $port -InstanceId $instance -GeneratedCoverage
if ($LASTEXITCODE) { throw 'Generated query coverage failed' }
```

Enter six distinct passwords in prompt order (runtime, provisioner, lifecycle, inviter, router, postgres). Empty, whitespace-only and duplicate passwords are rejected using case-sensitive comparisons before any external commands. The runner validates the inputs, checks the administrator destination in a read-only transaction and verifies all five restricted connections against the same instance. It pins both libpq host parameters to IPv4 loopback and clears inherited settings including PGHOSTADDR, PGHOST, PGSERVICE, PGSERVICEFILE, PGOPTIONS, PGPASSFILE and PGPASSWORD. Only psql receives the administrator password. Restricted passwords are scoped to the database test commands and removed in finally blocks. Keep the machine trusted because environment variables can be visible to other processes with sufficient privileges.

The [runner](../db/test/run_lifecycle.ps1) checks ten top-level integration tests and required concurrency subtests, repeats the revocation check after the independent administrator commit, and requires the router session and both rollback-only routing checks, the invitation privilege check and three audit scripts before printing a verified run ID. The first execution writes the ignored database profile `coverage.out`. Generated coverage uses a fresh fixture and leaves that profile intact. Repeat the runner for additional verification. Reusing a run ID would reuse mutated fixtures.

CI registers only its temporary service and isolated upgrade cluster. The service administrator uses the container socket and the Go tests connect using the published host port. They verify the same UUID and the internal server port 5432. The Windows runner always requires a local TCP marker.

### 3. Manual verification

In the window with the registered instance in `$adminArgs`, enter one verified run ID. Repeat both audit checks and inspect the fixture tenants.

```powershell
$runID = [guid]::Parse((Read-Host 'Verified run ID')).ToString()
psql @adminArgs -v "run_id=$runID" -f db/test/verify_provisioning.sql -f db/test/verify_lifecycle.sql
if ($LASTEXITCODE) { throw 'Check the run ID and fixture state' }
psql @adminArgs -v "run_id=$runID"
```

```sql
SELECT t.slug, t.name, t.status, e.action, count(*)
FROM authdock_test.runs r
JOIN public.tenants t ON t.id IN (r.id, r.race_id, r.revoke_id)
JOIN platform.audit_events e ON e.tenant_id=t.id
WHERE r.id=:'run_id'::uuid GROUP BY t.slug, t.name, t.status, e.action ORDER BY t.slug, e.action;
SELECT rolname,
       has_function_privilege(oid,'platform.get_tenant(uuid)','EXECUTE') AS can_read,
       has_function_privilege(oid,'platform.change_tenant(uuid,uuid,text,text)','EXECUTE') AS can_change,
       has_any_column_privilege(oid,'public.tenants','UPDATE') AS direct_update
FROM pg_roles WHERE rolname IN ('authdock_runtime','authdock_test_provisioner','authdock_test_lifecycle');
\q
```

Only the lifecycle test login can execute these functions among the three logins. None has direct tenant UPDATE. All three fixture tenants finish active. Their administrator seed inserts produce no platform creation events.

| Current run tenant | Updates | Suspensions | Reactivations | Total |
|---|---:|---:|---:|---:|
| Baseline (Concurrent) | 3 | 2 | 2 | 7 |
| Race | 0 | 6 | 6 | 12 |
| Revocation | 0 | 1 | 1 | 2 |
| Lifecycle total | 3 | 9 | 9 | 21 |

M5.1 separately checks three successful creation events. The [baseline test](../internal/database/lifecycle_integration_test.go) checks connection reuse, rollback, same-name no-ops, simultaneous rename and suspension, disabled accounts and memberships, and the unrelated M4 tenant. The [additional scenarios](../internal/database/lifecycle_scenarios_test.go) use PostgreSQL's blocker information to prove a second writer is waiting before releasing the first. Each of three rounds covers both lock orders and eight simultaneous reactivations with one change. The audit verifier checks each round's actor and actions.

The revocation tenant starts with a committed export grant. Go verifies access and suspends the tenant. The administrator removes only that grant in a separate transaction. A second Go process reactivates the tenant and requires an eligible member with zero permissions and denied export access. The administrator restores the test grant after this assertion, including on ordinary failures.

### 4. Troubleshooting and limits

- A missing marker, wrong instance ID, invalid credential, missing migration or failed connection must stop before seeding. Check the port, cluster, registered UUID and role passwords. Use the administrator's `\password` command only for a role whose password needs changing.
- Later failures can leave isolated rows for inspection. Use a fresh run ID for retries. After an abrupt interruption during revocation, restore that run's grant with the verified `$adminArgs`, registered `$instance` and interrupted `$runID` using `psql @adminArgs -v "instance_id=$instance" -v "run_id=$runID" -v grant_step=restore -f db/test/lifecycle_grant.sql`. The restoration is idempotent. CI restores the independent M4 cancellation fixture separately.
- A missing PASS, skipped integration test or missing event fails the runner. Offline tests intentionally skip ten live checks. Keep the administrator out of application tests. Server logs can contain synthetic identifiers from intentionally rejected writes.
- These checks cover fresh authorization decisions. Previously resolved principals, tokens and sessions remain outside the check. A lost commit acknowledgement requires trusted reconciliation before any retry. Never replay a write automatically.

## Initial owner invitations (M5.3)

### Install on the registered disposable database

For a fresh database follow the [M5.2 setup](#tenant-lifecycle-on-windows-11) through migration 004, roles and one-time registration. For an existing M5.2 installation reuse the instance UUID you recorded. The inviter is the fourth restricted login. Install the fifth in the routing step. CI can install all migrations first and register its service before installing the test-only inviter.

Use the project root in a fresh Windows PowerShell window. Verify the data directory and registered instance UUID independently before making changes. Use a local test administrator only. Never install these test logins on a production cluster or apply the following steps to `authdock_dev`.

```powershell
$env:Path = "C:\Program Files\PostgreSQL\18\bin;$env:Path"
Get-ChildItem Env: | Where-Object { $_.Name -like 'PG*' } | ForEach-Object { Remove-Item -LiteralPath "Env:$($_.Name)" }
$port = [int](Read-Host 'Verified disposable PostgreSQL port')
$instance = [guid]::ParseExact((Read-Host 'Independently recorded disposable instance UUID'), 'D')
if ($instance -eq [guid]::Empty) { throw 'Expected a nonzero instance UUID' }
$adminArgs = @('-X','-d',"host=127.0.0.1 hostaddr=127.0.0.1 port=$port dbname=authdock_tx_test user=postgres connect_timeout=5",
    '-v','ON_ERROR_STOP=1','-v',"expected_port=$port",'-v','expected_host=127.0.0.1','-v',"instance_id=$instance")
psql @adminArgs -f db/test/preflight.sql -c "SELECT current_database(), inet_server_addr(), inet_server_port(), current_setting('data_directory'), to_regclass('public.one_open_owner_invitation') AS migration_005, (SELECT convalidated AND strpos(pg_get_constraintdef(oid),'A-Za-z0-9')>0 FROM pg_constraint WHERE conrelid='public.action_tokens'::regclass AND conname='action_token_purpose_fields') AS migration_006, to_regclass('authdock_test.invitation_cases') AS test_setup"
if ($LASTEXITCODE) { throw 'Destination check failed' }
```

The read-only preflight ends in ROLLBACK. On a first upgrade from 004 all three installation indicators should be empty. For a completed 005 setup, expect the index and invitation_cases table to exist and migration_006 to be false. In that case **run only the 006 block**. If 006 is true and test setup exists, continue to [routing](#postgresql-client-routing-m62). Never repeat registration, role installation or earlier migrations on a completed installation. Apply the following files once. Each file has its own transaction. After a partial installation inspect the database and resume at the first unapplied file. Migrations 001–004 remain unchanged. The first new file validates existing rows and takes table locks. The previous product did not issue invitations. If the database already contains legacy user-bound `owner_invite` rows, migration 005 aborts. Preserve that data for an explicit owner review and conversion plan. Do not silently change a user's identity or remove an existing credential.

```powershell
psql @adminArgs -f db/test/preflight.sql -f db/migrations/005_owner_invitations.sql
if ($LASTEXITCODE) { throw 'Migration 005 failed' }
```

**Upgrade from 005 or continue fresh installation.** Migration 006 validates the widened ASCII constraint under a table lock. It leaves all existing rows, token digests, grants and audit references intact. Previously lowercased recipients cannot be reconstructed. Reissue uses the stored address exactly. Verify uncertain legacy addresses before real delivery.

```powershell
psql @adminArgs -f db/test/preflight.sql -f db/migrations/006_invitation_delivery_email.sql
if ($LASTEXITCODE) { throw 'Migration 006 failed' }
```

**Only for a new setup without invitation roles, grants and test login**, finish installation.

```powershell
psql @adminArgs -f db/test/preflight.sql -f db/invitation_roles.sql -f db/invitations.sql
if ($LASTEXITCODE) { throw 'Invitation role or capability setup failed' }
psql @adminArgs -f db/test/invitations.sql
if ($LASTEXITCODE) { throw 'Test-only invitation setup failed' }
psql @adminArgs -c '\password authdock_test_inviter'
if ($LASTEXITCODE) { throw 'Check the inviter password' }
```

Choose a fourth restricted password distinct from the administrator and all other logins. The cluster roles are non-login roles. The final test script alone creates the login, grants marker access, and creates a mapping and a protected proof view limited to these synthetic cases. The view compares a second hash of the stored digest with a fingerprint computed during delivery. Ordinary platform credentials have no access to that test schema. Never use real email addresses in the tests.

### Run and inspect

Finish [routing setup](#postgresql-client-routing-m62) first. Run the [complete quality checks](#2-repeatable-verification) from the project root. To repeat only the live suite and coverage, use the same window as the preflight. The default lifetime is 24h. Use the default for the race suite so operator input and machine speed do not affect validity. The credential check uses synthetic hidden prompts and rejects duplicates before any database or Go command. The rollback-only privilege check switches to each actual role on a registered instance. The expiry cases use a short dedicated TTL and wait for a database timestamp with bounded contexts. Blocking is verified through `pg_blocking_pids`.

```powershell
powershell.exe -NoProfile -File .\db\test\check_lifecycle_credentials.ps1
if ($LASTEXITCODE) { throw 'Credential checks failed' }
$env:OWNER_INVITATION_TTL = '24h'
powershell.exe -NoProfile -File .\db\test\run_lifecycle.ps1 -Port $port -InstanceId $instance
if ($LASTEXITCODE) { throw 'Full verification failed' }
go tool cover '-func=coverage.out'
if ($LASTEXITCODE) { throw 'Coverage report failed' }
powershell.exe -NoProfile -File .\db\test\run_lifecycle.ps1 -Port $port -InstanceId $instance -GeneratedCoverage
if ($LASTEXITCODE) { throw 'Generated query checks failed' }
```

Each invocation uses a new run UUID. Expect the eight M1–M5.2 checks, `TestOwnerInvitations`, the second committed M5.2 revocation phase, the router session, routing privilege and lifecycle checks, the invitation privilege PASS and three run-specific audit PASS notices. No required live test may skip. M5.3 adds ten fixtures independent of the three M5.2 tenants. An issuance request waits for a real row lock, then observes the committed suspension. For reissue versus revoke one request wins, and the other receives a stale-ID conflict.

| M5.3 fixture | Issued | Reissued | Revoked | Other events |
|---|---:|---:|---:|---|
| basic | 1 | 1 | 1 | None. Deliberate audit failures leave no event. |
| other | 1 | 1 | 0 | None. Includes operator recovery after delivery failure. |
| owned | 0 | 0 | 0 | Seeded administrator blocks enrollment. |
| expired | 1 | 0 | 0 | Eight issuers compete after a seeded expiry. |
| race | 1 | 1 | 1 | Eight contenders per operation. |
| mixed | 1 | 0 or 1 | 1 or 0 | Exactly one of reissue and revoke wins. |
| pause | 1 | 0 | 1 | Three suspensions and two reactivations. |
| wait | 2 | 0 | 0 | Expiration while blocked, followed by a fresh issue. |
| timeout | 1 | 0 | 0 | Reissue blocked behind suspension, expiry before reactivation. |
| ordered | 2 | 1 | 1 | Both orderings of revoke versus reissue. |

Expect 20 invitation events and seven lifecycle actions in these fixtures. With the 21 original lifecycle events and three provisioning events, the combined verification accounts for 51 platform events per run. The data is retained in the disposable database for inspection. The `ordered` fixture ends with one open replacement after its first issuance was revoked. The `wait` fixture retires its first issuance after expiration. The `timeout` fixture has an expired row without a retirement timestamp. An open row alone does not prove usability.

The existing lifecycle fixture uses each synthetic run UUID as its baseline tenant UUID. This overlap is intentional for audit traceability. Keep these test records separate from real identities. Use the persistent **instance** UUID only for `-InstanceId` and the administrator destination guard. Copy the **run** UUID from the final `Verified run ID =` line of the desired execution. Every call, including generated coverage, has its own run. Previous seven-case runs do not satisfy the new ten-case checks. To find candidate run IDs on the verified instance after closing PowerShell, rebuild `$adminArgs` above and list current-format runs. A matching ID alone does not verify success.

```powershell
psql @adminArgs -f db/test/preflight.sql -c "SELECT c.run_id, max(t.created_at) AS created FROM authdock_test.invitation_cases c JOIN public.tenants t ON t.id=c.tenant_id GROUP BY c.run_id HAVING count(*)=10 ORDER BY created DESC LIMIT 10"
if ($LASTEXITCODE) { throw 'Run lookup failed' }
psql @adminArgs -f db/test/invitation_privileges.sql
if ($LASTEXITCODE) { throw 'Privilege regression failed' }
```

Repeat the administrator verification with a **run** UUID from a successful invocation. Query only non-secret fields. The SQL checks the operator, event links, timestamps, disposition, absence of new accounts and grants, and the digest length. Passing an unrelated fresh UUID must fail. Check that only the test inviter among the five restricted logins can execute the function and that all five have no direct token writes.

```powershell
$runID = [guid]::Parse((Read-Host 'Verified run UUID'))
psql @adminArgs -v "run_id=$runID" -f db/test/verify_provisioning.sql -f db/test/verify_lifecycle.sql -f db/test/verify_invitations.sql
if ($LASTEXITCODE) { throw 'Run-specific checks failed' }
psql @adminArgs -v "run_id=$runID"
```

In psql run the following read-only inspection.

```sql
SELECT c.scenario, e.action, count(e.id)
FROM authdock_test.invitation_cases c
LEFT JOIN platform.audit_events e ON e.tenant_id=c.tenant_id
WHERE c.run_id=:'run_id'::uuid
GROUP BY c.scenario,e.action ORDER BY c.scenario,e.action;

SELECT rolname, has_function_privilege(oid,
    'platform.owner_invitation(uuid,uuid,text,uuid,text,bytea,integer)','EXECUTE') AS can_invite,
    has_any_column_privilege(oid,'public.action_tokens','INSERT,UPDATE') AS direct_write
FROM pg_roles WHERE rolname IN ('authdock_runtime','authdock_test_provisioner',
    'authdock_test_lifecycle','authdock_test_inviter','authdock_test_router') ORDER BY rolname;
\q
```

For `pause`, the independent audit check requires three suspensions and two reactivations with no other lifecycle actions. For `timeout`, the suspension and reactivation timestamps must straddle the invitation deadline. The Go tests cover cancellation before persistence, rollback after a real uncommitted mutation, and cancellation immediately after a simulated commit or during the callback.

The synthetic delivery callback is synchronous. It checks persistence using another connection after commit, then discards the secret. These tests do not exercise production identity verification, external delivery, real recipient ownership or invitation consumption. See the [security and acceptance requirements](ARCHITECTURE.md#initial-tenant-owner-invitations-m53).

## PostgreSQL client routing (M6.2)

### Automatic isolated verification

Use ordinary Windows PowerShell from the repository root. Install Python 3.10+ and PostgreSQL server tools. The [test runner](../db/test/routing_isolated.py) uses only Python's standard library and local executables. It needs no server, password, instance UUID or run UUID from an earlier session.

```powershell
$env:Path = "C:\Program Files\PostgreSQL\18\bin;$env:Path"
Get-Command python, initdb, pg_ctl, psql -ErrorAction Stop
python -I .\db\test\test_routing_tools.py
if ($LASTEXITCODE) { throw 'Offline safety or CI gate tests failed' }
python -I .\db\test\routing_gate.py isolated
if ($LASTEXITCODE) { throw 'Isolated routing checks failed' }
```

The harness excludes 5432, 55432 and 55433 and uses a fresh loopback port. It skips disk synchronization only for disposable initialization. If startup or shutdown cannot be confirmed, inspect the temporary directory and process before manual cleanup. Expect four PASS lines for upgrade, concurrency, cancellation and cleanup. The process ignores inherited database settings, creates a unique SCRAM cluster on a free loopback port, checks its data directory and registers the test marker. It stops and removes only that temporary installation on exit. A shutdown failure stops cleanup instead of deleting live data. This test and the combined Windows suite are independent.

- [Upgrade fixtures](../db/test/routing_upgrade.sql) seed six 006 clients across three tenants with disabled clients, a disabled application and a suspended tenant. A seventh registration commits while the installer waits. A separate synthetic historical UUID must remain retired. The test compares business rows, invitations and audit records in both directions before and after installation.
- Missing confirmation, filtered reads, a conflicting history, missing or overprivileged roles, swapped mappings, incorrect tombstones and a disabled trigger must fail. The test verifies recovery from the closed intermediate state. Only synthetic data on this throwaway installation is used to simulate durable drift.
- Two writers contend for one UUID. The waiter can succeed only after the first rolls back. A lookup during an uncommitted suspension, disablement or retirement sees the previous committed state. A fresh lookup after commit must reject it. `pg_blocking_pids` confirms waits before releasing the blocker or canceling a query. The router checks scope after savepoint recovery, transaction rollback and reuse of the same backend, including a statement deadline. Cancellation and deadline each interrupt the final scoped read while a second session holds the client lock. The harness checks both caller settings after savepoint recovery. It also overlaps application disablement, deletion and re-registration, unrelated tenant writes and a registration blocked during activation.

- Activation rejects an uncorrected resolver, changed ownership and unexpected triggers. The harness reconstructs the activated 007 configuration on its disposable database by removing the pin, then applies 008 twice and compares identities, grants, mappings and tombstones. Both caller RLS settings exercise the routing matrix. Batch tests check retirement and rollback on a reserved key.
- CI uses SCRAM on TCP, checks wrong-password rejection and requires a successful restricted session. The [verification gate](../db/test/routing_gate.py) checks producer exit status and exact output for all seven M6.2 routing results, the isolated Go routing run and the credential test. The [offline tests](../db/test/test_routing_tools.py) exercise missing, skipped, contradictory and failed results.

### Combined suite on a registered disposable instance

For a **new** installation complete [M5.3](#install-on-the-registered-disposable-database), then [007, 008, roles and activation](SETUP.md#8-install-postgresql-client-routing). For an existing 006 installation use the upgrade instructions with verified history. **Skip all installation steps on a completed test instance.** Keep the verified `$adminArgs`, `$port` and `$instance` in this window. On a dedicated test cluster only, install the login once and give it a new password distinct from the other five.

```powershell
psql @adminArgs -f db/test/routing_login.sql
if ($LASTEXITCODE) { throw 'Test router installation failed' }
psql @adminArgs -f db/test/preflight.sql -c '\password authdock_test_router'
if ($LASTEXITCODE) { throw 'Test router password setup failed' }
```

If login creation committed and the new password confirmation failed, keep the role. Repeat only the guarded `\password authdock_test_router` command above if a password is still needed. Keep all previously working credentials. A duplicate value entered at a runner prompt can be corrected by restarting the runner with the actual distinct passwords.

Run [repeatable verification](#2-repeatable-verification) with the verified port. The [router session](../db/test/router_session.sql) checks its own TCP login, instance, server endpoint, effective scope and expected permission denials. [Privilege checks](../db/test/routing_privileges.sql) compare effective grants and exercise role boundaries. [Lifecycle checks](../db/test/routing.sql) generate fresh UUIDs, test a scoped writer, inspect each route immediately and temporarily inject inconsistent bindings under installer control. Both administrator scripts roll back everything. Run one suite at a time because these checks briefly lock both tables. No routing cases contribute to the 51 retained platform events. The isolated upgrade test uses a separate database and separate audit baseline.

### Manual routing verification

Repeat just the rollback-only SQL checks or inspect an individual synthetic registration in a transaction. Use only the registered disposable server. The administrator creates the fixture and inspects the map. The lookup runs under the restricted test role.

```powershell
psql @adminArgs -f db/test/routing_privileges.sql -f db/test/routing.sql
if ($LASTEXITCODE) { throw 'Routing verification failed' }
psql @adminArgs -f db/test/preflight.sql -f -
```

In psql, paste the following block. Expect one route, true for clean scope, true for retirement and zero remaining routes. `ROLLBACK` discards the example, including its test reservation. A committed deletion would keep that reservation permanently.

```sql
BEGIN;
SELECT gen_random_uuid() AS tenant, gen_random_uuid() AS app, gen_random_uuid() AS client \gset
INSERT INTO public.tenants(id,slug,name) VALUES (:'tenant','manual-'||:'tenant','Manual');
INSERT INTO public.applications(tenant_id,id,name,audience) VALUES (:'tenant',:'app','Demo','demo-api');
INSERT INTO public.clients(tenant_id,app_id,client_id,redirect_uri)
VALUES (:'tenant',:'app',:'client','https://example.test');
SET LOCAL ROLE authdock_test_router;
SELECT * FROM routing.resolve_client(:'client');
SELECT nullif(current_setting('app.tenant_id',true),'') IS NULL AS clean_scope;
RESET ROLE;
DELETE FROM public.clients WHERE client_id=:'client';
SELECT tenant_id IS NULL AS retired FROM routing.client_tenants WHERE client_id=:'client';
SET LOCAL ROLE authdock_test_router;
SELECT count(*) FROM routing.resolve_client(:'client');
ROLLBACK;
\q
```

## Go client routing (M6.3)

Use the repository root, Go 1.25+, Python 3.10+, a race-compatible C compiler and local PostgreSQL 15+ server tools. A routing consumer uses [its own credentials](SETUP.md#internal-routing-configuration). Do not export a router password for these examples.

### Start without a database

```powershell
go test -count=1 -v -run '^TestResolve$' ./internal/routing
go test -count=1 -run '^TestRoutingConfig$' ./internal/config
go test -count=1 -run '^Test(RouteCandidate|RoutingStartup)$' ./internal/database
```

The [counting fake](../internal/routing/service_test.go) proves malformed selectors never reach the repository. The adapter test checks a missing row, a single row, duplicate results and invalid UUIDs.

### Live tests on an isolated installation

```powershell
$env:Path = "C:\Program Files\PostgreSQL\18\bin;$env:Path"
python -I .\db\test\test_routing_tools.py
if ($LASTEXITCODE) { throw 'Offline harness checks failed' }
python -I .\db\test\routing_gate.py isolated
if ($LASTEXITCODE) { throw 'M6.2 isolated verification failed' }
python -I .\db\test\routing_gate.py go
if ($LASTEXITCODE) { throw 'M6.3 isolated verification failed' }
```

Expect four M6.2 markers and `PASS Go routing integration`. Each gate runs a [supervisor](../db/test/routing_isolated.py) that owns a fresh cluster. It sends connection details through a private pipe to a bounded Python worker. The worker checks its destination before setup. The Go binary receives the restricted test login only. SQL operations observe a cooperative 420-second worker budget and their shorter per-operation limits. A stalled worker is terminated after another 35 seconds. Startup and verified cleanup have independent limits. The supervisor verifies directory identities, postmaster information, server address, port and system identifier before stopping PostgreSQL. If startup or shutdown is uncertain it fails and preserves the directory for inspection. A forced termination of the supervisor itself or a host crash still requires manual inspection.

The [Go worker](../db/test/routing_go.py) requires the parent test and eleven subtests, a terminal PASS, all synchronization steps and successful process exit. The additional tests are `parallel`, `competition` and `drain`. They cover simultaneous unrelated tenants blocked in PostgreSQL, cancellation while competing for one connection, and shutdown with both an active lookup and a waiting caller. A successful cross-tenant lookup follows each interruption. Normal lookups require physical backend reuse. Interruptions permit a verified clean replacement.

On this temporary installation only, controlled changes exercise excessive grants, loss of required reads, owner and membership drift, role attributes and forced RLS. Each case requires a separate catalog witness, a successful identity query returning false, rejection through an established pool, restoration and a fresh eligible route. Multiple grantors and SET options apply on PostgreSQL 16+, MAINTAIN on 17+. The isolated suite checks its platform audit count is unchanged. These tests are separate from the registered coverage profiles.

### Repeat on a registered disposable database

Use the [reconnection block](#reuse-a-registered-disposable-cluster) with your recorded port and data directory. Check [migration 008](SETUP.md#upgrade-an-existing-007-installation) and the existing six logins. M6.3 has no database installation step. Run [repeatable verification](#2-repeatable-verification) including both coverage commands. Enter the existing six distinct passwords at the hidden prompts.

The runner scopes the router password to the restricted session and full Go test invocation. It requires the original 17 Go results plus `TestRouting` and its `identity`, `acquisition` and `shutdown` subtests. These use the registered marker, deny direct registry reads, check an unknown ID, hold the only checkout to exercise both wait budgets and close the pool. No M6.3 fixture writes occur on the registered installation. Each complete standard run still contributes 51 platform audit events and receives its own verified run UUID. The isolated suite is required separately for positive and changing routes.

## Before the first live demonstration

Keep the pooled transaction checks in CI. Once authentication exists, use synthetic tenant A and B accounts and test an actual login and reset per tenant. Confirm that blocked requests leave no state changes or data leaks. Validate registered redirects, tenant-specific SSO behavior, expiry, logout and admin permission removal against the chosen provider. Document the exact environment and reproduce the same checks after restoring a backup.
