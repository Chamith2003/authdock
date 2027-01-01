-- name: OwnerInvitation :one
SELECT i.invitation_id::uuid AS id, i.invitation_state::text AS state,
       i.issued::timestamptz AS issued_at, i.expires::timestamptz AS expires_at,
       i.usable::boolean AS usable, i.changed::boolean AS changed, i.recipient::text AS recipient
FROM platform.owner_invitation(
    sqlc.arg(operator_id)::uuid, sqlc.arg(tenant_id)::uuid, sqlc.arg(operation)::text,
    sqlc.narg(invitation_id)::uuid, sqlc.narg(email)::text,
    sqlc.narg(digest)::bytea, sqlc.narg(ttl_seconds)::integer
) AS i;
