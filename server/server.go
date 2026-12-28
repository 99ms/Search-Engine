package server

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"search-engine/internal/crawler"
	"search-engine/internal/ingest"
	"search-engine/pkg/engine"
)

//go:embed all:ui
var ui embed.FS

type API struct {
	engine   *engine.Engine
	jobs     *crawler.Jobs
	config   Config
	keys     map[string]bool
	logger   *slog.Logger
	searches chan struct{}
	uploads  chan struct{}
	history  history
	rate     rateLimit
	count    atomic.Uint64
}

type rateLimit struct {
	mu     sync.Mutex
	last   time.Time
	tokens float64
}

func (l *rateLimit) allow(rate int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	l.tokens = min(float64(rate*2), l.tokens+now.Sub(l.last).Seconds()*float64(rate))
	l.last = now
	if l.tokens < 1 {
		return false
	}
	l.tokens--
	return true
}

func New(e *engine.Engine, jobs *crawler.Jobs, cfg Config, logger *slog.Logger) (http.Handler, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	keys, err := loadKeys(e)
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, errors.New("no administrator keys configured; run auth create before serving")
	}
	if logger == nil {
		logger = slog.Default()
	}
	a := &API{engine: e, jobs: jobs, config: cfg, keys: keys, logger: logger, searches: make(chan struct{}, cfg.SearchConcurrency), uploads: make(chan struct{}, 2)}
	api := http.NewServeMux()
	api.HandleFunc("GET /api/v1/indexes", a.indexes)
	api.HandleFunc("POST /api/v1/indexes", a.create)
	api.HandleFunc("GET /api/v1/indexes/{index}", a.index)
	api.HandleFunc("PATCH /api/v1/indexes/{index}", a.configure)
	api.HandleFunc("DELETE /api/v1/indexes/{index}", a.deleteIndex)
	api.HandleFunc("GET /api/v1/indexes/{index}/stats", a.statistics)
	api.HandleFunc("POST /api/v1/indexes/{index}/verify", a.verify)
	api.HandleFunc("POST /api/v1/indexes/{index}/rebuild", a.rebuild)
	api.HandleFunc("GET /api/v1/indexes/{index}/documents", a.documents)
	api.HandleFunc("POST /api/v1/indexes/{index}/documents", a.limitIngestion(a.upsert))
	api.HandleFunc("GET /api/v1/indexes/{index}/documents/{id}", a.document)
	api.HandleFunc("PUT /api/v1/indexes/{index}/documents/{id}", a.limitIngestion(a.replace))
	api.HandleFunc("DELETE /api/v1/indexes/{index}/documents/{id}", a.deleteDocument)
	api.HandleFunc("POST /api/v1/indexes/{index}/search", a.search)
	api.HandleFunc("GET /api/v1/indexes/{index}/suggestions", a.suggest)
	api.HandleFunc("POST /api/v1/indexes/{index}/uploads", a.limitIngestion(a.upload))
	api.HandleFunc("POST /api/v1/indexes/{index}/crawl", a.crawl)
	api.HandleFunc("GET /api/v1/jobs", a.listJobs)
	api.HandleFunc("GET /api/v1/jobs/{id}", a.getJob)
	api.HandleFunc("POST /api/v1/jobs/{id}/cancel", a.cancelJob)
	api.HandleFunc("GET /api/v1/analytics", func(w http.ResponseWriter, r *http.Request) { respond(w, 200, a.history.snapshot(a.config.Analytics)) })
	api.HandleFunc("DELETE /api/v1/analytics", func(w http.ResponseWriter, r *http.Request) { a.history.clear(); w.WriteHeader(204) })
	api.HandleFunc("GET /api/v1/system", a.system)
	api.HandleFunc("/api/v1/", func(w http.ResponseWriter, r *http.Request) {
		// Let ServeMux determine Allow for known patterns.
		if r.Pattern == "/api/v1/" {
			problem(w, 404, "not_found", "no such API route")
		}
	})
	root := http.NewServeMux()
	root.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { respond(w, 200, map[string]string{"status": "ok"}) })
	root.HandleFunc("GET /ready", func(w http.ResponseWriter, r *http.Request) {
		if _, err := a.engine.Indexes(r.Context()); err != nil {
			problem(w, 503, "unavailable", "database is unavailable")
			return
		}
		respond(w, 200, map[string]string{"status": "ready"})
	})
	root.Handle("/api/", a.protect(api))
	web := static()
	root.Handle("GET /{$}", web)
	root.Handle("GET /assets/", web)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; style-src 'self' 'unsafe-inline'")
		root.ServeHTTP(w, r)
	}), nil
}

