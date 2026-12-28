# Query syntax

| Example | Behavior |
|---|---|
| `database migration` | Match either term, with relevance ordering |
| `database AND migration` | Match both terms |
| `database OR cache` | Match either expression |
| `database NOT mysql` | Equivalent to `database AND NOT mysql` |
| `(database OR cache) AND performance` | Group alternatives |
| `"database migration"` | Match adjacent analyzed tokens in the same field |
| `title:database` | Match the title field |
| `title:(database OR storage)` | Apply the field to a group |
| `micro*` | Expand terms beginning with the prefix |
| `databse~1` | Expand terms at Levenshtein distance 0 or 1 |
| `indexng~2` | Allow up to two edits |

Uppercase operators bind in the order NOT, AND, OR. Adjacency acts as OR unless match-all mode is enabled. Parentheses override precedence. A query that resolves to the complement of a posting set is rejected because its result would require a collection-wide universe. Pair exclusions with a positive AND condition.

Position sequences include stop words and short tokens, even when omitted from ordinary term matching. Phrases operate on analyzed tokens and can bridge punctuation. With stemming enabled, phrases can match inflectional variants. Tags are joined with spaces, so a phrase can match across adjacent tags. Inside a phrase, escape a quote with `\"` and a backslash with `\\`. Lexer errors report a zero-based byte offset.

Tokens consist of Unicode letters and numbers plus combining marks. Embedded hyphens and underscores are kept when followed by a word character. `C++` is recognized explicitly. `HTTP`, `API`, `FastAPI`, and `PostgreSQL` each become one lowercase term. Oversized raw tokens are skipped and retain a position gap. NFKC and lowercase are applied to the token after its raw boundaries are found.

Prefixes and fuzzy terms expand against the stored dictionary. On stemmed indexes, the dictionary holds stems, so completion displays stems and expansion matches those stems. Query analysis uses the index's English settings. Tagged non-English documents skip English stemming at ingestion, so unexpanded English-stemmed queries can miss non-English terms that resemble English inflections. Use an index with stemming disabled for mixed-language collections where this matters.

Limits are 4096 UTF-8 query bytes, 128 lexer tokens, 24 parser levels, 64 matches per expansion, 128 distinct expanded terms per query, and 25,000 dictionary terms inspected per fuzzy expansion. Expansions accept terms of 2–64 runes. Search enforces a deadline, a million decoded posting records, and a bounded offset window. Exact result counts are returned on success. Errors identify resource-limit exits.
