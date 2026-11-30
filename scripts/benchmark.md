# Check performance baseline

Run `go run ./scripts/benchmark` from the repository root. The tool uses the
current checkout and builds the CLI into a temporary directory. Each concurrency
setting starts with a separate cold cache, then immediately repeats the same
check with that cache. The HTTP service listens only on loopback, returns fixed
answers, and simulates 12 ms of processing per request by default.

## Recorded sample

Source baseline: `9d453df` (before request merging). Environment: Linux x86-64
(kernel 7.3.4, glibc 2.43), Go 1.27.4. Wall time covers the CLI
invocation, not the binary build. Peak concurrency counts requests the local
service is processing, not worker goroutines.

| Concurrency | Cold wall time | Cold HTTP requests | Cold peak | Warm wall time | Warm HTTP requests | Warm cache hits |
|---:|---:|---:|---:|---:|---:|---:|
| 4 | 7.319 s | 2,112 | 4 | 0.399 s | 0 | 2,112 |
| 8 | 3.844 s | 2,112 | 8 | 0.384 s | 0 | 2,112 |
| 16 | 2.103 s | 2,112 | 16 | 0.394 s | 0 | 2,112 |

The `internal/` scan covered 34 files and 1,581 code units. All 10,500 rule
evaluations passed at each concurrency setting. Each cold run sent
9,001,081 request-body bytes and made no localization requests. The separate
`flags.go` fixture made one primary request and 2 localization requests
(1,714 body bytes) and reported one finding pinned to `Flag bool`. Its warm
run reported the same finding with no HTTP requests.

The historical exploratory run recorded the same file, unit, evaluation, and
request counts. It took about 28.61 / 14.37 / 7.31 seconds cold and 0.38 seconds
warm. The harness changed, so the cold timing difference does not show a speedup
in Jevlint. Compare future changes with this same script and checkout scope;
use request counts for deterministic comparisons and wall time as a signal,
not a threshold. This service does not measure live model behavior or rate limits.
