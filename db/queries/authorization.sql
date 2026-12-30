-- name: ReadAuthorization :many
-- Read all four eligibility checks and the grant set in one statement snapshot.
-- A membership with no grants must still produce a row.
SELECT t.status AS tenant_status, u.status AS account_status,
       a.enabled AS application_enabled, m.enabled AS membership_enabled,
       ep.code
FROM public.tenants AS t
JOIN public.users AS u ON u.tenant_id = t.id
JOIN public.applications AS a ON a.tenant_id = t.id
JOIN public.memberships AS m
  ON m.tenant_id = t.id AND m.app_id = a.id AND m.user_id = u.id
LEFT JOIN public.effective_permissions AS ep
  ON ep.tenant_id = t.id AND ep.app_id = a.id AND ep.user_id = u.id
 AND ep.audience = a.audience
WHERE t.id = sqlc.arg(tenant_id)
  AND u.id = sqlc.arg(user_id)
  AND a.audience = sqlc.arg(audience)
ORDER BY ep.code;
