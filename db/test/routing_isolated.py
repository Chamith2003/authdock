"""Disposable M6.2 upgrade and multi-session tests. Python 3.10+, local PostgreSQL tools only."""

import runpy
import json
import sys
import os
from pathlib import Path
import secrets
import shutil
import socket
import subprocess
import tempfile
import threading
import time
import uuid
from contextlib import contextmanager

DEADLINE = None
DB = "authdock_tx_test"
ROOT = Path(__file__).resolve().parents[2]
ENV = {k: v for k, v in os.environ.items()
       if not k.upper().startswith(("PG", "DB_", "AUTHDOCK_TEST_", "ROUTING_DB_"))}
ENV.update(PGCONNECT_TIMEOUT="5", PGOPTIONS="-c statement_timeout=15000 -c idle_in_transaction_session_timeout=30000")
MIGRATION = r"\i db/migrations/007_client_routing.sql"
CORRECTION = r"\i db/migrations/008_resolver_row_security.sql"
ACTIVATE = r"\i db/routing.sql"
ROUTER = "authdock_test_router"


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


class Session:
    """Keep one real backend across statements. Never print input, rows or raw errors."""

    def __init__(self, port, password, user, database):
        self.process = subprocess.Popen(
            ["psql", "-X", "-qAt", "-w", "-h", "127.0.0.1", "-p", str(port),
             "-U", user, "-d", database, "-v", "ON_ERROR_STOP=1", "-v", "VERBOSITY=sqlstate",
             "-v", "expected_host=127.0.0.1", "-v", f"expected_port={port}", "-f", "-"],
            cwd=ROOT, env=dict(ENV, PGPASSWORD=password), text=True,
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        self.pending = False

    def send(self, sql):
        remaining(1)
        require(not self.pending, "pending statement")
        self.pending = True
        self.process.stdin.write(sql + "\n\\echo completed\n")
        self.process.stdin.flush()

    def receive(self, error=None):
        # A blocked or disconnected client must not stall CI indefinitely.
        timer = threading.Timer(remaining(25), self.process.kill)
        timer.start()
        rows = []
        try:
            for line in self.process.stdout:
                if line.strip() == "completed":
                    self.pending = False
                    require(error is None, "expected database rejection")
                    return "\n".join(rows)
                rows.append(line.strip())
            code = self.process.wait(timeout=5)
            if error and code == 3 and any("ERROR:" in line and line.endswith(error) for line in rows):
                return
            state = next((s[-5:] for s in rows if "ERROR:" in s), "unknown")
            raise RuntimeError(f"unexpected psql failure (SQLSTATE {state})")
        finally:
            timer.cancel()

    def query(self, sql):
        self.send(sql)
        return self.receive()

    def expect(self, sql, expected="t"):
        require(self.query(sql) == expected, "unexpected SQL result")

    def close(self):
        if self.process.poll() is None:
            self.process.terminate()
        self.process.wait(timeout=5)
        self.process.stdin.close()
        self.process.stdout.close()


def temporary_port():
    for _ in range(20):
        try:
            with socket.socket() as listener:
                listener.bind(("127.0.0.1", 0))
                port = listener.getsockname()[1]
                if port not in (5432, 55432, 55433):
                    return port
        except OSError:
            continue
    raise RuntimeError("no available temporary port")


def remaining(limit):
    if DEADLINE is None:
        return limit
    left = DEADLINE - time.monotonic()
    require(left > 0, "routing worker deadline exceeded")
    return min(limit, left)


def identity(session, data, port):
    require(port not in (5432, 55432, 55433), "reserved port")
    require(Path(session.query("SHOW data_directory;")).resolve() == data, "wrong cluster")
    session.expect(f"SELECT inet_server_port()={port} AND inet_server_addr()=inet '127.0.0.1';")
    return int(session.query("SELECT system_identifier FROM pg_control_system();"))


def close_sessions(sessions):
    failed = False
    for session in sessions:
        try:
            session.close()
        except Exception:
            failed = True
    require(not failed, "session cleanup failed")


def server_stamp(data, port):
    lines = (data / "postmaster.pid").read_text(encoding="utf-8").splitlines()
    require(len(lines) >= 4 and Path(lines[1]).resolve() == data and int(lines[3]) == port
            and int(lines[0]) > 0, "unexpected postmaster")
    return int(lines[0]), int(lines[2])


class OwnedCluster:
    """Only the creating supervisor holds the original directory and server identities."""

    def __init__(self):
        self.root = Path(tempfile.mkdtemp(prefix="authdock-routing-")).resolve()
        self.data = self.root / "data"
        self.data.mkdir(mode=0o700)
        self.original = (self.root.stat(), self.data.stat())
        self.admin = secrets.token_hex(32)
        self.port = temporary_port()
        self.started = False
        self.stamp = None

    def check_paths(self):
        require(self.root.parent == Path(tempfile.gettempdir()).resolve()
                and self.root.name.startswith("authdock-routing-")
                and self.data == self.root / "data", "unexpected cleanup path")
        for path, original in zip((self.root, self.data), self.original):
            require(path.resolve() == path and os.path.samestat(path.stat(), original),
                    "unverified temporary directory")

    def cleanup(self, tool):
        self.check_paths()
        pid = self.data / "postmaster.pid"
        if self.started:
            require(self.stamp is not None and pid.exists(), "startup or shutdown unconfirmed")
            require(server_stamp(self.data, self.port) == self.stamp, "postmaster changed")
            probe = Session(self.port, self.admin, "postgres", "postgres")
            try:
                require(identity(probe, self.data, self.port) == self.system, "cluster changed")
            finally:
                probe.close()
            self.check_paths()
            require(server_stamp(self.data, self.port) == self.stamp, "postmaster changed")
            tool("pg_ctl", "-D", self.data, "-m", "fast", "-w", "stop")
            tool("pg_ctl", "-D", self.data, "status", expected=3)
        self.check_paths()
        require(not pid.exists(), "shutdown unconfirmed")
        shutil.rmtree(self.root)


@contextmanager
def cluster():
    owner = OwnedCluster()
    data, port, admin = owner.data, owner.port, owner.admin
    sessions = []

    def tool(*args, expected=0):
        result = subprocess.run(args, env=ENV, timeout=75, stdout=subprocess.DEVNULL,
                                stderr=subprocess.DEVNULL, stdin=subprocess.DEVNULL)
        require(result.returncode == expected, f"{args[0]} failed")

    def connect(user="postgres", password=admin, database=DB):
        session = Session(port, password, user, database)
        sessions.append(session)
        return session

    try:
        password_file = owner.root / "init"
        password_file.write_text(admin, encoding="ascii")
        try:
            tool("initdb", "-D", data, "-U", "postgres", "-E", "UTF8", "--locale=C", "--no-sync",
                 "--auth=scram-sha-256", f"--pwfile={password_file}")
        finally:
            password_file.unlink(missing_ok=True)
        with (data / "postgresql.conf").open("a", encoding="ascii") as settings:
            settings.write("\nunix_socket_directories = ''\nlog_statement = 'none'\n"
                           "log_min_error_statement = 'panic'\n")
        owner.check_paths()
        owner.started = True
        tool("pg_ctl", "-D", data, "-l", owner.root / "server.log", "-w", "start",
             "-o", f"-h 127.0.0.1 -p {port}")
        bootstrap = connect(database="postgres")
        owner.system = identity(bootstrap, data, port)
        owner.stamp = server_stamp(data, port)
        bootstrap.query(f"CREATE DATABASE {DB};")
        yield connect, admin
    finally:
        try:
            close_sessions(sessions)
        finally:
            try:
                owner.cleanup(tool)
            except Exception:
                raise RuntimeError(f"cleanup unconfirmed, inspect temporary directory {owner.root.name}") from None


@contextmanager
def worker_sessions():
    # Private pipe from the supervisor. The worker has no stop/delete capability here.
    global DEADLINE
    path, port, system, admin, DEADLINE = json.loads(sys.stdin.readline())
    data = Path(path)
    require(data.parent.parent == Path(tempfile.gettempdir()).resolve()
            and data.parent.name.startswith("authdock-routing-") and data.name == "data"
            and data.resolve() == data and port not in (5432, 55432, 55433), "invalid worker target")
    sessions = []

    def connect(user="postgres", password=admin, database=DB):
        session = Session(port, password, user, database)
        sessions.append(session)
        if user == "postgres":
            require(identity(session, data, port) == system, "worker cluster mismatch")
        return session

    try:
        yield connect, admin, data.parent
    finally:
        close_sessions(sessions)


def supervise(producer, budget=420, grace=35):
    # Never put the server-owning process under the worker's kill timer.
    with cluster() as (connect, admin):
        probe = connect()
        data = Path(probe.query("SHOW data_directory;")).resolve()
        port = int(probe.query("SHOW port;"))
        system = identity(probe, data, port)
        deadline = time.monotonic() + budget
        request = json.dumps([str(data), port, system, admin, deadline]) + "\n"
        try:
            result = subprocess.run(
                [sys.executable, "-I", "-B", "-c",
                 "import runpy,sys; runpy.run_path(sys.argv[1])['worker']()", str(producer)],
                input=request, env=ENV, cwd=ROOT, text=True, errors="replace",
                stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=budget + grace)
        except subprocess.TimeoutExpired:
            raise RuntimeError("routing worker exceeded hard deadline") from None
        require(time.monotonic() < deadline, "routing worker exceeded cooperative deadline")
        require(result.returncode == 0, "routing worker failed")
    return result.stdout


def blocked(observer, waiter, holder):
    deadline = time.monotonic() + 4
    while time.monotonic() < deadline:
        if observer.query(f"SELECT {holder}=ANY(pg_blocking_pids({waiter}));") == "t":
            return
        time.sleep(0.025)
    raise RuntimeError("expected lock wait not observed")


def upgrade(connect):
    admin = connect()
    for n in range(1, 7):
        path, = (ROOT / "db/migrations").glob(f"{n:03}_*.sql")
        admin.query(r"\i db/migrations/" + path.name)
    for name in ("runtime", "platform_roles", "provisioning", "test/provisioning",
                 "lifecycle_roles", "lifecycle", "test/lifecycle", "invitation_roles", "invitations"):
        admin.query(r"\i db/" + name + ".sql")

    def preflight(marker, port=None, error=None):
        probe = connect()
        prefix = f"\\set expected_port {port}\n" if port else ""
        probe.send(prefix + f"\\set instance_id {marker}\n\\i db/test/preflight.sql")
        probe.receive(error)

    preflight(uuid.uuid4(), error="42P01")
    marker = uuid.UUID(admin.query(r"\i db/test/mark_disposable.sql"))
    preflight(marker)
    preflight(marker, 1, "P0001")
    preflight(uuid.uuid4(), error="P0001")
    admin.expect("SELECT NOT EXISTS (SELECT FROM authdock_test.runs);")
    admin.query(f"\\set instance_id {marker}\n\\i db/test/invitations.sql\n\\i db/test/routing_upgrade.sql")
    retired = uuid.uuid4()
    history = ("SET authdock.routing_mode='upgrade';\n"
               "CREATE TEMP TABLE routing_retired(client_id uuid PRIMARY KEY);\n"
               f"INSERT INTO routing_retired VALUES ('{retired}');\n")

    def reject(sql, state):
        session = connect()
        session.send(sql)
        session.receive(state)

    reject(MIGRATION, "P0001")
    reject("SET authdock.routing_mode='fresh';\n" + MIGRATION, "P0001")
    reject("SET authdock.routing_mode='upgrade';\n" + MIGRATION, "42P01")
    # A role able to lock clients but subject to forced RLS cannot take inventory.
    admin.query("CREATE ROLE inventory_probe NOLOGIN; GRANT SELECT,UPDATE ON public.clients TO inventory_probe;")
    admin.query("BEGIN; SET LOCAL ROLE inventory_probe; LOCK public.clients IN SHARE ROW EXCLUSIVE MODE; ROLLBACK;")
    reject("SET ROLE inventory_probe; SET authdock.routing_mode='fresh';\n" + MIGRATION, "42501")
    reject(history + "INSERT INTO routing_retired SELECT client_id FROM public.clients;\n" + MIGRATION, "23505")
    admin.expect("SELECT to_regnamespace('routing') IS NULL;")

    # Hold an uncommitted registration, observe the migration waiting, then commit.
    writer = connect()
    pid = writer.query("SELECT pg_backend_pid();")
    writer.query("""BEGIN;
        INSERT INTO public.clients(tenant_id,app_id,redirect_uri)
        SELECT a.tenant_id,a.id,'https://late.test' FROM public.applications a
        JOIN public.tenants t ON t.id=a.tenant_id WHERE t.slug='upgrade-1';""")
    # Include the racing registration in the baseline on its own connection.
    relations = ("public.clients", "public.tenants", "public.applications", "public.users",
                 "public.action_tokens", "platform.audit_events", "public.audit_events")
    for n, relation in enumerate(relations):
        writer.query(f"CREATE TEMP TABLE snapshot_{n} AS TABLE {relation};")
    installer = connect()
    waiter = installer.query("SELECT pg_backend_pid();")
    installer.send(history + MIGRATION)
    blocked(admin, waiter, pid)
    writer.query("COMMIT;")
    installer.receive()
    admin.expect("""SELECT count(*)=7 AND bool_and(m.tenant_id=c.tenant_id)
        FROM public.clients c JOIN routing.client_tenants m USING(client_id);""")
    admin.expect(f"SELECT tenant_id IS NULL FROM routing.client_tenants WHERE client_id='{retired}';")
    admin.expect("SELECT count(*)=4 AND NOT bool_or(prosecdef) FROM pg_proc WHERE pronamespace='routing'::regnamespace;")
    admin.query("GRANT INSERT ON public.clients TO inventory_probe;")
    # Ordinary writers have no mapping rights between installation phases.
    a, app = admin.query("SELECT tenant_id,app_id FROM public.clients LIMIT 1;").split("|")
    denied_id = uuid.uuid4()
    reject(f"""BEGIN; SET LOCAL ROLE inventory_probe; SET LOCAL app.tenant_id='{a}';
        INSERT INTO public.clients(tenant_id,app_id,client_id,redirect_uri)
        VALUES ('{a}','{app}','{denied_id}','https://gap.test');""", "42501")
    admin.expect(f"SELECT NOT EXISTS (SELECT FROM public.clients WHERE client_id='{denied_id}');")
    # Roll back the actual correction at its commit boundary.
    admin.query("CREATE TEMP TABLE bindings AS TABLE routing.client_tenants;")

    def unchanged():
        admin.expect("""SELECT NOT EXISTS (
            (TABLE bindings EXCEPT ALL TABLE routing.client_tenants)
            UNION ALL (TABLE routing.client_tenants EXCEPT ALL TABLE bindings));""")

    correction = (ROOT / CORRECTION.removeprefix("\\i ")).read_text(encoding="utf-8").rstrip()
    require(correction.endswith("COMMIT;"), "unexpected 008 transaction")
    admin.query(correction.removesuffix("COMMIT;") + "ROLLBACK;")
    admin.expect("""SELECT proconfig=ARRAY['search_path=pg_catalog, pg_temp','app.tenant_id=']
                    FROM pg_proc WHERE oid='routing.resolve_client(uuid)'::regprocedure;""")
    unchanged()
    reject(history + ACTIVATE, "42704")
    admin.query(r"\i db/routing_roles.sql")
    reject(history + ACTIVATE, "AD606")
    admin.query(CORRECTION)
    for obj in ("SCHEMA routing", "TABLE routing.client_tenants", "FUNCTION routing.guard_reservation()"):
        admin.query(f"ALTER {obj} OWNER TO inventory_probe;")
        reject(history + ACTIVATE, "P0001" if obj.startswith("FUNCTION") else "AD604")
        admin.query(f"ALTER {obj} OWNER TO postgres;")
        unchanged()
    admin.query("""CREATE TRIGGER unexpected BEFORE DELETE ON public.clients
                   FOR EACH ROW EXECUTE FUNCTION routing.guard_reservation();""")
    reject(history + ACTIVATE, "AD605")
    admin.query("DROP TRIGGER unexpected ON public.clients;")
    admin.query("GRANT SELECT ON public.users TO authdock_router;")
    reject(history + ACTIVATE, "P0001")
    admin.query("REVOKE SELECT ON public.users FROM authdock_router;")
    # Equal counts with swapped tenants. Simulate installer drift on this isolated copy only.
    admin.query("""CREATE TEMP TABLE original AS TABLE routing.client_tenants;
        ALTER TABLE routing.client_tenants DISABLE TRIGGER guard_reservation;
        UPDATE routing.client_tenants m SET tenant_id=(SELECT id FROM public.tenants
            WHERE id<>m.tenant_id ORDER BY id LIMIT 1) WHERE tenant_id IS NOT NULL;
        ALTER TABLE routing.client_tenants ENABLE TRIGGER guard_reservation;""")
    reject(history + ACTIVATE, "P0001")
    admin.expect("""SELECT NOT bool_or(prosecdef) AND NOT bool_or(has_function_privilege(
        'authdock_router',oid,'EXECUTE')) FROM pg_proc WHERE pronamespace='routing'::regnamespace;""")
    admin.query("""ALTER TABLE routing.client_tenants DISABLE TRIGGER guard_reservation;
        UPDATE routing.client_tenants m SET tenant_id=o.tenant_id FROM original o WHERE m.client_id=o.client_id;
        ALTER TABLE routing.client_tenants ENABLE TRIGGER guard_reservation;""")
    reject(history + "DELETE FROM routing_retired;\n" + ACTIVATE, "P0001")
    admin.query("ALTER TABLE public.clients DISABLE TRIGGER register_client;")
    reject(history + ACTIVATE, "AD605")
    admin.query("ALTER TABLE public.clients ENABLE TRIGGER register_client;")
    # Hold the second lock so activation owns the first. An actual insert must queue.
    fence = connect()
    holder = fence.query("SELECT pg_backend_pid();")
    fence.query("BEGIN; LOCK routing.client_tenants IN SHARE MODE;")
    activation = connect()
    activating = activation.query("SELECT pg_backend_pid();")
    activation.send(history + ACTIVATE)
    blocked(admin, activating, holder)
    writer.send(f"""BEGIN; SET LOCAL ROLE inventory_probe; SET LOCAL app.tenant_id='{a}';
        INSERT INTO public.clients(tenant_id,app_id,client_id,redirect_uri)
        VALUES ('{a}','{app}','{denied_id}','https://activation.test');""")
    blocked(admin, pid, activating)
    fence.query("ROLLBACK;")
    activation.receive()
    writer.receive()
    writer.expect(f"SELECT EXISTS (SELECT FROM public.clients WHERE client_id='{denied_id}');")
    writer.query("ROLLBACK;")
    unchanged()
    admin.query(r"\i db/test/routing_login.sql")
    # Reconstruct the activated 007 catalog on this disposable database only.
    # The old and new activation scripts differ only in checks, not grants or owners.
    admin.query("""ALTER FUNCTION routing.resolve_client(uuid) RESET row_security;
        CREATE TEMP TABLE original_functions AS
          SELECT oid,proowner,proacl,prosecdef,prosrc FROM pg_proc WHERE pronamespace='routing'::regnamespace;""")
    admin.query(CORRECTION)
    admin.query(CORRECTION)  # safe after lost commit acknowledgement
    admin.expect("""SELECT count(*)=4 AND bool_and(
        (p.proowner,p.proacl,p.prosecdef,p.prosrc) IS NOT DISTINCT FROM
        (o.proowner,o.proacl,o.prosecdef,o.prosrc))
        FROM pg_proc p JOIN original_functions o USING(oid);""")
    unchanged()
    for n, relation in enumerate(relations):
        writer.expect(f"""SELECT NOT EXISTS (
            (TABLE {relation} EXCEPT ALL TABLE snapshot_{n})
            UNION ALL (TABLE snapshot_{n} EXCEPT ALL TABLE {relation}));""")
    admin.expect(r"\i db/test/routing_privileges.sql", "PASS routing privileges")
    admin.expect(r"\i db/test/routing.sql", "PASS routing lifecycle")
    admin.expect("""SELECT count(*)=1 FROM public.clients c
        CROSS JOIN LATERAL routing.resolve_client(c.client_id) r WHERE c.redirect_uri='https://upgrade.test';""")
    return admin


def concurrency(connect, admin, password):
    router = connect(ROUTER, password)
    router_pid = router.query("SELECT pg_backend_pid();")
    clear = "nullif(current_setting('app.tenant_id',true),'') IS NULL"
    router.expect(f"SELECT {clear};")
    a, app = admin.query("""SELECT t.id,a.id FROM public.tenants t JOIN public.applications a
        ON a.tenant_id=t.id WHERE t.slug='upgrade-1';""").split("|")
    b = admin.query("SELECT id FROM public.tenants WHERE slug='upgrade-2';")
    # First lookup with genuinely missing scope, then a different directory on the same backend.
    key = admin.query(f"SELECT client_id FROM public.clients WHERE tenant_id='{a}' AND enabled LIMIT 1;")
    router.query("BEGIN;")
    router.expect(f"SELECT * FROM routing.resolve_client('{key}');", f"{a}|{app}")
    router.expect(f"SELECT {clear};")
    router.query("COMMIT;")
    second = admin.query(f"SELECT client_id FROM public.clients WHERE tenant_id='{b}' AND enabled;")
    admin.query(f"UPDATE public.applications SET enabled=true WHERE tenant_id='{b}';")
    router.expect(f"SELECT * FROM routing.resolve_client('{second}');", f"{b}|{app}")
    router.expect(f"SELECT {clear} AND pg_backend_pid()={router_pid};")
    writer = connect()
    pid = writer.query("SELECT pg_backend_pid();")
    for commit in (True, False):
        key = uuid.uuid4()
        insert = (f"INSERT INTO public.clients(client_id,tenant_id,app_id,redirect_uri) "
                  f"VALUES ('{key}','{a}','{app}','https://race.test');")
        contender = connect()
        waiter = contender.query("SELECT pg_backend_pid();")
        writer.query("BEGIN; " + insert)
        contender.send(insert)
        blocked(admin, waiter, pid)
        router.expect(f"SELECT count(*)=0 FROM routing.resolve_client('{key}');")
        writer.query("COMMIT;" if commit else "ROLLBACK;")
        contender.receive("23505" if commit else None)
        admin.expect(f"""SELECT count(*)=1 FROM public.clients JOIN routing.client_tenants
            USING (client_id,tenant_id) WHERE client_id='{key}' AND tenant_id='{a}';""")

    def lookup(eligible):
        router.query(f"BEGIN; SET LOCAL row_security=off; SET LOCAL app.tenant_id='{b}';")
        result = router.query(f"SELECT * FROM routing.resolve_client('{key}');")
        require(result == (f"{a}|{app}" if eligible else ""), "wrong routing snapshot")
        router.expect(f"SELECT current_setting('row_security')='off' AND current_setting('app.tenant_id')='{b}';")
        router.query("COMMIT;" if eligible else "ROLLBACK;")
        router.expect(f"SELECT {clear} AND pg_backend_pid()={router_pid};")


    for change, undo in (
        (f"UPDATE public.tenants SET status='suspended' WHERE id='{a}'",
         f"UPDATE public.tenants SET status='active' WHERE id='{a}'"),
        (f"UPDATE public.clients SET enabled=false WHERE client_id='{key}'",
         f"UPDATE public.clients SET enabled=true WHERE client_id='{key}'"),
        (f"UPDATE public.applications SET enabled=false WHERE tenant_id='{a}' AND id='{app}'",
         f"UPDATE public.applications SET enabled=true WHERE tenant_id='{a}' AND id='{app}'"),
    ):
        writer.query(f"BEGIN; {change};")
        lookup(True)
        writer.query("COMMIT;")
        lookup(False)
        admin.query(undo + ";")
        lookup(True)

    # Wait for the source PK, then prove the permanent key survives commit.
    for commit in (False, True):
        rival = connect()
        waiter = rival.query("SELECT pg_backend_pid();")
        writer.query(f"BEGIN; DELETE FROM public.clients WHERE client_id='{key}';")
        rival.send(insert)
        blocked(admin, waiter, pid)
        lookup(True)
        # An unrelated tenant can still register and resolve another client.
        independent = uuid.uuid4()
        admin.query(f"""INSERT INTO public.clients(tenant_id,app_id,client_id,redirect_uri)
                        VALUES ('{b}','{app}','{independent}','https://independent.test');""")
        router.expect(f"SELECT * FROM routing.resolve_client('{independent}');", f"{b}|{app}")
        writer.query("COMMIT;" if commit else "ROLLBACK;")
        rival.receive("23505")
        lookup(not commit)
        admin.expect(f"""SELECT count(*)=1 FROM public.clients JOIN routing.client_tenants
                         USING(client_id,tenant_id) WHERE tenant_id='{b}' AND client_id='{independent}';""")
        if not commit:
            admin.expect(f"""SELECT count(*)=1 FROM public.clients JOIN routing.client_tenants
                         USING(client_id,tenant_id) WHERE tenant_id='{a}' AND client_id='{key}';""")
    admin.expect(f"""SELECT tenant_id IS NULL AND NOT EXISTS
        (SELECT FROM public.clients WHERE client_id='{key}') FROM routing.client_tenants WHERE client_id='{key}';""")
    reuse = connect()
    reuse.send(insert)
    reuse.receive("23505")
    admin.expect(f"SELECT NOT EXISTS (SELECT FROM public.clients WHERE client_id='{key}');")
    print("PASS routing concurrency")

    # The map read can finish. Only the final scoped query needs this lock.
    key = admin.query(f"SELECT client_id FROM public.clients WHERE tenant_id='{a}' AND enabled LIMIT 1;")
    for interrupt in ("cancel", "deadline"):
        router.query(f"BEGIN; SET LOCAL row_security=off; SET LOCAL app.tenant_id='{b}';")
        router.expect(f"SELECT pg_backend_pid()={router_pid};")
        router.query("SAVEPOINT before_call;")
        writer.query("BEGIN; LOCK public.clients IN ACCESS EXCLUSIVE MODE;")
        if interrupt == "deadline":
            router.query("SET LOCAL statement_timeout='2s';")
        router.send(f"\\set ON_ERROR_STOP off\nSELECT * FROM routing.resolve_client('{key}');\n"
                    "\\echo :SQLSTATE\n\\set ON_ERROR_STOP on")
        blocked(admin, router_pid, pid)
        if interrupt == "cancel":
            admin.expect(f"SELECT pg_cancel_backend({router_pid});")
        result = router.receive().splitlines()
        require(result[-1] == "57014" and not any("|" in line for line in result),
                f"expected {interrupt} without a route")
        writer.query("ROLLBACK;")
        router.query("ROLLBACK TO before_call;")
        router.expect(f"""SELECT current_setting('app.tenant_id')='{b}'
                          AND current_setting('row_security')='off';""")
        router.query("ROLLBACK;")
        router.expect(f"SELECT {clear} AND pg_backend_pid()={router_pid} AND current_setting('row_security')='on';")
        lookup(True)
    print("PASS routing cancellation")


def worker():
    with worker_sessions() as (open_session, admin_password, _):
        administrator = upgrade(open_session)
        print("PASS routing upgrade")
        secret = secrets.token_hex(32)
        require(secret != admin_password, "duplicate credential")
        administrator.query(f"ALTER ROLE {ROUTER} PASSWORD '{secret}';")
        concurrency(open_session, administrator, secret)


if __name__ == "__main__":
    runpy.run_path(str(Path(__file__).with_name("routing_gate.py")))["run_cluster"]("isolated")
