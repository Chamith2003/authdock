"""Require successful producers and exact completion evidence. Never echo raw diagnostics."""
import subprocess
import sys

EXPECTED = {
    "isolated": ("PASS routing upgrade", "PASS routing concurrency",
                 "PASS routing cancellation", "PASS routing cleanup"),
    "session": ("PASS router session",),
    "privileges": ("PASS routing privileges",),
    "lifecycle": ("PASS routing lifecycle",),
    "credentials": ("PASS: six-role password validation, early rejection and cleanup",),
}


def verify(group, status, output):
    lines = tuple(line.strip() for line in output.splitlines() if line.strip())
    if status or lines != EXPECTED[group]:
        raise SystemExit(f"{group} verification failed (exit {status}, check completion markers)")
    print(*lines, sep="\n")


if __name__ == "__main__":
    label = sys.argv[1]
    # Capture both channels so SKIP cannot hide on stderr or alongside PASS.
    result = subprocess.run(sys.argv[2:], stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                            text=True, errors="replace", timeout=300)
    verify(label, result.returncode, result.stdout)
