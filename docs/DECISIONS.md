# Engineering decisions

| Decision | Rationale | Trade-off |
|---|---|---|
| Use a bbolt sub-bucket per term | Sequential cursor traversal and per-document mutations | Cold lookups and small bucket metadata have overhead |
| Encode field positions as uvarint deltas | Compact, inspectable postings with exact phrases | Reading field frequencies still scans varint boundaries before reaching each count |
| Keep forward vectors outside stored documents | Ranking can read length/sort data before loading text | Filtering reads canonical metadata, including the JSON record |
| Use a positive/negative set representation | Boolean exclusion can avoid enumerating the entire collection | Unbounded complement results are rejected |
| Select top-k with a bounded heap | Limits ranking memory under pagination | Deep offsets use more heap operations |
| Use dictionary length pruning for fuzzy search | Easy to explain and test with Unicode | Tight caps may reject broad requests |
| Preserve duplicated sources | Each source keeps provenance and metadata | Duplicate content may produce several hits |
| Use scoped local origins for internal crawling | Gives operators explicit access without an API bypass | One permitted origin can still expose multiple paths |
| Keep bearer credentials in browser memory | Browser restart and refresh discard the key | Operators reconnect after refresh |
| Keep bbolt and the web interface in one binary | Simple setup and backups | A CLI process cannot share the open database directly |
