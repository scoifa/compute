# Local distributed rehearsal

Measured on one Linux AMD64 workstation (Intel Core i7-13620H), using the pinned Nix binaries, TLS over loopback, and a SQLite database in a temporary directory. Each worker had one compute slot, one core of Go parallelism, and a 64 MiB application memory budget. The job was a 1,024 × 1,024 Mandelbrot image with a 4,096-iteration bound and 32 independent tiles.

| Measurement | Observed |
| --- | ---: |
| One local CLI process, including PNG write | 3.165 s |
| Two workers, submit through PNG download | 4.328 s |
| Worker loss and coordinator restart, submit through download | 10.304 s |
| Median authenticated lease dispatch round trip | 3.293 ms |

The dispatch timing is the median of 20 warmed HTTPS requests on a reused connection. Each request allocated one tiny queued tile. It includes HTTP, authentication, the SQLite transaction and response decoding. It does not measure pure scheduler CPU time.

The normal job assigned 16 completed tiles to each worker. For recovery, the test stopped a worker while its tile beginning at row 256 was marked running, killed it, restarted the coordinator against the same SQLite database and resumed the surviving worker. The job finished with 33 attempts for 32 tiles. The old attempt returned HTTP 409. The accepted attempt returned 204 when retried with the same bytes and rejected changed bytes. Normal, interrupted and local runs produced identical PNG bytes. The renderer uses fixed-point arithmetic, and separate AMD64 and emulated ARM64 local renders matched byte for byte.

The ARM64 Nix cross-built coordinator also completed the full rehearsal under local ARM64 emulation with AMD64 workers. ARM64 emulation and loopback timings do not establish Raspberry Pi throughput, remote network performance, or a speedup. This small workload was faster as a local process in the reported run.

```sh
nix build --no-update-lock-file
nix develop --no-update-lock-file --command python3 integration/run.py --bin-dir "$PWD/result/bin"
nix build --no-update-lock-file .#arm64
```
