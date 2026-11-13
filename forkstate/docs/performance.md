# Performance

FORKSTATE prioritizes deterministic correctness and durable publication over
minimum latency. The reference engine is intentionally simple: replay clones
the state for each event, so workloads with many distinct keys or long
histories should use snapshots when available.

## Benchmark method

Run:

```bash
go test ./internal/engine -run=^$ \
  -bench='BenchmarkReplay(1K|10K|100K)$' \
  -benchtime=1x -count=1
```

The benchmarks construct an ordered `add counter 1` history and measure one
full replay for each history size. Results are environment-specific and are
not a compatibility guarantee.

## Measured result

Measured on 2026-11-13 in the repository's Linux amd64 environment with Go
1.26.10:

```text
goos: linux
goarch: amd64
cpu: Intel(R) Core(TM) i5-7300U CPU @ 2.60GHz
BenchmarkReplay1K-4          1    611801 ns/op      256256 B/op      2002 allocs/op
BenchmarkReplay10K-4         1  16022929 ns/op     2560256 B/op     20002 allocs/op
BenchmarkReplay100K-4        1 123291020 ns/op    25600480 B/op    200004 allocs/op
```

These measurements are a single `-benchtime=1x` sample and must be refreshed
on target release hardware. No production throughput or latency guarantee is
claimed from these local measurements.

The current benchmark set does not yet cover append latency, snapshot
creation/recovery, branch comparison, promotion, disk usage, or memory
profiles.
