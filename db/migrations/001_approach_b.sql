-- Fresh, dedicated PostgreSQL 15+ database. Run once with an owner role.
-- This is not an upgrade migration. No logins, secrets or default grants.
BEGIN;
CREATE TABLE tenants (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 slug text NOT NULL UNIQUE CHECK(slug ~ '^[a-z][a-z0-9-]{1,62}$'),
 name text NOT NULL CHECK(char_length(name) BETWEEN 1 AND 100),
 status text NOT NULL DEFAULT 'active' CHECK(status IN ('active','suspended')),
 created_at timestamptz NOT NULL DEFAULT now()
);
-- One issuer for this project. Unique UUID subject for each tenant-local account.
CREATE TABLE users (
 tenant_id uuid NOT NULL REFERENCES tenants(id),
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), UNIQUE(tenant_id,id),
 email text NOT NULL CHECK(email=btrim(email) AND email<>''),
 display_name text NOT NULL CHECK(char_length(display_name) BETWEEN 1 AND 100),
 status text NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','active','suspended')),
 verified_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(),
 CHECK(status <> 'active' OR verified_at IS NOT NULL)
);
CREATE UNIQUE INDEX user_directory_email_idx ON users(tenant_id,lower(email));
CREATE TABLE credentials (
 tenant_id uuid, user_id uuid, PRIMARY KEY(tenant_id,user_id),
 FOREIGN KEY(tenant_id,user_id) REFERENCES users(tenant_id,id),
 password_hash text NOT NULL CHECK(password_hash<>''),
 updated_at timestamptz NOT NULL DEFAULT now()
);
-- An initial verified owner must be enrolled separately. Tenant authority
-- cannot be granted through a business role with an identical name.
CREATE TABLE tenant_admins (
 tenant_id uuid, user_id uuid, PRIMARY KEY(tenant_id,user_id),
 FOREIGN KEY(tenant_id,user_id) REFERENCES users(tenant_id,id)
);
CREATE TABLE applications (
 tenant_id uuid NOT NULL REFERENCES tenants(id), id uuid DEFAULT gen_random_uuid(),
 PRIMARY KEY(tenant_id,id), name text NOT NULL CHECK(char_length(name) BETWEEN 1 AND 100),
 audience text NOT NULL CHECK(audience ~ '^[a-z][a-z0-9-]{1,62}$'
   AND audience NOT IN ('authdock-api','authdock-platform')),
 UNIQUE(tenant_id,audience), enabled boolean NOT NULL DEFAULT true
);
-- Demo registry for public clients only. Provider state needs its own migration.
-- Validate a full URI in Go, reject wildcards/fragments and store the exact redirect.
CREATE TABLE clients (
 tenant_id uuid NOT NULL, app_id uuid NOT NULL,
 FOREIGN KEY(tenant_id,app_id) REFERENCES applications(tenant_id,id),
 client_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 redirect_uri text NOT NULL CHECK(redirect_uri ~ '^https://[^[:space:]#*]+$'),
 enabled boolean NOT NULL DEFAULT true
);
CREATE TABLE memberships (
 tenant_id uuid, app_id uuid, user_id uuid, PRIMARY KEY(tenant_id,app_id,user_id),
 FOREIGN KEY(tenant_id,app_id) REFERENCES applications(tenant_id,id),
 FOREIGN KEY(tenant_id,user_id) REFERENCES users(tenant_id,id),
 enabled boolean NOT NULL DEFAULT true
);
CREATE INDEX membership_user_idx ON memberships(tenant_id,user_id);
CREATE TABLE roles (
 tenant_id uuid, app_id uuid, id uuid DEFAULT gen_random_uuid(),
 PRIMARY KEY(tenant_id,app_id,id), UNIQUE(tenant_id,app_id,code),
 FOREIGN KEY(tenant_id,app_id) REFERENCES applications(tenant_id,id),
 code text NOT NULL CHECK(code ~ '^[a-z][a-z0-9_-]{0,62}$')
);
CREATE TABLE permissions (
 tenant_id uuid, app_id uuid, id uuid DEFAULT gen_random_uuid(),
 PRIMARY KEY(tenant_id,app_id,id), UNIQUE(tenant_id,app_id,code),
 FOREIGN KEY(tenant_id,app_id) REFERENCES applications(tenant_id,id),
 code text NOT NULL CHECK(code ~ '^[a-z][a-z0-9:_-]{0,95}$')
);
CREATE TABLE member_roles (
 tenant_id uuid, app_id uuid, user_id uuid, role_id uuid,
 PRIMARY KEY(tenant_id,app_id,user_id,role_id),
 FOREIGN KEY(tenant_id,app_id,user_id) REFERENCES memberships(tenant_id,app_id,user_id),
 FOREIGN KEY(tenant_id,app_id,role_id) REFERENCES roles(tenant_id,app_id,id)
);
CREATE TABLE role_permissions (
 tenant_id uuid, app_id uuid, role_id uuid, permission_id uuid,
 PRIMARY KEY(tenant_id,app_id,role_id,permission_id),
 FOREIGN KEY(tenant_id,app_id,role_id) REFERENCES roles(tenant_id,app_id,id),
 FOREIGN KEY(tenant_id,app_id,permission_id) REFERENCES permissions(tenant_id,app_id,id)
);
-- Public ID is a handle, never a credential.
CREATE TABLE sessions (
 tenant_id uuid NOT NULL, id uuid DEFAULT gen_random_uuid(), user_id uuid NOT NULL,
 PRIMARY KEY(tenant_id,id), FOREIGN KEY(tenant_id,user_id) REFERENCES users(tenant_id,id),
 secret_digest bytea UNIQUE NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL, revoked_at timestamptz, CHECK(expires_at>created_at)
);
CREATE INDEX live_sessions_idx ON sessions(tenant_id,user_id,expires_at) WHERE revoked_at IS NULL;
CREATE TABLE action_tokens (
 tenant_id uuid NOT NULL, id uuid DEFAULT gen_random_uuid(), user_id uuid NOT NULL,
 PRIMARY KEY(tenant_id,id), FOREIGN KEY(tenant_id,user_id) REFERENCES users(tenant_id,id),
 purpose text NOT NULL CHECK(purpose IN ('verify','reset','owner_invite')),
 secret_digest bytea UNIQUE NOT NULL,
 expires_at timestamptz NOT NULL, consumed_at timestamptz
);
CREATE TABLE audit_events (
 tenant_id uuid NOT NULL REFERENCES tenants(id),
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, occurred_at timestamptz NOT NULL DEFAULT now(),
 actor_id uuid, app_id uuid, target_id uuid, request_id uuid NOT NULL,
 FOREIGN KEY(tenant_id,actor_id) REFERENCES users(tenant_id,id),
 FOREIGN KEY(tenant_id,app_id) REFERENCES applications(tenant_id,id),
 action text NOT NULL, outcome text NOT NULL CHECK(outcome IN ('allowed','denied','failed'))
);
CREATE INDEX audit_app_idx ON audit_events(tenant_id,app_id,occurred_at DESC,id DESC);
-- Public schema in a fresh dedicated DB. Obtain tenant UUID from verified context.
-- Set app.tenant_id ONLY with transaction-local parameterized set_config.
-- Use a constrained, non-owner, non-superuser role without BYPASSRLS.
DO $$
DECLARE rel text; col text;
BEGIN
 FOREACH rel IN ARRAY ARRAY['tenants','users','credentials','tenant_admins','applications',
 'clients','memberships','roles','permissions','member_roles','role_permissions',
 'sessions','action_tokens','audit_events'] LOOP
  col:=CASE WHEN rel='tenants' THEN 'id' ELSE 'tenant_id' END;
  EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY',rel);
  EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY',rel);
  EXECUTE format($p$CREATE POLICY scope_tenant ON %I FOR ALL
   USING (%I=nullif(current_setting('app.tenant_id',true),'')::uuid)
   WITH CHECK (%I=nullif(current_setting('app.tenant_id',true),'')::uuid)$p$,rel,col,col);
 END LOOP;
END $$;
CREATE VIEW effective_permissions WITH(security_invoker=true) AS
SELECT DISTINCT m.tenant_id, m.app_id, a.audience, m.user_id, p.code
FROM memberships m
JOIN tenants t ON t.id=m.tenant_id
JOIN users u ON (u.tenant_id,u.id)=(m.tenant_id,m.user_id)
JOIN applications a ON (a.tenant_id,a.id)=(m.tenant_id,m.app_id)
JOIN member_roles mr ON (mr.tenant_id,mr.app_id,mr.user_id)=(m.tenant_id,m.app_id,m.user_id)
JOIN role_permissions rp ON (rp.tenant_id,rp.app_id,rp.role_id)=(mr.tenant_id,m.app_id,mr.role_id)
JOIN permissions p ON (p.tenant_id,p.app_id,p.id)=(rp.tenant_id,rp.app_id,rp.permission_id)
WHERE t.status='active' AND u.status='active' AND m.enabled AND a.enabled;
COMMIT;
