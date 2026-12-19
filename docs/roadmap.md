# Integration roadmap

The initial worker is a separately installable Linux process. It executes one built-in, partitionable CPU workload. The coordinator and workers are intended for local development or an explicitly approved pilot. Public job submission, third-party code and GPU scheduling remain future work.

## Resource pools

| Pool | Intended execution | Access policy |
| --- | --- | --- |
| Dedicated SCOIFA nodes | Coordinator or commissioned services with explicit capacity limits | Operators own node access and credential management. |
| Trusted Kubernetes / K3s workers | Reviewed OCI workloads via Jobs with deadline, retry, CPU and memory limits | Separate service identity, namespace and network policy. Use vendor device plugins only after validating trusted GPU nodes. |
| Volunteer CPU workers | Reviewed built-in CPU computation on devices that can disappear mid-attempt | Separate worker-scoped enrollment and a restricted route to the HTTPS API. Owners control execution limits and availability. |
| Volunteer GPU workers | Compatible, allowlisted independent tasks on verified devices | Explicit GPU opt-in, separate capability and allocation checks, and tested cancellation. See [GPU research](gpu.md). |

Do not expose the Kubernetes API to volunteer workers or install Kubernetes agents on participants' devices. Keep management-plane routes and credentials independent. A later trusted-pool adapter can translate reviewed task requests into Jobs and translate Job completion back into coordinator results. Preserve pool constraints and lease ownership across retries. Require a separate identity and scoped namespace permissions for the adapter. [Kubernetes Jobs](https://kubernetes.io/docs/concepts/workloads/controllers/job/) · [Kubernetes GPU scheduling](https://kubernetes.io/docs/tasks/manage-gpus/scheduling-gpus/) · [SCOIFA cluster](https://github.com/scoifa/cluster)

Separate artifact storage once workloads outgrow the small pilot result limit. Use an approved store with short-lived, object-scoped access. Bind each object to a content digest, size and task attempt, and let workers transfer directly after authorization. The Pi should maintain queue metadata and small results, with large model weights or datasets originating from an approved artifact store.

## Student desktop experience

Build a small UI around the existing worker and its local stop mechanism. Evaluate Wails or another lightweight desktop wrapper once Linux controls and the daemon interface are stable. Use local IPC with user-scoped filesystem permissions. Show machine capabilities, chosen limits, availability, the current reviewed task, its approximate resource use, and the state of the worker credential. Keep pause, resume and stop offline-capable. Availability extensions can feed the existing local worker gate. For scheduled, idle, battery and thermal policies, default to unavailable when the required sensor or permission is missing. Add schedules and GPU controls only after testing those policies. Include credential revocation, local deletion and clean uninstall. Evaluate accessibility and collect no always-on device information beyond the volunteer agreement.

## Read-only Shaky integration

Potential commands include `/compute status`, `/compute jobs`, `/compute my-contributions`, and `/compute help`. Start with static help and opt-in, aggregate status. Before offering member-specific commands, design and review an explicit identity link with consent and unlink support. Use a separate read-only credential exposing only the required fields. Shaky should have no access to enrollment, revocation, cancellation or coordinator administration. Apply Discord authorization at the command boundary, use private replies for participant data, and omit host details and credentials. The initial operator API is not the bot's integration interface.

## Public website wording

> SCOIFA Compute is an experimental project for sharing spare computing capacity with student consent. The first version distributes CPU rendering tiles among explicitly enrolled Linux workers and is intended for controlled testing. Contributors can pause or stop work on their devices. Public job submissions, GPU support and a desktop app are planned. Read the volunteer policy or try the local development walkthrough before proposing a trial.

Use the site’s infrastructure page for this wording and link to the repository’s getting-started instructions, [draft policy](volunteer-policy.md) and contribution guide. Publish deployment claims only with fresh operator evidence.
