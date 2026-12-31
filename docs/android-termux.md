# Experimental Android ARM64 worker through Termux

Status: prototype, **Android execution unverified**. The native worker and CLI
cross-build on Linux as Android ARM64 executables. Linux tests simulate an
Android heartbeat alongside a Linux worker; they do not run Android code on a
phone. The first blocking step is launching these binaries in an authorized
Termux session. Do not describe Android support as verified until the device
checks below have evidence.

## Compatibility decision

The default coordinator continues to accept only Linux AMD64 and ARM64. An
operator can enable `--experimental-android-arm64` on a disposable coordinator.
This additionally accepts `os=android`, `arch=arm64`, and exactly one CPU slot.
Other Android architectures and multiple Android slots remain rejected. The
worker reports `runtime.GOOS` and `runtime.GOARCH` without impersonating Linux.
The flag changes no credentials, TLS checks, workloads, admission limits or
attempt rules. The only workload remains `mandelbrot-v1`. Reported capabilities
are worker declarations, not hardware attestation. This option has no NixOS
service setting and is not enabled for a production coordinator.

Use a native Android build. A Linux ARM64 binary targets a different userspace;
matching the instruction set alone does not establish Termux compatibility.

## Build and launch candidate

On the Linux development host, at the reviewed revision:

```sh
go version
CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -o bin/android-arm64/worker ./cmd/worker
CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -o bin/android-arm64/compute ./cmd/compute
file bin/android-arm64/worker bin/android-arm64/compute
```

