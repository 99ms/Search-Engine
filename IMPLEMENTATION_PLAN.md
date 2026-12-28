# Implementation record

| Phase | Acceptance checkpoint | Delivery |
|---|---|---|
| Foundation | Define canonical documents, index configuration, and core package boundaries | Implemented in `pkg/engine`, with CLI, server, and ingestion packages |
| Analysis | Handle Unicode, identifiers, positions, configurable stop words and English stemming | Analyzer and Unicode tests |
| Inverted index | Look up and merge sorted postings and maintain collection statistics | Cursor-aligned bbolt posting keys and custom set merges |
| Ranking | Calculate deterministic field-weighted BM25 and bounded top-k | Manual score test, controlled title/body matches, comparison command |
| Query language | Validate Boolean, phrase, field, prefix, and fuzzy expressions | Custom lexer, parser, evaluator and syntax tests |
| Persistence | Commit consistent changes and reopen existing data | Versioned bbolt, batch mutations, verify, rebuild, backup |
| Advanced search | Complete terms, suggest typos, filter, and highlight | Dictionary ranges, rune-length buckets, safe text segments |
| Ingestion | Index supported formats with bounded extraction | TXT, Markdown, HTML, mapped JSON, PDF; controlled directory sync |
| CLI and REST | Expose the same core with authenticated remote access | Cobra, versioned HTTP, structured errors and OpenAPI |
| Crawl jobs | Limit crawl expansion and egress, observe cancellation and restart | Same-origin egress policy, robots, persisted job states |
| Web workspace | Exercise search, ingestion and administration through Chromium | Strict TypeScript, React, query cache and accessible controls |
| Measurement | Collect actual relevance, timing, storage and memory samples | 1k, 10k, 50k corpus runs, Go benchmarks and profiles |
| Quality assurance | Run native, concurrency, fuzz, React and end-to-end checks | Test evidence below |
| Packaging | Build embedded UI, standalone binaries and a private Compose deployment | Docker smoke, release workflow, embedded Windows binary |

## Verification

- All 19 native Go unit and integration tests passed, and the race-detector run passed. Statement coverage was 75.5% for the engine, 68.8% for ingestion, 68.3% for crawling, and 57.8% for the HTTP package. The built executable also passed a CLI demo, verification, snapshot, restore, and search workflow.
- Seven built-in fuzz targets ran for six seconds each on Go 1.26.12 with two workers. The final runs covered 541,992 executions with no reported failing inputs. An earlier pass used eight seconds per target.
- All four React Testing Library tests and all four Chromium Playwright tests passed. The browser ran against the actual embedded Go server, including a restart and a controlled local crawl.
- `npm audit` reported zero known vulnerabilities after frontend tooling updates. `govulncheck` reported no vulnerabilities after the Go toolchain and module updates.
- The local Docker build used the verified module cache after the Docker network failed to reach the Go module proxy. The Compose service reached readiness and returned an authenticated response as UID 10001.

## Evidence and follow-up

- [Benchmark report](docs/BENCHMARKS.md) records corpus size, environment, latency, throughput and the measured ranking improvement.
- [Relevance evaluation](docs/RELEVANCE_EVALUATION.md) records labels and the tied ranker results.
- [Decision log](docs/DECISIONS.md) covers deduplication, storage, egress, and credential handling.
- [Security model](docs/SECURITY_MODEL.md) covers operator responsibilities and residual parser and deployment risks.

The standalone release was exercised on Windows amd64, and the container on Linux amd64. Standalone Linux and macOS builds also succeeded for amd64 and arm64. GitHub-hosted CI, native macOS, and Linux arm64 execution remain unverified. Future profiling should focus on posting allocation and the remaining JSON validation cost for common terms. The stretch corpus of 100,000 documents was outside the measured run.
