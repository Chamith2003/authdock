-- Repeatable administrator fixture. Never grant the application permission to
-- mutate grants. Re-run with psql -v revoke_cancel=1 for the revocation check.
BEGIN;
DO $$
DECLARE
    org record;
    app record;
    main_app constant uuid := '10000000-0000-4000-8000-000000000001';
    reader_role constant uuid := '20000000-0000-4000-8000-000000000001';
    second_role constant uuid := '20000000-0000-4000-8000-000000000002';
    read_action constant uuid := '30000000-0000-4000-8000-000000000001';
    cancel_action constant uuid := '30000000-0000-4000-8000-000000000002';
    update_action constant uuid := '30000000-0000-4000-8000-000000000003';
BEGIN
    IF current_database() <> 'authdock_tx_test' THEN
        RAISE EXCEPTION 'authorization fixtures require authdock_tx_test';
    END IF;

    -- Reuse application, role and permission UUIDs across independent scopes.
    FOR org IN SELECT * FROM (VALUES
        ('cccccccc-cccc-4ccc-8ccc-cccccccccccc'::uuid, 'authz-c', 'active',    'c0000000-0000-4000-8000-000000000001'::uuid),
        ('dddddddd-dddd-4ddd-8ddd-dddddddddddd'::uuid, 'authz-d', 'active',    'd0000000-0000-4000-8000-000000000001'::uuid),
        ('eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee'::uuid, 'authz-e', 'suspended', 'e0000000-0000-4000-8000-000000000001'::uuid)
    ) AS orgs(id, slug, status, subject) LOOP
        PERFORM set_config('app.tenant_id', org.id::text, true);
        INSERT INTO tenants(id, slug, name, status)
        VALUES (org.id, org.slug, org.slug, org.status) ON CONFLICT DO NOTHING;
        INSERT INTO users(tenant_id, id, email, display_name, status, verified_at)
        VALUES (org.id, org.subject, 'member@example.test', 'Member', 'active', now())
        ON CONFLICT DO NOTHING;

        FOR app IN SELECT * FROM (VALUES
            (main_app, 'hotel-api', CASE WHEN org.slug = 'authz-d' THEN 'other:read' ELSE 'reservation:read' END),
            ('10000000-0000-4000-8000-000000000002', 'reports-api', 'report:read'),
            ('10000000-0000-4000-8000-000000000003', 'disabled-api', 'disabled:read'),
            ('10000000-0000-4000-8000-000000000004', 'former-api', 'former:read'),
            ('10000000-0000-4000-8000-000000000005', 'missing-api', 'missing:read'),
            ('10000000-0000-4000-8000-000000000006', 'no-roles-api', 'unused:read'),
            ('10000000-0000-4000-8000-000000000007', 'empty-role-api', 'unused:read')
        ) AS apps(id, audience, permission)
        WHERE org.slug = 'authz-c' OR id = main_app LOOP
            INSERT INTO applications(tenant_id, id, name, audience, enabled)
            VALUES (org.id, app.id, app.audience, app.audience, app.audience <> 'disabled-api')
            ON CONFLICT DO NOTHING;
            CONTINUE WHEN app.audience = 'missing-api';
            INSERT INTO memberships VALUES (org.id, app.id, org.subject, app.audience <> 'former-api')
            ON CONFLICT DO NOTHING;
            CONTINUE WHEN app.audience = 'no-roles-api';
            INSERT INTO roles(tenant_id, app_id, id, code)
            VALUES (org.id, app.id, reader_role, 'reader') ON CONFLICT DO NOTHING;
            INSERT INTO member_roles VALUES (org.id, app.id, org.subject, reader_role)
            ON CONFLICT DO NOTHING;
            CONTINUE WHEN app.audience = 'empty-role-api';
            INSERT INTO permissions(tenant_id, app_id, id, code)
            VALUES (org.id, app.id, read_action, app.permission) ON CONFLICT DO NOTHING;
            INSERT INTO role_permissions VALUES (org.id, app.id, reader_role, read_action)
            ON CONFLICT DO NOTHING;
        END LOOP;
        CONTINUE WHEN org.slug <> 'authz-c';

        INSERT INTO users(tenant_id, id, email, display_name, status) VALUES
            (org.id, 'c0000000-0000-4000-8000-000000000002', 'paused@example.test', 'Suspended', 'suspended'),
            (org.id, 'c0000000-0000-4000-8000-000000000003', 'pending@example.test', 'Pending', 'pending')
        ON CONFLICT DO NOTHING;
        INSERT INTO memberships(tenant_id, app_id, user_id)
        SELECT org.id, main_app, id FROM users WHERE tenant_id = org.id
          AND id IN ('c0000000-0000-4000-8000-000000000002', 'c0000000-0000-4000-8000-000000000003')
        ON CONFLICT DO NOTHING;
        INSERT INTO member_roles
        SELECT org.id, main_app, id, reader_role FROM users WHERE tenant_id = org.id
          AND id IN ('c0000000-0000-4000-8000-000000000002', 'c0000000-0000-4000-8000-000000000003')
        ON CONFLICT DO NOTHING;

        INSERT INTO roles(tenant_id, app_id, id, code)
        VALUES (org.id, main_app, second_role, 'manager') ON CONFLICT DO NOTHING;
        INSERT INTO member_roles VALUES (org.id, main_app, org.subject, second_role)
        ON CONFLICT DO NOTHING;
        INSERT INTO permissions(tenant_id, app_id, id, code) VALUES
            (org.id, main_app, cancel_action, 'reservation:cancel:any'),
            (org.id, main_app, update_action, 'reservation:update')
        ON CONFLICT DO NOTHING;
        INSERT INTO role_permissions VALUES
            (org.id, main_app, second_role, read_action),
            (org.id, main_app, second_role, cancel_action),
            (org.id, main_app, second_role, update_action)
        ON CONFLICT DO NOTHING;
    END LOOP;
END $$;

\if :{?revoke_cancel}
SELECT set_config('app.tenant_id', 'cccccccc-cccc-4ccc-8ccc-cccccccccccc', true);
DELETE FROM role_permissions
WHERE tenant_id = 'cccccccc-cccc-4ccc-8ccc-cccccccccccc'
  AND app_id = '10000000-0000-4000-8000-000000000001'
  AND role_id = '20000000-0000-4000-8000-000000000002'
  AND permission_id = '30000000-0000-4000-8000-000000000002';
\endif
COMMIT;