Record the Git revision, Go version, target and binary digests privately. Use
[Termux's official installation guidance](https://github.com/termux/termux-app#installation)
and record the actual Android and Termux versions. Use an authorized ARM64 phone
and keep the initial trial foreground-only. No root, wake lock, battery
exemption, background startup, GPU or Linux/proot environment is required by
this candidate procedure. Whether execution works on the chosen device remains
a check, not an assumption.

The operator must approve a disposable coordinator and any phone-reachable HTTPS
route before starting. Use the existing [operations guide](operations.md) for
TLS and separate worker/submitter credentials; add
`--experimental-android-arm64` to that coordinator's launch. The certificate
must cover the approved hostname. Keep administrator and submitter credentials
on the operator's host, and give the phone only its dedicated worker credential.
This task needs no node-01, production credentials or firewall changes.

Transfer the reviewed binaries, public pilot CA (if needed), and worker token
through an approved private method directly to Termux-private storage. Do not
use public links, chat messages, Git, shared storage or shell history for tokens.
In Termux, with the transferred files under `$HOME/scoifa-trial`:

```sh
umask 077
cd "$HOME/scoifa-trial"
chmod 700 worker compute
chmod 600 worker.token
getprop ro.build.version.release
getprop ro.build.version.sdk
termux-info
./compute --help
./worker --help
```

Keep `termux-info` and other raw output private because it can contain environment
details. Record only the versions needed for review. `--help` execution is the
first device gate; if it fails, stop and record the exit status and a redacted
error. Do not try a Linux package as evidence of native Android execution.

Set `origin` to the approved HTTPS coordinator origin, and `ca_file` to the
transferred public pilot CA. Launch in the foreground:

```sh
./worker --url "$origin" --ca "$ca_file" --token "$HOME/scoifa-trial/worker.token" \
  --state "$HOME/scoifa-trial/state" --cpu 1 --concurrency 1 --memory 64
```

For normal system-trusted HTTPS, omit `--ca` rather than disabling verification.
Never skip certificate or hostname verification.

## Device evidence needed to finish the issue

Keep raw identifiers, network names, tokens and logs private. Publish only
redacted observations and aggregate outcomes. Use small synthetic data first.

1. On Linux, start a normal Linux worker with its own token against the same
   disposable coordinator. Inspect `compute nodes` with an operator credential
   and privately confirm Android/ARM64/one slot for the phone and Linux for the
   other worker. Submit a small job, for example `compute submit --width 128
   --height 128 --iterations 256 --rows 8`. Use the approved origin and the
   submitter credential for job commands.
2. Confirm at least one completed tile from **each** worker. In the disposable
   coordinator's private SQLite state, query `SELECT worker,count(*) FROM tiles
   WHERE job=? AND state='completed' GROUP BY worker` with the job ID as a bound
   parameter, as in `integration/run.py`. Do not publish worker or job IDs.
   If a fast run finishes on only one worker, repeat while pausing/resuming the
   workers to obtain evidence for both; do not claim distribution from enrollment.
   Download the finished PNG and run `compute local --width 128 --height 128
   --iterations 256 --rows 8 local.png`. Compare it with the downloaded PNG using
   `cmp`. Choose fresh output names because the CLI refuses overwrites.
3. In a second Termux session, issue `./compute worker pause
   "$HOME/scoifa-trial/state"` while work is active. Disconnect networking and
   confirm `./compute worker status "$HOME/scoifa-trial/state"` still reports
   paused. Keep the process foregrounded and observe that local CPU work stops.
   Ctrl-C in the worker session stops it offline. A local marker is a control
   request, not a measured CPU-stop latency; record what actually happened.
4. For loss recovery, temporarily pause the Linux worker so the phone acquires
   an active tile. Privately record its attempt and row bounds from the synthetic
   database. Interrupt the phone during that tile, resume Linux, and wait past
   the configured lease. Confirm that the same rows finish under a different
   attempt on Linux. Using the old phone credential and old attempt, submit the
   correct bytes to `PUT /v1/work/attempts/{old-attempt}` and require HTTP 409.
   `integration/run.py` demonstrates the JSON/base64 payload and the equivalent
   Linux process-loss check. Compare the complete recovered PNG with local output.
5. Separately record screen lock, brief backgrounding and connectivity loss:
   whether Android suspended/killed the process, heartbeat availability, lease
   recovery and the owner's ability to pause/stop. Do not enable wake locks or
   battery exemptions to make these checks pass. If the OS suspends execution,
   the coordinator must rely on lease expiry rather than local timers running.
6. Revoke the phone's worker principal from the operator host, verify enrollment
   is denied, stop the worker, and delete only the dedicated trial directory
   (binaries, state, token and copied CA). If the route is shared, disable the
   experimental flag and revoke Android enrollments before further use.

Stop for heat, discomfort, low battery or an owner request. Use short runs and
let the device cool. `--cpu 1` bounds Go parallelism and `--concurrency 1` bounds
active tiles; neither enforces a CPU percentage or a thermal ceiling. `--memory
64` configures a Go soft memory limit and workload admission budget, not a hard
Android process/RSS limit. Android may terminate the process. The trial adds no
battery monitor or automatic thermal management.

## Validation record

On 2026-12-20, Linux AMD64 with Go `go1.27.5-X:nodwarf5` built both native Android
ARM64 binaries using the commands above. `file` identified AArch64 PIE ELF files
using `/system/bin/linker64`. This is a build result only. Store tests exercise
default rejection, opt-in admission, platform/slot restrictions, mixed-worker
output, lease expiry/reassignment and stale-result rejection using Linux-hosted
simulation. Existing Linux checks are recorded in the PR.

Pending: an authorized phone session, Android/Termux versions, launch evidence,
real phone tile completion, mixed physical-device output comparison, offline
pause/stop, interruption/reassignment, screen/background/network behavior and
revocation/uninstall observations. On failure, record the exact command, exit
status, redacted error, versions and revision needed to reproduce. Keep issue
#14 open until those acceptance criteria are met.

References checked 2026-12-20: [Termux execution environment](https://github.com/termux/termux-packages/wiki/Termux-execution-environment)
explains Android userspace and execution constraints;
[Android Doze and App Standby](https://developer.android.com/training/monitoring-device-state/doze-standby)
describes suspension and network restrictions. These sources do not verify this
worker on a particular phone.
