package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"search-engine/internal/crawler"
	"search-engine/pkg/engine"
)

func TestAPIWorkflow(t *testing.T) {
	e, err := engine.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	_, token, err := NewKey(e, "test")
	if err != nil {
		t.Fatal(err)
	}
	current, err := loadKeys(e)
	if err != nil || current[token] || !current[keyDigest(token)] {
		t.Fatal("credential was not hashed")
	}
	jobs, err := crawler.NewJobs(t.Context(), e, crawler.Policy{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.Close()
	cfg := Defaults()
	cfg.Analytics = true
	cfg.RequestsPerSecond = 1000
	handler, err := New(e, jobs, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	makeRequest := func(method, path, body, key string, want int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+key)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("%s %s got %d want %d: %s", method, path, response.Code, want, response.Body.String())
		}
		return response
	}
	makeRequest("GET", "/health", "", "", 200)
	makeRequest("GET", "/ready", "", "", 200)
	makeRequest("GET", "/api/v1/indexes", "", "", 401)
	makeRequest("POST", "/api/v1/indexes", `{"id":"docs","name":"Documentation"}`, token, 201)
	makeRequest("POST", "/api/v1/indexes", `{"id":"docs"}`, token, 409)
	makeRequest("POST", "/api/v1/indexes", `{"unexpected":true}`, token, 400)
	makeRequest("PATCH", "/api/v1/indexes/docs", `{"name":"Renamed"}`, token, 200)
	makeRequest("POST", "/api/v1/indexes/docs/documents", `[{"id":"1","title":"Database article","content":"database schema migration","tags":["demo"]},{"id":"2","title":"Database reference","content":"mysql database reference"}]`, token, 200)
	var raw bytes.Buffer
	multipartWriter := multipart.NewWriter(&raw)
	file, err := multipartWriter.CreateFormFile("files", "guide.md")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(file, "# Worker guide\nGoroutine cancellation.")
	if err = multipartWriter.Close(); err != nil {
		t.Fatal(err)
	}
	upload := httptest.NewRequest("POST", "/api/v1/indexes/docs/uploads", &raw)
	upload.Header.Set("Authorization", "Bearer "+token)
	upload.Header.Set("Content-Type", multipartWriter.FormDataContentType())
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, upload)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"added":1`) {
		t.Fatal(response.Code, response.Body.String())
	}
	result := makeRequest("POST", "/api/v1/indexes/docs/search", `{"query":"database","limit":1,"filters":[{"field":"tag","equals":"demo"}]}`, token, 200)
	var hits engine.Result
	if err = json.Unmarshal(result.Body.Bytes(), &hits); err != nil || hits.Total != 1 || hits.Hits[0].Document.ID != "1" {
		t.Fatal(hits, err)
	}
	makeRequest("POST", "/api/v1/indexes/docs/search", `{"query":"database","offset":1,"limit":1}`, token, 200)
	makeRequest("POST", "/api/v1/indexes/docs/search", `{"query":"database OR"}`, token, 400)
	makeRequest("PUT", "/api/v1/indexes/docs/documents/1", `{"title":"Replacement","content":"freshwater"}`, token, 200)
	makeRequest("POST", "/api/v1/indexes/docs/verify", "", token, http.StatusNoContent)
	makeRequest("GET", "/api/v1/jobs", "", token, 200)
	makeRequest("POST", "/api/v1/indexes/docs/crawl", `{"seed":"file:///bad"}`, token, 400)
	makeRequest("DELETE", "/api/v1/indexes/docs/documents/1", "", token, 400)
	makeRequest("DELETE", "/api/v1/indexes/docs/documents/1?confirm=true", "", token, 204)
	makeRequest("GET", "/api/v1/indexes/docs/documents/1", "", token, 404)
	makeRequest("GET", "/api/v1/analytics", "", token, 200)
	makeRequest("DELETE", "/api/v1/indexes/docs?confirm=true", "", token, 204)
	keys, err := Keys(e)
	if err != nil || len(keys) != 1 {
		t.Fatal(keys, err)
	}
	if err = RevokeKey(e, keys[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err = New(e, jobs, cfg, nil); err == nil {
		t.Fatal("revoked key was accepted after restart")
	}
}
