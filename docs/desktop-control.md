# Local desktop worker control panel

The first desktop control panel prototype is a user-scoped, loopback-only Go HTTP interface (`compute panel`) built with vanilla HTML and CSS. Choosing a local loopback UI over Wails for the initial prototype avoids WebKitGTK and CGo build requirements, keeps Nix builds reproducible across Linux AMD64 and ARM64, and preserves native browser keyboard navigation and screen-reader semantics.

## Architecture and trust boundary

- **Loopback only:** `compute panel` refuses non-loopback `--listen` addresses and defaults to `127.0.0.1:0` (ephemeral loopback port).
- **User-scoped state:** Controls read and write `0600` marker files (`paused`, `stop`) and `status.json` inside the worker's `0700` state directory. No coordinator network access is required for pause, resume, or stop.
- **Session CSRF protection:** Every panel instance generates a per-launch random token required on `POST /action`, and responds with strict `Content-Security-Policy` and `Cache-Control: no-store` headers.
- **Keyboard accessibility:** Includes a skip link, semantic `<dl>` status summary, standard `<button>` controls with visible `:focus-visible` outlines, and a `role="status"` live region announcing control changes.

## Install and run locally

Build the CLI with Nix or Go:

```sh
nix build --no-update-lock-file
./result/bin/compute panel --state "$HOME/.local/state/scoifa-worker"
```

Open the printed `http://127.0.0.1:<port>/` URL in any local browser.

To exercise the panel offline against a synthetic fixture without running a coordinator or worker:

```sh
cat > /tmp/worker-fixture.json <<'EOF'
{
  "available": true,
  "policy": "schedule",
  "slots": 2,
  "memory_mib": 256,
  "active_tasks": 1,
  "current_task": "mandelbrot-v1"
}
EOF
./result/bin/compute panel --state /tmp/demo-worker-state --fixture /tmp/worker-fixture.json
```

Equivalent offline CLI controls remain available without a browser:

```sh
compute worker status "$HOME/.local/state/scoifa-worker"
compute worker pause  "$HOME/.local/state/scoifa-worker"
compute worker resume "$HOME/.local/state/scoifa-worker"
compute worker stop   "$HOME/.local/state/scoifa-worker"
```

## Revoke enrollment and uninstall cleanly

1. Stop the local worker (click **Stop worker** in the panel, run `compute worker stop STATE_DIR`, or stop your user service).
2. Ask the coordinator operator to revoke your worker credential ID (`compute revoke PRINCIPAL_ID`), which invalidates the token server-side immediately.
3. Delete your local credential file and worker state directory:
   ```sh
   rm -rf "$HOME/.local/state/scoifa-worker" "$HOME/.config/scoifa-compute"
   ```
4. Remove the installed binary or Nix profile entry (`nix profile remove scoifa-compute` or delete the local `compute` and `worker` binaries). No system-wide files or elevated privileges are used.
