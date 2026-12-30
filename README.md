# Search Engine

**A lightweight, self-hosted full-text search engine.**

Search Engine indexes independent document collections in a single bbolt database. Its Go engine implements positional postings, Boolean and phrase evaluation, field-weighted BM25, bounded prefix and fuzzy matching, metadata filters, and highlighted snippets. The Cobra CLI and versioned HTTP API share the engine. The React workspace is embedded in the production executable.

## Quick start

Requires Go 1.26.12 or later and Node.js 24 to build. The resulting executable contains the web interface and runs without Node.js.

### Windows PowerShell

```powershell
npm --prefix web ci
npm --prefix web run build
go build -trimpath -o search-engine.exe ./cmd/search-engine
.\search-engine.exe demo
.\search-engine.exe auth create local
.\search-engine.exe serve
```

### Linux and macOS

```sh
npm --prefix web ci
npm --prefix web run build
go build -trimpath -o search-engine ./cmd/search-engine
./search-engine demo
./search-engine auth create local
./search-engine serve
```

Open [the local workspace](http://127.0.0.1:8080) and enter the key printed by `auth create`. Store it in a password manager. The generated key is displayed once. Demo creates new synthetic software documentation, product catalogue, and knowledge-base indexes and skips IDs that already exist.

## Search and ingest

Run local CLI commands while the server is stopped, or use `--server http://127.0.0.1:8080` and set `SEARCH_API_KEY` for supported remote commands. The examples use the Linux/macOS executable path.

```sh
./search-engine index create documentation --stop-words
./search-engine ingest directory documentation ./docs --recursive --exclude "*.json"
./search-engine ingest file documentation ./README.md
./search-engine query documentation 'database AND NOT mysql' --explain
./search-engine query software 'title:"database migration"' --format json
./search-engine query software 'micro* OR databse~1'
./search-engine index verify documentation
./search-engine documents list documentation
```

The scanner skips hidden paths and symlinks by default. `--sync` explicitly removes stale indexed records within the selected directory scope after a successful run. It leaves source files intact. Local files, browser uploads, and direct JSON API submissions have separate source namespaces. Identical content at different sources is retained and flagged as a duplicate so each record can preserve its metadata.

Supported inputs are UTF-8 TXT and Markdown, HTML, mapped JSON, and PDFs with extractable text. Markdown source is kept as text. JSON import defaults to `title`, `content`/`text`/`description`, and `tags`. Customize fields with `--mapping fields.json` or a multipart `mapping` value. Metadata import uses an explicit scalar allowlist. PDFs that require OCR are reported as extraction failures.

## REST API

```sh
curl -H "Authorization: Bearer $SEARCH_API_KEY" http://127.0.0.1:8080/api/v1/indexes
curl -X POST http://127.0.0.1:8080/api/v1/indexes/software/search \
  -H "Authorization: Bearer $SEARCH_API_KEY" -H 'Content-Type: application/json' \
  -d '{"query":"database","filters":[{"field":"tag","equals":"database"}],"limit":10,"explain":true}'
curl -X POST http://127.0.0.1:8080/api/v1/indexes/software/uploads \
  -H "Authorization: Bearer $SEARCH_API_KEY" -F 'files=@README.md'
```

See [API guide](docs/API.md), [OpenAPI](docs/openapi.json), and [query syntax](docs/QUERY_SYNTAX.md).

## Web workspace

Choose an index in the header. Search supports completion, syntax help, source/tag/language/content-type filters, highlighted results, pagination, and score explanations. Indexes, documents, ingestion, jobs, analytics, and settings are available from the workspace navigation. The interface supports dark, light, and AMOLED themes. The browser keeps its administrator key in memory and persists only the theme preference.

![Desktop search results in the software documentation demo](docs/screenshots/search-desktop.png)

[Mobile screenshot](docs/screenshots/search-mobile.png)

## Configuration and crawling

The default data path is `./data/index.db` and the default listener is `127.0.0.1:8080`. Precedence is flags, environment variables, JSON configuration, then defaults. Pass `--config search.example.json` or set `SEARCH_CONFIG`. Environment overrides include `SEARCH_DATA_DIR`, `SEARCH_ADDRESS`, `SEARCH_WORKERS`, `SEARCH_QUERY_TIMEOUT_MS`, `SEARCH_CRAWL_WORKERS`, `SEARCH_ANALYTICS`, and `SEARCH_LOG_LEVEL`. See [example configuration](search.example.json).

A crawl uses a bounded same-origin queue, configurable depth, page count, delay, timeout, response size, user agent, and path patterns. Robots exclusions apply to ordinary URLs and redirects. Public addresses are allowed by default. Private or loopback origins require an exact entry in `internal_crawl_origins`, set by the instance operator. Configure egress rules and crawl only material you have permission to index. See [Security model](docs/SECURITY_MODEL.md).

```sh
./search-engine crawl software https://docs.example.org/ --depth 1 --pages 10
./search-engine --server http://127.0.0.1:8080 jobs list
```

## Docker

```sh
docker compose up --build
docker compose exec search sh -c 'cat /run/search/bootstrap.key && rm /run/search/bootstrap.key'
```

Compose binds the service to host loopback and stores the database in the named `search-data` volume. The first start creates a key in a container-only tmpfs and the second command displays and removes it. The database holds its hash. If the temporary copy was lost, stop Compose and run `docker compose run --rm --no-deps search auth create recovery` against the same volume, then restart the service.

## Backup and restore

```sh
./search-engine backup create search-backup.db
./search-engine backup verify search-backup.db
./search-engine backup restore search-backup.db ./recovered-data
./search-engine --data-dir ./recovered-data index list
```

The CLI opens the source database in local mode. Backup streams a consistent bbolt transaction snapshot. Restore requires a new destination directory. Backup includes extracted text and administrator-key hashes. Protect it accordingly. See [storage format](docs/STORAGE_FORMAT.md).

## Architecture and verification

[Architecture](ARCHITECTURE.md) covers the consistency model and service boundaries. [Algorithms](docs/ALGORITHMS.md) works through postings, Boolean and phrase search, ranking, edit distance, top-k, and updates. The [Go example](examples/basic/main.go) uses the engine directly.

```sh
go test ./...
go test -race ./...
go vet ./...
npm --prefix web run lint
npm --prefix web test
go test ./pkg/engine -run '^$' -bench . -benchmem
./search-engine benchmark --documents 1000 --format json
./search-engine evaluate
```

See [benchmark results](docs/BENCHMARKS.md), [relevance evaluation](docs/RELEVANCE_EVALUATION.md), and the [implementation record](IMPLEMENTATION_PLAN.md).

## Known limitations

The service has one administrative role and a single bbolt writer. Rebuilds take one transaction and can use substantial memory. Posting-heavy queries still scan encoded delta boundaries to read field frequencies. Position decoding happens for phrase candidates after posting intersection. Metadata filtering currently reads matching documents to apply scalar predicates. Offset pagination has a finite window. Crawling fetches HTML sequentially within each job and does not render JavaScript. English stemming is optional and other languages use Unicode tokenization. Search analytics are local, process-scoped, and opt-in. A future release could add a frequency-only header, compact filter records, and segment-based rebuilding if larger-corpus profiles justify them.

See [Security policy](SECURITY.md), [contribution guide](CONTRIBUTING.md), and [interview guide](INTERVIEW_GUIDE.md). MIT licensed.
