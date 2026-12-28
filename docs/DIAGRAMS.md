# System diagrams

## Ingestion and concurrency

```mermaid
flowchart LR
    Discover --> InputQueue[Bounded input queue]
    InputQueue --> WorkerA[Extractor]
    InputQueue --> WorkerB[Extractor]
    WorkerA --> OutputQueue[Bounded output queue]
    WorkerB --> OutputQueue
    OutputQueue --> Batch
    Batch --> Analyze
    Analyze --> Writer[bbolt transaction]
```

Extraction reads bounded input and creates canonical documents. The worker count caps file parsing. The two channels provide backpressure and context cancellation unwinds queues. The engine prepares analysis outside the transaction and bbolt serializes writes.

## Positional inverted index

```mermaid
flowchart LR
    Dictionary --> Database["database"]
    Database --> Doc7["Document 7 · title [0]"]
    Database --> Doc14["Document 14 · content [1, 8]"]
    Forward14["Forward vector 14"] --> Database
    Forward14 --> Migration["migration"]
```

Stable document IDs map to compact sequence keys sorted by bbolt. A second dictionary orders terms by rune length. Forward vectors keep term lists and field lengths. Stored documents carry extracted text, timestamps, and scalar metadata.

## Parsing, execution and ranking

```mermaid
flowchart LR
    Query --> Lexer --> Parser --> AST
    AST --> Expansion[Term and expansion lookup]
    Expansion --> Boolean[Posting merges and phrase checks]
    Boolean --> Filters --> Score[Weighted field BM25]
    Score --> Heap[Bounded top-k heap]
    Heap --> Render[Document metadata and snippets]
```

Set operations combine ordered IDs and complement flags. Phrase matching checks adjacent positions inside one field. Ranking reads document frequency and average field lengths from the same snapshot. Explanations report scoring contributions and highlights use offsets into original text.

## Crawler

```mermaid
flowchart LR
    Request --> Queue[Persistent job state and bounded queue]
    Queue --> Robots[Robots rules]
    Robots --> Check[Same-origin and IP policy]
    Check --> Dial[Dial validated IP]
    Dial --> Extract[Extract HTML and links]
    Extract --> Store[Update the engine]
    Extract --> Next[Bounded link discovery]
    Next --> Check
```

Workers run independent jobs. Within a job one request runs at a time, and the delay and URL policy apply to redirects. Persisted running and queued jobs become interrupted after restart. The interface polls state.
