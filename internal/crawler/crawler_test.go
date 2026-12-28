package crawler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"search-engine/pkg/engine"
)

func crawlEngine(t *testing.T) *engine.Engine {
	t.Helper()
	e, err := engine.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	if _, err = e.Create(context.Background(), engine.Index{ID: "docs"}); err != nil {
		t.Fatal(err)
	}
	return e
}
func TestAddressPolicy(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1", "169.254.169.254", "100.100.100.200", "fe80::1", "0.0.0.0", "240.0.0.1", "224.0.0.1", "2001:db8::1", "64:ff9b::7f00:1", "192.0.2.2"} {
		if allowedAddress(netip.MustParseAddr(ip), false) {
			t.Fatalf("accepted %s", ip)
		}
	}
	for _, ip := range []string{"8.8.8.8", "2606:4700::1111"} {
		if !allowedAddress(netip.MustParseAddr(ip), false) {
			t.Fatalf("denied %s", ip)
		}
	}
	if !allowedAddress(netip.MustParseAddr("127.0.0.1"), true) || allowedAddress(netip.MustParseAddr("169.254.169.254"), true) {
		t.Fatal("incorrect internal exception")
	}
}

func TestCrawlControlledWebsite(t *testing.T) {
	var blocked, other atomic.Int64
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { other.Add(1) }))
	defer external.Close()
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprintln(w, "User-agent: *\nDisallow: /secret")
		case "/secret":
			blocked.Add(1)
		case "/forward":
			http.Redirect(w, r, "/guide", 302)
		case "/external":
			http.Redirect(w, r, external.URL, 302)
		default:
			w.Header().Set("Content-Type", "text/html")
			if r.URL.Path == "/" {
				fmt.Fprintln(w, `<main>database instructions <a href="/forward">guide</a><a href="/forward#fragment">same</a><a href="/secret">secret</a><a href="/external">blocked</a></main>`)
			} else {
				fmt.Fprintln(w, `<main>storage design <a href="/deep">deep</a></main>`)
			}
		}
	}))
	defer service.Close()
	e := crawlEngine(t)
	o := Options{Seed: service.URL, Depth: 1, Pages: 8, DelayMS: 100}
	if err := Crawl(t.Context(), e, "docs", o, Policy{}, nil); err == nil {
		t.Fatal("local crawl should require administrator configuration")
	}
	policy := Policy{InternalOrigins: []string{service.URL}}
	var progress Progress
	if err := Crawl(t.Context(), e, "docs", o, policy, func(p Progress) error { progress = p; return nil }); err != nil {
		t.Fatal(err)
	}
	if progress.Indexed != 2 || progress.Processed != 4 || blocked.Load() != 0 || other.Load() != 0 {
		t.Fatal(progress, blocked.Load(), other.Load())
	}
	result, err := e.Search(t.Context(), "docs", engine.SearchOptions{Query: "storage"})
	if err != nil || result.Total != 1 {
		t.Fatal(result, err)
	}
}

func TestJobCancellationAndRestart(t *testing.T) {
	e := crawlEngine(t)
	raw, err := json.Marshal(Job{ID: "interrupted", Index: "docs", Status: "running"})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.SaveState("crawl", "interrupted", raw); err != nil {
		t.Fatal(err)
	}
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer service.Close()
	jobs, err := NewJobs(t.Context(), e, Policy{InternalOrigins: []string{service.URL}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.Close()
	prior, err := jobs.Get("interrupted")
	if err != nil || prior.Status != "interrupted" {
		t.Fatal(prior, err)
	}
	job, err := jobs.Start(t.Context(), "docs", Options{Seed: service.URL})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		current, _ := jobs.Get(job.ID)
		if current.Status == "running" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if err := jobs.Cancel(job.ID); err != nil {
		t.Fatal(err)
	}
	current, err := jobs.Get(job.ID)
	if err != nil || current.Status != "cancelled" {
		t.Fatal(current, err)
	}
}

func FuzzURL(f *testing.F) {
	for _, s := range []string{"https://example.com/path#fragment", "http://user:pass@localhost/", "\xff", "http://[::ffff:10.0.0.1]/"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		u, err := normalize(s)
		if err == nil && (u.Hostname() == "" || u.User != nil || u.Fragment != "") {
			t.Fatal(u)
		}
	})
}
