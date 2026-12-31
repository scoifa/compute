# Run and maintain SCOIFA Compute

## Local installation and rehearsal

On Linux, use `nix develop` and `nix build`, then use the three binaries in `result/bin`. Alternatively use `go build -o bin/ ./cmd/...` with Go 1.26. The [process rehearsal](../integration/run.py) shows certificate generation, worker enrollment, job submission, recovery, and local comparison using synthetic data and loopback.

For a foreground-only, opt-in Android ARM64 experiment, see the [Termux prototype](android-termux.md). Android device execution is unverified and the default coordinator remains Linux-only.

## Deploy an approved coordinator

For node-01, prepare the deployment in its private NixOS flake. Keep the existing Discord service independent. Review available memory and storage, and use a permitted compute network ingress. The default listener is loopback. A remote trial requires an authorized HTTPS route and firewall configuration with no path from volunteer devices to SSH, administrative routes beyond credential scope, or the Kubernetes API. Validate current node health before activation. The following configuration uses example file paths.

```nix
# Add a pinned compute input and import inputs.compute.nixosModules.default.
services.scoifa-compute.coordinator = {
  enable = true;
  adminTokenFile = "/run/secrets/compute-admin";
  tlsCertificateFile = "/run/secrets/compute-cert";
  tlsKeyFile = "/run/secrets/compute-key";
};
```

Provision an operator-generated administrator token of at least 26 characters (for example `openssl rand -hex 32`) and a certificate covering the selected HTTPS hostname. Use a trusted issuer or the pilot CA. Put all credential files outside the Nix store and give systemd access to load them. Build the reviewed configuration with `nixos-rebuild build --flake .#node-01` in the private deployment checkout. Activate only in an authorized window. Use `systemctl status scoifa-coordinator` and `journalctl -u scoifa-coordinator -b` locally to check startup. Verify `/healthz` through the intended TLS route.

The module uses a dedicated user, `/var/lib/scoifa-coordinator/state.db`, restart on failure, and CPU and memory ceilings of one core and 192 MiB. The optional Docker archive is `nix build .#coordinatorImage`. It runs as UID 65532. Mount a private writable state directory and read-only credential files and pass the same coordinator flags. Use an approved bind address. The image does not include deployment credentials.

## Enroll a worker and submit

Run `compute --url "$origin" --ca "$ca_file" --token "$admin_file" issue worker`. The JSON contains a principal ID and a one-time token. Issue a separate `submitter` credential in the same way. Move each token into a restrictive file without logging or committing it. Use one worker credential per device. Leave `--ca` out when using normal system trust roots.

Start a worker as the participant, without elevated privileges:

```sh
worker --url "$origin" --ca "$ca_file" --token "$worker_file" \
  --state "$worker_state" --cpu 1 --concurrency 1 --memory 64
compute worker status "$worker_state"
compute worker pause "$worker_state"
compute worker resume "$worker_state"
```

A participant can stop the process or service at any time. For an opt-in daily working window, see [worker schedules](worker-schedules.md). Pause is offline-capable and persists across restart. Remove only the worker's local state and credential when uninstalling, and ask the operator to revoke the enrollment. The worker opt-in is starting the process or explicitly enabling the NixOS unit. No hidden auto-enrollment occurs.

For hard unit limits, import the same NixOS module on a commissioned worker and set `services.scoifa-compute.worker` with `enable = true`, `url`, `tokenFile`, optional `caFile`, `cpu`, `concurrency`, and `memoryMiB`. The service is `scoifa-worker` and its control directory is `/var/lib/scoifa-worker`. Service control requires permissions on that machine. Standalone learners can start and stop their own process directly.

Use the submitter credential for job operations:

```sh
run_compute() { compute --url "$origin" --ca "$ca_file" --token "$submitter_file" "$@"; }
run_compute submit --width 1024 --height 768 --iterations 2048 --rows 32
run_compute jobs
run_compute status "$job_id"
run_compute watch --interval 1s "$job_id"
run_compute download "$job_id" result.png
```

Use `cancel JOB` to stop an active job and `delete JOB` to remove a terminal job from the database. The CLI emits JSON for results and progress. A separate `reader` credential can query aggregated `metrics`. `nodes` is operator-only. The [Shaky status rehearsal](shaky-status.md) exercises an aggregate-only reader surface, failures and credential rotation locally before requesting a guild trial. Use `revoke PRINCIPAL_ID` with an administrator credential before replacing a worker secret. Restart that worker with the replacement token.

## Recovery, upgrade and rollback

1. Use the SQLite shell with an approved local account to make an online backup into a new private file. Run `sqlite3 "$database" ".backup '$backup'"`, then `sqlite3 "$backup" 'PRAGMA integrity_check;'`. Protect the backup as operator data.
2. Before upgrades, back up SQLite and retain the reviewed flake lock and prior node generation. Plan worker interruption and check for active jobs. Evaluate and build the pinned change on AMD64 or ARM64 before activating it.
3. Stop the coordinator before restoring or replacing the database. Retain the old database and any journal or WAL files privately. Restore the verified snapshot to an empty destination with the proper service ownership and mode. While the service is still stopped, invalidate restored live leases with `sqlite3 "$database" "UPDATE tiles SET expires=0 WHERE state IN ('leased','running');"`. The startup sweep will recover eligible work. Before reopening worker ingress, reapply revocations and deletions that occurred after the snapshot, or replace the affected credentials.
4. After restarting, check TLS health, aggregate metrics and known synthetic job state. If rolling the NixOS generation back, restore a schema-compatible database when needed. Review results and consent changes between the backup and the rollback before restoring. Host rollback alone does not rewind SQLite or restore revoked credentials.

| Symptom | Check |
| --- | --- |
| TLS verification fails | Verify hostname, certificate validity, host clock and CA selection. |
| Worker cannot enroll | Check credential scope, revocation, worker state path and local settings. |
| Jobs stay active with queued tiles | Check availability and heartbeat age with the operator node list, then check local pause and limits. |
| Results get HTTP 409 | The attempt was replaced, cancelled or expired, or its result was already accepted with different bytes. Check the job status. |
| Submission reports active queue full | Wait for active jobs to finish or cancel one of your active jobs before retrying. |
| Submission reports retained job history full | Delete your terminal jobs with `compute delete JOB`. If you have none, ask the operator to review retention with other owners; you cannot inspect or delete their history. |
| Unit repeatedly restarts | Check credentials, journal, disk space, and the unit memory ceiling. Keep raw logs private. |

## Watch a submitted job

`compute watch [--interval 1s] JOB` polls the owner-scoped status route and emits
newline-delimited JSON events. A `progress` event contains the current job;
unchanged observations are suppressed. `unavailable` means the latest poll
failed, and contains only the retry delay, never a fabricated progress value.
It retries transport failures, HTTP 429 and server errors up to three consecutive
failures; a successful poll resets that limit and re-emits current progress.
Other HTTP errors and invalid responses stop immediately. The interval must be
100ms–1m. Put watch flags before the job ID.

Completion exits successfully. Failed or cancelled jobs emit their final progress
and exit with an error. Ctrl-C cancels polling and in-flight requests cleanly;
it does not cancel the remote job. Use `compute cancel JOB` for that action.
