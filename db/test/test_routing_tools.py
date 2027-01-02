"""Offline checks for routing CI evidence and temporary cluster safety."""
import contextlib
import io
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import time
import shutil
import unittest
from unittest.mock import Mock, patch

HERE = Path(__file__).resolve().parent
GATE = HERE / "routing_gate.py"
gate = runpy.run_path(str(GATE))
harness = runpy.run_path(str(HERE / "routing_isolated.py"))


class EvidenceTests(unittest.TestCase):
    def test_missing_skipped_contradictory_and_failed(self):
        groups = gate["EXPECTED"]
        self.assertEqual(sum(map(len, groups.values())), 9)
        for name, markers in groups.items():
            output = "\n".join(markers)
            with self.subTest(name=name), contextlib.redirect_stdout(io.StringIO()):
                gate["verify"](name, 0, output)
                with self.assertRaises(SystemExit):
                    gate["verify"](name, 1, output)
                for marker in markers:
                    for bad in ("", "SKIP " + marker, marker + "\nSKIP " + marker):
                        with self.subTest(marker=marker, replacement=bad), self.assertRaises(SystemExit):
                            gate["verify"](name, 0, output.replace(marker, bad))

    def test_isolated_go_evidence(self):
        go = runpy.run_path(str(HERE / "routing_go.py"))
        names = ["TestRouting"] + ["TestRouting/" + name for name in go["CASES"]]
        self.assertEqual(len(names), 12)
        passes = ["--- PASS: " + name + " (0.01s)" for name in names]

        def verify(lines, status=0, complete=True):
            results = go["GoResults"]()
            for line in lines:
                results.accept(line)
            results.verify(status, complete)

        good = passes + ["PASS"]
        verify(good)
        for lines in ([], passes, good[1:], [passes[0]] + good, good + ["PASS"],
                      ["--- SKIP: TestRouting"] + good, ["--- FAIL: TestRouting"] + good):
            with self.assertRaises(RuntimeError):
                verify(lines)
        for status, complete in ((1, True), (0, False)):
            with self.assertRaises(RuntimeError):
                verify(good, status, complete)

    def test_real_producer_exit_and_stderr(self):
        producer = "print('PASS router session')"
        for suffix, success in [("", True), ("; raise SystemExit(2)", False),
                                ("; import sys; print('SKIP', file=sys.stderr)", False)]:
            result = subprocess.run([sys.executable, "-I", str(GATE), "session",
                                     sys.executable, "-I", "-c", producer + suffix],
                                    capture_output=True, timeout=15)
            self.assertEqual(result.returncode == 0, success)


class ClusterTests(unittest.TestCase):
    @patch("socket.socket")
    def test_port_selection(self, socket):
        listener = socket.return_value.__enter__.return_value
        listener.bind.side_effect = [OSError(), None, None, None, None]
        listener.getsockname.side_effect = [("127.0.0.1", p) for p in (5432, 55432, 55433, 49158)]
        self.assertEqual(harness["temporary_port"](), 49158)
        listener.bind.side_effect = OSError()
        with self.assertRaises(RuntimeError):
            harness["temporary_port"]()

    def setUp(self):
        self.owner = harness["OwnedCluster"]()
        self.addCleanup(shutil.rmtree, self.owner.root, ignore_errors=True)
        self.scope = harness["supervise"].__globals__

    def test_close_all_sessions(self):
        first, last = Mock(), Mock()
        first.close.side_effect = RuntimeError()
        with self.assertRaisesRegex(RuntimeError, "session cleanup"):
            harness["close_sessions"]([first, last])
        last.close.assert_called_once()

    def test_unverified_directory(self):
        self.owner.original = self.owner.original[::-1]
        with self.assertRaisesRegex(RuntimeError, "unverified"):
            self.owner.cleanup(Mock())
        self.assertTrue(self.owner.data.exists())

    def test_interrupted_start_preserved(self):
        with patch.dict(self.scope, OwnedCluster=lambda: self.owner), patch("subprocess.run") as run:
            run.side_effect = [Mock(returncode=0), Mock(returncode=1)]
            with self.assertRaisesRegex(RuntimeError, "cleanup unconfirmed"):
                with harness["cluster"]():
                    self.fail("unexpected startup")
            self.assertEqual(run.call_count, 2)
            self.assertTrue(self.owner.data.exists())

    def test_init_failure_never_passes(self):
        with patch.dict(self.scope, OwnedCluster=lambda: self.owner), patch("subprocess.run") as run:
            run.return_value.returncode = 1
            with self.assertRaisesRegex(RuntimeError, "initdb failed"):
                with harness["cluster"]():
                    self.fail("unexpected startup")
            self.assertFalse(self.owner.root.exists())

    def test_identity_stop_and_shutdown_proof(self):
        owner = self.owner
        owner.started, owner.system, owner.stamp = True, 17, (1, 2)
        pid = owner.data / "postmaster.pid"
        pid.write_text(f"1\n{owner.data}\n2\n{owner.port}\n", encoding="utf-8")
        stop = Mock()
        with patch.dict(self.scope, Session=Mock(), identity=Mock(return_value=23)):
            with self.assertRaisesRegex(RuntimeError, "cluster changed"):
                owner.cleanup(stop)
            stop.assert_not_called()
        with patch.dict(self.scope, Session=Mock(), identity=Mock(return_value=17)):
            with self.assertRaisesRegex(RuntimeError, "shutdown unconfirmed"):
                owner.cleanup(stop)
            self.assertTrue(owner.root.exists())
            stop.side_effect = lambda *args, **kwargs: pid.unlink(missing_ok=True)
            owner.cleanup(stop)
            self.assertFalse(owner.root.exists())

    def test_deadline(self):
        with patch.dict(self.scope, DEADLINE=time.monotonic() - 1):
            with self.assertRaisesRegex(RuntimeError, "deadline"):
                harness["remaining"](25)

    def test_supervisor_survives_timeout_and_abnormal_exit(self):
        for program in ("import time; time.sleep(10)", "raise SystemExit(2)"):
            cleanup = Mock()

            @contextlib.contextmanager
            def fake_cluster():
                try:
                    yield Mock(return_value=Mock(query=Mock(return_value="49158"))), "synthetic"
                finally:
                    cleanup()

            with tempfile.TemporaryDirectory() as tmp:
                script = Path(tmp) / "test_worker.py"
                script.write_text("def worker():\n    " + program + "\n", encoding="utf-8")
                with patch.dict(self.scope, cluster=fake_cluster, identity=Mock(return_value=1)):
                    with self.assertRaisesRegex(RuntimeError, "worker"):
                        harness["supervise"](script, budget=0.5, grace=0.5)
                cleanup.assert_called_once()


if __name__ == "__main__":
    unittest.main()
