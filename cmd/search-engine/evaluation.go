package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"search-engine/internal/demo"
	"search-engine/pkg/engine"
)

func (a *app) evaluate() *cobra.Command {
	return &cobra.Command{Use: "evaluate", Short: "Measure relevance on labelled synthetic queries", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		path, err := os.MkdirTemp("", "search-relevance-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(path)
		e, err := engine.Open(filepath.Join(path, "corpus.db"))
		if err != nil {
			return err
		}
		defer e.Close()
		if err = demo.Load(cmd.Context(), e); err != nil {
			return err
		}
		type label struct {
			query, intent string
			relevant      map[string]int
		}
		labels := []label{
			{"database", "General database guidance", map[string]int{"migration": 3, "pool": 2, "tests": 1}},
			{"database rollback", "Reversible schema changes", map[string]int{"migration": 3}},
			{`"database migration"`, "Exact contiguous phrase", map[string]int{"migration": 3}},
			{"context cancellation", "Cancellation design for busy work", map[string]int{"workers": 3, "network": 2}},
			{"database AND transaction", "Documents on database transactions", map[string]int{"tests": 2, "pool": 3}},
			{"micro*", "Microservice deployment terminology", map[string]int{"micro": 3}},
			{"databse~1", "Database typo", map[string]int{"migration": 3, "pool": 2, "tests": 1}},
			{"title:storage", "Storage in title", map[string]int{"storage": 3}},
			{"index", "Search indexing", map[string]int{"storage": 3}},
		}
		for _, mode := range []string{"tf", "bm25", "weighted"} {
			var precision, recall, mrr, ndcg float64
			for _, q := range labels {
				result, err := e.Search(cmd.Context(), "software", engine.SearchOptions{Query: q.query, Limit: 3, Baseline: mode})
				if err != nil {
					return err
				}
				matched := 0
				dcg := 0.0
				for i, hit := range result.Hits {
					grade := q.relevant[hit.Document.ID]
					if grade > 0 {
						matched++
						if matched == 1 {
							mrr += 1 / float64(i+1)
						}
					}
					dcg += (math.Exp2(float64(grade)) - 1) / math.Log2(float64(i+2))
				}
				grades := make([]int, 0, len(q.relevant))
				for _, grade := range q.relevant {
					grades = append(grades, grade)
				}
				slices.Sort(grades)
				slices.Reverse(grades)
				ideal := 0.0
				for i, grade := range grades[:min(3, len(grades))] {
					ideal += (math.Exp2(float64(grade)) - 1) / math.Log2(float64(i+2))
				}
				precision += float64(matched) / 3
				recall += float64(matched) / float64(len(grades))
				ndcg += dcg / ideal
				fmt.Fprintf(cmd.OutOrStdout(), "%s  %-26s  %d/%d  %s\n", mode, q.query, matched, len(grades), q.intent)
			}
			n := float64(len(labels))
			fmt.Fprintf(cmd.OutOrStdout(), "%s  P@3 %.4f  R@3 %.4f  MRR@3 %.4f  nDCG@3 %.4f\n", mode, precision/n, recall/n, mrr/n, ndcg/n)
		}
		return nil
	}}
}

func (a *app) benchmark() *cobra.Command {
	var size int
	cmd := &cobra.Command{Use: "benchmark", Short: "Measure a deterministic synthetic corpus in a temporary database", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if size < 100 || size > 100000 {
			return errors.New("--documents must be between 100 and 100000")
		}
		stats, err := benchmarkCorpus(cmd.Context(), size)
		if err != nil {
			return err
		}
		return a.print(cmd.OutOrStdout(), stats)
	}}
	cmd.Flags().IntVar(&size, "documents", 1000, "Synthetic corpus size")
	return cmd
}