func static() http.Handler {
	assets, _ := fs.Sub(ui, "ui")
	if _, err := assets.Open("index.html"); err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "Web assets are unavailable. Build the React application before compiling the binary.", 503)
		})
	}
	files := http.FileServerFS(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && !strings.HasPrefix(r.URL.Path, "/assets/") {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/" {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) { w.status = code; w.ResponseWriter.WriteHeader(code) }

func (a *API) protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		requestID := strconv.FormatUint(a.count.Add(1), 36)
		w.Header().Set("X-Request-ID", requestID)
		if !a.rate.allow(a.config.RequestsPerSecond) {
			w.Header().Set("Retry-After", "1")
			problem(w, 429, "rate_limit", "request rate exceeded")
			return
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || len(token) != 46 || !a.keys[keyDigest(token)] {
			w.Header().Set("WWW-Authenticate", "Bearer")
			problem(w, 401, "unauthorized", "valid administrator key required")
			return
		}
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(sw, r)
		a.logger.Info("request", "id", requestID, "method", r.Method, "route", r.Pattern, "index", r.PathValue("index"), "job", jobID(r), "status", sw.status, "duration", time.Since(start))
	})
}

func jobID(r *http.Request) string {
	if strings.HasPrefix(r.Pattern, "GET /api/v1/jobs/") || strings.HasPrefix(r.Pattern, "POST /api/v1/jobs/") {
		return r.PathValue("id")
	}
	return ""
}

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func problem(w http.ResponseWriter, status int, code, message string) {
	respond(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, engine.ErrInvalid):
		problem(w, 400, "invalid_input", err.Error())
	case errors.Is(err, engine.ErrNotFound):
		problem(w, 404, "not_found", "index, document or job was not found")
	case errors.Is(err, engine.ErrConflict):
		problem(w, 409, "conflict", err.Error())
	case errors.Is(err, engine.ErrLimit):
		problem(w, 422, "resource_limit", err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		problem(w, 504, "timeout", "operation timed out")
	case errors.Is(err, context.Canceled):
		problem(w, 408, "cancelled", "operation cancelled")
	default:
		problem(w, 500, "internal", "operation failed")
	}
}

func decode(w http.ResponseWriter, r *http.Request, target any, limit int64) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		invalidJSON(w, err)
		return false
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		invalidJSON(w, err)
		return false
	}
	return true
}

func invalidJSON(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		problem(w, 413, "body_size", "request body exceeds the configured maximum")
		return
	}
	problem(w, 400, "invalid_json", "expected a single JSON value with supported fields")
}

func confirmed(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Query().Get("confirm") == "true" {
		return true
	}
	problem(w, 400, "confirmation_required", "set confirm=true to confirm this operation")
	return false
}

func result[T any](w http.ResponseWriter, status int, v T, err error) {
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, status, v)
}
func done(w http.ResponseWriter, err error) {
	if err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(204)
}
func indexID(r *http.Request) string { return r.PathValue("index") }

func (a *API) indexes(w http.ResponseWriter, r *http.Request) {
	v, err := a.engine.Indexes(r.Context())
	result(w, 200, v, err)
}
func (a *API) create(w http.ResponseWriter, r *http.Request) {
	var input engine.Index
	if !decode(w, r, &input, 16<<10) {
		return
	}
	if input.Ranking == (engine.Ranking{}) {
		input.Ranking = a.config.Ranking
	}
	v, err := a.engine.Create(r.Context(), input)
	result(w, 201, v, err)
}
func (a *API) index(w http.ResponseWriter, r *http.Request) {
	v, err := a.engine.Index(r.Context(), indexID(r))
	result(w, 200, v, err)
}
func (a *API) statistics(w http.ResponseWriter, r *http.Request) {
	v, err := a.engine.Statistics(r.Context(), indexID(r))
	result(w, 200, v, err)
}
func (a *API) configure(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name        *string         `json:"name"`
		Description *string         `json:"description"`
		Ranking     *engine.Ranking `json:"ranking"`
	}
	if !decode(w, r, &input, 16<<10) {
		return
	}
	v, err := a.engine.Configure(r.Context(), indexID(r), input.Name, input.Description, input.Ranking)
	result(w, 200, v, err)
}
func (a *API) deleteIndex(w http.ResponseWriter, r *http.Request) {
	if confirmed(w, r) {
		done(w, a.engine.DeleteIndex(r.Context(), indexID(r)))
	}
}
func (a *API) verify(w http.ResponseWriter, r *http.Request) {
	done(w, a.engine.Verify(r.Context(), indexID(r)))
}
func (a *API) rebuild(w http.ResponseWriter, r *http.Request) {
	if confirmed(w, r) {
		done(w, a.engine.Rebuild(r.Context(), indexID(r)))
	}
}

