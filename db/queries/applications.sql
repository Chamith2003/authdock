-- name: GetApplicationByAudience :one
SELECT id, name
FROM public.applications
WHERE tenant_id = sqlc.arg(tenant_id)
  AND audience = sqlc.arg(audience);
