-- name: GetTenant :one
SELECT t.id::uuid AS id, t.slug::text AS slug, t.name::text AS name, t.status::text AS status
FROM platform.get_tenant(sqlc.arg(tenant_id)::uuid) AS t;

-- name: ChangeTenant :one
SELECT platform.change_tenant(
    sqlc.arg(operator_id)::uuid, sqlc.arg(tenant_id)::uuid,
    sqlc.arg(operation)::text, sqlc.narg(name)::text
)::text AS outcome;
