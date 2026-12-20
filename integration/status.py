#!/usr/bin/env python3
"""Rehearse Shaky's proposed aggregate-only status surface over local HTTPS."""

import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import subprocess
import tempfile

from run import Rehearsal, require


FIELDS = {"workers_available", "jobs_active", "tiles_queued", "tiles_running", "observed_at"}
UNAVAILABLE = "Compute status unavailable. Try again later."


def command(rehearsal, token):
    # A Discord adapter must use the same failure rule: never substitute zeros
    # or reuse an earlier healthy result when the source cannot be read.
    try:
        result = subprocess.run(
            [rehearsal.binaries / "compute", "--url", rehearsal.url, "--ca", rehearsal.cert,
             "--token", token, "metrics"],
            capture_output=True, text=True, timeout=5,
        )
    except (OSError, subprocess.TimeoutExpired):
        return UNAVAILABLE
    if result.returncode:
        require(not result.stdout, "failed metrics command emitted a success document")
        return UNAVAILABLE
    return render(result.stdout)


def render(raw):
    try:
        metrics = json.loads(raw)
        if not isinstance(metrics, dict) or set(metrics) != FIELDS:
            return UNAVAILABLE
        for field in FIELDS - {"observed_at"}:
            if type(metrics[field]) is not int or metrics[field] < 0:
                return UNAVAILABLE
        observed = datetime.fromisoformat(metrics["observed_at"].replace("Z", "+00:00"))
        if observed.tzinfo is None or observed.utcoffset().total_seconds() != 0:
            return UNAVAILABLE
        if abs((datetime.now(timezone.utc) - observed).total_seconds()) >= 5:
            return UNAVAILABLE
    except (ValueError, TypeError, AttributeError, OverflowError):
        return UNAVAILABLE
    return (
        f"Compute: {metrics['workers_available']} available workers; "
        f"{metrics['jobs_active']} active jobs; {metrics['tiles_queued']} queued tiles; "
        f"{metrics['tiles_running']} running tiles. Observed {metrics['observed_at']}."
    )


def exercise(rehearsal):
    coordinator = rehearsal.coordinator()
    reader_id, reader = rehearsal.enroll("shaky-reader", "reader")
    for method, path, body in (
        ("GET", "/v1/nodes", None),
        ("GET", "/v1/jobs", None),
        ("POST", "/v1/jobs", {}),
        ("POST", "/v1/credentials", {"role": "worker"}),
        ("DELETE", "/v1/credentials/" + reader_id, None),
        ("POST", "/v1/work/sync", {}),
        ("PUT", "/v1/work/attempts/" + "A" * 26, {}),
    ):
        require(rehearsal.api(method, path, reader, body)[0] == 403,
                "reader could access a privileged route")
    empty = command(rehearsal, reader)
    require(empty != UNAVAILABLE, "healthy empty coordinator reported unavailable")
    _, submitter = rehearsal.enroll("synthetic-submitter", "submitter")
    rehearsal.cli(submitter, "submit", "--width", "16", "--height", "16",
                  "--iterations", "8", "--rows", "16")
    active = command(rehearsal, reader)
    require("1 active jobs; 1 queued tiles" in active, "status lost nonzero work")
    rehearsal.cli(rehearsal.admin, "revoke", reader_id)
    revoked = command(rehearsal, reader)
    require(revoked == UNAVAILABLE, "revoked credential reported a healthy service")
    require(rehearsal.api("GET", "/healthz")[0] == 200, "revocation stopped the coordinator")
    _, replacement = rehearsal.enroll("replacement-reader", "reader")
    require(command(rehearsal, replacement) != UNAVAILABLE, "replacement credential failed")
    coordinator.terminate()
    require(coordinator.wait(timeout=7) == 0, "coordinator shutdown failed")
    stopped = command(rehearsal, replacement)
    require(stopped == UNAVAILABLE, "unreachable source reported healthy")
    return {"surface": "/compute status (local rehearsal only)", "empty": empty,
            "active": active, "revoked": revoked, "unreachable": stopped,
            "reader_scope_checks": "passed"}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bin-dir", type=Path, required=True)
    args = parser.parse_args()
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="scoifa-status-") as directory:
        rehearsal = Rehearsal(args.bin_dir.resolve(), Path(directory))
        try:
            print(json.dumps(exercise(rehearsal), indent=2))
        finally:
            rehearsal.close()


if __name__ == "__main__":
    main()
