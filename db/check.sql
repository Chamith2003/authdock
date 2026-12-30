-- Disposable DB only. Run after 001_approach_b.sql, using a local test admin
-- with CREATEROLE and SET ROLE privileges. Fixture role and all data roll back.
BEGIN;
CREATE ROLE authdock_isolation_probe NOLOGIN NOSUPERUSER NOBYPASSRLS;
GRANT USAGE ON SCHEMA public TO authdock_isolation_probe;
GRANT SELECT, INSERT, UPDATE ON ALL TABLES IN SCHEMA public TO authdock_isolation_probe;
SET LOCAL ROLE authdock_isolation_probe;
DO $$
DECLARE
 h uuid:=gen_random_uuid(); u uuid:=gen_random_uuid();
 a uuid:=gen_random_uuid(); b uuid:=gen_random_uuid();
 x uuid:=gen_random_uuid(); y uuid:=gen_random_uuid(); lms uuid:=gen_random_uuid();
 r uuid:=gen_random_uuid(); p uuid:=gen_random_uuid(); q uuid:=gen_random_uuid();
BEGIN
 IF (SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname=current_user)
 THEN RAISE EXCEPTION 'test role bypasses RLS'; END IF;
 IF (SELECT count(*) FROM pg_class WHERE relnamespace='public'::regnamespace
 AND relkind='r' AND relrowsecurity AND relforcerowsecurity)<>14
 THEN RAISE EXCEPTION 'RLS inventory mismatch'; END IF;
 PERFORM set_config('app.tenant_id',h::text,true);
 INSERT INTO tenants(id,slug,name) VALUES(h,'abc','ABC Hotels');
 INSERT INTO users(tenant_id,id,email,display_name,status,verified_at)
 VALUES(h,a,'chamith@example.com','Chamith','active',now());
 BEGIN
  INSERT INTO users(tenant_id,email,display_name) VALUES(h,'CHAMITH@example.com','Duplicate');
  RAISE EXCEPTION 'duplicate email accepted';
 EXCEPTION WHEN unique_violation THEN NULL; END;
 INSERT INTO applications(tenant_id,id,name,audience)
 VALUES(h,x,'Reservations','hotel-api'),(h,y,'Reports','reports-api');
 INSERT INTO memberships VALUES(h,x,a,true),(h,y,a,true);
 INSERT INTO roles(tenant_id,app_id,id,code) VALUES(h,x,r,'manager');
 INSERT INTO permissions(tenant_id,app_id,id,code) VALUES(h,x,p,'reservation:cancel:any'),(h,y,q,'report:read');
 INSERT INTO member_roles VALUES(h,x,a,r);
 INSERT INTO role_permissions VALUES(h,x,r,p);
 IF (SELECT count(*) FROM effective_permissions WHERE code='reservation:cancel:any')<>1
 THEN RAISE EXCEPTION 'expected one grant'; END IF;
 BEGIN
  INSERT INTO role_permissions VALUES(h,x,r,q);
  RAISE EXCEPTION 'cross-app permission accepted';
 EXCEPTION WHEN foreign_key_violation THEN NULL; END;
 BEGIN
  INSERT INTO users(tenant_id,email,display_name) VALUES(u,'a@example.com','Wrong');
  RAISE EXCEPTION 'out of scope insert accepted';
 EXCEPTION WHEN insufficient_privilege THEN NULL; END;
 PERFORM set_config('app.tenant_id',u::text,true);
 INSERT INTO tenants(id,slug,name) VALUES(u,'university','University');
 INSERT INTO users(tenant_id,id,email,display_name,status,verified_at)
 VALUES(u,b,'chamith@example.com','Chamith','active',now());
 INSERT INTO applications(tenant_id,id,name,audience) VALUES(u,lms,'LMS','lms-api');
 IF (SELECT count(*) FROM users)<>1 OR EXISTS(SELECT 1 FROM users WHERE id=a) OR EXISTS(SELECT 1 FROM effective_permissions)
 THEN RAISE EXCEPTION 'cross-tenant read'; END IF;
 UPDATE users SET status='suspended' WHERE id=a;
 IF FOUND THEN RAISE EXCEPTION 'cross-tenant update'; END IF;
 BEGIN
  INSERT INTO memberships VALUES(u,lms,a,true);
  RAISE EXCEPTION 'foreign subject accepted';
 EXCEPTION WHEN foreign_key_violation THEN NULL; END;
 PERFORM set_config('app.tenant_id',h::text,true);
 UPDATE memberships SET enabled=false WHERE app_id=x;
 IF EXISTS(SELECT FROM effective_permissions) THEN RAISE EXCEPTION 'disabled membership has grant'; END IF;
 UPDATE memberships SET enabled=true WHERE app_id=x;
 UPDATE users SET status='suspended' WHERE id=a;
 IF EXISTS(SELECT FROM effective_permissions) THEN RAISE EXCEPTION 'suspended user has grant'; END IF;
 PERFORM set_config('app.tenant_id',u::text,true);
 IF NOT EXISTS(SELECT FROM users WHERE id=b AND status='active') THEN RAISE EXCEPTION 'university account affected'; END IF;
 PERFORM set_config('app.tenant_id','',true);
 IF EXISTS(SELECT FROM users) OR EXISTS(SELECT FROM tenants) THEN RAISE EXCEPTION 'unscoped read'; END IF;
 RAISE NOTICE 'PASS: directory, application, RLS, account and permission checks';
END $$;
ROLLBACK;
