# ADR 001 · Volunteer workers pull reviewed jobs

SCOIFA will build a Go coordinator and a pull protocol for intermittent, explicitly enrolled devices. The first workload is a fixed Mandelbrot renderer compiled into the worker. Volunteers control local availability and resource limits. SQLite owns job and attempt state. One coordinator owns the database, even after restarts.

## Alternatives and integration

| System | What we learned and where it fits |
| --- | --- |
| BOINC | Pull scheduling, heterogeneous platform matching, validation replicas and separate data servers suit volunteer computation. Consider a BOINC integration for established scientific applications. Its executable distribution model falls outside the first pilot. [Overview](https://github.com/BOINC/boinc/wiki/BOINC-overview) |
| HTCondor | Local execute policies, matchmaking, vacating and application checkpoints are useful for an administered desktop pool. Try HTCondor before building a general-purpose executor. [Execute policy](https://htcondor.readthedocs.io/en/latest/admin-manual/ep-policy-configuration.html), [checkpoints](https://htcondor.readthedocs.io/en/25.0/users-manual/self-checkpointing-applications.html) |
| Kubernetes and K3s | Jobs already support indexed tasks, retries and deadlines. Integrate those for dedicated, trusted nodes through a separately authorized adapter. The existing cluster rehearses workloads in a disposable local K3s environment. [Jobs](https://kubernetes.io/docs/concepts/workloads/controllers/job/), [SCOIFA cluster](https://github.com/scoifa/cluster) |
| Ray | Useful for trusted Python and GPU workloads with logical resources and retries. Ray expects a trusted cluster and is unsuitable as the volunteer trust boundary. [Tasks](https://docs.ray.io/en/latest/ray-core/tasks.html), [security](https://docs.ray.io/en/latest/ray-security/index.html) |
| Slurm | Established option for administered HPC with configured GPU resources and preemption. Evaluate for a stable dedicated fleet. [GPU resources](https://slurm.schedmd.com/gres.html), [preemption](https://slurm.schedmd.com/preempt.html) |
| Hivemind and DiLoCo | Research candidates for infrequent model synchronization. Evaluate convergence, bandwidth, device reliability and model fit on a separate trusted testbed. [Hivemind](https://github.com/learning-at-home/hivemind), [DiLoCo](https://deepmind.google/research/publications/57039/) |
| OCI runtimes | Reuse packaging and operating-system resource controls for later reviewed workloads. General student code needs a separate isolation decision. [OCI Linux runtime configuration](https://github.com/opencontainers/runtime-spec/blob/main/config-linux.md) |

The coordinator owns scoped credentials, compatibility matching, leases, retries, job progress and bounded results. Workers render tiles locally and only accept typed, bounded input. Small results live beside metadata in SQLite so result acceptance is atomic. The submitter assembles the PNG. Larger future artifacts should transfer directly between an authorized executor and separate object storage under a reviewed protocol. A Pi need only handle metadata for those jobs.

The volunteer pool has its own credentials and network boundary. SCOIFA-owned nodes and trusted Kubernetes jobs can use separate adapters, schedulers and data policies. Interruption retries a small tile from the beginning, which is the first workload's recovery checkpoint. General process checkpointing, GPU execution and personal-device sandboxing for arbitrary code are separate milestones.
