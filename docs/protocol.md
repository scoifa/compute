# Compute protocol v1

Use a verified HTTPS origin, with a private CA file for an approved test deployment if needed. Requests carry a credential in the Authorization header. Role grants are issued per principal. All request and response bodies are JSON except empty successful responses.

| Scope | Request | Effect |
| --- | --- | --- |
| Unauthenticated | `GET /healthz`, `HEAD /healthz` | Basic database readiness. |
| Administrator | `POST /v1/credentials`, `DELETE /v1/credentials/{id}` | Issue a worker, submitter or aggregate-reader credential, or revoke it. Issue returns the secret once. |
| Administrator | `GET /v1/nodes` | Worker identifiers, architecture, capacity, availability and last heartbeat. |
| Administrator or reader | `GET /v1/metrics` | Aggregate available workers, active jobs, queued and leased/running tiles, and coordinator observation time (`observed_at`, UTC RFC 3339). |
| Worker | `POST /v1/work/sync` | Register capabilities and availability, renew only listed valid attempts, release omitted attempts, and claim available slots. |
| Worker | `PUT /v1/work/attempts/{id}` | Submit raw grayscale tile bytes encoded as JSON base64. The server checks identity, attempt, deadline, job state and pixel shape. |
| Submitter | `POST /v1/jobs`, `GET /v1/jobs`, `GET /v1/jobs/{id}` | Submit a bounded Mandelbrot spec and see that principal's history. |
| Submitter | `POST /v1/jobs/{id}/cancel`, `DELETE /v1/jobs/{id}` | Cancel an active job or remove a terminal job from that principal's history. |
| Submitter | `GET /v1/jobs/{id}/result` | Fetch the completed pixel buffer and spec. The CLI encodes PNG locally. |

`GET /healthz` returns only `{"status":"ok"}` with HTTP 200 when the datastore is available, or HTTP 503 when it is unavailable. `HEAD` has the same status and no response body. Both are unauthenticated and send `Cache-Control: no-store`; metrics and node details still require credentials.

The reader metrics response contains exactly `workers_available`, `jobs_active`, `tiles_queued`, `tiles_running` and `observed_at`. Availability uses the coordinator clock: a worker is available only while its last heartbeat is strictly newer than one lease ago and it is neither paused nor revoked. The timestamp records observation time, not a guarantee about later service availability.

Each workload is a rectangular image split into aligned row intervals. Version 1 defines coordinates and iterations with signed fixed-point arithmetic for consistent pixel values across CPU architectures. A slot represents one CPU tile budget on Linux AMD64 or ARM64. Claims rotate between jobs by last dispatch sequence. The MVP has global active and retained job caps, with fairness per job. Per-student quotas are future policy.

A disposable coordinator explicitly started with `--experimental-android-arm64` also accepts a native Android ARM64 worker with exactly one slot for the [unverified Termux prototype](android-termux.md). All other platform restrictions remain in place.

```text
queued -> leased -> running -> completed
             |         |
             +---------+-> queued, or failed at the attempt limit
queued / leased / running -> cancelled
```

A worker can finish a tile before its next heartbeat, so `leased` can also go directly to `completed`. Granting a lease increments the attempt count and binds a fresh attempt identifier to the authenticated worker. The coordinator clock owns expiry. Heartbeats renew short leases only up to a 60-second hard attempt deadline. A local worker keeps its own conservative lease watchdog and stops work on failed heartbeats, local pause, or hard timeout. Explicit pause releases attempts on the next successful heartbeat. Power loss or a disconnected worker recovers through expiry. Each tile has at most four attempts. A terminal tile failure fails its job and cancels unfinished siblings.

SQLite serializes the result, expiry and cancellation decisions. Completed results are immutable. Re-sending the same bytes for the same accepted attempt is acknowledged, and different bytes, another worker, or an expired attempt are rejected. A result that arrives before a committed cancellation may win the race. Computing a tile more than once can happen after interruption. Only one attempt contributes to the stored image.

On restart, the coordinator opens the same database and sweeps expired leases. Unexpired leases can still be renewed or completed by their owner, subject to the original deadline. Keep clock synchronization working on the coordinator. Hard preemption currently restarts a tile. The renderer uses small independent tiles as its recovery unit.

Invalid requests return HTTP 400, missing and inactive credentials return 401 or 403, missing owner-visible resources return 404, and state or lease conflicts return 409. Queue and history limits both return 429 with distinct actionable errors: `active queue full` means retry after active jobs finish; `retained job history full` means delete your terminal history or contact the operator. If both limits are reached, the active-queue error takes precedence. These global diagnostics expose no other owner's job identifiers, counts or state. Clients must not treat a lost submission response as proof a job was never created. Use `compute jobs` before submitting again.
