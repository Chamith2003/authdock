"""Exercise the real Go router on M6.2's throwaway upgrade cluster (Python 3.10+)."""
import json
import os
from pathlib import Path
import runpy
import secrets
import subprocess
import tempfile
import threading
import time
import uuid

# -I removes the script directory from sys.path. Load only the adjacent harness.
harness = runpy.run_path(str(Path(__file__).with_name("routing_isolated.py")))
require = harness["require"]
ROOT = harness["ROOT"]
ROUTER = harness["ROUTER"]
ENV = {k: v for k, v in harness["ENV"].items() if not k.upper().startswith(("PG", "ROUTING_DB_"))}
CASES = ("identity", "acquisition", "bindings", "privileges", "cancel", "timeout", "disconnect", "parallel", "competition", "drain", "shutdown")


def fixture(admin):
    ids = {name: str(uuid.uuid4()) for name in
           ("A", "B", "App", "Other", "Hidden", "Web", "Mobile", "POS", "Retail", "Disabled", "Off", "Retired")}
    admin.query("""BEGIN;
        INSERT INTO public.tenants(id,slug,name) VALUES
            ('{A}','go-a-{A}','Alpha'), ('{B}','go-b-{B}','Beta');
        INSERT INTO public.applications(tenant_id,id,name,audience,enabled) VALUES
            ('{A}','{App}','Primary','primary-api',true), ('{A}','{Other}','Other','other-api',true),
            ('{A}','{Hidden}','Hidden','hidden-api',false), ('{B}','{App}','Retail','primary-api',true);
        INSERT INTO public.clients(tenant_id,app_id,client_id,enabled,redirect_uri) VALUES
            ('{A}','{App}','{Web}',true,'https://web.test'),
            ('{A}','{App}','{Mobile}',true,'https://mobile.test'),
            ('{A}','{Other}','{POS}',true,'https://pos.test'),
            ('{A}','{App}','{Disabled}',false,'https://disabled.test'),
            ('{A}','{Hidden}','{Off}',true,'https://hidden.test'),
            ('{A}','{App}','{Retired}',true,'https://retired.test'),
            ('{B}','{App}','{Retail}',true,'https://retail.test');
        DELETE FROM public.clients WHERE client_id='{Retired}';
        COMMIT;""".format(**ids))
    return ids


