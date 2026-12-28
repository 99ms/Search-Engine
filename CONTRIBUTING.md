# Contributing

Install Go 1.26.12 or later and Node.js 24. Run the relevant unit and integration tests before proposing a change.

```sh
gofmt -w cmd internal pkg server examples
go vet ./...
go test ./...
go test -race ./...
npm --prefix web ci
npm --prefix web run lint
npm --prefix web test
npm --prefix web run build
go build -o search-engine ./cmd/search-engine
(cd web && npx playwright install chromium && npm run e2e)
```

Preserve fixture determinism and use local HTTP test servers. Describe changes to on-disk formats, explain ranking changes using the labelled evaluation, and record baseline and follow-up measurements for performance claims.
