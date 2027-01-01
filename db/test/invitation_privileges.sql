-- Only the disposable administrator can switch to these roles. No grants.
\set ON_ERROR_STOP on
BEGIN;
\ir require_destination.sql
SET LOCAL lock_timeout = '5s';
DO $$
DECLARE
    target uuid := gen_random_uuid();
    other uuid := gen_random_uuid();
    actor uuid := gen_random_uuid();
    member uuid := gen_random_uuid();
    invite uuid;
    role_name text;
    token_kind text;
    result text;
    visible integer;
    violated text;
    capability oid := 'platform.owner_invitation(uuid,uuid,text,uuid,text,bytea,integer)'::regprocedure;
BEGIN
    INSERT INTO public.tenants(id,slug,name) VALUES
        (target,'priv-'||target,'Fixture'), (other,'priv-'||other,'Other');
    INSERT INTO public.users(tenant_id,id,email,display_name)
        VALUES (target,member,'fixture@example.test','Fixture');
    FOREACH token_kind IN ARRAY ARRAY['verify','reset'] LOOP
        INSERT INTO public.action_tokens(tenant_id,user_id,purpose,secret_digest,expires_at)
            VALUES (target,member,token_kind,sha256(uuid_send(gen_random_uuid())),now()+interval '1 day');
    END LOOP;
    PERFORM set_config('app.tenant_id',other::text,true);
    SET LOCAL ROLE authdock_test_inviter;
    SELECT invitation_id INTO STRICT invite FROM platform.owner_invitation(actor,target,
        'owner_invitation:issue',NULL,'A.B+Tag@Example.TEST',sha256(uuid_send(gen_random_uuid())),3600);
    IF current_setting('app.tenant_id')::uuid<>other THEN RAISE EXCEPTION 'scope leaked on success'; END IF;
    BEGIN
        PERFORM platform.owner_invitation(actor,other,'owner_invitation:read',invite,NULL,NULL,NULL);
        RAISE EXCEPTION 'foreign invitation visible';
    EXCEPTION WHEN SQLSTATE 'AD505' THEN NULL;
    END;
    IF current_setting('app.tenant_id')::uuid<>other THEN RAISE EXCEPTION 'scope leaked on failure'; END IF;
    BEGIN
        PERFORM platform.owner_invitation(actor,other,'owner_invitation:issue',NULL,
            'invalid..mail@example.test',sha256(uuid_send(gen_random_uuid())),3600);
        RAISE EXCEPTION 'invalid mailbox accepted';
    EXCEPTION WHEN check_violation THEN
        GET STACKED DIAGNOSTICS violated = CONSTRAINT_NAME;
        IF violated <> 'action_token_purpose_fields' THEN RAISE; END IF;
    END;
    RESET ROLE;

    PERFORM set_config('app.tenant_id',target::text,true);
    SET LOCAL ROLE authdock_invitation_owner;
    IF NOT has_column_privilege('public.tenants','status','UPDATE')
       OR has_column_privilege('public.tenants','name','UPDATE')
       OR has_column_privilege('public.action_tokens','secret_digest','SELECT') THEN
        RAISE EXCEPTION 'unexpected owner column privileges';
    END IF;
    PERFORM id FROM public.tenants WHERE id=target FOR NO KEY UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'required row lock filtered'; END IF;
    IF EXISTS (SELECT id FROM public.tenants WHERE id=other) THEN RAISE EXCEPTION 'tenant scope failed'; END IF;
    BEGIN
        UPDATE public.tenants SET status='suspended' WHERE id=target;
        RAISE EXCEPTION 'expected RLS rejection of status change';
    EXCEPTION WHEN insufficient_privilege THEN NULL;
    END;
    BEGIN
        UPDATE public.tenants SET name='Forbidden' WHERE id=target;
        RAISE EXCEPTION 'owner could rename tenant';
    EXCEPTION WHEN insufficient_privilege THEN NULL;
    END;
    SELECT count(id) INTO visible FROM public.action_tokens;
    IF visible<>1 OR NOT EXISTS (SELECT id FROM public.action_tokens WHERE id=invite AND purpose='owner_invite') THEN
        RAISE EXCEPTION 'incorrect token visibility';
    END IF;
    UPDATE public.action_tokens SET revoked_at=now() WHERE purpose IN ('reset','verify');
    IF FOUND THEN RAISE EXCEPTION 'unrelated token updated'; END IF;
    PERFORM set_config('app.tenant_id',other::text,true);
    IF EXISTS (SELECT id FROM public.action_tokens WHERE id=invite) THEN RAISE EXCEPTION 'token scope failed'; END IF;
    RESET ROLE;

    FOREACH role_name IN ARRAY ARRAY['authdock_test_inviter','authdock_runtime',
                                      'authdock_test_provisioner','authdock_test_lifecycle'] LOOP
        EXECUTE format('SET LOCAL ROLE %I',role_name);
        IF current_user<>role_name OR
           has_function_privilege(capability,'EXECUTE')
               IS DISTINCT FROM (role_name='authdock_test_inviter')
           OR has_any_column_privilege('public.action_tokens','INSERT,UPDATE,SELECT')
           OR has_table_privilege('public.action_tokens','DELETE,TRUNCATE')
           OR has_any_column_privilege('public.tenants','UPDATE,INSERT') THEN
            RAISE EXCEPTION 'unexpected login privileges for %',role_name;
        END IF;
        BEGIN
            UPDATE public.action_tokens SET retired_at=now() WHERE id=invite;
            RAISE EXCEPTION 'direct token update allowed';
        EXCEPTION WHEN insufficient_privilege THEN NULL;
        END;
        BEGIN
            UPDATE public.tenants SET status='suspended' WHERE id=other;
            RAISE EXCEPTION 'direct status update allowed';
        EXCEPTION WHEN insufficient_privilege THEN NULL;
        END;
        BEGIN
            INSERT INTO platform.audit_events(tenant_id,operator_id,action) VALUES (other,actor,'tenant.updated');
            RAISE EXCEPTION 'direct audit insert allowed';
        EXCEPTION WHEN insufficient_privilege THEN NULL;
        END;
        RESET ROLE;
    END LOOP;
    SET LOCAL ROLE authdock_test_provisioner;
    SELECT platform.create_tenant(actor,'prov-'||actor,'Fixture') INTO STRICT other;
    RESET ROLE;
    SET LOCAL ROLE authdock_test_lifecycle;
    SELECT platform.change_tenant(actor,other,'tenant:suspend',NULL) INTO STRICT result;
    IF result IS DISTINCT FROM 'changed' THEN RAISE EXCEPTION 'lifecycle capability failed'; END IF;
    RESET ROLE;
    RAISE NOTICE 'PASS: invitation lock, purpose, scope, role separation and platform capabilities';
END $$;
ROLLBACK;
