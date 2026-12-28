# Search Engine

Keep algorithms and bbolt transactions in pkg/engine. Ingestion and crawl packages produce canonical documents. HTTP and Cobra call the same engine. The React application consumes the HTTP API.

Format Go with gofmt and run go vet and go test ./... before completing changes. Run go test -race ./... where a C toolchain is available. Use the committed npm lockfile and run npm ci, npm test and npm run build in web. Use controlled fixtures for network tests.

Validate untrusted data at boundaries. Publish index changes atomically, preserve source identity, and keep crawl egress and API authentication enabled. Report measured benchmarks with corpus, hardware, and command.
