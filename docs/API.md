# HTTP API

Use `Authorization: Bearer <administrator-key>` for every `/api/v1` route. `GET /health` and `GET /ready` are public status checks. Errors from implemented handlers use `{"error":{"code":"invalid_input","message":"..."}}`. Requests carry an `X-Request-ID` response header on the API. Keys survive restarts and can be revoked locally while the server is stopped.

| Method | Path | Operation |
|---|---|---|
| GET, POST | `/api/v1/indexes` | List or create indexes |
| GET, PATCH, DELETE | `/api/v1/indexes/{index}` | Inspect, rename/update ranking, or delete |
| GET | `/api/v1/indexes/{index}/stats` | Read dictionary count, document count, field lengths and settings |
| POST | `/api/v1/indexes/{index}/verify` | Verify stored records and derived data |
| POST | `/api/v1/indexes/{index}/rebuild` | Regenerate derived data |
| GET, POST | `/api/v1/indexes/{index}/documents` | Page through metadata or upsert one document or a batch |
| GET, PUT, DELETE | `/api/v1/indexes/{index}/documents/{id}` | Inspect, replace, or delete a document |
| POST | `/api/v1/indexes/{index}/uploads` | Ingest multipart parts named `files` and optional `mapping` JSON |
| POST | `/api/v1/indexes/{index}/search` | Search a collection |
| GET | `/api/v1/indexes/{index}/suggestions` | Complete a term or offer a typo suggestion |
| POST | `/api/v1/indexes/{index}/crawl` | Queue a crawl and return HTTP 202 |
| GET | `/api/v1/jobs`, `/api/v1/jobs/{id}` | Inspect crawl jobs |
| POST | `/api/v1/jobs/{id}/cancel` | Cancel a queued or running crawl |
| GET, DELETE | `/api/v1/analytics` | Read or clear process-scoped analytics |
| GET | `/api/v1/system` | Runtime and configured limits |

Append `?confirm=true` to index deletion, index rebuild, and document deletion. Maintenance operations return HTTP 204 on success. Document listing takes `limit`, `offset`, and optional `source` prefix. Suggestions take `q`, `limit`, and `typo=true`.

Index creation accepts an `id`, optional display name and description, selectable fields, analysis options, and ranking options. Patches can change `name`, `description` or `ranking`. The document model accepts stable `id` or `external_id`, title, extracted content, tags, language, provenance, dates, and scalar metadata. The server sets index ID, checksum, and indexing timestamp. Replacing a document keeps its original provenance. With no source or external ID, identical content within a source type gets the same fallback identity.

A query body can use `query`, `all`, `sort`, `limit`, `offset`, `explain`, `snippet_length`, and `filters`. Sort accepts `relevance`, `title`, `indexed`, or `modified`. Filters are conjunctive. Source type, MIME type, tag, source and language accept exact string `equals`. Indexed and modified timestamps accept inclusive RFC 3339 `since` and `until`. Fields named `metadata.<key>` accept string or Boolean equality or inclusive numeric `min`/`max`. The hit list contains stored metadata and structured text segments. Complete extracted content is available through the document endpoint.

Crawling accepts `seed`, `depth`, `pages`, `timeout_ms`, `delay_ms`, `max_bytes`, and path-pattern arrays `include` and `exclude`. The HTTP API cannot change the operator's egress policy. Jobs progress through queued, running, completed, failed, cancelled, or interrupted. A completed job can contain skipped pages or per-page errors.

See [OpenAPI specification](openapi.json) and [security model](SECURITY_MODEL.md).
