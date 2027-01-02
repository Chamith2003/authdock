# AuthDock

[![AuthDock Go checks on dev](https://github.com/Chamith2003/authdock/actions/workflows/ci.yml/badge.svg?branch=dev)](https://github.com/Chamith2003/authdock/actions/workflows/ci.yml?query=branch%3Adev)

**Multi-Tenant IAM Backend Foundation** · Development alpha · [`v0.1.0-alpha.1`](https://github.com/Chamith2003/authdock/releases/tag/v0.1.0-alpha.1)

AuthDock is an educational Go and PostgreSQL project exploring how to isolate customer directories and make application-specific authorization decisions. The M1–M5 foundation runs locally with synthetic data. Only two health probes are exposed over HTTP.

## Why independent identities?

A hotel manager might also be a university student using the same email address. Who can cancel a hotel booking? Looking up the address alone cannot answer that question.

AuthDock uses **Approach B, independent identity per tenant**. Each account belongs to one directory. The same email can identify a different account in another directory. Within the hotel, the manager can have a reservations role and read-only reporting access. A university membership grants no hotel permissions. The demo walks through these decisions.

## Quick start

From the repository root in a fresh Windows PowerShell session, use Go 1.25 or newer. Leave database test flags unset. The generated queries are checked in, so this path needs neither PostgreSQL nor sqlc.

```powershell
go mod download
go test -count=1 ./...
go run ./cmd/demo
```

Expect `12/12 checks passed`. A `PASS` with `false` means the policy correctly denied access. The ordinary test run skips ten opt-in database suites.

## What runs today

| Area | Implemented |
|---|---|
| Local API | Environment validation, structured logs, bounded database pings, graceful shutdown and recovery after database outages |
| Tenant data | Pooled connections, transaction-local tenant context, forced row-level security (RLS) and sqlc queries |
| Application authorization | Tenant-scoped application lookup and fresh permission resolution using account, application and membership state |
| Internal platform services | Create, look up, rename, suspend and reactivate tenants. Issue, inspect, revoke and reissue initial owner invitations. Commit audited changes atomically. |
| Internal client routing | Reserve client UUIDs, maintain bindings and resolve an eligible tenant and application through an execute-only lookup. The Go service validates the public ID before lookup. There is no HTTP handler. |

The platform services run through injected dependencies in tests. They have no operator login or public management routes. The demo uses in-memory fixtures.

```mermaid
flowchart LR
    API["Local HTTP server"] --> Live["GET /healthz"]
    API --> Ready["GET /readyz"]
    Ready -->|Ping| Pool["Runtime pool"]
    Pool --> PG[("PostgreSQL")]
    Tests["Integration tests"] --> Access["Application authorization"]
    Access --> Tx["Tenant transaction"]
    Tx --> Pool
    Tests --> Platform["Internal platform services"]
    Platform --> Roles["Separate restricted pools"]
    Roles -->|Audited functions| PG
```

**Stack** · Go `net/http` and `slog`, pgx/v5 and pgxpool, PostgreSQL 15+, [pinned sqlc](.sqlc-version), PowerShell and [GitHub Actions](.github/workflows/ci.yml).

## Run the local API

1. Follow [Windows setup](docs/SETUP.md#1-create-an-isolated-local-postgresql-instance-once) to create a dedicated loopback cluster. The minimal `authdock_dev` setup applies migration 001, checks isolation and creates the restricted `authdock_runtime` login.
2. [Set the process environment](docs/SETUP.md#2-configure-the-api-and-run-the-live-test), including `DB_PORT` and a hidden prompt for `DB_PASSWORD`. The API does not load [.env.example](.env.example). Run `go run ./cmd/api` in that shell.
3. In a second window use `curl.exe -i http://127.0.0.1:8080/healthz` and `curl.exe -i http://127.0.0.1:8080/readyz`.

| HTTP endpoint | What it checks | Expected status |
|---|---|---|
| `GET /healthz` | HTTP process can respond | 200 even during a database outage |
| `GET /readyz` | Runtime pool can ping PostgreSQL within the deadline | 200 on success, 503 on failure or timeout |

Readiness recovers on the next successful ping. It does not verify the schema or grants for business operations.

## Security and verification

Trusted application code must establish the tenant and subject. A UUID, email or request header alone proves no authority. Tenant reads combine explicit filters with PostgreSQL policies. Platform writes use separate credentials and narrowly privileged functions. Invitation delivery receives the secret only after commit. The database stores its digest. See [security guidance](SECURITY.md).

For integration work, use a separate disposable `authdock_tx_test` database with migrations 001–008 and synthetic fixtures. Use the verified test port and persistent instance UUID. An already activated 007 installation needs [008 only](docs/SETUP.md#upgrade-an-existing-007-installation). Follow the [testing guide](docs/TESTING.md) for setup, race detection, privilege checks and independent audit verification. The [isolated routing test](docs/TESTING.md#postgresql-client-routing-m62) creates and removes its own cluster. CI runs Go checks and a PostgreSQL 16 job on pushes and pull requests.

## Repository map

| Path | Contents |
|---|---|
| [cmd/api](cmd/api) · [cmd/demo](cmd/demo) | Local probes and standalone authorization demo |
| [internal/config](internal/config) · [internal/database](internal/database) | Configuration, pool, transactions, repositories and generated queries |
| [internal/access](internal/access) · [internal/platform](internal/platform) | Application policies and operator services |
| [db](db) | Migrations, role grants, query sources and disposable test scripts |
| [api](api) · [docs](docs) | Management contract and engineering guides |

## Scope and roadmap

The [first alpha](CHANGELOG.md) covers M1–M5. The [OpenAPI contract](api/authdock.openapi.yaml) has its own version `0.3.0`. Of 34 operations, only the two probes run. All 32 operations under the planned `/v1` API are design work. See the [route index](docs/ROUTES.md).

**M6.3 · Go client routing** — [ADR 0001](docs/adr/0001-trusted-client-routing.md) records the accepted design. [Migrations 007–008 and activation](docs/SETUP.md#8-install-postgresql-client-routing) implement its database portion after the published alpha. The lookup returns a point-in-time route. It proves no identity or permission. The [Go service](internal/routing/service.go) uses a [separate verified pool](docs/SETUP.md#internal-routing-configuration). Run the [isolated Go routing tests](docs/TESTING.md#go-client-routing-m63) to exercise this boundary.

Future work includes application and client management, owner acceptance and registration, role administration, authentication, OAuth 2.0, OpenID Connect and tenant-local SSO. Real invitation delivery, container deployment and AWS infrastructure are outside this alpha. Use synthetic data only.

## Engineering guides

- [Architecture and trust boundaries](docs/ARCHITECTURE.md) · [Windows setup](docs/SETUP.md) · [Testing](docs/TESTING.md) · [HTTP routes](docs/ROUTES.md)
- [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md) · [Changelog](CHANGELOG.md)

The [original Approach B engineering guide](docs/AuthDock_Approach_B.pdf) is a historical architecture proposal. Its startup commands and operation counts predate this implementation. Use this README and the current engineering guides above for setup, behavior and scope.
