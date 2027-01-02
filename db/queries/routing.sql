-- name: ResolveClient :many
SELECT r.tenant_id::uuid AS tenant_id, r.app_id::uuid AS app_id
FROM routing.resolve_client(sqlc.arg(client_id)::uuid) AS r
LIMIT 2;
