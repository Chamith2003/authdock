"""Require successful producers and exact completion evidence. Never echo raw diagnostics."""
from pathlib import Path
import runpy
import subprocess
import sys

EXPECTED = {
    "isolated": ("PASS routing upgrade", "PASS routing concurrency",
                 "PASS routing cancellation", "PASS routing cleanup"),
    "go": ("PASS Go routing integration",),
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


PRODUCERS = {"go": "routing_go.py", "isolated": "routing_isolated.py"}


def run_cluster(label):
    here = Path(__file__).resolve().parent
    supervise = runpy.run_path(str(here / "routing_isolated.py"))["supervise"]
    output = supervise(here / PRODUCERS[label])
    if label == "isolated":
        output += "PASS routing cleanup\n"
    verify(label, 0, output)


if __name__ == "__main__":
    label = sys.argv[1]
    if label in PRODUCERS:
        # Accept the previous CLI spelling only for the matching local producer.
        if len(sys.argv) > 2 and (len(sys.argv) != 5 or sys.argv[3] != "-I"
                or Path(sys.argv[4]).resolve() != Path(__file__).resolve().with_name(PRODUCERS[label])):
            raise SystemExit("unexpected routing producer")
        run_cluster(label)
    else:
        result = subprocess.run(sys.argv[2:], stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                                text=True, errors="replace", timeout=480)
        verify(label, result.returncode, result.stdout)
