# Relevance evaluation

Run `search-engine evaluate` to compare ranking variants against the same fixed synthetic software documentation collection. The command creates a temporary database and loads the original demo text and labels. The three variants use the same analyzer and Boolean candidates. TF sums matching occurrences with the same fuzzy match penalty as BM25. Unweighted BM25 applies equal field weights. Field-weighted BM25 uses the default 3/1/2 title/content/tags weights.

## Labels

| Query | Intent | Document IDs with graded relevance |
|---|---|---|
| `database` | General database guidance | migration 3, pool 2, tests 1 |
| `database rollback` | Reversible schema changes | migration 3 |
| `"database migration"` | Exact adjacent phrase | migration 3 |
| `context cancellation` | Cancellation design for busy work | workers 3, network 2 |
| `database AND transaction` | Documents about database transactions | pool 3, tests 2 |
| `micro*` | Microservice deployment terminology | micro 3 |
| `databse~1` | Database typo | migration 3, pool 2, tests 1 |
| `title:storage` | Storage in the title | storage 3 |
| `index` | Search indexing | storage 3 |

## Metrics

- Precision@3 is the number of relevant documents in the first three positions divided by three.
- Recall@3 divides the same number by the number of labelled relevant documents.
- MRR@3 averages the reciprocal rank of the first relevant hit, or zero if none of the first three hits is relevant.
- nDCG@3 sums `(2^grade - 1) / log2(rank + 1)` and divides by the ideal ordering's sum. Rank starts at one.

## Measured results

| Ranking | Precision@3 | Recall@3 | MRR@3 | nDCG@3 |
|---|---:|---:|---:|---:|
| Term frequency | 0.4815 | 0.9259 | 1.0000 | 0.9882 |
| BM25 with equal field weights | 0.4815 | 0.9259 | 1.0000 | 0.9882 |
| Field-weighted BM25 | 0.4815 | 0.9259 | 1.0000 | 0.9882 |

The comparisons were tied at three results. Two broad queries, `database` and `databse~1`, each retrieved two of three labelled relevant documents in the first three positions for all rankers. The other seven retrieved every labelled relevant result within three positions. Several queries have only one relevant document, so precision at a fixed cutoff measures result density as well as ranking quality. This small collection does not establish an improvement from either BM25 variant. The core tests separately verify that field weighting can change the ranking of a controlled title/body case.
