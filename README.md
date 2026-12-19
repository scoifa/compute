# SCOIFA Compute

Run independent CPU jobs across explicitly enrolled, volunteer-owned Linux devices. Participants can pause or stop their worker locally. The coordinator reschedules unfinished Mandelbrot tiles when a worker leaves, and accepts results only for the active, authenticated attempt.

This is experimental software for a local rehearsal or approved small pilot. GPU execution, arbitrary student code, and public compute access require further work.

## Try it locally

With Go 1.26, Python 3 and OpenSSL, or inside `nix develop`:

```sh
go build -o bin/ ./cmd/...
python3 integration/run.py --bin-dir "$PWD/bin"
```

The rehearsal creates disposable HTTPS credentials, starts a coordinator and two real worker processes, renders and downloads an image, then interrupts a worker and restarts the coordinator during a second job. It checks rejection of stale and unauthorized requests and compares the image to the same workload rendered locally. It uses loopback and cleans up its test state. See [benchmark notes](docs/benchmark.md).

- [Install, enroll, submit and operate](docs/operations.md)
- [Protocol, scheduling and recovery](docs/protocol.md)
- [Architecture decision](docs/architecture.md) and [security model](docs/security.md)
- [Volunteer participation and acceptable use](docs/volunteer-policy.md)
- [GPU research](docs/gpu.md) and [integration roadmap](docs/roadmap.md)
- [Contributor checks](CONTRIBUTING.md)
