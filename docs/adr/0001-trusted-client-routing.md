# ADR 0001 — Trusted client-to-tenant routing

**Status** — Accepted

**Acceptance date** — 2027-01-01

**Implementation** — Pending. M6.1 records the architecture only. The published alpha has no client routing service or authentication flow.

**Milestone** — M6.1 · [Issue #20](https://github.com/Chamith2003/authdock/issues/20)

**Baseline** — [v0.1.0-alpha.1](https://github.com/Chamith2003/authdock/tree/v0.1.0-alpha.1), equivalent to the files at `dev` commit `ec2f373`

## Decision

Use **option C**. Reserve each client UUID permanently in a private registry. Keep its candidate tenant UUID only while the client record exists. Allow a dedicated login to execute one lookup function. Inside that function, bind the candidate locally and check the original client, application and tenant under forced row-level security (RLS). Only an eligible match yields a route. Revalidate at the point of use.

The decision establishes the routing and security requirements. The object names, Go signatures and tests below illustrate future implementation work. The option letters here are independent of AuthDock's **Approach B** identity model.

[Evidence](#current-sources-of-truth) · [Comparison](#alternatives-considered) · [Database](#postgresql-design) · [Go](#go-design) · [Races](#transactions-and-concurrency) · [Risks](#security-review) · [Tests](#testing-strategy) · [Plan](#incremental-plan)

## Context and problem statement

A future login must know which directory to search before it can look up a user. Registration must determine which directory owns the new account before checking email uniqueness. Searching every directory would reveal unrelated identities. A caller choosing a tenant header could steer the operation into the wrong organization.

Today `TenantTx.Run` needs a tenant before it can read tenant rows. That includes the very client row that identifies the tenant. A globally unique client key solves ambiguity, but the row remains invisible without tenant scope. An index changes how rows are found, never which rows the caller may see.

### Working example

These are hypothetical registrations. Short labels stand for different UUIDs. Chamith LMS is an independent organization in this example.

| Entry point | Registered client | Application and audience | Tenant |
|---|---|---|---|
| Chamith Hotel website | Hotel web | Reservations, `hotel-api` | Chamith Hotel |
| Chamith Hotel mobile application | Hotel mobile | Reservations, `hotel-api` | Chamith Hotel |
| Chamith Hotel POS | Hotel terminal | Point of sale, `pos-api` | Chamith Hotel |
| Chamith LMS | LMS web | Courses, `courses-api` | Chamith LMS |
| Unrelated retail organization | Retail terminal | Checkout, `pos-api` | Retail |

The website and mobile application can share an API while having separate redirect registrations and switches. Disabling mobile leaves the website eligible. Suspending the hotel stops all three hotel clients. Retail still works even though the POS audience repeats. A person using the same email at the hotel and LMS has two subjects. A successful hotel login could eventually support tenant-local SSO, but access to POS would still require its own membership and permissions.

| Term | Meaning in this design |
|---|---|
| Tenant | Organization with its own directory and lifecycle |
| Application | A tenant's protected API or resource with an audience and its own roles |
| Registered client | One registered caller of the future protocol, associated with one application in this schema |
| Client identifier | Public lookup key. Anyone can copy it. |
| User identity | One tenant-local account, identified by its subject within the trusted issuer |
| Authentication | Evidence establishing who a user is, or separate credentials proving a client's identity when applicable |
| Authorization | A decision about a particular actor, resource and action under current policy |
| Routing context | A request-local association between client, tenant and application at a point in time. It carries no subject or rights. |

### Current sources of truth

Line numbers refer to the baseline above. All schema evidence comes from the repository.

| Relationship | Authority and relevant constraint |
|---|---|
| Directory | [001, lines 4–10](../../db/migrations/001_approach_b.sql#L4-L10) defines `tenants.id`, unique slug and active or suspended status. [004, lines 5–9](../../db/migrations/004_tenant_name_validation.sql#L5-L9) validates names. |
| Account and administration | [001, lines 11–33](../../db/migrations/001_approach_b.sql#L11-L33) defines a globally unique user UUID, required tenant, unique `(tenant_id, lower(email))`, tenant-bound credentials and separate `tenant_admins`. |
| Application | [001, lines 34–40](../../db/migrations/001_approach_b.sql#L34-L40) keys applications by `(tenant_id, id)`. Audience uniqueness is local to one tenant. The application owns its enabled flag. |
| Client | [001, lines 41–49](../../db/migrations/001_approach_b.sql#L41-L49) defines a public-client demo registry with `client_id uuid PRIMARY KEY DEFAULT gen_random_uuid()`, one redirect URI and an enabled flag. The composite foreign key binds tenant and application. Several clients may share one app. There is no issuer column, client secret or provider state. |
| Membership and permissions | [001, lines 50–80](../../db/migrations/001_approach_b.sql#L50-L80) ties each user membership to a tenant and app. `member_roles` and `role_permissions` reference scoped keys. [The invoker view, lines 122–131](../../db/migrations/001_approach_b.sql#L122-L131) derives effective grants. |
| Sessions and audit | [001, lines 81–104](../../db/migrations/001_approach_b.sql#L81-L104) binds sessions to tenant and user, with expiry, revocation and secret digest. Sessions have no client association. Public audit records have tenant-local actors. Neither table provides discovery. |
| Platform audit | [002, lines 8–15](../../db/migrations/002_tenant_provisioning.sql#L8-L15) records operator actions separately. [003, lines 3–10](../../db/migrations/003_tenant_lifecycle.sql#L3-L10) preserves one creation event while allowing transitions. [005, lines 28–39](../../db/migrations/005_owner_invitations.sql#L28-L39) links invitation events. [006, lines 1–22](../../db/migrations/006_invitation_delivery_email.sql#L1-L22) preserves recipient spelling. No platform event authorizes routing or represents client registration. |

### Existing execution boundaries

- [Tenant scope, lines 18–63](../../internal/database/tenant.go#L18-L63) validates UUID syntax and binds `app.tenant_id` via transaction-local `set_config`. The caller supplies trust. [The shared helper, lines 18–45](../../internal/database/transaction.go#L18-L45) owns begin, cancellation checks, commit and independently bounded rollback. [001, lines 105–121](../../db/migrations/001_approach_b.sql#L105-L121) forces the same scope policy on all 14 public tables. Empty or missing scope admits no tenant rows.
- [Runtime installation](../../db/runtime.sql) grants connectivity. [Optional authorization grants](../../db/authorization_read.sql) omit clients and application names. The [application query](../../db/queries/applications.sql) already needs a tenant and returns display metadata. Its name access is a [fixture grant](../../db/test/tenant_transactions.sql). [The pool check, lines 43–58](../../internal/database/postgres.go#L43-L58) requires `authdock_runtime` without memberships or preset scope.
- [Access service, lines 9–86](../../internal/access/service.go#L9-L86) consumes a verified subject. Its [database adapter](../../internal/database/authorization.go#L22-L56) opens a tenant transaction. [ReadAuthorization](../../db/queries/authorization.sql) checks tenant, account, app and membership together. It has no client eligibility check. [Resource policy](../../internal/access/policy.go#L13-L38) separately checks target and permission.
- [Operator decisions, lines 88–106](../../internal/platform/service.go#L88-L106) and [lifecycle requests, lines 42–55](../../internal/platform/lifecycle.go#L42-L55) require independent platform authority. The [creation](../../db/provisioning.sql), [lifecycle](../../db/lifecycle.sql) and [invitation](../../db/invitations.sql) grants install different executors. None is a discovery credential.
- [Routes](../ROUTES.md) and [actual handlers](../../cmd/api/routes.go) expose only the probes. The [registration proposal](../../api/authdock.openapi.yaml#L295-L305) selects a path tenant and does not yet require this discovery step. [Client management](../../api/authdock.openapi.yaml#L1977-L1985) and [UUID client metadata](../../api/authdock.openapi.yaml#L2811-L2841) are planned. Before public onboarding, revise the contract to bind an eligible client or server-held flow and reject path disagreement. No implicit trust in the existing URL.

## Requirements and constraints

**Functional.** Resolve one untrusted client ID to exactly one eligible tenant and application or no result. Support multiple clients and applications. Observe committed lifecycle changes on fresh reads. Preserve independent accounts and tenant-local audiences.

**Security.** Allow only parameterized point lookups. Preserve forced RLS and existing roles. No unrestricted client listing, credential or identity reads, arbitrary tenant binding by the requester, direct routing writes or authentication evidence in a result. Reject missing, inconsistent or ambiguous evidence. Keep all diagnostics free of inputs and secrets.

**Constraints.** Keep migrations 001–006 intact, use PostgreSQL 15+, pgx and the pinned sqlc workflow. No policy exception, elevated routing login, cache, Redis, external directory, endpoint or provider integration. A request can be canceled at any stage. Never automatically retry a write after an uncertain commit.

## Alternatives considered

- **A — Private registry queried directly.** The login reads the key-to-tenant map and the service separately verifies scoped data. Even a parameterized repository leaves the credential able to list all mappings. Adding a filter based only on a caller-set variable does not authenticate that caller.
- **B — Function over existing tables only.** With today's `scope_tenant` policy, a restricted definer has no visible clients before tenant selection. PostgreSQL [supports policies for specific roles and commands](https://www.postgresql.org/docs/15/sql-createpolicy.html). A separate permissive SELECT policy for a tightly restricted lookup owner could admit just the requested client under a function-controlled client selector. Forced RLS could remain enabled. A restrictive policy alone cannot grant that visibility. This variant would require reviewing how the new policy combines with the existing permissive policy, inherited roles and caller-controlled settings. AuthDock keeps the current tenant policy unchanged and avoids a second access path on `public.clients`. B would also need a separate non-reuse mechanism after deletion.
- **C — Minimal private registry behind one function.** A trusted function reads one hint, applies scope and validates against live authoritative rows. The login can request one key per function invocation.

### Comparison matrix

| Criterion | A · Direct | B · Existing rows | C · Private function and map |
|---|---|---|---|
| Least privilege and isolation | Can enumerate mappings | Needs carefully scoped pre-tenant visibility | Execute only, explicit scoped joins |
| Forced RLS | Preserved for live checks | Possible with a policy change | Preserved with existing policies |
| Privilege complexity | Direct map access plus scoped reads | Special owner, selector and policy composition | Isolated schema, owners and executor |
| Duplication and consistency | Mapping may drift, more if flags copied | No duplicate data | Duplicate only tenant binding, transactional maintenance |
| Registration and removal | Coordinate writes and retirement | Single base row, reuse after delete possible | Atomic reservation, retired keys retained |
| Suspension and reactivation | Needs live second check | Live if reachable | Reads current tenant status |
| App and client disablement | Separate live checks required | Live if reachable | Both flags in one final join |
| Transactions and races | Risk of split reads | Good single join if reachable | One final snapshot, recheck protected use |
| Indexing and performance | Key seek plus separate validation | Existing PK supports lookup with revised visibility | Extra PK probe, one round trip, no tenant scan |
| Scaling | More calls and global read exposure | Indexed lookup, extra retirement state needed | One row per issued ID, bounded pool, monitor growth |
| Maintenance and operations | Simple SQL, logic spread across callers | Review policy interactions on every grant change | Extra installation and triggers, centralized eligibility |
| Migration safety | Backfill and restrict direct access | Changes a tenant table's visibility rules | Backfill and verify before exposing function |
| Testability | Must test each consumer and grants | Test role policies, scope and retirement separately | Test lookup, privileges and write invariant independently |
| OAuth and OIDC evolution | Can add issuer key | Existing single namespace | Can evolve lookup key without exposing registry |

**Rationale.** A second client catalogue is unnecessary. Given only a public UUID and unchanged tenant policies, C supplies the first trusted candidate and enforces permanent non-reuse with the same key. It limits pre-tenant visibility to a two-column registry behind a point lookup. B could be reconsidered if the policy constraint changes or a trusted issuer independently establishes tenant scope.

## Trust boundaries

```mermaid
flowchart LR
    U["Untrusted caller"] -->|Public client ID| S["Go routing service"]
    subgraph PG["Private database capability"]
        F["Lookup function"] --> M["Client to tenant hint"]
        F -->|Local tenant scope| R["RLS clients, applications, tenants"]
    end
    S -->|Execute only| F
    F -->|Eligible IDs only| S
    S --> C["Request-local route"]
    C --> V["Future service rechecks eligibility and identity"]
```

### Identifier policy

- Accept exactly one `client_id`. The future transport adapter must reject duplicate fields before decoding to a single string. Reject blanks, whitespace, braces, uppercase, non-ASCII, embedded NUL, nil UUIDs and any form other than 36 ASCII bytes of lowercase hex in `8-4-4-4-12` groups. Check length before parsing and compare the parsed canonical spelling byte for byte. Never trim or case-fold. This local wire policy is stricter than [PostgreSQL UUID input](https://www.postgresql.org/docs/16/datatype-uuid.html). No new version-bit constraint on existing nonzero UUIDs.
- Retain server-generated, globally unique, immutable UUIDs for one issuer. Replace a registration with a fresh ID. Never transfer or recycle an ID. A public key can appear in client configuration and protocol requests. Keep resolved tenant and app IDs inside this service flow even where management APIs may legitimately expose UUIDs. IDs and slugs are selectors, never secrets or proof.
- Ignore identity hints in untrusted headers. Reject conflicting required path, expected app or established flow bindings. Never switch directories silently, fall back to an email search or accept a caller-selected redirect. A copied **valid** retail key can select retail's public entry flow. It cannot establish that the caller is retail software or that a user belongs there.
- [RFC 6749, section 2.2](https://www.rfc-editor.org/rfc/rfc6749.html#section-2.2) scopes identifiers to an authorization server. For multiple issuers, first derive the issuer from trusted configuration and an established protocol transaction. Key by `(issuer_id, client_id)` if namespaces can overlap. Revisit the existing global PK, reference types and UUID-only validation before importing external IDs. Never derive the issuer from an unverified token or raw Host header.
- Future flows must bind client, issuer, exact registered redirect, request state and tenant across steps. Apply [RFC 9700, section 2.1](https://www.rfc-editor.org/rfc/rfc9700.html#section-2.1) including PKCE for public clients and redirect matching rules. [OIDC Core, section 3.1.3.7](https://openid.net/specs/openid-connect-core-1_0.html#IDTokenValidation) requires issuer and audience validation. An ID token's client audience and AuthDock's protected API audience have different meanings. No protocol compliance is claimed.

## PostgreSQL design

### Minimal mapping and lifecycle

Add a private migration-owned schema `routing`. Deny PUBLIC access. Its only cross-tenant relation, `routing.client_tenants`, is deliberately outside tenant RLS so a lookup can begin. Protect it with schema and table privileges. No application login can read or write it directly. No changes to `scope_tenant`, forced RLS or existing grants.

| Registry column | Constraints and purpose |
|---|---|
| `client_id uuid` | Nonzero primary key with no default. Copy the generated client key. The unique B-tree supports exact lookup and reserves the ID permanently. |
| `tenant_id uuid` | Nonzero and required for a current association. NULL exclusively marks a retired ID. A non-null value references `public.tenants(id)` with `ON DELETE RESTRICT`. |

Do not store application ID, audience, redirect, status, email, user, grants, digest or secret. Use existing client, application and tenant primary keys for the final join. No status index or broad search API. Add a tenant index only if measured maintenance or foreign key checks justify it. Verify plans at representative cardinality without forcing a particular plan for tiny fixtures.

### Identifier retention

| State | Registry invariant | Routing consequence |
|---|---|---|
| Registered | Exactly one non-null mapping matches the client and its tenant. This includes disabled clients and clients of disabled apps or suspended tenants. | Check all three live records. A mapping alone does not imply eligibility. |
| Temporarily ineligible | Keep the same association. Change only the authoritative flag or tenant status. | Allow a fresh route only when every gate passes again. |
| Retired | Physical deletion of the client and clearing the mapping's tenant reference commit together. Only the UUID remains as a permanent reservation, called a tombstone. | Never resolve or reassign this ID, even to the original application or tenant. |
| Inconsistent | An existing client lacks its exact binding, a tombstone has a client, or a non-null binding has no client. | Deny discovery, report drift privately and stop affected writes. Never infer retirement from absence or repair on read. |

The only normal transitions are **unused → registered → retired**. Disablement is reversible within the registered state. Prefer disablement for routine administration. M6 defines the database invariant for a deletion without introducing a deletion API. A replacement client always gets a fresh ID. A rolled-back registration never issued a committed ID.

**Why one nullable association?** A permanent non-null tenant FK would retain an unnecessary historical link and block future tenant deletion. Cascading deletion would free reserved keys. A separate reservation table would add a second set of keys to coordinate. Clearing the tenant in place preserves a single uniqueness constraint. The registry stores no past owner or application history. Any separately required audit history has its own retention rules.

A current binding blocks tenant deletion. A tombstone has no tenant FK target. Future tenant removal must first retire its clients and resolve other dependencies, including audit records. Never delete reservations, cascade them away or treat suspension as erasure. Tenant deletion and historical data disposal are deferred.

### Mapping consistency and trigger security

Use non-deferred row triggers for the client changes below. PostgreSQL runs them [in the source transaction](https://www.postgresql.org/docs/15/trigger-definition.html). The future client writer establishes tenant scope under forced RLS and verifies current administrative authority and redirect ownership. A failed statement or trigger must abort the business operation, including any required success audit. Never catch a conflict and continue as if registration succeeded.

| Event on `public.clients` | Required result |
|---|---|
| Insert | An `AFTER INSERT` trigger inserts exactly the generated client UUID and its non-null tenant UUID. Failure of the client insert creates no reservation. Failure of the mapping or audit leaves no committed client. |
| Duplicate or conflicting ID | Reject any existing key, including a matching pair or tombstone. No upsert, replacement or ignored conflict. Concurrent inserts for one ID serialize through the unique keys. At most one commits. A waiter can succeed only if the other attempt rolled back and no reservation exists. |
| Update | Compare final OLD and NEW values in an `AFTER UPDATE` trigger. Reject any change to client, tenant or application ID. For all other updates assert the original non-null pair still matches exactly once. Leave the mapping unchanged. Names, slugs and audience changes never rekey clients. |
| Delete | An `AFTER DELETE` trigger must match exactly one row by `OLD.client_id` and `OLD.tenant_id` and clear only `tenant_id`. A missing, wrong or already retired binding aborts deletion. Rollback restores both records. Delete and reinsert of the same key must fail even in one transaction. |

Restrict each trigger function to the expected relation, row level, timing and operation. Use fixed, schema-qualified statements, bound row values and no caller-supplied table names. Reject unexpected invocation. Guard the registry itself with an invoker-rights trigger that permits only the one-way update from a bound tenant to NULL with an unchanged client ID. Deny tombstone revival, reassignment and deletion. Reserve maintenance of the guard and triggers for the installer. No application role may truncate either table, disable triggers or change replication behavior.

The caller’s modification of a client remains subject to the existing tenant policies. The client trigger functions operate only on the private registry, which has no tenant policy. They never choose a different tenant scope for client changes. Neither the routing nor runtime login receives table writes, direct registry access, trigger privileges or membership in an owner role.

### Lookup and least privilege

Use `routing.resolve_client(uuid)` returning zero or one row with `tenant_id` and `app_id`. The Go service already knows the input key. Use static, schema-qualified SQL and bound parameters. Keep the function `VOLATILE` because it changes a local setting. It performs no persistent writes or row locking.

1. Reject null and zero UUIDs. Start with function-level `SET app.tenant_id = ''` to neutralize inherited scope. Read exactly one candidate from the private map by primary key. Stop before setting scope if absent or retired (NULL).
2. Set `pg_catalog.set_config('app.tenant_id', candidate, true)` inside the function, converting the UUID to text. Never accept an external tenant argument. Never rely on expression evaluation order within a single SELECT to set scope.
3. In **one final statement**, join the map again to `public.clients` on client **and** tenant, `public.applications` on tenant **and** app, and `public.tenants` on tenant. Require the original key, the same candidate, nonzero IDs, an active tenant and both enabled flags. No fallback, unscoped scan or `LIMIT 1` to hide ambiguity. The keys ensure at most one match. Treat unexpected multiplicity as failure.
4. Restore the previous setting on function exit via the matching function `SET` clause and local assignment. Never set session scope. Roll back on error. Do not leak a route after cancellation or transaction failure.

At READ COMMITTED the internal statements can use different [snapshots](https://www.postgresql.org/docs/16/xfunc-volatility.html). Only the final joined read establishes eligibility. Require a fresh READ COMMITTED transaction on the primary. Reusing an old repeatable-read transaction or a lagging replica would break the freshness assumption.

#### Tenant context restoration

| Scope | PostgreSQL behavior | Routing rule |
|---|---|---|
| Session | Ordinary `SET` or `set_config(..., false)` can survive commit and reach another pool borrower. | Prohibited in the resolver and its callees. A session assignment can override function restoration. |
| Transaction | `SET LOCAL` or `set_config(..., true)` alone lasts until transaction end unless rolled back sooner. | Appropriate for `TenantTx.Run`. Alone it can leave the resolved tenant visible to later statements in the same transaction. |
| Function | A function `SET` clause saves the caller's value on entry. Local changes to **that same setting** unwind on function exit. | Pair `SET app.tenant_id = ''` on the function with transaction-local assignment inside it. Each nested call gets its own scope. |

Follow [PostgreSQL function settings](https://www.postgresql.org/docs/15/sql-createfunction.html), [local assignment](https://www.postgresql.org/docs/15/functions-admin.html#FUNCTIONS-ADMIN-SET) and [savepoint behavior](https://www.postgresql.org/docs/15/sql-set.html). Manual save and restore is fragile across early returns and exceptions. Clearing to empty on exit would also erase a legitimate outer tenant.

- **Normal exit.** Success, unknown ID, missing mapping, tombstone, disabled client or application and suspended tenant all restore the previous effective value **before the next statement**. A nested lookup must restore its immediate caller, then the outer function restores its own caller. Never authorize using the inherited value.
- **Initially unscoped.** Missing and empty custom settings both mean no tenant under [the existing policy](../../db/migrations/001_approach_b.sql#L117-L119). Test the normalized value with `nullif(current_setting('app.tenant_id', true), '')`. Do not require the custom setting to disappear from the session's catalog of known settings.
- **Exception or cancellation.** Propagate failure and discard results. In a controlled test, roll back to a pre-call savepoint before inspecting the surviving outer transaction. In the service, roll back the whole failed transaction with bounded independent cleanup. A full rollback removes an outer transaction-local setting too. Never query a failed transaction to prove restoration.
- **Pool return.** Start each routing checkout with no effective tenant and reject an unexpected preset. Verify clean reuse after commit or rollback. Discard an aborted, contaminated or uncertain connection. A nested-scope test deliberately establishes its outer value inside a controlled transaction.

#### Roles and installation privileges

| Principal | Required privileges and exclusions |
|---|---|
| Installation administrator | Owns schema, mapping and base tables as appropriate. Installs and validates functions, triggers and grants. No application uses this identity. |
| `authdock_routing_owner` | Restricted NOLOGIN lookup owner. USAGE on needed schemas, SELECT only on map keys, `clients(client_id, tenant_id, app_id, enabled)`, `applications(tenant_id, id, enabled)` and `tenants(id, status)`. No table ownership or writes. |
| `authdock_routing_writer` | NOLOGIN owner of the insertion trigger function. Routing schema USAGE and INSERT on the two map columns only. No map reads, updates, deletes or base table grants. |
| `authdock_routing_maintainer` | Separate NOLOGIN owner of the client update and retirement trigger logic. Routing schema USAGE, SELECT on the two map columns to match the old pair and UPDATE on `tenant_id` only for retirement. No INSERT, DELETE, key updates or base table grants. The registry guard enforces the one-way transition. |
| `authdock_router` | NOLOGIN executor group with routing schema USAGE and EXECUTE on the exact lookup signature only. No trigger execution rights or direct table access. |
| Dedicated routing login | CONNECT and membership only in the executor group. Use a separate credential and small bounded pgxpool. Verify effective privileges on connect. No membership path to owners, runtime, platform or migration roles. |
| Runtime and M5 executors | No access to the map, lookup or trigger functions. Preserve their existing responsibilities. |

All new roles lack superuser, RLS bypass, replication, database and role creation privileges. Owners and executor group use NOINHERIT and have no memberships. The login inherits only the executor capability, without grant administration. For PostgreSQL 16+ also restrict membership SET where supported. On 15 ensure any settable role has no greater rights. Audit transitive memberships, PUBLIC and default grants, writable schemas, ownership and actual `SET ROLE` behavior. [Role membership](https://www.postgresql.org/docs/16/role-membership.html) matters even when login attributes look safe.

#### Function execution modes

**Schema installation.** Create all functions as `SECURITY INVOKER` with `search_path = pg_catalog, pg_temp` and qualified object names. Revoke `EXECUTE` from `PUBLIC` on each exact signature in its creation transaction. Check default grants and overloads. Only the trusted installer attaches the triggers. Keep application access closed during this intermediate phase.

**Privilege installation.** Follow the M5 pattern in [migration 002](../../db/migrations/002_tenant_provisioning.sql#L17-L38), [provisioning](../../db/provisioning.sql), [lifecycle](../../db/lifecycle.sql) and [invitations](../../db/invitations.sql). Grant the restricted NOLOGIN owners only the privileges listed above. For each function requiring definer rights, temporarily grant its new owner schema CREATE for the transfer, transfer ownership, revoke CREATE, then enable `SECURITY DEFINER`. Preserve the fixed search path and PUBLIC revocations throughout.

| Function or trigger responsibility | Final mode | Source of access |
|---|---|---|
| `routing.resolve_client(uuid)` | `SECURITY DEFINER` | `authdock_routing_owner` reads the private mapping and the scoped client, application and tenant columns. [Forced RLS](https://www.postgresql.org/docs/16/ddl-rowsecurity.html) still applies to those tenant tables. |
| Client insertion trigger | `SECURITY DEFINER` | `authdock_routing_writer` inserts the new binding. The registering caller gets no registry grant. |
| Client update validation and deletion trigger | `SECURITY DEFINER` | `authdock_routing_maintainer` reads the original pair to verify consistency. Only the deletion branch may clear `tenant_id`. Share the function across these events and reject other operations. |
| Registry transition guard | `SECURITY INVOKER` throughout | Checks the operation and OLD/NEW values using the role that triggered the change. It needs no additional table access or privileged helper. |

**Activation.** After [final reconciliation](#installation-order), grant `authdock_router` schema USAGE and EXECUTE only on the lookup. The dedicated login inherits that capability. Neither it nor `authdock_runtime` can manipulate the registry directly, attach triggers or execute their functions directly. The runtime login also lacks lookup access. Keep the original client write subject to its caller's privileges and RLS. Verify the final grants before commit. See [PostgreSQL function security](https://www.postgresql.org/docs/16/sql-createfunction.html) and [trigger execution](https://www.postgresql.org/docs/current/trigger-definition.html).

A dedicated login adds a credential and a pool budget. It avoids extending the identity enforced by `database.Open`. Do not disable that check or switch a runtime session into a more powerful role. Keep the routing credential out of current probe and demo processes. A compromised executor can still test known keys repeatedly, including via repeated SQL calls. Limit access to trusted processes, bound concurrency and query duration, and rate-limit future public flows. A single-key function does not eliminate probing.

### Successful resolution

```mermaid
sequenceDiagram
    participant S as Routing service
    participant D as Database adapter
    participant F as Lookup function
    participant T as Tenant tables
    S->>D: Validated public client UUID
    D->>F: Execute on routing connection
    F->>F: Find candidate and set local scope
    F->>T: Check binding and all three states
    T-->>F: Exactly one eligible match
    F-->>D: Tenant and app IDs, prior scope restored
    D-->>S: Valid row after transaction succeeds
    S->>S: Bind client and IDs to this request
```

## Go design

Use `internal/routing` for the validation policy, domain errors, result and service-owned lookup interface. `internal/database` implements it with pgx and [sqlc](../../sqlc.yaml). This follows the existing dependency direction. Putting discovery in `access` would confuse pre-authentication input with a verified subject. Putting it in `platform` would mix a public selector with operator authority. Keeping all policy in a database adapter would make validation and future flow binding harder to test.

Illustrative signatures only.

```go
type Request struct{ ClientID string } // untrusted
type ClientID struct{ canonical string }
type Candidate struct{ TenantID, ApplicationID string }

type Lookup interface {
    LookupClient(context.Context, ClientID) (Candidate, error)
}

type Route struct {
    client ClientID
    tenantID, applicationID string
}

type Resolver interface {
    Resolve(context.Context, Request) (Route, error)
}
```

Inject a non-nil `Lookup` and a bounded duration at construction. Expose read-only accessors and a validity check. Only the routing package builds a nonzero `Route` after validating every field. Reject zero values and never decode a route from HTTP, JSON or context values. Private fields prevent accidental construction. A malicious or miswired adapter can still lie, so trusted composition and independent checks remain essential.

```text
Resolve(ctx, request)
    derive a bounded child context and defer cancellation
    reject cancellation, malformed input or a missing dependency
    call the injected lookup once with the validated client key
    discard all data on error, cancellation, invalid IDs or bad cardinality
    return a request-local route with the original client and the two IDs
```

- The adapter receives only the routing pool. The composition root supplies the routing adapter to the service. The service depends only on its own interface and the standard library. Use a named, parameterized sqlc query in `db/queries/routing.sql` calling the qualified function. Prefer `:many` with an explicit 0/1 cardinality check so unexpected extra rows cannot pass silently. Keep pgx and generated types inside the adapter. Generate only via the pinned tool.
- Run the lookup via `runTransaction` on that pool and pass `dbgen.New(q)` the callback handle. Do not start `TenantTx` before discovery. The lookup owner has only read access to data. No need to change the shared helper. Apply the [context deadline](https://go.dev/doc/database/cancel-operations) through acquisition, query and commit. Preserve cancellation and deadline identity via `errors.Is`, sanitize driver errors and discard partial results.
- A future client-bound consumer accepts a `Route` explicitly, checks expected flow bindings and parses the resolved tenant via `database.ParseTenantID`. Use `TenantTx.Run` with an appropriately privileged tenant-side capability and its callback handle for every statement. Recheck the client and app binding. Never turn a route into `access.VerifiedIdentity`, a platform decision, a session, or an authorization grant.
- Authentication must independently establish the subject in the chosen directory. Registration must enforce enrollment policy and proof of address. Later compare the authenticated tenant, trusted target, API audience and fresh grants. No default membership. Never hold a database transaction across an interactive login.

## Failure handling

These are internal outcomes and proposed future presentation rules. No HTTP endpoint is added.

| Condition | Internal result | Safe external behavior |
|---|---|---|
| Missing, duplicate or malformed client ID | `ErrInvalidClient` before I/O | Generic invalid request, no echoed input |
| Unknown or retired ID, disabled client or app, suspended tenant | `ErrUnroutable` for zero rows | Same generic rejection, no tenant details or redirect |
| Missing or mismatched mapping, app or tenant | Same zero-row outcome. A restricted reconciliation check can flag drift. | Same rejection |
| Conflicting path or flow | Reject before using tenant data | Same rejection, no switch to another route |
| Multiple results, invalid return IDs or broken invariant | `ErrRoutingIntegrity`, discard result and alert privately | Generic failure, no partial route |
| Pool unavailable, role check failure or database error | `ErrRoutingUnavailable` | Generic temporary failure, no fallback |
| Deadline or query timeout | Preserve deadline when applicable, otherwise sanitized timeout | Temporary failure if still connected |
| Context canceled | Preserve `context.Canceled` and release resources | Stop work, avoid writing to a disconnected caller |

```mermaid
sequenceDiagram
    participant U as Future caller
    participant S as Routing service
    participant D as Database adapter
    U->>S: Untrusted identifier
    alt Malformed or duplicate
        S-->>U: Generic rejection
    else Valid syntax
        S->>D: Resolve once
        alt No eligible match
            D-->>S: No route
            S-->>U: Generic rejection
        else Failure or timeout
            D-->>S: Sanitized error
            S-->>U: Temporary failure if connected
        end
    end
```

Future handlers should make status, body and redirect behavior uniform for unknown and ineligible keys. Never forward an error to an unverified redirect. Avoid diagnostic queries that reveal why an individual row was absent. Different execution paths may take different time. Bound request rates and monitor aggregate outcomes. Use `slog` with an opaque request ID, operation, duration and low-cardinality outcome only. Exclude client and tenant identifiers, URLs, headers, email, tokens, secrets, SQL parameters, DSNs and raw errors from logs, traces and metric labels. Review database-side logging separately. See [OWASP logging guidance](https://cheatsheetseries.owasp.org/cheatsheets/Logging_Cheat_Sheet.html#data-to-exclude).

## Transactions and concurrency

**A route is a snapshot.** Discovery establishes eligibility at the final read. A committed suspension or disablement must prevent a later protected effect while it remains in force. A successful lookup never reserves the tenant or supplies authorization.

```mermaid
sequenceDiagram
    participant R as Request
    participant O as Operator
    participant DB as PostgreSQL
    R->>DB: Resolve hotel mobile
    DB-->>R: Eligible route
    O->>DB: Lock tenant, suspend and audit
    DB-->>O: Commit
    R->>DB: Begin tenant operation and recheck
    DB-->>R: Suspended
    R->>DB: Roll back without protected effect
```

1. **Discovery.** Use a short READ COMMITTED lookup without explicit row locks. The final read can precede a concurrent disablement, suspension or deletion. An uncommitted client and its mapping are invisible. Concurrent duplicate registrations contend on unique keys. A fresh request can observe a later commit. Never retain results between requests.
2. **Ordinary reads.** Revalidate the exact client, tenant, app, enabled flags and tenant status in the same statement snapshot as the protected read, alongside the authenticated identity and resource checks required for that action. Do not perform a second preflight on a different connection and treat it as atomic. [READ COMMITTED](https://www.postgresql.org/docs/16/transaction-iso.html) gives successive statements separate snapshots.
3. **Sensitive effects.** A check followed by a write in one READ COMMITTED transaction still leaves a race. Require a definite order between the protected effect and every competing eligibility change. A blocker that commits first must be observed. Once validated for a write, the relevant state must remain protected through commit. Use a future narrow tenant-side operation that locks by exact keys in order **tenant → application → client → operation-specific subject, membership and resource rows**. Within a class sort by stable keys. Recheck bindings and eligibility after waits, check live authority, write and audit before releasing locks. Require compatible ordering from lifecycle and administrative writers. Guard absent rows or grant sets with a parent lock that their writers also take.
4. **Lock strength.** Use `FOR SHARE` on eligibility rows when they are read dependencies, stronger locks up front for rows to change. `FOR KEY SHARE` permits non-key status updates. [FOR SHARE conflicts](https://www.postgresql.org/docs/16/explicit-locking.html#LOCKING-ROWS) with the existing [lifecycle lock](../../db/migrations/003_tenant_lifecycle.sql#L44-L49) and [invitation lock](../../db/migrations/005_owner_invitations.sql#L72-L76). If the protected operation holds the lock first, suspension waits and takes effect afterwards. If suspension wins, revalidation denies. Apply the same rule to client and application disablement.
5. **Privilege boundary.** [Locking reads require UPDATE privilege](https://www.postgresql.org/docs/16/sql-select.html). Never grant it to the router. Current runtime grants also lack client reads. Design and test a narrow operation-specific capability before enabling protected consumers. Consider the [lock-only policy precedent](../../db/invitations.sql#L3-L7). M4's separate transaction cannot authorize a later write atomically.
6. **Cleanup.** Respect cancellation and bound pool, statement and lock waits. Keep critical sections short. On error, deadlock or cancellation, discard results and roll back with independent cleanup. Verify a clean connection or discard it. If commit acknowledgement is lost, reconcile the target and audit evidence before any further write. Never automatically replay the write.

**Equivalent safeguards.** For two protected writes, shared eligibility locks alone do not protect their shared business resource. Serialize conflicting changes on that resource or use a version-checked conditional write and require exactly one affected row. A conditional write is sufficient for eligibility only if it also coordinates with **every** relevant status writer, for example through a common guard row locked through commit. A plain snapshot predicate on another table leaves the race open. Higher isolation may abort conflicting work. Treat serialization failures as failures and never publish an uncommitted result.

### Suspension and reactivation

After suspension commits, fresh lookups reject all clients for that tenant. Reactivation permits a fresh lookup only if the application and client are still independently enabled. It restores no permissions, memberships or disabled records. Recheck grants separately at use. An unrelated tenant is unaffected.

**Future authentication requirement.** A pending authentication flow started before suspension must restart even after reactivation. The sequence `active → suspended → active` looks identical to continuous activity if the consumer only compares the initial and final status. A fresh route cannot validate the old flow.

Prefer a monotonic tenant suspension generation. A future authentication service would capture it atomically with the active-state check at flow creation. Every committed transition into suspension would advance it in the same transaction as the status change. Rollback or a no-op would leave it unchanged. Reactivation must never reset it. At continuation and again under the final issuance locks, compare the trusted flow's captured generation with the tenant's current value and reject missing, different or untrusted values. A newly started flow can use the current generation. Explicitly invalidating all pending flows at suspension is another option, but requires tracking and updating every outstanding flow consistently.

This is a requirement for future authentication design. M6 adds no flow tracking, generation column or session invalidation. Existing [M5.3 invitation usability](../../db/migrations/005_owner_invitations.sql#L84-L100) remains governed by pending state, expiry, active tenant and absence of an administrator. The restart rule does not retire invitations.

## Security review

Severity describes the potential impact if a future flow ignores the control. **G** marks a confirmed gap relative to the future routing service. No public discovery endpoint exists in the alpha. **R** marks a prospective design or integration risk. These are design review findings, not demonstrated exploits.

| ID | Severity | Cause | Potential impact | Mitigation | Required regression |
|---|---|---|---|---|---|
| G1 | High | Forced RLS needs a tenant before client reads | Guessing a directory or bypassing isolation | Private hint and scoped join | Unscoped reads deny, known key resolves via function only |
| G2 | High | Planned registration has a path tenant without a client binding | Account created in an unintended tenant | Require verified route and compare expected target | Hotel key plus retail path fails before any account lookup |
| G3 | High | M4 reads grants independently and omits clients | Disabled client used for a later protected write | Same-transaction eligibility and authorization | Disable after resolution, assert no protected effect |
| G4 | Medium | Client PK enforces current uniqueness only | Deleted IDs could be rebound to a different target | Permanent UUID tombstones and immutable bindings | Reject reuse by the same app, a sibling app and another tenant |
| R1 | High | Cross-tenant join on audience or app ID alone | Wrong directory or application | Composite joins and exact key binding | Duplicate app IDs and audiences across tenants |
| R2 | High | Untrusted tenant, slug, issuer or session setting | Caller selects scope | Ignore hints, check required bindings, reset local scope | Spoofed header, stale GUC and contradictory flow |
| R3 | High | Excessive grants, PUBLIC execute or unsafe object resolution | Enumeration or privilege escalation | Isolated roles, pinned search path and atomic installation | Effective ACL, role-switch, temporary object and interrupted install tests |
| R4 | Medium | Different rejection details or repeatable key probing | Client or tenant state disclosure | Minimal results, generic errors and future rate limits | Compare unknown, suspended and disabled responses and logs |
| R5 | High | Missing, corrupted or stale hint | Wrong data or denial of service | Atomic trigger, live join and restricted reconciliation | Deliberately mismatch or remove test mapping, verify denial |
| R6 | High | Lifecycle changes between discovery and use | Ineligible writes or stale authentication flows | Serialize sensitive effects and invalidate interrupted flows | Exercise both lock orders and independent disables. Future authentication must reject a pre-suspension flow after reactivation. |
| R7 | High | Scope survives a function call or a failed checkout | Cross-request contamination | Matching function setting, local assignment and bounded cleanup | Inspect nested scope before commit and alternate tenants on one backend after failures |
| R8 | Medium | Driver details, URLs or identifiers logged | Sensitive metadata enters persistent logs | Allowlisted fields, restricted server logs | Inject synthetic markers and assert absence in responses and logs |
| R9 | High | Public ID mistaken for authentication or permission | Unauthorized access, redirect or issuer confusion | Independent identity, protocol binding and live grants | A valid key alone creates no identity, grant, redirect or session |
| R10 | Medium | Noncanonical spellings, duplicates or multiple issuers | Inconsistent resolution across layers | Strict parser, one namespace, reject ambiguity | Test aliases, duplicate fields, multiple rows and issuer mismatch |

Review the future consumer against [OWASP authorization guidance](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html#validate-the-permissions-on-every-request). G2, G3 and the protocol portions of R4, R6 and R9 require consumer tests before those features ship. Routing-only tests cannot establish those guarantees.

## Migration strategy

No migration is included here. Use the next free forward number after 006. Keep cluster roles, database grants and disposable login setup separate.

### Installation order

1. **Preflight.** For a fresh installation, apply 001–006 unchanged before enabling client creation. For an upgrade, verify the 006 schema, keys, roles and ACLs, and preserve a recoverable backup. A preliminary inventory helps plan the work but cannot prove completeness. A registration or deletion can commit between that scan and cutover. Both paths require the locked checks below.
2. **Verify inventory authority.** Use an already authorized offline administrator able to inspect the complete inventory. Forced RLS can hide all rows even from an owner. Transaction-local `row_security = off` is a [fail-fast guard](https://www.postgresql.org/docs/15/ddl-rowsecurity.html) that raises when filtering would apply. It grants no visibility. Stop if coverage is uncertain. Never disable policies or elevate the router.
3. **Take the authoritative inventory.** Pause and drain all client writers, including administrative jobs, and keep consumers offline across both installation transactions. In the schema transaction, acquire a bounded [writer-excluding table lock](https://www.postgresql.org/docs/15/sql-lock.html) on `public.clients` before reading the authoritative inventory. Use a fresh READ COMMITTED statement after acquiring the lock so earlier commits are visible. Verify the expected empty set on a fresh installation. Record the business and audit baseline and reconcile historical retirements through this cutover. Abort on lock timeout, invalid IDs, broken references or conflicts.
4. **Create and backfill.** Hold the lock through commit. Create the private schema, restricted ACLs, registry, primary key, checks and tenant FK. Apply the [initial invoker and revocation rules](#function-execution-modes). Copy every existing `(client_id, tenant_id)` exactly once, including disabled clients and clients of disabled apps or suspended tenants. Import verified historical retirements as UUID-only tombstones. Never suppress conflicts. Attach the guard and client triggers and run [both directions of reconciliation](#proof-of-complete-coverage) before committing the schema transaction.
5. **Reconcile and activate.** Transaction locks end at commit. Maintain the writer pause between phases, when triggers still have invoker rights and ordinary writers lack registry access. Install or verify the restricted roles. In the privilege transaction reacquire writer-excluding locks on `public.clients` then `routing.client_tenants`. Apply the [ownership and final execution modes](#function-execution-modes). Repeat the full reconciliation from a fresh snapshot under both locks, including the visibility check and retirement inventory. Verify trigger timing and enabled state, owners, function settings, forced RLS and role separation. Only then grant lookup access, verify effective privileges and commit while still holding the locks. Resume writers and consumers only after restricted-role checks pass. A racing registration must be included in the locked inventory, pass through the installed triggers or fail closed.
6. **Recover by phase.** Roll back a failed schema transaction in full. If roles or grants fail later, leave the committed registry guarded and inaccessible to application logins. Inspect actual objects and grants, reconcile under lock and resume only the failed phase. After activation failure, disconnect consumers, revoke lookup execution and drain the pool. Preserve all reservations and triggers. Use a reviewed forward repair and verify again before reopening. Never drop retired keys to undo an installation.

### Proof of complete coverage

- Compare **all** source clients with **non-null** mappings. Require equal counts, exactly one matching tenant per client UUID, no duplicates and zero differences between the two sets of pairs in both directions. Equal counts alone could conceal swapped tenants.
- Separately require zero overlap between tombstones and current clients. Compare the retired-key set to the approved historical inventory and any prior reservations during recovery. Confirm original clients, app bindings, redirects, statuses, users, permissions and audit records remain intact. Backfill produces no business events.
- The schema through migration 006 cannot reconstruct previously deleted client IDs. Establish whether any were issued and deleted before cutover. If history is incomplete, stop activation for that installation until reconciled. A restore from an older backup also requires recovery of later reservations before issuing any further IDs.

## Testing strategy

All tests in this section are **future work**. No database execution is part of M6.1.

| Layer | Cases and evidence |
|---|---|
| Go unit tests with a fake lookup | Validate canonical UUIDs, duplicate inputs, size bounds, cancellation before and during lookup, deadlines, unavailable dependency, invalid results, no partial route, error identity and sanitized logs. Invalid input makes zero repository calls. Verify route cannot supply subject or grants. |
| Real PostgreSQL installation | Exercise fresh and populated 006 paths through [both verification gates](#proof-of-complete-coverage). Include all ineligible parent states, equal-count swapped pairs, missing rows, filtered inventory and registration attempts before locking, between phases and during final reconciliation. Verify that drift blocks activation. Inject failures before schema commit and during grants. Verify recovery, original data and audit preservation. |
| Real PostgreSQL role tests | Use actual restricted logins. Verify only the router can execute discovery among application logins. Deny registry reads, inserts, updates, deletes, truncation and trigger manipulation to both router and runtime. Check invoker mode before activation and each final mode, owner, search path and grant afterwards. Test role escalation, PUBLIC revocation, temp shadowing and forced RLS on all 14 tables. |
| Real PostgreSQL trigger tests | Assert a successful client insert creates one exact binding. Force client and map insertion failures and verify no partial change survives. Simulate a later audit failure and verify rollback. Retest with the actual audit writer when introduced. Reject duplicate keys, contradictory bindings, changes to each ID, and updates or deletes against missing or incorrect mappings. Test rollback of deletion, committed retirement, forbidden revival and all reuse cases in G4. Verify disabled records retain their bindings. |
| Real PostgreSQL routing | Seed all five example clients, including repeated audiences and app UUIDs across tenants. Exercise every rejection state, independent flag combinations, suspension and reactivation. Verify previously revoked grants remain absent, unrelated routes remain eligible and a lookup produces no platform success event. |
| Function scope tests | Within one open transaction, inspect effective scope **immediately after each call** for success, unknown client, missing mapping, tombstone, disabled client, disabled app and suspended tenant. Use a fresh session for initially absent scope. Repeat with empty scope and with tenant A already set while looking up B. Nest calls and verify inner B → outer A → original scope. Force an exception after binding and inspect after savepoint recovery. |
| Pool and cancellation tests | With `MaxConns=1` record backend PID, alternate tenants after commit, denial and rollback. Cancel a blocked lookup after scope binding and test acquisition and statement deadlines separately. Verify no partial route, clean next checkout and unscoped RLS denial using a suitable test principal. A discarded connection may have a different PID. |
| Concurrency tests | Use separate connections, barriers and [blocker evidence](../../internal/database/lifecycle_scenarios_test.go#L141-L162). Race duplicate registration including rollback, delete/reinsert, disablement and suspension. Assert legal snapshots and fresh rejection after commit. Exercise both lock orders with a synthetic guarded effect and two conflicting protected writes. Verify commit order or rollback with no unauthorized change or success event. |
| Future consumer tests | Retest actual protected effects. Reject route swapping, mismatched tenant or app and invalid redirects. Verify live authority. Start an authentication flow, suspend and reactivate, reject its continuation and allow a fresh eligible start. Test independent disables, rollback, no-op transitions and unchanged M5.3 invitation behavior. |

### Disposable infrastructure and CI

Reuse the [registered disposable database workflow](../TESTING.md#2-repeatable-verification), [destination guard](../../db/test/require_destination.sql) and [runner](../../db/test/run_lifecycle.ps1#L73-L112). Preserve the persistent instance UUID and fresh per-execution run UUID distinction. Provision a distinct synthetic router login with test-only marker access. Verify destination before fixture writes. Extend password uniqueness and cleanup tests for the additional credential. Keep admin credentials outside Go. Avoid simultaneous fixture runs and use run-specific identifiers.

Extend the [CI database job](../../.github/workflows/ci.yml#L114-L150) alongside each implementation. Keep SQL checks in the disposable PostgreSQL job, offline unit and pinned sqlc checks in the Go job. Require explicit PASS for each new suite and reject skipped or missing live tests in both CI and PowerShell. Preserve all nine existing suites, seven invitation scenarios, revocation phases and 51 baseline platform events. Account separately for any added lifecycle fixtures. Include the race detector, a one-connection pool and installation failure cases. Do not log credentials or reuse development data.

## Consequences and deferred decisions

**Benefits.** A bounded lookup works before a directory is known. Live eligibility has one source of truth. Existing tenant policies and the runtime identity remain intact.

**Costs.** Budget for indexed storage per issued UUID, permanent tombstones, trigger maintenance, inventory reconciliation and restore testing. The dedicated login needs provisioning, credential rotation, revocation and privilege checks. Size the separate pool across all replicas within PostgreSQL connection limits, including runtime and administrative headroom. Monitor saturation, acquisition deadlines, query latency and aggregate rejection rates. An executor can still probe individual keys.

**Future authentication.** Interrupted authentication flows must restart after suspension, including after reactivation. The [suspension generation](#suspension-and-reactivation) is a possible implementation for the authentication milestone.

**Future extensibility.** Defer multiple issuers, provider storage, authorization codes, redirect and native app policy, client authentication, registration contract changes, client-management audits and tenant erasure. Future protocol decisions must specify how to bind sessions and revoke in-flight flows. Revisit the map if a trusted provider later owns the entire registration namespace.

## Incremental plan

Replace each `<issue>` placeholder with the issue number assigned by GitHub. Open one short-lived branch at a time from `dev`. Each stage includes tests for its own changes.

### M6.2 — PostgreSQL routing infrastructure

- **Issue** — Design and install restricted PostgreSQL client discovery. **Branch** — `feature/<issue>-postgres-client-routing`.
- **Objective and dependencies** — Verify the migration 006 baseline and inventory authority. Establish the isolated lookup, trigger and permanent UUID reservation invariants.
- **Expected files** — `db/migrations/007_client_routing.sql` if available, `db/routing_roles.sql`, `db/routing.sql`, `db/test/routing.sql`, `db/test/routing_privileges.sql`, migration fixtures, runner and CI SQL checks, `docs/TESTING.md`.
- **Acceptance and tests** — Fresh and upgrade installation, backfill completeness, rollback at each boundary, exact grants, no direct enumeration, immutable binding, retirement, current eligibility and restored scope pass with real PostgreSQL. Run pinned sqlc compile and diff. No production login secret, application route or RLS change.

### M6.3 — Go routing service and repository

- **Issue** — Resolve registered client routes through a typed Go service. **Branch** — `feature/<issue>-go-client-routing`.
- **Objective and dependencies** — Use the verified M6.2 function, existing pgx transaction helper and pinned generator. Inject the dedicated pool into a database adapter. Keep the HTTP surface unchanged.
- **Expected files** — `internal/routing/service.go` and `service_test.go`, `internal/database/routing.go`, `routing_integration_test.go`, `db/queries/routing.sql`, generated `internal/database/internal/dbgen` output and test-only pool configuration. Extend the runner, credential tests, CI and guides together.
- **Acceptance and tests** — Parser and service unit tests, generated query checks, fresh authorization-independent results, restricted-login integration, one-connection reuse, timeout, cancellation, no secret logging and mandatory CI PASS. No unverified route construction or new runtime grants.

### M6.4 — Integration and security verification

- **Issue** — Verify client routing isolation and lifecycle races end to end. **Branch** — `feature/<issue>-routing-security-verification`.
- **Objective and dependencies** — Exercise the combined M6.2 and M6.3 boundaries on disposable installations with the existing M5 lifecycle capability.
- **Expected files** — `internal/database/routing_scenarios_test.go`, `db/test/routing_fixture.sql`, `db/test/verify_routing.sql`, `db/test/run_lifecycle.ps1`, credential checks, `.github/workflows/ci.yml`, `docs/TESTING.md` and `docs/ARCHITECTURE.md`.
- **Acceptance and tests** — Repeat the full example matrix, migration recovery, privilege regressions, cancellation, conflict ordering, role separation, diagnostic redaction and audit checks under race detection. Prove a missing or skipped new test fails CI. Record evidence and residual risks. Keep authentication and public endpoints deferred.

## References

- [Current architecture](../ARCHITECTURE.md) · [Route inventory](../ROUTES.md) · [Verification guide](../TESTING.md) · [Security guidance](../../SECURITY.md)
- [RFC 6749, client identifiers](https://www.rfc-editor.org/rfc/rfc6749.html#section-2.2) · [RFC 9700, security best current practice](https://www.rfc-editor.org/rfc/rfc9700.html) · [OpenID Connect Core](https://openid.net/specs/openid-connect-core-1_0.html)
- [PostgreSQL row security](https://www.postgresql.org/docs/16/ddl-rowsecurity.html) · [Function security](https://www.postgresql.org/docs/16/sql-createfunction.html) · [Isolation](https://www.postgresql.org/docs/16/transaction-iso.html) · [Locking](https://www.postgresql.org/docs/16/explicit-locking.html)
- [Go cancellation](https://go.dev/doc/database/cancel-operations) · [OWASP authorization](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html) · [OWASP logging](https://cheatsheetseries.owasp.org/cheatsheets/Logging_Cheat_Sheet.html)
