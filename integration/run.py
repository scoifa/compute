#!/usr/bin/env python3
"""Run a local HTTPS process rehearsal and a same-host render comparison."""

import argparse
import base64
from contextlib import closing
import hashlib
import http.client
import json
import os
import platform
from pathlib import Path
import secrets
import signal
import socket
import sqlite3
import ssl
import statistics
import subprocess
import tempfile
import time
from urllib.parse import urlsplit


SPEC = ["--width", "1024", "--height", "1024", "--iterations", "4096", "--rows", "32"]


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def until(predicate, timeout=30):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        result = predicate()
        if result:
            return result
        time.sleep(0.01)
    raise RuntimeError(f"timed out awaiting {predicate.__name__}")


class Rehearsal:
    def __init__(self, binaries, directory):
        self.binaries = binaries
        self.directory = directory
        self.children = []
        self.db = self.path("compute.db")
        self.admin = self.path("admin.token")
        self.cert = self.path("localhost.crt")
        self.key = self.path("localhost.key")
        self.admin.write_text(secrets.token_urlsafe(32))
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            self.port = listener.getsockname()[1]
        self.url = f"https://localhost:{self.port}"
        self.run(
            "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
            "-subj", "/CN=localhost", "-addext", "subjectAltName=DNS:localhost",
            "-keyout", self.key, "-out", self.cert,
        )
        self.tls = ssl.create_default_context(cafile=self.cert)

    def path(self, name):
        return self.directory / name

    @staticmethod
    def run(*args):
        result = subprocess.run(args, capture_output=True, text=True, timeout=60)
        if result.returncode:
            # Commands use token file paths. Credential responses are never printed.
            raise RuntimeError(f"{Path(args[0]).name} failed: {result.stderr.strip()}")
        return result.stdout

    def child(self, label, binary, *args):
        with self.path(label + ".log").open("ab") as log:
            proc = subprocess.Popen([self.binaries / binary, *args], stdout=log, stderr=log)
        self.children.append(proc)
        return proc

    def api(self, method, path, token=None, body=None, connection=None):
        if connection is None:
            parts = urlsplit(self.url)
            with closing(http.client.HTTPSConnection(parts.hostname, parts.port, context=self.tls, timeout=3)) as conn:
                return self.api(method, path, token, body, conn)
        headers = {}
        if token is not None:
            headers["Authorization"] = "Bearer " + token.read_text().strip()
        if body is not None:
            headers["Content-Type"] = "application/json"
            body = json.dumps(body)
        connection.request(method, path, body, headers)
        response = connection.getresponse()
        return response.status, response.read()

    def coordinator(self):
        proc = self.child(
            "coordinator", "coordinator", "--listen", f"127.0.0.1:{self.port}",
            "--db", self.db, "--admin-token", self.admin, "--cert", self.cert,
            "--key", self.key, "--lease", "2s",
        )

        def healthy():
            require(proc.poll() is None, "coordinator exited during startup")
            try:
                status, _ = self.api("GET", "/healthz")
                return status == 200
            except OSError:
                return False

        until(healthy)
        return proc

    def cli(self, token, *args):
        return self.run(
            self.binaries / "compute", "--url", self.url, "--ca", self.cert,
            "--token", token, *args,
        )

    def enroll(self, label, role):
        credential = json.loads(self.cli(self.admin, "issue", role))
        token = self.path(label + ".token")
        token.write_text(credential["token"])
        return credential["id"], token

    def worker(self, label, token):
        return self.child(
            label, "worker", "--url", self.url, "--ca", self.cert, "--token", token,
            "--state", self.path(label), "--cpu", "1", "--concurrency", "1",
            "--memory", "64", "--poll", "100ms",
        )

    def control(self, action, name):
        return self.run(self.binaries / "compute", "worker", action, self.path(name))

    def query(self, statement, args):
        with closing(sqlite3.connect(self.db, timeout=3)) as connection:
            return connection.execute(statement, args).fetchall()

    def status(self, token, job):
        status, raw = self.api("GET", "/v1/jobs/" + job, token)
        require(status == 200, f"job status returned HTTP {status}")
        return json.loads(raw)

    def completed(self, token, job):
        previous = None

        def job_completed():
            nonlocal previous
            status = self.status(token, job)
            done = status["done"]
            if previous is None or done == status["tiles"] or done >= previous + 8:
                print(f"  {done}/{status['tiles']} tiles, {status['attempts']} attempts", flush=True)
                previous = done
            require(status["state"] not in ("cancelled", "failed"), "job did not complete")
            return status if status["state"] == "completed" else None

        return until(job_completed)

    def distribution(self, job):
        return dict(self.query(
            "SELECT worker,count(*) FROM tiles WHERE job=? AND state='completed' GROUP BY worker", (job,),
        ))

    def attach(self, workers, available=True):
        def enrolled_workers():
            nodes = json.loads(self.cli(self.admin, "nodes"))
            seen = {node["id"] for node in nodes if node["available"] == available}
            return workers <= seen

        until(enrolled_workers)

    def dispatch_latency(self, submitter, worker):
        spec = {"kind": "mandelbrot-v1", "width": 16, "height": 16, "iterations": 1, "rows": 16}
        heartbeat = {
            "os": "linux", "arch": {"x86_64": "amd64", "aarch64": "arm64"}[platform.machine()],
            "slots": 1, "memory_mib": 64, "available": True, "active": [],
        }
        pixels = {"pixels": base64.b64encode(bytes(16 * 16)).decode("ascii")}
        samples = []
        with closing(http.client.HTTPSConnection("localhost", self.port, context=self.tls, timeout=3)) as conn:
            for i in range(21):
                status, data = self.api("POST", "/v1/jobs", submitter, spec, conn)
                require(status == 201, "dispatch sample submission failed")
                job = json.loads(data)["id"]
                began = time.monotonic()
                status, data = self.api("POST", "/v1/work/sync", worker, heartbeat, conn)
                elapsed = 1000 * (time.monotonic() - began)
                require(status == 200, "sample lease request failed")
                assignment, = json.loads(data)["assignments"]
                require(assignment["job"] == job, "sample leased an unexpected job")
                path = "/v1/work/attempts/" + assignment["attempt"]
                require(self.api("PUT", path, worker, pixels, conn)[0] == 204, "sample completion failed")
                require(self.api("DELETE", "/v1/jobs/" + job, submitter, connection=conn)[0] == 204,
                        "sample cleanup failed")
                if i:  # Exclude the first round.
                    samples.append(elapsed)
        return round(statistics.median(samples), 3)

    def interrupted_tile(self, job, victim, proc):
        def stop_during_lease():
            leases = self.query(
                "SELECT start,end,attempt FROM tiles WHERE job=? AND worker=? AND state='running'",
                (job, victim),
            )
            if not leases:
                return None
            proc.send_signal(signal.SIGSTOP)
            # Wait for the kernel to report the stop before examining the lease.
            pid, status = os.waitpid(proc.pid, os.WUNTRACED)
            require(pid == proc.pid and os.WIFSTOPPED(status), "worker failed to stop")
            # Give an upload already in flight time to commit before selecting the victim attempt.
            time.sleep(0.1)
            after = self.query(
                "SELECT start,end,attempt FROM tiles WHERE job=? AND worker=? AND state='running'",
                (job, victim),
            )
            if after and after == leases:
                return after[0]
            proc.send_signal(signal.SIGCONT)
            return None

        return until(stop_during_lease, timeout=10)

    def exercise(self):
        coordinator = self.coordinator()
        first, first_token = self.enroll("first", "worker")
        second, second_token = self.enroll("second", "worker")
        _, submitter = self.enroll("submitter", "submitter")
        _, other_submitter = self.enroll("other-submitter", "submitter")
        _, reader = self.enroll("reader", "reader")
        latency = self.dispatch_latency(submitter, first_token)
        worker_one = self.worker("first", first_token)
        self.worker("second", second_token)
        self.attach({first, second})
        require(self.api("GET", "/v1/nodes")[0] == 401, "anonymous request was allowed")
        require(self.api("GET", "/v1/nodes", first_token)[0] == 403, "worker could inspect registry")
        require(self.api("GET", "/v1/metrics", reader)[0] == 200, "reader cannot see aggregate metrics")
        require(self.api("POST", "/v1/jobs", submitter, {"kind": "unapproved"})[0] == 400, "invalid job was accepted")

        print("Two-worker run", flush=True)
        start = time.monotonic()
        job = json.loads(self.cli(submitter, "submit", *SPEC))["id"]
        self.completed(submitter, job)
        output = self.path("distributed.png")
        self.cli(submitter, "download", job, output)
        distributed = time.monotonic() - start
        distribution = self.distribution(job)
        require(set(distribution) == {first, second}, "both processes did not complete tiles")
        require(self.api("GET", "/v1/jobs/" + job, other_submitter)[0] == 404, "job visible to another submitter")

        print("Interrupted run", flush=True)
        self.control("pause", "second")
        require(json.loads(self.control("status", "second"))["paused"], "local pause was not recorded")
        self.attach({second}, available=False)
        start = time.monotonic()
        failure_job = json.loads(self.cli(submitter, "submit", *SPEC))["id"]
        y0, y1, stale_attempt = self.interrupted_tile(failure_job, first, worker_one)
        worker_one.kill()
        worker_one.wait(timeout=5)

        # Restart with the same credentials and DB while the lease is outstanding.
        coordinator.terminate()
        require(coordinator.wait(timeout=7) == 0, "coordinator shutdown failed")
        self.coordinator()
        require(self.status(submitter, job)["state"] == "completed", "completed history lost on restart")
        self.status(submitter, failure_job)
        self.control("resume", "second")
        recovered = self.completed(submitter, failure_job)
        require(recovered["attempts"] > recovered["tiles"], "no interrupted tile was retried")
        retried = self.query(
            "SELECT worker,attempt,tries,pixels FROM tiles WHERE job=? AND start=?", (failure_job, y0),
        )
        require(len(retried) == 1, "interrupted tile disappeared")
        winning_worker, winning_attempt, tries, pixels = retried[0]
        require(winning_worker == second and winning_attempt != stale_attempt and tries >= 2,
                "interrupted tile was not completed by the surviving worker")
        stale_path = "/v1/work/attempts/" + stale_attempt
        winning_path = "/v1/work/attempts/" + winning_attempt
        payload = {"pixels": base64.b64encode(pixels).decode("ascii")}
        require(len(pixels) == (y1-y0)*1024, "unexpected recovered tile size")
        require(self.api("PUT", stale_path, first_token, payload)[0] == 409, "stale result accepted")
        require(self.api("PUT", winning_path, second_token, payload)[0] == 204, "identical retry should be idempotent")
        changed = bytes([1 - min(pixels[0], 1)]) + pixels[1:]
        require(self.api("PUT", winning_path, second_token, {"pixels": base64.b64encode(changed).decode("ascii")})[0] == 409,
                "different retry overwrote accepted result")
        require(self.status(submitter, failure_job) == recovered, "duplicate changed task accounting")
        recovered_output = self.path("recovered.png")
        self.cli(submitter, "download", failure_job, recovered_output)
        recovery = time.monotonic() - start

        local_output = self.path("local.png")
        previous = os.environ.get("GOMAXPROCS")
        os.environ["GOMAXPROCS"] = "1"
        try:
            start = time.monotonic()
            self.run(self.binaries / "compute", "local", *SPEC, local_output)
            local = time.monotonic() - start
        finally:
            if previous is None:
                del os.environ["GOMAXPROCS"]
            else:
                os.environ["GOMAXPROCS"] = previous
        local_bytes = local_output.read_bytes()
        require(output.read_bytes() == recovered_output.read_bytes() == local_bytes, "image outputs differed")
        return {
            "workload": "Mandelbrot 1024x1024, 4096 iterations, 32 tiles",
            "tiles_per_worker": [distribution[first], distribution[second]],
            "recovered_tile_start": y0,
            "recovered_job_attempts": recovered["attempts"],
            "png_sha256": hashlib.sha256(local_bytes).hexdigest(),
            "seconds_submit_to_download_two_workers": round(distributed, 3),
            "seconds_submit_to_download_with_worker_loss_and_restart": round(recovery, 3),
            "seconds_local_one_process": round(local, 3),
            "median_authenticated_tile_lease_round_trip_ms": latency,
        }

    def close(self):
        for proc in reversed(self.children):
            if proc.poll() is None:
                proc.kill()
                proc.wait(timeout=5)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bin-dir", type=Path, required=True, help="folder containing coordinator, worker and compute")
    args = parser.parse_args()
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="scoifa-rehearsal-") as directory:
        rehearsal = Rehearsal(args.bin_dir.resolve(), Path(directory))
        try:
            print(json.dumps(rehearsal.exercise(), indent=2))
        finally:
            rehearsal.close()


if __name__ == "__main__":
    main()