func benchmarkCorpus(ctx context.Context, size int) (map[string]any, error) {
	root, err := os.MkdirTemp("", "search-benchmark-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(root)
	path := filepath.Join(root, "corpus.db")
	e, err := engine.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if e != nil {
			e.Close()
		}
	}()
	if _, err = e.Create(ctx, engine.Index{ID: "bench"}); err != nil {
		return nil, err
	}
	rng := rand.New(rand.NewPCG(21, 8))
	topics := []string{"database migration", "http caching", "worker queues", "testing workflows", "network troubleshooting", "storage indexing", "microservice deployment", "query ranking", "accessibility audit", "product catalogue"}
	parts := []string{"Verify the request deadline and inspect the structured error response.", "Capture a representative benchmark before changing production limits.", "Validate transactional consistency by reopening the data directory.", "Review configuration defaults and compare the deployment documentation.", "Keep monitoring and retries bounded during a network incident.", "Inspect phrase positions and ranking scores with a controlled collection."}
	start := time.Now()
	var samplePeak uint64
	for offset := 0; offset < size; offset += 100 {
		var documents []engine.Document
		for i := offset; i < min(offset+100, size); i++ {
			topic := topics[rng.IntN(len(topics))]
			var description strings.Builder
			description.WriteString("Reference guide for " + topic + ". ")
			for range 5 + rng.IntN(10) {
				description.WriteString(parts[rng.IntN(len(parts))])
				description.WriteByte(' ')
			}
			if i%997 == 0 {
				description.WriteString("The heliotrope audit tracks an uncommon deployment marker. ")
			}
			content := description.String()
			if i%250 == 1 {
				content = "Common maintenance note. Confirm that the index is readable before deployment."
			}
			documents = append(documents, engine.Document{ID: fmt.Sprintf("doc-%06d", i), Title: topic, Content: content, SourceType: "synthetic", Tags: []string{"guide", strings.Split(topic, " ")[0]}, Metadata: map[string]any{"revision": i % 17, "category": topic}})
		}
		if _, err = e.Upsert(ctx, "bench", documents); err != nil {
			return nil, err
		}
		var memory runtime.MemStats
		runtime.ReadMemStats(&memory)
		samplePeak = max(samplePeak, memory.HeapAlloc)
	}
	duration := time.Since(start)
	stats := map[string]any{"documents": size, "index_seconds": duration.Seconds(), "documents_per_second": float64(size) / duration.Seconds(), "database_bytes": e.Size(), "sampled_indexing_heap_bytes": samplePeak, "go": runtime.Version(), "os": runtime.GOOS, "arch": runtime.GOARCH, "logical_cpus": runtime.NumCPU(), "indexing_workers": 1}
	for label, query := range map[string]string{"term": "database", "phrase": `"database migration"`, "prefix": "micro*", "fuzzy": "databse~1"} {
		// Warm up the file cache before recording each query family.
		if _, err = e.Search(ctx, "bench", engine.SearchOptions{Query: query}); err != nil {
			return nil, err
		}
		samples := make([]float64, 12)
		for i := range samples {
			start := time.Now()
			if _, err = e.Search(ctx, "bench", engine.SearchOptions{Query: query}); err != nil {
				return nil, err
			}
			samples[i] = float64(time.Since(start)) / float64(time.Millisecond)
		}
		slices.Sort(samples)
		stats[label+"_median_ms"] = (samples[5] + samples[6]) / 2
		stats[label+"_p95_ms"] = samples[11]
	}
	start = time.Now()
	if _, err = e.Upsert(ctx, "bench", []engine.Document{{ID: "doc-000000", Content: "A replacement document about benchmarking and retrieval."}}); err != nil {
		return nil, err
	}
	stats["update_ms"] = float64(time.Since(start)) / float64(time.Millisecond)
	if err = e.Close(); err != nil {
		return nil, err
	}
	e = nil
	start = time.Now()
	e, err = engine.Open(path)
	if err != nil {
		return nil, err
	}
	stats["reopen_ms"] = float64(time.Since(start)) / float64(time.Millisecond)
	start = time.Now()
	failures := make(chan error, 4)
	var workers sync.WaitGroup
	for range 4 {
		workers.Go(func() {
			for range 8 {
				if _, err := e.Search(ctx, "bench", engine.SearchOptions{Query: "database"}); err != nil {
					failures <- err
					return
				}
			}
		})
	}
	workers.Wait()
	close(failures)
	for err := range failures {
		return nil, err
	}
	stats["parallel_queries_per_second"] = 32 / time.Since(start).Seconds()
	return stats, nil
}
