# Draft volunteer computing policy

This is a policy proposal for a bounded pilot. SCOIFA and each device owner approve participation before enrollment. College-owned devices require authorization from the organization responsible for them.

## Consent and local control

Tell a participant what code runs, which inputs and outputs are transferred, the coordinator's operator, the maximum or expected CPU and memory use, typical job duration, bandwidth, and any electricity or thermal impact. Ask before changing approved workload types, limits, or data handling. GPU access requires separate opt-in after hardware verification.

Participation is voluntary. Owners choose limits, can pause the worker locally, can stop its process, and can withdraw at any time. The local stop remains available if the coordinator is unreachable. Partial work may be reassigned when a lease expires. Volunteers can ask an operator to revoke their worker credential and then remove the worker package, local credential file and any service configuration. An operator should verify revocation and explain what data remains under the retention schedule.

The pilot uses only reviewed workload types and synthetic or explicitly approved public data. Run only what was described in enrollment. Exclude cryptocurrency mining, unsolicited scanning, arbitrary shell commands, unauthorized devices or datasets, and undisclosed background work. Proposals involving code or data outside the initial allowlist require their own security, data and workload review.

## Resource stewardship and fair allocation

Set limits conservatively, test the local stop control during enrollment, and keep the first trial small. Participants may stop the worker if the device overheats, runs on battery, or interferes with classes or other work. Explain whether battery, idle and temperature automation exists in the installed build before anyone relies on it.

Review pending jobs and limit one submitter's ability to monopolize the queue. Favor workloads whose resource needs fit the pilot and whose results can be checked. Provide participants a simple record of what ran and what resources it used where measurements are available. Avoid rankings or promises of compensation.

## Data and response

Use pseudonymous worker labels and collect only capabilities, availability, job metadata and result data needed to operate and verify the pilot. Keep contributor identities or associations with device owners away from public status pages. Treat credentials, database files, results and backups as private operator data.

Before enrolling participants, publish who can see each retained field, how someone can request removal, and when data is purged. A starting proposal is to delete pilot results and per-device operational records within 30 days, expire backups within 30 days of taking them, and retain aggregate non-identifying observations if needed for evaluation. Confirm the purge process before making these commitments. This proposal does not imply automatic retention controls in the software.

Assign a named operator and private incident contact before opening enrollment. If work or results look unsafe, stop scheduling that workload, revoke affected credentials, preserve minimal relevant evidence privately, and notify affected participants. Reissue credentials and resume only after reviewing the cause and verifying the fix on a test host. Review each research proposal for consent, isolation and reproducibility before moving it into a larger pilot.
