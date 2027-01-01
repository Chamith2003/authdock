-- Keep the validated delivery address verbatim. Existing lowercase values
-- remain authoritative for reissue. Their original spelling is unknown.
BEGIN;
ALTER TABLE public.action_tokens
    DROP CONSTRAINT action_token_purpose_fields,
    ADD CONSTRAINT action_token_purpose_fields CHECK (
        CASE WHEN purpose = 'owner_invite' THEN
            user_id IS NULL AND invite_email IS NOT NULL AND issued_at IS NOT NULL
            AND isfinite(issued_at) AND isfinite(expires_at) AND expires_at > issued_at
            AND octet_length(secret_digest) = 32
            AND num_nonnulls(revoked_at,retired_at,consumed_at) <= 1
            AND octet_length(invite_email) <= 254
            AND octet_length(split_part(invite_email,'@',1)) BETWEEN 1 AND 64
            AND invite_email COLLATE "C" ~ '^[A-Za-z0-9!#$%&''*+/=?^_{|}~@.-]+$'
            AND invite_email COLLATE "C" ~ '^[^@.]+([.][^@.]+)*@[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?([.][A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)+$'
        ELSE user_id IS NOT NULL AND invite_email IS NULL AND issued_at IS NULL
            AND revoked_at IS NULL AND retired_at IS NULL END
    );

COMMENT ON COLUMN public.action_tokens.invite_email IS
    'Exact delivery address. Compare lower(invite_email) within tenant only.';
COMMIT;
