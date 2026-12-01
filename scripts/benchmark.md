# Check performance baseline

Run `go run ./scripts/benchmark` from the repository root. The tool uses the
current checkout and builds the CLI into a temporary directory. Each concurrency
setting starts with a separate cold cache, then immediately repeats the same
check with that cache. Pass `--root DIR` to lint another checkout with the
current binary; that is how the samples below compare two revisions of Jevlint
on one corpus. The HTTP service listens only on loopback, returns fixed
answers, and simulates 12 ms of processing per request by default.

## Recorded sample

Source baseline: `9d453df` (before request merging). Environment: Linux x86-64
(kernel 7.3.4, glibc 2.43), Go 1.27.4. Wall time covers the CLI
invocation, not the binary build. Peak concurrency counts requests the local
service is processing, not worker goroutines.

| Binary | Concurrency | Cold wall time | Cold HTTP requests | Cold peak | Warm wall time | Warm HTTP requests | Warm cache hits |
|---|---|---:|---:|---:|---:|---:|---:|
| `9d453df` (unmerged) | 4 | 7.283 s | 2,112 | 4 | 0.389 s | 0 | 2,112 |
| merged | 4 | 6.064 s | 1,736 | 4 | 0.398 s | 0 | 1,736 |
| `9d453df` (unmerged) | 8 | 3.804 s | 2,112 | 8 | 0.382 s | 0 | 2,112 |
| merged | 8 | 3.211 s | 1,736 | 8 | 0.411 s | 0 | 1,736 |
| `9d453df` (unmerged) | 16 | 2.096 s | 2,112 | 16 | 0.374 s | 0 | 2,112 |
| merged | 16 | 1.804 s | 1,736 | 16 | 0.396 s | 0 | 1,736 |

Both rows of a concurrency setting lint the `9d453df` source tree with a fresh
cold cache, so the request counts are directly comparable. The merged binary
reports the same 34 files, 1,581 code units, and 10,500 evaluations at every
setting.

## Request merging

Merging sends one request per distinct evidence state inside a code unit instead
of one per requested context flag. On the same `9d453df` corpus the cold run
sends 1,736 requests instead of 2,112, a reduction of 376 (17.8%), and
8,791,456 body bytes instead of 9,001,081. Rule evaluations, files, and code
units are unchanged, so the saving is request overhead only. The estimate in the
tracking issue was 376 requests; the measured value matches.

On a fixture whose three rules all fail over one Go file, the JSON report was
byte-identical before and after while the request count fell from 77 to 55.
Warm runs still send no requests and hit the cache once per cold request.

No run made a localization request for `internal/`. The separate `flags.go`
fixture made one primary request and 2 localization requests (1,714 body bytes)
and reported one finding pinned to `Flag bool`. Its warm run reported the same
finding with no HTTP requests.

The historical exploratory run recorded the same file, unit, evaluation, and
request counts. It took about 28.61 / 14.37 / 7.31 seconds cold and 0.38 seconds
warm. The harness changed, so the cold timing difference does not show a speedup
in Jevlint. Compare future changes with this same script and checkout scope;
use request counts for deterministic comparisons and wall time as a signal,
not a threshold. This service does not measure live model behavior or rate limits.
