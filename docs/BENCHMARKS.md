# Performance measurements

Measured on Windows amd64 build 26300 with Go 1.26.12, an AMD Ryzen 5 5600X (12 logical CPUs), and 31.9 GiB RAM. The development workstation was shared with other verification processes. Numbers describe this run on synthetic data.

## Corpus benchmark

Run `search-engine benchmark --documents 1000 --format json` and repeat with `10000` and `50000`. The generator uses fixed seeds, technical topics, repeated passages, variable document lengths, rare marker terms, deliberately duplicated content, and scalar metadata. Each case indexed once in batches of 100 with one indexing worker. One warm-up search preceded 12 serial timing samples per query shape. The parallel throughput test ran 32 term queries across four goroutines. The p95 is the nearest-rank sample, so at 12 observations it is also the maximum. The heap figure is the largest sample at batch boundaries. Database size is from the bbolt transaction file extent. Reopen was measured without clearing the OS cache.

| Documents | Index time | Docs/sec | Database | Sampled heap | Update | Reopen | Parallel queries/sec |
|---:|---:|---:|---:|---:|---:|---:|---:|
| 1,000 | 0.315 s | 3,177 | 6.56 MiB | 4.90 MiB | 12.72 ms | 6.24 ms | 1,097.3 |
| 10,000 | 4.281 s | 2,336 | 59.19 MiB | 7.94 MiB | 13.36 ms | 6.01 ms | 247.8 |
| 50,000 | 27.804 s | 1,798 | 292.63 MiB | 10.43 MiB | 45.46 ms | 11.02 ms | 45.9 |

| Documents | Term median / p95 | Phrase median / p95 | Prefix median / p95 | Fuzzy median / p95 |
|---:|---:|---:|---:|---:|
| 1,000 | 1.51 / 2.41 ms | 1.51 / 2.52 ms | 1.51 / 2.52 ms | 1.34 / 2.09 ms |
| 10,000 | 11.56 / 13.82 ms | 11.58 / 11.80 ms | 10.93 / 14.04 ms | 10.48 / 13.18 ms |
| 50,000 | 60.93 / 63.76 ms | 73.58 / 93.66 ms | 54.83 / 62.04 ms | 56.60 / 65.42 ms |

The synthetic vocabulary is relatively compact. Fuzzy scans against a large real vocabulary can cost more, and a query with multiple broad terms can decode substantially more postings. Search throughput declined as the candidate sets grew. The 100,000-document stretch case was outside this run.

## CPU and heap profiles

```sh
go test ./pkg/engine -run '^$' -bench '^BenchmarkCommonSearch$' -benchtime 750ms -count 3 -benchmem -cpuprofile search.cpu.prof -memprofile search.mem.prof
go tool pprof -top search.cpu.prof
go tool pprof -top -alloc_space search.mem.prof
```

The baseline decoded full forward JSON vectors during ranking. CPU profiles showed JSON validation and decoding among the largest costs. The optimized path decodes the stable ID and field lengths for relevance sorting, with additional sort fields only for title and date ordering. Updates and verification still read the full vector. The on-disk format and rankings are unchanged.

| 2,000-document common-query benchmark | Median time/op | Median bytes/op | Median allocations/op |
|---|---:|---:|---:|
| Full forward-vector decode | 33.51 ms | 5,739,541 | 112,081 |
| Ranking projection | 13.85 ms | 2,917,521 | 48,068 |

In these three-sample runs, median time fell 58.7% and allocated bytes fell 49.2%. Forward-slice growth was the largest sampled allocation site in the baseline. Posting loading was the largest sampled allocation site after the projection. JSON validation still scans the stored vector. A separately encoded rank record or deferred position decoding may be worth measuring as collections grow.

## Go microbenchmarks

Observed with `go test ./pkg/engine -run '^$' -bench . -benchtime 400ms -benchmem`.

| Benchmark | Time/op | Bytes/op | Allocations/op |
|---|---:|---:|---:|
| Analyze about 9 KB | 144.35 µs | 159,299 | 412 |
| Intersect two 10,000-ID lists | 36.80 µs | 81,920 | 1 |
| Union two 10,000-ID lists | 59.32 µs | 163,840 | 1 |
| Encode/decode posting | 207.1 ns | 72 | 5 |
| BM25 contribution | 22.46 ns | 0 | 0 |
| Parse Boolean query | 2.02 µs | 2,112 | 23 |
| Banded edit distance | 286.3 ns | 224 | 2 |
| Positional phrase search | 300.31 µs | 185,418 | 177 |
| Incremental transaction | 4.73 ms | 38,644 | 560 |
| Select top 20 from 10,000 | 249.67 µs | 5,296 | 22 |
| Index/update a batch of 100 | 19.50 ms | 5,474,275 | 31,563 |
| Read one stored document | 25.95 µs | 5,680 | 64 |
| Common query on 2,000 documents | 12.65 ms | 2,917,026 | 48,008 |
