-- name: CreateTenant :one
SELECT platform.create_tenant(
    sqlc.arg(operator_id)::uuid,
    sqlc.arg(slug)::text,
    sqlc.arg(name)::text
)::uuid AS tenant_id;
