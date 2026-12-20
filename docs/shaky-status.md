# Shaky compute status rehearsal

This is a local rehearsal for the proposed `/compute status` command in Shaky.
It uses a synthetic HTTPS coordinator and a dedicated `reader` credential. It
does not register a Discord command or contact a guild. Coordinate the eventual
Discord surface with [scoifa/discord#11](https://github.com/scoifa/discord/issues/11).
An interest role expresses interest only; this status cannot establish individual
contribution or grant a role, enrollment or access.

Build the binaries and run:

```sh
go build -o bin/ ./cmd/...
python3 integration/status.py --bin-dir "$PWD/bin"
```

The rehearsal renders only available worker, active job, queued tile and running
tile counts plus the coordinator's UTC observation time. No job IDs, owners,
worker identifiers, architecture, addresses or credentials appear in the output.
It tests an empty coordinator, nonzero synthetic work, reader scope denials,
credential revocation while the coordinator remains healthy, replacement of the
credential, and an unreachable source. An error returns **Compute status
unavailable. Try again later.** It emits no counts, zero fallback, previous
healthy result or raw server error. Counts are an observation, not a live uptime
guarantee or proof of completed work.

## Before an authorized guild trial

1. Obtain the compute operator's approval for the source, workload, audience and
   aggregate fields, and the guild operator's approval for the command and its
   visibility. Review pilot consent and withdrawal under
   [scoifa/.github#11](https://github.com/scoifa/.github/issues/11). Local rehearsal
   success is not pilot approval.
2. Have the compute operator issue one dedicated `reader` credential. Deliver it
   directly into the bot's private secret storage, outside Git and message
   content. Use verified HTTPS, a request timeout and bounded responses. Do not
   give Shaky an administrator, worker or submitter credential.
3. Implement the Discord adapter against the documented metrics contract. Show
   the observation time. Treat timeout, TLS, HTTP, decode or stale-data failures
   as unavailable; do not infer health from a previous response. Verify guild
   visibility and withdrawal with synthetic data before enabling a live source.
4. Rotate by issuing a replacement reader, installing it privately, checking the
   aggregate response, then revoking the old principal with the administrator
   CLI. Verify the old credential fails and the replacement works. For exposure,
   revoke first and show unavailable until replacement succeeds. Remove the
   credential and disable the adapter when withdrawing the trial.

No authorized guild behavior or production integration has been verified here.
