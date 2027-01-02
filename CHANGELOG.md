# Changelog

## Unreleased

### Internal client discovery

- Added an internal Go service for strict client UUID validation and point-in-time discovery through the PostgreSQL resolver created in migration 007 and hardened in 008. The new pool is opt-in. HTTP routes and probe credentials stay unchanged.

### Proposed v0.1.0-alpha.1 — Multi-Tenant IAM Backend Foundation

This entry tracks the first development alpha while it is under review.

#### Added

- A local Go API with environment validation, a pgxpool runtime connection, structured logs, graceful shutdown and separate liveness and readiness probes.
- Independent tenant directories with forced PostgreSQL row-level security, tenant-scoped transactions and restricted runtime privileges.
- Pinned sqlc generation, application lookups and database-backed permission decisions scoped by tenant and application.
- Internal tenant creation, lookup, rename, suspension and reactivation. Separate database capabilities protect platform functions and couple each committed change to an audit event.
- Initial owner invitation issuance, metadata lookup, revocation and reissue with expiry, digest storage and a post-commit delivery interface.
- A synthetic authorization demo, offline and race tests, disposable PostgreSQL checks for isolation, concurrency, privileges and audit history, and GitHub Actions on pushes and pull requests.

#### Changed

- Aligned the Go module and internal imports with `github.com/Chamith2003/authdock`.
- Separated the [current architecture](docs/ARCHITECTURE.md), [local setup](docs/SETUP.md) and [verification instructions](docs/TESTING.md) from the historical proposal.

#### Known limitations

Only [two probes](docs/ROUTES.md) run over HTTP. Operator decisions and delivery use test implementations. There is no registration, invitation acceptance, authentication, OAuth, OIDC, SSO, public management API or deployment. A lost commit acknowledgement requires reconciliation before retrying a write. Use synthetic data only.
