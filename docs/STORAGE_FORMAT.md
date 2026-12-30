# Storage format 1

bbolt owns page layout and durability. All application keys below are within the database.

```mermaid
flowchart LR
  DB --> Indexes
  DB --> State
  Indexes --> Format
  Indexes --> Collection
  Collection --> Meta
  Collection --> Documents
  Collection --> IDs
  Collection --> Vectors
  Collection --> Postings
  Collection --> Dictionary
  Collection --> LengthDictionary
  Collection --> Checksums
```

| Bucket or key inside an index | Key | Value |
|---|---|---|
| `meta` | Literal key | JSON index configuration, timestamps and counts |
| `documents` | Eight-byte big-endian sequence | Canonical JSON document and extracted text |
| `ids` | Stable external document ID | Sequence key |
| `vectors` | Sequence key | JSON forward term list, field lengths, and sort values |
| `postings/<term>` | Sequence key | Position arrays for title, content, and tags |
| `dictionary` | UTF-8 analyzed term | Eight-byte document frequency |
| `dictionary_by_length` | Two-byte big-endian rune count followed by term bytes | Presence byte |
| `checksums` | Hex SHA-256 content checksum | Eight-byte reference count |

Top-level `indexes/_format` and each index's metadata carry a version. Database open rejects unsupported root versions. Index operations reject unsupported collection versions. Separate `state:crawl` and `state:administrator_keys` buckets store application records. A snapshot includes both.

Each posting encodes three field arrays in fixed order. For each field it stores a uvarint count and that many uvarint position deltas. The first position is relative to zero. Subsequent positions must increase strictly. No additional compression is used. For title positions `[0, 2]`, no content positions, and tag position `[1]`, the bytes are `02 00 02 00 01 01`. Term frequency is the number of positions in a field. The bbolt sequence key yields sorted document IDs through cursor traversal.

Search reads frequencies and checks posting framing by scanning delta boundaries. Phrase checks reconstruct positions for intersected candidates and validate those deltas. Index verification validates complete position streams across the collection.

The engine prepares token maps before entering the writer. One bbolt transaction changes the old and new postings, ID mappings, checksums, vectors, documents, and metadata. Each search reads one repeatable snapshot. A crawler or directory ingest can commit multiple batches, so completed batches remain visible after later failure or cancellation.

Verify reanalyzes stored text and checks the expected posting bytes, references, dictionary counts, and metadata totals. Rebuild regenerates derived buckets in one transaction. It requires readable canonical documents, supported metadata, and matching document checksums. A malformed document record needs restore from a validated snapshot or source re-ingestion.

Backup writes a transaction snapshot to a new file. Backup verification opens the snapshot and verifies each collection. Restore creates a new directory and writes another consistent snapshot. Deletion is logical and bbolt can retain reusable pages. Secure erasure depends on the filesystem, device, and backup policy.
