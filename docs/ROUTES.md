# HTTP contract

The [HTTP server](../cmd/api/routes.go) implements only `GET /healthz` and `GET /readyz`. These are the two operations marked `x-implemented: true` in the [OpenAPI document](../api/authdock.openapi.yaml). The other 32 of 34 operations are planned. Access and response codes for those routes describe intended behavior.

| Identifier | Scope |
|---|---|
| `v0.1.0-alpha.1` | Repository release for the M1–M5 backend foundation |
| `0.3.0` | Design revision in `info.version` of the management contract, written using OpenAPI 3.0.3 |
| `/v1` | Planned URL prefix for the first major management API. Both existing probes are unversioned. |

Internal provisioning, lifecycle and invitation services do not expose HTTP routes. In particular, tenant creation and invitation issuance are separate transactions today. The planned `POST /v1/tenants` combines them. Future handlers must verify the identity, tenant, session, API audience and current privileges. Tenant paths are selectors. OpenID Connect protocol endpoints remain outside this contract.

The accepted [ADR 0001](adr/0001-trusted-client-routing.md) requires future public registration to verify the client binding. A tenant in a URL cannot establish that binding. M6.3 adds [internal Go discovery](ARCHITECTURE.md#go-routing-boundary) over the M6.2 database function. The HTTP contract is unchanged.

## Operations

| Verb | Path | Access | Success | Purpose |
|---|---|---|---|---|
| GET | `/healthz` | public | 200 | Liveness of the HTTP process |
| GET | `/readyz` | public | 200 | Database ping succeeds. Returns 503 on failure or timeout |
| POST | `/v1/tenants` | platform | 201 | Provision a tenant and invite its first owner |
| GET | `/v1/tenants` | platform | 200 | List directory metadata |
| PATCH | `/v1/tenants/{tenantId}` | platform | 204 | Suspend or reactivate a tenant |
| POST | `/v1/tenants/{tenantId}/registrations` | public | 202 | Request a user account |
| POST | `/v1/tenants/{tenantId}/verifications` | public | 204 | Confirm email once |
| POST | `/v1/tenants/{tenantId}/password-resets` | public | 202 | Request a reset link |
| POST | `/v1/tenants/{tenantId}/password-resets/confirm` | public | 204 | Consume a one-time reset link |
| GET | `/v1/tenants/{tenantId}/me` | self | 200 | Read own profile |
| PATCH | `/v1/tenants/{tenantId}/me` | self | 200 | Change own display name |
| GET | `/v1/tenants/{tenantId}/me/sessions` | self | 200 | List active sessions |
| DELETE | `/v1/tenants/{tenantId}/me/sessions/{sessionId}` | self | 204 | Revoke one session and its refresh grants |
| GET | `/v1/tenants/{tenantId}/users` | tenant-admin | 200 | Find users for membership assignment |
| PATCH | `/v1/tenants/{tenantId}/users/{userId}/status` | tenant-admin | 204 | Suspend or reactivate an account |
| POST | `/v1/tenants/{tenantId}/apps` | tenant-admin | 201 | Register an API audience |
| GET | `/v1/tenants/{tenantId}/apps` | tenant-admin | 200 | List API audiences |
| PATCH | `/v1/tenants/{tenantId}/apps/{appId}` | tenant-admin | 204 | Enable or disable an application |
| POST | `/v1/tenants/{tenantId}/apps/{appId}/roles` | tenant-admin | 201 | Create a role |
| GET | `/v1/tenants/{tenantId}/apps/{appId}/roles` | tenant-admin | 200 | List roles |
| POST | `/v1/tenants/{tenantId}/apps/{appId}/permissions` | tenant-admin | 201 | Create a permission |
| GET | `/v1/tenants/{tenantId}/apps/{appId}/permissions` | tenant-admin | 200 | List permissions |
| PUT | `/v1/tenants/{tenantId}/apps/{appId}/members/{userId}` | tenant-admin | 204 | Set membership status |
| PUT | `/v1/tenants/{tenantId}/apps/{appId}/members/{userId}/roles/{roleId}` | tenant-admin | 204 | Attach a member role |
| DELETE | `/v1/tenants/{tenantId}/apps/{appId}/members/{userId}/roles/{roleId}` | tenant-admin | 204 | Detach a member role |
| PUT | `/v1/tenants/{tenantId}/apps/{appId}/roles/{roleId}/permissions/{permissionId}` | tenant-admin | 204 | Attach a role permission |
| DELETE | `/v1/tenants/{tenantId}/apps/{appId}/roles/{roleId}/permissions/{permissionId}` | tenant-admin | 204 | Detach a role permission |
| GET | `/v1/tenants/{tenantId}/apps/{appId}/audit-events` | tenant-admin | 200 | List audit events by newest first |
| POST | `/v1/tenants/{tenantId}/apps/{appId}/clients` | tenant-admin | 201 | Register a public PKCE client |
| GET | `/v1/tenants/{tenantId}/apps/{appId}/clients` | tenant-admin | 200 | List registered clients |
| PATCH | `/v1/tenants/{tenantId}/apps/{appId}/clients/{clientId}` | tenant-admin | 204 | Enable or disable a client |
| PUT | `/v1/tenants/{tenantId}/admins/{userId}` | tenant-admin | 204 | Grant tenant administrator authority |
| DELETE | `/v1/tenants/{tenantId}/admins/{userId}` | tenant-admin | 204 | Remove tenant administrator authority |
| GET | `/v1/tenants/{tenantId}/audit-events` | tenant-admin | 200 | Read tenant events |
