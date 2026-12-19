# Contribute to SCOIFA Compute

Use the pinned Go, Python and OpenSSL development shell with `nix develop`.

```sh
gofmt -l cmd internal
go vet ./...
go test -race ./...
go build -o bin/ ./cmd/...
python3 integration/run.py --bin-dir "$PWD/bin"
nix flake check --all-systems --no-build --no-update-lock-file
nix build --no-update-lock-file
```

Prefer synthetic jobs and loopback. Use a disposable SQLite file, test credential files outside Git, and a fixed clock for lease edge cases. Test a change to scheduling against expiry, cancellation and worker loss. A real GPU, new network route or physical device requires approval. In your pull request record the Go toolchain, architecture, exact checks and any unverified hardware claims.

The main components are the HTTP API under `internal/api`, SQLite state transitions under `internal/store`, local controls under `internal/worker`, and the fixed workload under `internal/work`.
