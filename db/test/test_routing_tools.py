"""Offline checks for routing CI evidence and temporary cluster safety."""
import contextlib
import io
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import Mock, mock_open, patch

HERE = Path(__file__).resolve().parent
GATE = HERE / "routing_gate.py"
gate = runpy.run_path(str(GATE))
harness = runpy.run_path(str(HERE / "routing_isolated.py"))


class EvidenceTests(unittest.TestCase):
    def test_missing_skipped_contradictory_and_failed(self):
        groups = gate["EXPECTED"]
        self.assertEqual(sum(map(len, groups.values())), 8)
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
        self.root = Path(tempfile.gettempdir()).resolve() / "authdock-routing-mock"

    @patch("shutil.rmtree")
    @patch.object(Path, "exists", return_value=False)
    def test_close_all_sessions(self, exists, remove):
        first, last = Mock(), Mock()
        first.close.side_effect = OSError()
        with self.assertRaisesRegex(RuntimeError, "session cleanup"):
            harness["cleanup"](self.root, [first, last], Mock())
        last.close.assert_called_once()
        remove.assert_called_once_with(self.root)

    @patch("shutil.rmtree")
    @patch.object(Path, "exists", return_value=True)
    def test_refuse_unverified_stop_and_live_removal(self, exists, remove):
        tool = Mock(side_effect=RuntimeError("shutdown failed"))
        with patch.object(Path, "read_text", return_value="1\nunrelated\n"):
            with self.assertRaisesRegex(RuntimeError, "postmaster"):
                harness["cleanup"](self.root, [], tool)
        tool.assert_not_called()
        with patch.object(Path, "read_text", return_value=f"1\n{self.root / 'data'}\n"):
            with self.assertRaisesRegex(RuntimeError, "shutdown failed"):
                harness["cleanup"](self.root, [], tool)
        with self.assertRaisesRegex(RuntimeError, "cleanup path"):
            harness["cleanup"](self.root.parent / "other", [], tool)
        remove.assert_not_called()

    @patch("shutil.rmtree")
    @patch.object(Path, "exists", return_value=False)
    def test_uncertain_start_does_not_remove(self, exists, remove):
        with self.assertRaisesRegex(RuntimeError, "startup incomplete"):
            harness["cleanup"](self.root, [], Mock(), startup_uncertain=True)
        remove.assert_not_called()

    @patch("shutil.rmtree")
    @patch("tempfile.mkdtemp")
    @patch.object(Path, "write_text")
    @patch.object(Path, "unlink")
    @patch.object(Path, "open", new_callable=mock_open)
    @patch.object(Path, "exists", return_value=False)
    @patch("subprocess.run")
    def test_server_start_failure(self, run, exists, opened, unlink, write, make, remove):
        make.return_value = str(self.root)
        run.side_effect = [Mock(returncode=0), Mock(returncode=1)]
        with self.assertRaisesRegex(RuntimeError, "startup incomplete"):
            with harness["cluster"]():
                self.fail("unexpected startup")
        self.assertEqual(run.call_count, 2)
        remove.assert_not_called()

    @patch("shutil.rmtree")
    @patch("tempfile.mkdtemp")
    @patch.object(Path, "write_text")
    @patch.object(Path, "exists", return_value=False)
    @patch("subprocess.run")
    def test_init_failure_never_passes(self, run, exists, write, make, remove):
        make.return_value = str(self.root)
        run.return_value.returncode = 1
        out = io.StringIO()
        with contextlib.redirect_stdout(out), self.assertRaisesRegex(RuntimeError, "initdb failed"):
            with harness["cluster"]():
                self.fail("unexpected cluster")
        self.assertEqual(out.getvalue(), "")
        remove.assert_called_once_with(self.root)


if __name__ == "__main__":
    unittest.main()
