# Verification scope

The policy demo, HTTP tests and SQL checks can run independently. The Go connectivity test requires a migrated disposable database with the runtime role. See the Windows setup in the README.

| Command or check | Evidence | Limitation |
|---|---|---|
| go vet ./... and go build ./... | Static checks and package compilation | No runtime integration |
| go test -race -cover ./... | Policy decisions, configuration, HTTP probes, shutdown and a stalled handshake | Race checks only cover executed paths |
| AUTHDOCK_TEST_POSTGRES=1 with go test -count=1 -v ./internal/database | Real pool ping, role verification and absence of user and credential grants | Skipped without opt-in. No tenant queries |
| go run ./cmd/demo | 12 expected decisions | Synthetic, trusted inputs |
| db/check.sql | Two tenant contexts on one connection, scoped reads and writes, no context, cross-app assignment, suspension and duplicate email | No live Go connection pool |
| OpenAPI 3.0.3 structural validation | File parses and follows the schema | No conformance claim for planned routes |
| CI workflow | Linux jobs for Go, SQL and runtime connectivity | No hosted run or deployment bundled |

## Before the first live demonstration

Test a real pool with reused connections across separate transactions, including error and cancellation paths. Use synthetic tenant A and B accounts and test an actual login and reset per tenant. Confirm that blocked requests leave no state changes or data leaks. Validate registered redirects, tenant-specific SSO behavior, expiry, logout and admin permission removal against the chosen provider. Document the exact environment and reproduce the same checks after restoring a backup.
