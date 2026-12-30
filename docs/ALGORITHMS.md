# Search algorithms

## Tokenization and forward indexing

A linear pass over UTF-8 finds raw token boundaries. Normalize each accepted token and retain its original byte range and word position. For each searchable field, append positions to a term map. The forward vector lists terms for future removal. In `Café café`, both tokens normalize to `café`, with positions 0 and 1 and distinct offsets. Work is proportional to input length plus configured stemming, and the map uses space proportional to tokens. See `pkg/engine/analyze.go` and `storage.go`.

## Inverted index and set merges

```text
for token in each searchable field:
    postings[token.term][document][field].append(token.position)
```

bbolt groups records into a bucket per term and stores keys in internal ID order. For example, `database → {7: title [0], 14: content [1, 8]}`. Seek to one term, then scan its posting cursor. For lists `[1, 4, 7]` and `[2, 4, 9]`, intersection yields `[4]`, union yields `[1, 2, 4, 7, 9]`, and difference yields `[1, 7]`. Each merge advances the pointer for the lower ID or advances both for equality. Time is O(A+B). Intersection allocates up to min(A,B) IDs and union up to A+B. See `postings.go` and `search.go`. Posting scans read the field frequencies and walk varint boundaries. They retain a reference to the encoded record for phrase evaluation within the same read transaction.

## Query parsing and Boolean evaluation

```text
parse the prefix operand
while the next operator binds strongly enough:
    parse the right operand with higher minimum precedence
    combine operands into a node
```

For `a OR b AND NOT c`, the right subtree is `b AND (NOT c)`. Lexing and parsing consume the input once within query limits. Space is O(tokens), with bounded recursion. Evaluation represents a negative set as IDs plus a complement flag. De Morgan's rules combine it with positive sets. An overall complement is rejected to avoid enumerating every document. See `query.go` and `search.go`.

## Phrase positions

```text
intersect candidate lists in shortest-first order
for each remaining document and allowed field:
    for each occurrence of the first token:
        check positions start+1, start+2, ... by binary search
```

`database [2, 6]` and `migration [3, 9]` match at start 2. After intersection, phrase evaluation reconstructs each surviving document's positions from its encoded postings. It reuses one buffer per distinct phrase term across candidates, and repeated terms share the same buffer. The searches for the remaining terms are logarithmic in each term's field frequency. For first-term frequency F and a phrase of P tokens, positional matching for one field is O(F × P × log(max field frequency)), in addition to decoding that candidate's positions. The same field must contain every position. See `phrase` and `phraseMatches` in `search.go`.

## Field-weighted BM25

For a term with document frequency df, collection size N, field frequency f, field length L, and average length A:

```text
idf = ln(1 + (N - df + 0.5) / (df + 0.5))
score = idf × f × (k1 + 1) / (f + k1 × (1 - b + b × L/A))
```

The ranker applies per-field BM25 contributions with title/content/tags weights of 3/1/2 and one global document frequency per term. With N=5, df=2, f=2, L=20, A=10, k1=1.2, and b=.75, IDF is about .8755 and the unweighted contribution about .9405. A fuzzy expansion scales the contribution by `1/(distance+1)`. Repeated query terms do not duplicate a field contribution. Score calculation is O(unique positive terms × fields) per candidate. Zero frequencies and empty average lengths contribute zero. This is a weighted sum of per-field BM25 scores. See `bm25` and `score` in `search.go`.

## Top-k selection

Keep a min-heap of the best `offset + limit` entries. Replace its weakest entry when a stronger candidate arrives, then sort the bounded heap for output. With scores `[.2,.8,.4,.9]` and k=2, only `.9,.8` survive. Candidate selection is O(C log K), with O(K) heap space and O(K log K) final sorting. Stable document IDs break ties across rebuilds. Large offsets increase heap work. See `ranked` and `Search`.

## Prefix and fuzzy expansion

Prefix lookup seeks the first eligible term in the sorted dictionary and traverses adjacent entries while the prefix matches. `micro*` can expand to `microphone` and `microservice`. Work is one B-tree seek plus the matching range, bounded by expansion limits.

Fuzzy lookup seeks only dictionary buckets in the rune-length range `length(query) ± d`. For each candidate, dynamic programming checks insertion, deletion, and substitution inside the diagonal band of width `2d+1`. `databse → database` needs one insertion. Band work is O(len(query) × (d+1) + len(candidate)) per candidate with O(len(candidate)) row space. Length pruning is inexpensive and can still leave many same-length terms. The scan, deadline, distance, and result count all have limits. See `expand` and `levenshtein`.

## Incremental maintenance

```text
prepare new term positions outside the write transaction
inside the transaction:
    walk old forward terms, remove old postings and decrement counters
    insert new postings, increment counters and write the new vector
    commit the document, checksum mapping and index metadata
```

Replacing `old database` with `new database` removes the `old` entry for the document and writes fresh positions for `database`. Work scales with old and new term counts and B-tree operations, plus token analysis for the new text. Shared terms are rewritten within the same transaction for clarity. Prepared batch space scales with its text and postings. Reader snapshots see the previous index or the committed result. See `storage.go`.
