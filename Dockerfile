FROM node:24-alpine AS frontend
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.26.12-alpine AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,id=search-engine-go-mod,target=/go/pkg/mod go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY pkg/ pkg/
COPY server/ server/
COPY --from=frontend /src/server/ui/ server/ui/
RUN --mount=type=cache,id=search-engine-go-mod,target=/go/pkg/mod CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/search-engine ./cmd/search-engine

FROM alpine:3.23
RUN addgroup -S -g 10001 search && adduser -S -D -H -u 10001 -G search search \
    && mkdir -p /data /run/search && chown 10001:10001 /data /run/search
COPY --from=backend /out/search-engine /usr/local/bin/search-engine
COPY docker/entrypoint.sh /usr/local/bin/search-entrypoint
RUN chmod 755 /usr/local/bin/search-entrypoint
USER 10001:10001
ENV SEARCH_DATA_DIR=/data SEARCH_ADDRESS=0.0.0.0:8080
VOLUME ["/data"]
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/search-entrypoint"]
CMD ["serve"]