func queryInt(r *http.Request, key string, d int) (int, error) {
	value := r.URL.Query().Get(key)
	if value == "" {
		return d, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%w: %s must be an integer", engine.ErrInvalid, key)
	}
	return n, nil
}
func (a *API) documents(w http.ResponseWriter, r *http.Request) {
	offset, err := queryInt(r, "offset", 0)
	if err != nil {
		fail(w, err)
		return
	}
	limit, err := queryInt(r, "limit", 50)
	if err != nil {
		fail(w, err)
		return
	}
	if offset > 100000 {
		fail(w, engine.ErrLimit)
		return
	}
	v, err := a.engine.Documents(r.Context(), indexID(r), r.URL.Query().Get("source"), offset, limit)
	result(w, 200, v, err)
}
func (a *API) document(w http.ResponseWriter, r *http.Request) {
	v, err := a.engine.Document(r.Context(), indexID(r), r.PathValue("id"))
	result(w, 200, v, err)
}

func (a *API) upsert(w http.ResponseWriter, r *http.Request) {
	var raw json.RawMessage
	if !decode(w, r, &raw, a.config.UploadBytes) {
		return
	}
	var docs []engine.Document
	if len(raw) > 0 && raw[0] == '[' {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(&docs); err != nil {
			invalidJSON(w, err)
			return
		}
	} else {
		var d engine.Document
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&d); err != nil {
			invalidJSON(w, err)
			return
		}
		docs = []engine.Document{d}
	}
	if len(docs) == 0 || len(docs) > min(250, a.config.Extraction.Documents) {
		fail(w, engine.ErrLimit)
		return
	}
	for i := range docs {
		if docs[i].SourceType == "directory" {
			fail(w, fmt.Errorf("%w: directory provenance is reserved for CLI ingestion", engine.ErrInvalid))
			return
		}
		if len(docs[i].Content) > a.config.Extraction.TextBytes {
			fail(w, engine.ErrLimit)
			return
		}
		if docs[i].SourceType == "" {
			docs[i].SourceType = "json"
		}
	}
	v, err := a.engine.Upsert(r.Context(), indexID(r), docs)
	result(w, 200, v, err)
}
func (a *API) replace(w http.ResponseWriter, r *http.Request) {
	var d engine.Document
	if !decode(w, r, &d, int64(a.config.Extraction.TextBytes)+256<<10) {
		return
	}
	if len(d.Content) > a.config.Extraction.TextBytes {
		fail(w, engine.ErrLimit)
		return
	}
	d.ID = r.PathValue("id")
	v, err := a.engine.Replace(r.Context(), indexID(r), d)
	result(w, 200, v, err)
}
func (a *API) deleteDocument(w http.ResponseWriter, r *http.Request) {
	if confirmed(w, r) {
		done(w, a.engine.Delete(r.Context(), indexID(r), r.PathValue("id")))
	}
}

func (a *API) search(w http.ResponseWriter, r *http.Request) {
	var options engine.SearchOptions
	if !decode(w, r, &options, 64<<10) {
		return
	}
	maxWindow := a.config.ResultWindow
	if options.Limit == 0 {
		options.Limit = min(20, maxWindow)
	}
	if options.Offset > maxWindow-options.Limit {
		fail(w, engine.ErrLimit)
		return
	}
	select {
	case a.searches <- struct{}{}:
		defer func() { <-a.searches }()
	default:
		problem(w, 429, "search_busy", "search concurrency limit reached")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(a.config.QueryTimeoutMS)*time.Millisecond)
	defer cancel()
	v, err := a.engine.Search(ctx, indexID(r), options)
	if err == nil && a.config.Analytics {
		a.history.record(observation{v.DurationMS, v.Total == 0, indexID(r)})
	}
	result(w, 200, v, err)
}
func (a *API) suggest(w http.ResponseWriter, r *http.Request) {
	limit, err := queryInt(r, "limit", 8)
	if err != nil {
		fail(w, err)
		return
	}
	select {
	case a.searches <- struct{}{}:
		defer func() { <-a.searches }()
	default:
		problem(w, 429, "search_busy", "search concurrency limit reached")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(a.config.QueryTimeoutMS)*time.Millisecond)
	defer cancel()
	v, err := a.engine.Suggest(ctx, indexID(r), r.URL.Query().Get("q"), r.URL.Query().Get("typo") == "true", limit)
	result(w, 200, v, err)
}

