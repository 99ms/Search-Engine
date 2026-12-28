# Search Engine interview guide

**Why build it?** The engine exposes the parts of retrieval hidden behind a hosted search API. Go combines straightforward concurrency, CPU profiling, a race detector, and a standalone executable. The React interface is a client of the same engine used by the CLI.

**How does a query avoid scanning stored documents?** Terms map to ordered posting buckets. The evaluator reads only relevant buckets and merges candidate IDs. Position arrays handle phrase matching. The ranker reads field lengths from the forward vector and materializes excerpts for returned records.

**Why prefer BM25 over occurrence count?** Term frequency saturates, rare terms contribute more, and field lengths normalize repeat opportunities. Field weights let a focused title outrank a weak content-only hit. The implementation sums weighted field BM25 contributions, using one collection IDF per term. See [algorithms](docs/ALGORITHMS.md).

**How are exclusions and phrases handled?** The parser validates syntax and applies precedence before any index access. Exclusions carry a complement flag and combine with positive candidates. A phrase checks adjacent positions within a field and can use retained stop-word positions.

**What makes fuzzy search expensive?** Edit distance must compare a query with dictionary terms. Numeric length buckets prune impossible candidates before the banded calculation. Scan and expansion limits protect against large same-length vocabularies.

**Why a heap?** The engine scores candidates once and keeps only the requested offset plus limit. It sorts the small heap at the end. Stable identifiers break ties. Seek-style pagination or query cursors are worth exploring if users need deep pagination.

**How do updates preserve consistency?** A forward vector identifies old postings. Related writes happen in a single bbolt transaction, and each query uses one reader transaction. If a batch fails, its intermediate writes are rolled back. Rebuild uses the stored canonical records.

**Where are Go concurrency primitives used?** Bounded channels connect file discovery and extraction workers. Backpressure stops producers when queues fill. Cancellation flows through the pipeline. The bbolt writer serializes persistence, and crawler jobs use a bounded queue with individual cancellation. Python threads generally suit blocking I/O in CPython, while Go goroutines can run CPU work in parallel on multiple OS threads.

**What evidence supports correctness and performance?** The [implementation record](IMPLEMENTATION_PLAN.md) lists the test results. The [benchmark report](docs/BENCHMARKS.md) gives measured timings and observed costs, and [relevance evaluation](docs/RELEVANCE_EVALUATION.md) compares rankers on one fixed labelled corpus.

**What would change at greater scale?** First measure hot terms, posting decoding, and write amplification. Then consider selective positions, compact projections, or immutable segments and background compaction. Replication and sharding add routing and consistency costs outside this project.