# Each change has an independent catalog witness. Restore before the next case.
def variations(version):
    owner = "authdock_routing_owner"
    group = "authdock_router"
    cases = {
        "excess": (f"GRANT SELECT ON routing.client_tenants TO {ROUTER}",
                   f"has_table_privilege('{ROUTER}','routing.client_tenants','SELECT')",
                   f"REVOKE SELECT ON routing.client_tenants FROM {ROUTER}"),
        "write": (f"GRANT UPDATE (enabled) ON public.clients TO {owner}",
                  f"has_column_privilege('{owner}','public.clients','enabled','UPDATE')",
                  f"REVOKE UPDATE (enabled) ON public.clients FROM {owner}"),
        "read": (f"REVOKE SELECT (status) ON public.tenants FROM {owner}",
                 f"NOT has_column_privilege('{owner}','public.tenants','status','SELECT')",
                 f"GRANT SELECT (status) ON public.tenants TO {owner}"),
        "owner": (f"CREATE TABLE public.ownership_probe (); ALTER TABLE public.ownership_probe OWNER TO {owner}",
                  "to_regclass('public.ownership_probe') IS NOT NULL",
                  "DROP TABLE public.ownership_probe"),
        "indirect": (f"GRANT authdock_runtime TO {group}",
                     f"pg_has_role('{ROUTER}', 'authdock_runtime', 'MEMBER')",
                     f"REVOKE authdock_runtime FROM {group}"),
        "admin": (f"ALTER ROLE {ROUTER} CREATEROLE",
                  f"(SELECT rolcreaterole FROM pg_roles WHERE rolname='{ROUTER}')",
                  f"ALTER ROLE {ROUTER} NOCREATEROLE"),
        "force": ("ALTER TABLE public.clients NO FORCE ROW LEVEL SECURITY",
                  "(SELECT NOT relforcerowsecurity FROM pg_class WHERE oid='public.clients'::regclass)",
                  "ALTER TABLE public.clients FORCE ROW LEVEL SECURITY"),
        "rls": ("ALTER TABLE public.applications DISABLE ROW LEVEL SECURITY",
                "(SELECT NOT relrowsecurity FROM pg_class WHERE oid='public.applications'::regclass)",
                "ALTER TABLE public.applications ENABLE ROW LEVEL SECURITY"),
    }
    if version >= 160000:
        cases["switch"] = (f"GRANT {group} TO {ROUTER} WITH SET TRUE",
                           f"pg_has_role('{ROUTER}','{group}','SET')",
                           f"GRANT {group} TO {ROUTER} WITH SET FALSE")
        cases["grantor"] = (
            f"CREATE ROLE extra_grantor NOLOGIN; GRANT {group} TO extra_grantor WITH ADMIN TRUE; "
            f"SET ROLE extra_grantor; GRANT {group} TO {ROUTER} WITH ADMIN TRUE; RESET ROLE",
            f"(SELECT count(*)=2 AND bool_or(admin_option) FROM pg_auth_members "
            f"WHERE member='{ROUTER}'::regrole AND roleid='{group}'::regrole)",
            f"SET ROLE extra_grantor; REVOKE {group} FROM {ROUTER}; RESET ROLE; "
            f"REVOKE {group} FROM extra_grantor; DROP ROLE extra_grantor")
    if version >= 170000:
        cases["maintain"] = (f"GRANT MAINTAIN ON public.clients TO {group}",
                             f"has_table_privilege('{ROUTER}','public.clients','MAINTAIN')",
                             f"REVOKE MAINTAIN ON public.clients FROM {group}")
    return cases


def require_drained(admin, pid):
    deadline = time.monotonic() + 4
    while time.monotonic() < deadline:
        if admin.query(f"SELECT count(*)=0 FROM pg_stat_activity WHERE usename='{ROUTER}' AND pid<>{pid};") == "t":
            return
        time.sleep(0.02)
    raise RuntimeError("startup left a routing backend")


class GoResults:
    def __init__(self):
        self.names = set()
        self.finished = False

    def accept(self, line):
        require(not self.finished and "--- SKIP:" not in line and "--- FAIL:" not in line,
                "contradictory routing evidence")
        if line.startswith("--- PASS: "):
            name = line.split()[2]
            require(name not in self.names, "duplicate routing result")
            self.names.add(name)
        self.finished = line == "PASS"

    def verify(self, status, complete):
        expected = {"TestRouting"} | {"TestRouting/" + name for name in CASES}
        require(status == 0 and complete and self.finished and self.names == expected,
                "incomplete routing evidence")


