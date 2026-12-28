# Architecture

The reusable engine stores title, content, tags, provenance, scalar metadata, and timestamps. It normalizes Unicode tokens and retains positional data for phrases. Queries parse into a bounded expression tree and evaluate posting sets against a bbolt snapshot. The ranker computes weighted per-field BM25, followed by a bounded result window and snippets.

```mermaid
flowchart LR
    CLI --> Engine
    UI --> API
    API --> Engine
    API --> Jobs
    Jobs --> Crawl
    Crawl --> Extract
    CLI --> Extract
    Extract --> Engine
    Engine --> bbolt
```

Each index has separate buckets. Candidate selection and document materialization share one read transaction. A write transaction updates document records, forward terms, dictionary, postings and metadata together. The crawler and extraction workers prepare documents before committing them.

See [system diagrams](docs/DIAGRAMS.md), [storage format](docs/STORAGE_FORMAT.md), [algorithms](docs/ALGORITHMS.md), and [security boundaries](docs/SECURITY_MODEL.md) for the implementation details.
