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
| OWNER_INVITATION_TTL | 24h | Whole seconds from 1s to 168h. Use Go durations such as 30m. |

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

The normal development login retains connectivity-only permissions. Follow [the disposable database instructions](docs/TESTING.md#tenant-transactions-on-windows-11) for the two extra test-only column grants.

## Database-backed authorization

Authentication establishes a tenant-local identity. Authorization decides whether that identity may perform an action on a resource. The [access service](internal/access/service.go) expects a `VerifiedIdentity` from trusted authentication code. Constructing this value does not validate credentials, a token or a session. Never populate it directly from HTTP input. The resource owner determines the target tenant, API audience and required permission.

The service takes a `GrantReader` interface. The [PostgreSQL repository](internal/database/authorization.go) implements that interface and receives the existing transaction runner. For example, a caller with a verified identity and a trusted booking could check one permission as follows.

```go
grants := database.NewAuthorizationRepository(database.NewTenantTx(pool))
authorizer := access.NewService(grants)
allowed, err := authorizer.Authorize(ctx, who, booking.Tenant, "hotel-api", "reservation:cancel:any")
```

Proceed only when `err == nil && allowed`. For the full booking decision, use `authorizer.Resolve(ctx, who, "hotel-api")` and, on success, pass the principal and booking to `access.CanCancel`. It also considers ownership and booking state.

### Permission resolution lifecycle

1. Reject incomplete identity or a mismatched resource tenant. The repository validates nonzero tenant and subject UUIDs.
2. `TenantTx.Run` binds the tenant locally and supplies the transaction handle to sqlc. The [authorization query](db/queries/authorization.sql) reads the tenant, account, application, membership and grants in one PostgreSQL statement. All checks share a snapshot under READ COMMITTED.
3. The existing view follows membership → role assignments → role permissions → permission codes. DISTINCT collapses overlapping grants. Joins include tenant, application and subject keys. The audience is unique only within its tenant.
4. A missing membership yields no row. A LEFT JOIN retains a membership without grants as a row with a NULL permission. The service accepts only active tenants and accounts with an enabled application and membership. It sorts and deduplicates permissions before returning an `access.Principal`.
5. `Resolve` returns `access.ErrDenied` for missing or ineligible identities. Eligible members without grants get an empty permission set. `Authorize` uses `access.Allows` and returns `false, nil` for policy denial. Database, cancellation and deadline failures return `false, err`. No partial principal survives a failed transaction. The resolver does not log identity or query values.

Every decision reads the database again. A later read sees committed permission changes. A previously returned principal is a snapshot. Recheck sensitive privileges at the point of use. This read alone cannot make a later business write atomic.

### View security and grants

The migration defines `effective_permissions` with [security_invoker=true](https://www.postgresql.org/docs/16/sql-createview.html). The migration role owns the view. PostgreSQL applies the caller's privileges and RLS policies to the underlying tables. Access to the view alone is insufficient.

The optional [authorization grants](db/authorization_read.sql) give `authdock_runtime` SELECT on the view and the referenced columns of seven tables. They include identifiers, statuses, application audience, enabled flags, role assignment keys, permission links and codes. These columns are also directly readable under RLS. The script grants no writes or access to emails, credentials, sessions, recovery tokens or audit events. It leaves `db/runtime.sql` and the applied migration unchanged.

For this milestone apply the grants only in the [disposable test database](docs/TESTING.md#authorization-on-windows-11). Only its administrator changes the authorization fixtures. No HTTP endpoint calls the service yet.

## Internal tenant creation (M5.1)

Tenant provisioning starts an independent directory. The [platform service](internal/platform/service.go) creates only the tenant and its success audit event. It gives the operator no tenant membership and creates no users, administrators, clients or invitations. **There is no production authorizer, operator login, command or HTTP route wired into AuthDock.** The planned `POST /v1/tenants` still has `x-implemented: false`. Its full contract includes `ownerEmail` and an invitation, so the internal creation input accepts only slug and name. Keep the API pointed at the ordinary runtime database.

### Authority and lifecycle

1. A trusted `platform.Authorizer` must supply a fresh decision for creation. The service requires an explicit allow, a nonzero UUID operator subject and the exact `authdock-platform` audience. A future adapter must authenticate that identity, verify operator entitlement and establish any business ownership checks. An audience string alone proves nothing. Only tests inject decisions today. Tenant administrators manage their own directory, and M4 permissions apply to one application. Neither grants platform privileges.
2. Authorize before validation or database work. Slugs must already match `^[a-z][a-z0-9-]{1,62}$` exactly. Reject spaces and uppercase instead of silently renaming a directory. Repeated or trailing hyphens are valid under 001. Require valid UTF-8 names of at most 100 code points before trimming, reject control characters, trim surrounding Unicode whitespace and reject an empty result. Preserve case and interior spaces.
3. The service binds the operator and validated input into a `Creation` with private fields. The [repository](internal/database/provisioning.go) opens an explicit pgx transaction on a separate pool and calls [one generated query](db/queries/provisioning.sql) on the transaction handle. No caller supplies a tenant ID, status or audit timestamp.
4. [Migration 002](db/migrations/002_tenant_provisioning.sql) adds the private `platform` schema, `platform.audit_events` and `platform.create_tenant`. The function generates a UUID, binds it locally to satisfy the existing forced RLS insert check, inserts an active tenant, then writes `tenant.created` with its ID, operator UUID and database timestamp. The function restores the prior setting on exit. The platform actor has no tenant-local user foreign key. Tenant audit readers have no access to this schema.
5. PostgreSQL enforces the existing globally unique slug, including during concurrent requests. Only a violation of `tenants_slug_key` maps to `platform.ErrSlugTaken`. Specific name and slug checks map to validation errors. An audit failure aborts the entire transaction. The [shared transaction helper](internal/database/transaction.go) checks cancellation before commit and bounds rollback independently of the caller. A canceled client can leave a statement running on the server, so an explicit commit matters even for a single function call.
6. Return the tenant only after commit. Denial, an unavailable authorizer, invalid input, conflict and operational failure have separate errors. The adapter suppresses driver details. There are no application logs of names, slugs, credentials or raw failures. A lost acknowledgement during commit can leave the outcome unknown. Have a trusted administrator reconcile the slug and audit event before any retry.

### Database privileges

Apply 001 once, then 002 once in the disposable test database. Leave the readiness-only development setup above unchanged. The original tenant policies and runtime grants remain intact. A general insert grant would let its holder skip auditing. The function ties both writes together and avoids any need for a global tenant read policy.

| Principal | Authority |
|---|---|
| Migration administrator | Owns the schema and tables. Runs [cluster role creation](db/platform_roles.sql) once and [database grants](db/provisioning.sql) separately. No application runs under this identity. |
| `authdock_tenant_creator` | NOLOGIN function owner. Schema usage and column INSERT for the two writes. No table ownership, tenant reads, updates or RLS bypass. CREATE on the private schema exists only during ownership transfer. |
| `authdock_provisioner` | NOLOGIN group with private schema usage and execute on the one function. No direct table privileges. |
| `authdock_test_provisioner` | Disposable login inheriting the execute role, with a separate test password. Never grant it access to real data. |
| `authdock_runtime` | Existing tenant and probe access only. Cannot create tenants or use the platform schema. |

The function starts with invoker rights and PUBLIC execution revoked. Only after ownership transfer does it gain [SECURITY DEFINER](https://www.postgresql.org/docs/16/sql-createfunction.html#SQL-CREATEFUNCTION-SECURITY) rights. Its fixed search path puts `pg_catalog` first and `pg_temp` last, and table names are schema-qualified. The owner remains subject to [row security](https://www.postgresql.org/docs/16/ddl-rowsecurity.html). The platform table is private through schema and table privileges. It has no tenant-facing policy or grants.

The database enforces the write boundary. Anyone holding the execute credential can assert an operator UUID directly, so protect that credential separately and keep it out of the HTTP process. Production authentication and operator registry integration remain future work. Follow the [Windows provisioning checks](docs/TESTING.md#tenant-provisioning-on-windows-11) to exercise the service in a disposable environment.

## Internal tenant lifecycle (M5.2)

The [lifecycle service](internal/platform/lifecycle.go) manages a single existing directory by UUID. The [creation service](internal/platform/service.go) and lifecycle service use the same injected `Authorizer`. Each call requests a specific operation and target. Creation has no target. The decision must explicitly allow the requested operation, match the `authdock-platform` audience and identify a nonzero operator UUID. Only tests supply decisions. A tenant administrator or application permission cannot establish platform authority.

| Method | Required operation | Result | Platform audit on change |
|---|---|---|---|
| `CreateTenant` | `tenant:create` | New active directory | `tenant.created` |
| `GetTenant` | `tenant:read` | ID, slug, display name and status in either state | None |
| `UpdateTenantName` | `tenant:update` | Replace the display name in either state | `tenant.updated` |
| `SuspendTenant` | `tenant:suspend` | Active → suspended | `tenant.suspended` |
| `ReactivateTenant` | `tenant:reactivate` | Suspended → active | `tenant.reactivated` |

The UUID must be nonzero and hyphenated. The service normalizes its hexadecimal digits to lowercase. It validates names with the same rules as creation. Only the name update accepts a replacement field. No operation accepts a new slug, ID or creation timestamp. A private-field `LifecycleRequest` carries the authorized actor, operation and target to the adapter.

[Migration 004](db/migrations/004_tenant_name_validation.sql) adds a shared tenant name constraint for creation, rename and direct writes. On UTF8 databases it rejects whitespace-only names and Unicode control characters (C0, DEL and C1). PostgreSQL text already excludes NUL. The constraint uses explicit code points and the C collation to avoid locale-dependent character classes. The original 1–100 character limit still applies. Go checks length before trimming outer Unicode whitespace. SQL accepts surrounding spaces on otherwise valid names and preserves them. Neither layer normalizes Unicode or counts grapheme clusters. Existing rows must satisfy the new constraint before the migration commits.

The three mutations return `(changed, error)`. A committed change returns `true, nil`. An already-suspended or already-active target for the corresponding operation, or the same trimmed name, returns `false, nil`. No-op calls produce no success event. A denial returns `ErrDenied`, invalid input gives `ErrInvalidTenantID` or `ErrInvalidName`, and an authorized lookup or change of an absent tenant gives `ErrTenantNotFound`. An unavailable authorizer, a database error or cancellation fails the operation. Never infer success from an error or automatically retry a write after a lost commit acknowledgement. Reconcile the target and its audit trail through trusted administration first.

### How the transaction works

1. The [repository](internal/database/lifecycle.go) uses `runTransaction` and passes its transaction-bound handle to [sqlc](db/queries/lifecycle.sql). The two database functions set the target UUID locally, use explicit ID filters and restore the previous setting on exit. All existing tenant RLS policies remain forced.
2. [Migration 003](db/migrations/003_tenant_lifecycle.sql) uses [FOR NO KEY UPDATE](https://www.postgresql.org/docs/16/explicit-locking.html#LOCKING-ROWS) for a change. A second writer waits for the row and compares the latest committed values under READ COMMITTED. This distinguishes a missing tenant from a no-op without a second lookup. Different tenants can change independently. Concurrent renames use the last serialized name. A simultaneous rename and suspension retain both changes.
3. A fixed SQL branch updates only the chosen column. Each change appends an actor UUID, tenant UUID, action and database timestamp in the same transaction. Failure of either write aborts both. Cancellation is checked before commit and cleanup has its own deadline. The migration replaces 002's unique tenant/action constraint with a [partial unique index](https://www.postgresql.org/docs/16/indexes-partial.html) for creation only. Multiple complete suspension/reactivation cycles and renames can now be audited.

### Authority and limitations

The [new roles](db/lifecycle_roles.sql) and [database grants](db/lifecycle.sql) separate creation from lifecycle access. `authdock_lifecycle_owner` is a restricted non-login function owner with SELECT on four tenant columns, UPDATE on name and status, and INSERT on four audit columns. `authdock_lifecycle` is a non-login group with schema usage and execution on the two lifecycle functions. Neither the runtime login nor the M5.1 provisioner receives these grants. PUBLIC execution is revoked in 003. The administrator enables definer rights only after ownership transfer and revocation of temporary schema CREATE. Both functions fix their search path to `pg_catalog, pg_temp`. No production login is installed.

The database credential can call both functions for a chosen UUID and assert the audit actor. The future trusted adapter must authenticate operators and check their exact permissions and target. Keep execute credentials outside the HTTP process. Restrict database logs because PostgreSQL error details may include row identifiers even when Go returns sanitized errors.

**Suspension affects fresh M4 decisions.** The existing [grant query](db/queries/authorization.sql) and access service recheck tenant status. After suspension commits, a fresh decision denies the member. Reactivation rechecks the account, application, membership and remaining grants. It never repairs revoked permissions or changes those records. An earlier principal or in-flight snapshot can still carry the old permissions. There is no token invalidation, session revocation or tenant-side audit integration here. The planned OpenAPI status operation includes additional responsibilities and remains disabled. No list, rename or administrative route is exposed.

Follow the [Windows upgrade and verification steps](docs/TESTING.md#tenant-lifecycle-on-windows-11) on the disposable database. Preserve installed migrations and explicitly register the test database once. Keep the instance UUID for `run_lifecycle.ps1 -InstanceId`. Complete the M5.3 setup below before running the combined suite. The runner verifies the administrator endpoint and all four restricted logins before seeding any records. Each run uses isolated baseline, concurrency and revocation tenants with 7, 12 and 2 lifecycle events respectively. M5.1 checks three separate creation events.

## Initial tenant owner invitations (M5.3)

The [internal invitation service](internal/platform/invitation.go) operates on an existing tenant. It requires a fresh, explicit `authdock-platform` decision for the exact operation and normalized tenant UUID before validation or storage. Tenant grants and application roles confer no platform authority. A trusted operator must verify business ownership first. There is no production operator adapter, HTTP route, delivery implementation or acceptance flow.

| Permission | Operation and result |
|---|---|
| `owner_invitation:issue` | Issue for an active tenant without administrators or another pending invitation. Returns safe metadata after commit. |
| `owner_invitation:read` | Read one tenant and invitation ID pair. Returns IDs, state, creation and expiry times, and current usability. No address or secret. |
| `owner_invitation:revoke` | Invalidate a pending ID, including during suspension. Repeating a revoke returns unchanged with no new event. |
| `owner_invitation:reissue` | Replace this pending ID with a new ID, secret and deadline for the same address. An old ID cannot change a newer invitation. |

**Enrollment boundary.** Migration 001 has a tenant administrator relationship and no separate owner flag. Any administrator closes initial enrollment, regardless of account status. Invitations never create users, credentials, memberships or privileges. M5.1 remains independently callable and commits only tenant creation and its event. Combining two existing service calls could leave a partially completed operation because each uses its own pool and transaction. A future atomic implementation of the planned `POST /v1/tenants` contract (including `ownerEmail`) needs its own narrow capability, authorization for both actions, and one transaction covering both records and events. The route remains disabled.

**Email.** Use an ASCII dot-atom subset with a dotted DNS-style domain, at most 64 local-part bytes, 63 bytes per domain label and 254 bytes total. Reject whitespace, controls, display names, quoted local parts, empty labels and non-ASCII input. Keep the exact validated address, including local and domain case, dots and plus tags. Reissue uses that same stored recipient. Derive `lower(invite_email)` only for comparison against `lower(users.email)` within the same tenant. This avoids a second mutable representation. A comparison match alone cannot prove mailbox ownership. There is no provider-specific rewriting, DNS lookup or global email uniqueness. The recipient is stored in the protected invitation row and returned only for delivery. [Migration 006](db/migrations/006_invitation_delivery_email.sql) widens the ASCII case check without rewriting any rows. Old lowercase addresses stay as stored. If the original recipient is uncertain, verify it independently and revoke and issue anew before any real delivery.

**Time and concurrency.** Inject the validated `Config.OwnerInvitationTTL` duration into `NewInvitationService`. PostgreSQL takes the same tenant row lock as lifecycle changes and samples the database clock after acquiring it. Under READ COMMITTED the next writer sees committed state. [Migration 005](db/migrations/005_owner_invitations.sql) reuses the forced-RLS `action_tokens` table. Only an owner invitation can omit a user. A separate tenant foreign key stays mandatory because the composite user reference is skipped when the user ID is NULL. Verify/reset tokens still require the original tenant-local user relationship. A partial unique index permits one open invitation per tenant. Index membership depends on stored state. At or beyond expiry the invitation is unusable immediately, and a new issue retires the expired row before insertion. No scheduled cleanup is required.

A pending invitation becomes revoked, replaced or expired. Reissue and revoke of stale IDs conflict, except repeated revocation. Expired or revoked invitations require a new issue. Suspension temporarily prevents use, issue and reissue. Time continues to pass. Reactivation restores usability only if the invitation is still pending and the directory has no administrator. Concurrent suspension and issue serialize. An invitation committed just before suspension may still be delivered but cannot authorize enrollment while suspended.

**Secret handling.** The service draws 32 bytes from Go's crypto/rand, encodes unpadded URL-safe Base64 and hashes those encoded bytes with SHA-256. Only the digest reaches sqlc. The [repository](internal/database/invitation.go) commits the mutation and event together. The synchronous delivery callback receives a temporary byte slice only after confirmed commit. The service clears its buffers on return. The callback must never log, persist or retain a copy. If delivery fails, the service returns the committed metadata alongside `ErrDelivery`. Reconcile the ID and explicitly reissue to invalidate the previous secret. If commit acknowledgement is lost, no delivery is attempted. Reconcile the tenant and audit history through trusted administration before any further write. Never automatically replay an uncertain operation. Lost commit acknowledgement testing remains with M52-07.

**Cancellation.** Cancellation before persistence prevents a write. Cancellation observed before commit causes rollback. A commit interrupted in flight may have succeeded. After confirmed commit, cancellation detected before callback entry skips delivery and returns the committed metadata with `ErrDelivery`. During delivery the synchronous callback must observe its context. A callback error also becomes `ErrDelivery` without exposing its details. A successful callback confirms handoff even if cancellation raced it. Clearing borrowed buffers cannot erase copies made by an adapter.

**Privileges and audit.** The non-login `authdock_inviter` group can execute one function. Its distinct non-login owner has narrow column privileges, a restrictive owner-invite purpose policy and no digest read privilege. PostgreSQL [requires an UPDATE privilege for row locking](https://www.postgresql.org/docs/16/sql-select.html). A restrictive UPDATE policy with a false WITH CHECK prevents tenant rewrites by this owner. The function has a fixed search path, function-local tenant context and no PUBLIC execution. The original runtime, provisioner and lifecycle roles retain their separate grants. Access to the invitation credential allows asserting an actor and target, so keep it outside untrusted processes. Platform events record the operator, tenant, invitation ID, action and timestamp. Never log driver parameters or failing rows, which may contain recipient information and digests.

**Future acceptance** must lock the same tenant first, recheck active status, absent ownership, purpose, address, tenant binding, expiry, revocation, replacement and consumption, and securely verify the submitted secret. Verify the recipient, consume once, establish credentials and ownership and record the event atomically. All ownership assignment paths must observe this locking protocol. An earlier metadata read alone confers no authority. Retention and removal of historical invitations must account for the audit foreign key. Before acceptance, decide whether security-related suspension must permanently invalidate pending invitations. Before administrator removal, prevent the last removal from silently reopening initial enrollment. Establishment, transfer and recovery must use the same tenant lock.

See [Windows installation, tests and manual checks](docs/TESTING.md#initial-owner-invitations-m53) for the forward upgrade and the additional disposable login.

## What works

- The [policy demo](internal/access/policy_test.go) uses trusted fixtures. The Go API uses PostgreSQL only for readiness.
- [OpenAPI](api/authdock.openapi.yaml) and the [route index](docs/ROUTES.md) cover the two probes and 32 planned operations. The [original guide](docs/AuthDock_Approach_B.pdf) describes the earlier starter and long-term design.
- PostgreSQL integration tests cover tenant transactions, application metadata, permission resolution, creation, internal lifecycle operations and owner invitations. Authentication, management endpoints, cloud resources and deployment remain future work.

## Design invariants

- Resolve the registered client through an operator-controlled registry. Authenticate the user inside its tenant. Bind every later action to the authenticated subject, target API, session, tenant and current membership. Verify the tenant again on the business object. A path, header, client ID or email match alone proves no access.
- Use a separate, non-owner, least-privilege application role without superuser or BYPASSRLS rights. For each tenant-scoped transaction bind the verified tenant UUID with parameterized set_config('app.tenant_id', $1, true) before any query. Use the same transaction throughout. The custom setting is trusted application state. Keep explicit tenant filters. The schema does not create runtime roles or grants.
- One trusted issuer, globally unique UUID subjects and one tenant per subject. The demo labels T001 and U001 are readable aliases. An audience can recur in different tenants. Membership roles match both tenant and app. Tenant administrators are a separate relation. An app's manager role cannot grant tenant or operator authority.
- Registration grants no application access by default. Bootstrap the first owner through a verified one-use invite generated by a separate operator. An authenticated admin must still grant membership and roles. Recheck effective permissions, account and session status for high-impact changes.
- The external control plane, operator registry, OIDC transactions, refresh rotation, client credentials for confidential clients, recovery email delivery and deployment are future work. Use a maintained provider implementation and review storage semantics before integrating. No production-readiness or security audit is claimed.

## Transition from the shared account plan

This is a new baseline, not an upgrade script. For a new project start in a separate folder and database. For an existing installation, retain a verified backup, map applications to organizations, resolve ambiguous ownership, issue fresh per-tenant subjects and enroll users again, map bookings to the right new subject, revoke prior sessions and verify counts and access in staging. Never auto-merge users by email or copy old password hashes to independent tenants. See the guide for the cutover checklist.
