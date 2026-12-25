# Trusted K3s compute fallback adapter

This design keeps **trusted SCOIFA K3s nodes** strictly separate from **volunteer student laptops**. Volunteer devices never join K3s and never receive Kubernetes credentials; conversely, the K3s adapter only executes reviewed OCI workloads inside a dedicated, restricted namespace (`scoifa-compute-trusted`).

## Pool separation and scoped identity

- **Namespace:** `scoifa-compute-trusted` with Kubernetes Pod Security Standards set to `restricted` (`deploy/k3s-fallback/namespace.yaml`).
- **Identities:**
  - `compute-adapter`: namespace-scoped `ServiceAccount` with a `Role` limited to `batch/v1` `jobs` (`create`, `get`, `list`, `watch`, `delete`) and read-only `pods` in `scoifa-compute-trusted` only (`deploy/k3s-fallback/rbac.yaml`).
  - `compute-workload`: zero-permission `ServiceAccount` with `automountServiceAccountToken: false` attached to every Job pod.
- **Network isolation:** `default-deny` `NetworkPolicy` (`deploy/k3s-fallback/networkpolicy.yaml`) blocks all pod ingress and egress by default.
- **No cross-pool dispatch:** `internal/k3s.BuildJob` enforces `Pool == "trusted-k3s"` and rejects any mutable `:latest` image tag.

## Attempt, retry, and cancellation mapping

- **One attempt = one Job:** `k3s.JobName(attempt)` maps each 26-character coordinator attempt ID deterministically to `compute-attempt-<lowercase-attempt>`.
- **Coordinator owns retries:** Every generated Job sets `backoffLimit: 0` and `restartPolicy: Never`. If a pod fails or a lease expires, Kubernetes never retries a stale attempt; the coordinator issues a new fenced attempt ID and either dispatches it to a volunteer worker or creates a fresh Job.
- **Bounded execution and cleanup:** `activeDeadlineSeconds` is capped below the coordinator task timeout and `ttlSecondsAfterFinished: 60` cleans up completed Jobs automatically.
- **Cancellation:** When a job is cancelled or a lease expires, the adapter issues a foreground delete to `k3s.CancelPath(namespace, attempt)` (`propagationPolicy=Foreground`) so running pods terminate immediately.

## Large artifact movement (offloading `node-01`)

The Raspberry Pi coordinator (`node-01`) stores only job metadata, small task parameters, and compact results. For future workloads with datasets, checkpoints, or rendered frames larger than a few megabytes:

1. Upload inputs to an approved S3-compatible or campus object store and record only `{uri, sha256, size_bytes}` in the coordinator SQLite job spec.
2. Issue short-lived, object-scoped pre-signed GET/PUT URLs (or content-addressed read tokens) scoped to a single attempt.
3. Let trusted K3s pods (or authorized workers) stream inputs and outputs directly to the object store and submit only the verified output digest + size back to the coordinator.

## Offline rehearsal

Validate the Kustomize manifests and Go Job translation offline without contacting a cluster or real volunteer endpoints:

```sh
go test -race ./internal/k3s/...
kubectl kustomize deploy/k3s-fallback >/dev/null
```