func (a *API) limitIngestion(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		select {
		case a.uploads <- struct{}{}:
			defer func() { <-a.uploads }()
			next(w, r)
		default:
			problem(w, 429, "upload_busy", "ingestion concurrency limit reached")
		}
	}
}

func (a *API) upload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, a.config.UploadBytes)
	parts, err := r.MultipartReader()
	if err != nil {
		problem(w, 400, "invalid_upload", "expected multipart form data")
		return
	}
	var inputs []ingest.Input
	var mapping ingest.Mapping
	seen := map[string]bool{}
	for partCount := 0; ; partCount++ {
		p, err := parts.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			invalidJSON(w, err)
			return
		}
		if partCount >= min(250, a.config.Extraction.Documents)+1 {
			fail(w, engine.ErrLimit)
			return
		}
		if p.FormName() == "mapping" && p.FileName() == "" {
			raw, err := ingest.ReadLimited(p, 16<<10)
			if err != nil {
				fail(w, err)
				return
			}
			if err = json.Unmarshal(raw, &mapping); err != nil {
				invalidJSON(w, err)
				return
			}
			continue
		}
		if p.FormName() != "files" || p.FileName() == "" || len(inputs) >= min(250, a.config.Extraction.Documents) {
			problem(w, 400, "invalid_upload", "expected file parts named files")
			return
		}
		name := path.Base(strings.ReplaceAll(p.FileName(), "\\", "/"))
		if name == "." || name == ".." || seen[name] {
			problem(w, 400, "invalid_upload", "file names must be unique in each upload")
			return
		}
		seen[name] = true
		// Retain at most one byte above the per-file limit so other files can still be ingested.
		raw, err := io.ReadAll(io.LimitReader(p, a.config.Extraction.FileBytes+1))
		if err != nil {
			invalidJSON(w, err)
			return
		}
		if _, err = io.Copy(io.Discard, p); err != nil {
			invalidJSON(w, err)
			return
		}
		inputs = append(inputs, ingest.Input{Name: name, Source: name, SourceType: "upload", Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(raw)), nil }})
	}
	if len(inputs) == 0 {
		problem(w, 400, "invalid_upload", "select at least one file")
		return
	}
	report, err := ingest.Run(r.Context(), a.engine, indexID(r), inputs, a.config.Extraction, mapping, nil)
	result(w, 200, report, err)
}

func (a *API) jobsAvailable(w http.ResponseWriter) bool {
	if a.jobs != nil {
		return true
	}
	problem(w, 503, "unavailable", "crawl workers are unavailable")
	return false
}
func (a *API) crawl(w http.ResponseWriter, r *http.Request) {
	if !a.jobsAvailable(w) {
		return
	}
	var o crawler.Options
	if !decode(w, r, &o, 32<<10) {
		return
	}
	v, err := a.jobs.Start(r.Context(), indexID(r), o)
	result(w, 202, v, err)
}
func (a *API) listJobs(w http.ResponseWriter, r *http.Request) {
	if a.jobsAvailable(w) {
		respond(w, 200, a.jobs.List())
	}
}
func (a *API) getJob(w http.ResponseWriter, r *http.Request) {
	if a.jobsAvailable(w) {
		v, err := a.jobs.Get(r.PathValue("id"))
		result(w, 200, v, err)
	}
}
func (a *API) cancelJob(w http.ResponseWriter, r *http.Request) {
	if a.jobsAvailable(w) {
		done(w, a.jobs.Cancel(r.PathValue("id")))
	}
}

func (a *API) system(w http.ResponseWriter, r *http.Request) {
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	jobs := []crawler.Job{}
	if a.jobs != nil {
		jobs = a.jobs.List()
	}
	pending, running := 0, 0
	for _, j := range jobs {
		if j.Status == "queued" {
			pending++
		}
		if j.Status == "running" {
			running++
		}
	}
	respond(w, 200, map[string]any{"format": engine.Format, "database_bytes": a.engine.Size(), "heap_bytes": memory.Alloc, "active_searches": len(a.searches), "active_uploads": len(a.uploads), "crawl_pending": pending, "crawl_running": running, "extraction_workers": a.config.Extraction.Workers, "query_timeout_ms": a.config.QueryTimeoutMS, "max_window": a.config.ResultWindow, "upload_bytes": a.config.UploadBytes, "crawl_max_pages": a.config.CrawlPages, "analytics": a.config.Analytics})
}