def exercise(binary, connect, admin, password):
    port = int(admin.query("SHOW port;"))
    marker = uuid.UUID(admin.query("SELECT id FROM authdock_test.instance;"))
    baseline = admin.query("SELECT count(*) FROM platform.audit_events;")
    data = fixture(admin)
    lock = connect()
    holder = lock.query("SELECT pg_backend_pid();")
    env = dict(ENV, DB_NAME=harness["DB"], DB_PORT=str(port), AUTHDOCK_TEST_INSTANCE_ID=str(marker),
               ROUTING_DB_USER=ROUTER, ROUTING_DB_PASSWORD=password, ROUTING_DB_MAX_CONNS="1",
               ROUTING_DB_ACQUIRE_TIMEOUT="1s", ROUTING_DB_QUERY_TIMEOUT="2s",
               AUTHDOCK_TEST_ROUTING="isolated", AUTHDOCK_TEST_ROUTING_DATA=json.dumps(data))
    drift = variations(int(admin.query("SHOW server_version_num;")))
    steps = ["suspend", "reactivate"]
    for name in drift:
        steps.extend((name, "restore-" + name))
    for action in ("cancel", "timeout", "disconnect", "both", "competition", "drain"):
        steps.extend(("lock", action, "unlock"))
    results = GoResults()
    with subprocess.Popen([binary, "-test.v", "-test.run=^TestRouting$", "-test.timeout=60s"],
                          env=env, cwd=ROOT, text=True, stdin=subprocess.PIPE,
                          stdout=subprocess.PIPE, stderr=subprocess.STDOUT) as child:
        timer = threading.Timer(harness["remaining"](75), child.kill)
        timer.start()
        try:
            for raw in child.stdout:
                line = raw.strip()
                results.accept(line)
                if not line.startswith("SYNC "):
                    continue
                _, action, pid = line.split()
                require(steps and action == steps.pop(0), "unexpected routing test step")
                if action in ("suspend", "reactivate"):
                    state = "active" if action == "reactivate" else "suspended"
                    admin.query(f"UPDATE public.tenants SET status='{state}' WHERE id='{data['A']}';")
                elif action in drift:
                    change, witness, _ = drift[action]
                    admin.expect(f"{change}; SELECT {witness};")
                elif action.startswith("restore-"):
                    if action == "restore-excess":
                        require_drained(admin, int(pid))
                    _, witness, restore = drift[action[8:]]
                    admin.expect(f"{restore}; SELECT NOT ({witness});")
                elif action == "lock":
                    lock.query("BEGIN; LOCK public.clients IN ACCESS EXCLUSIVE MODE;")
                elif action == "both":
                    deadline = time.monotonic() + 4
                    while time.monotonic() < deadline:
                        if admin.query(f"""SELECT count(*)=2 FROM pg_stat_activity
                                WHERE usename='{ROUTER}' AND datname=current_database()
                                AND {holder}=ANY(pg_blocking_pids(pid));""") == "t":
                            break
                        time.sleep(0.02)
                    else:
                        raise RuntimeError("simultaneous blocked lookups missing")
                elif action == "unlock":
                    lock.query("ROLLBACK;")
                else:
                    waiter = int(pid)
                    harness["blocked"](admin, waiter, holder)
                    if action == "disconnect":
                        admin.expect(f"""SELECT pg_terminate_backend(pid) FROM pg_stat_activity
                            WHERE pid={waiter} AND usename='{ROUTER}' AND datname=current_database();""")
                child.stdin.write("ok\n")
                child.stdin.flush()
            results.verify(child.wait(timeout=5), not steps)
        finally:
            timer.cancel()
            if child.poll() is None:
                child.kill()
    admin.expect("SELECT count(*) FROM platform.audit_events;", baseline)
    admin.expect(r"\i db/test/routing_privileges.sql", "PASS routing privileges")


def run(open_session, admin_password, root):
    with tempfile.TemporaryDirectory(dir=root, prefix="authdock-go-test-") as tmp:
        binary = Path(tmp) / ("database.test.exe" if os.name == "nt" else "router")
        # Match go test: omit debug sections from the external Windows race binary.
        flags = ["-ldflags=-linkmode=external -s -w"] if os.name == "nt" else []
        subprocess.run(["go", "test", "-race", *flags, "-c", "-o", binary, "./internal/database"],
                       cwd=ROOT, env=ENV, check=True, capture_output=True, timeout=harness["remaining"](300))
        administrator = harness["upgrade"](open_session)
        secret = secrets.token_hex(32)
        require(secret != admin_password, "duplicate test credentials")
        administrator.query(f"ALTER ROLE {ROUTER} PASSWORD '{secret}';")
        exercise(binary, open_session, administrator, secret)


def worker():
    with harness["worker_sessions"]() as (connect, admin, root):
        run(connect, admin, root)
    print("PASS Go routing integration")


if __name__ == "__main__":
    runpy.run_path(str(Path(__file__).with_name("routing_gate.py")))["run_cluster"]("go")
