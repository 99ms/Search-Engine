package ingest

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"search-engine/pkg/engine"
)

type Input struct {
	Name       string
	Source     string
	SourceType string
	Modified   time.Time
	Open       func() (io.ReadCloser, error)
}

type Failure struct {
	Source string `json:"source"`
	Error  string `json:"error"`
}

type Report struct {
	Accepted   int             `json:"accepted"`
	Added      int             `json:"added"`
	Updated    int             `json:"updated"`
	Unchanged  int             `json:"unchanged"`
	Duplicates int             `json:"duplicates"`
	Removed    int             `json:"removed"`
	Failures   []Failure       `json:"failures"`
	Seen       map[string]bool `json:"-"`
}

type extraction struct {
	source string
	docs   []engine.Document
	err    error
}

// Run applies backpressure through queues sized to the extraction worker count.
// Each successful commit is atomic, and cancellation leaves earlier commits visible.
func Run(ctx context.Context, e *engine.Engine, index string, inputs []Input, l Limits, m Mapping, progress func(string, error)) (Report, error) {
	report := Report{Failures: []Failure{}, Seen: map[string]bool{}}
	if err := l.Validate(); err != nil {
		return report, err
	}
	if len(inputs) > l.Documents {
		return report, engine.ErrLimit
	}
	if _, err := e.Index(ctx, index); err != nil {
		return report, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	todo := make(chan Input, l.Workers)
	ready := make(chan extraction, l.Workers)
	var workers sync.WaitGroup
	for range l.Workers {
		workers.Go(func() {
			for in := range todo {
				docs, err := extractInput(ctx, in, l, m)
				select {
				case ready <- extraction{in.Source, docs, err}:
				case <-ctx.Done():
					return
				}
			}
		})
	}
	go func() {
		defer close(todo)
		for _, in := range inputs {
			select {
			case todo <- in:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() { workers.Wait(); close(ready) }()
	var batch []engine.Document
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		defer func() { batch = batch[:0] }()
		results, err := e.Upsert(ctx, index, batch)
		if err != nil {
			if len(batch) == 1 && (errors.Is(err, engine.ErrInvalid) || errors.Is(err, engine.ErrLimit)) {
				report.Failures = append(report.Failures, Failure{batch[0].Source, err.Error()})
				if progress != nil {
					progress(batch[0].Source, err)
				}
				return nil
			}
			if !errors.Is(err, engine.ErrInvalid) && !errors.Is(err, engine.ErrLimit) {
				return err
			}
			for _, d := range batch {
				one, err := e.Upsert(ctx, index, []engine.Document{d})
				if err != nil {
					if !errors.Is(err, engine.ErrInvalid) && !errors.Is(err, engine.ErrLimit) {
						return err
					}
					report.Failures = append(report.Failures, Failure{d.Source, err.Error()})
					if progress != nil {
						progress(d.Source, err)
					}
					continue
				}
				results = append(results, one...)
			}
		}
		for _, result := range results {
			report.Seen[result.ID] = true
			switch result.Status {
			case "added":
				report.Added++
			case "updated":
				report.Updated++
			case "unchanged":
				report.Unchanged++
			}
			if result.Duplicate {
				report.Duplicates++
			}
		}
		return nil
	}
	count := 0
	var failure error
	for item := range ready {
		if failure != nil {
			continue
		}
		if item.err != nil {
			report.Failures = append(report.Failures, Failure{item.source, item.err.Error()})
			if progress != nil {
				progress(item.source, item.err)
			}
			continue
		}
		report.Accepted++
		for _, d := range item.docs {
			count++
			if count > l.Documents {
				failure = engine.ErrLimit
				cancel()
				break
			}
			batch = append(batch, d)
			if len(batch) >= l.Batch {
				if err := flush(); err != nil {
					failure = err
					cancel()
					break
				}
			}
		}
		if progress != nil {
			progress(item.source, nil)
		}
	}
	if failure != nil {
		return report, failure
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	return report, flush()
}

func extractInput(ctx context.Context, in Input, l Limits, m Mapping) ([]engine.Document, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r, err := in.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	docs, err := Extract(ctx, in.Name, in.Source, in.SourceType, r, l, m)
	for i := range docs {
		docs[i].Modified = in.Modified
	}
	return docs, err
}

type DirectoryOptions struct {
	Recursive  bool
	Hidden     bool
	Sync       bool
	Extensions []string
	Exclude    []string
}

func Directory(ctx context.Context, e *engine.Engine, index, root string, l Limits, m Mapping, o DirectoryOptions, progress func(string, error)) (Report, error) {
	if err := l.Validate(); err != nil {
		return Report{}, err
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return Report{}, err
	}
	info, err := os.Lstat(absolute)
	if err != nil {
		return Report{}, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return Report{}, fmt.Errorf("%w: expected a real directory", engine.ErrInvalid)
	}
	directoryKey := fmt.Sprintf("dir:%x/", sha256.Sum256([]byte(absolute)))
	for _, pattern := range o.Exclude {
		if _, err := filepath.Match(pattern, ""); err != nil {
			return Report{}, err
		}
	}
	var inputs []Input
	selected := func(relative string) bool {
		parts := strings.Split(relative, "/")
		if !o.Recursive && len(parts) > 1 {
			return false
		}
		for i, part := range parts {
			if !o.Hidden && strings.HasPrefix(part, ".") {
				return false
			}
			prefix := strings.Join(parts[:i+1], "/")
			for _, pattern := range o.Exclude {
				matched, _ := filepath.Match(pattern, prefix)
				basename, _ := filepath.Match(pattern, part)
				if matched || basename {
					return false
				}
			}
		}
		return Supported(relative) && (len(o.Extensions) == 0 || slices.Contains(o.Extensions, strings.ToLower(filepath.Ext(relative))))
	}
	rootFS, err := os.OpenRoot(absolute)
	if err != nil {
		return Report{}, err
	}
	defer rootFS.Close()
	err = fs.WalkDir(rootFS.FS(), ".", func(relative string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if relative == "." {
			return nil
		}
		if d.IsDir() {
			if !o.Recursive || (!o.Hidden && strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			for _, pattern := range o.Exclude {
				a, _ := filepath.Match(pattern, relative)
				b, _ := filepath.Match(pattern, d.Name())
				if a || b {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !d.Type().IsRegular() || !selected(relative) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if len(inputs) >= l.Documents {
			return engine.ErrLimit
		}
		inputs = append(inputs, Input{Name: relative, Source: directoryKey + relative, SourceType: "directory", Modified: info.ModTime().UTC(), Open: func() (io.ReadCloser, error) {
			entry, err := rootFS.Lstat(relative)
			if err != nil {
				return nil, err
			}
			if !entry.Mode().IsRegular() {
				return nil, fmt.Errorf("%w: file changed type", engine.ErrInvalid)
			}
			return rootFS.Open(relative)
		}})
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	report, err := Run(ctx, e, index, inputs, l, m, progress)
	if err != nil || !o.Sync || len(report.Failures) > 0 {
		return report, err
	}
	// A source represented by a failed extraction is never removed by synchronization.
	present := map[string]bool{}
	for _, in := range inputs {
		present[in.Source] = true
	}
	var remove []string
	for offset := 0; ; offset += 250 {
		docs, err := e.Documents(ctx, index, directoryKey, offset, 250)
		if err != nil {
			return report, err
		}
		for _, d := range docs {
			if d.SourceType == "directory" && selected(strings.TrimPrefix(d.Source, directoryKey)) && (!present[d.Source] || !report.Seen[d.ID]) {
				remove = append(remove, d.ID)
			}
		}
		if len(docs) < 250 {
			break
		}
	}
	for len(remove) > 0 {
		count := min(250, len(remove))
		if err := e.Delete(ctx, index, remove[:count]...); err != nil {
			return report, err
		}
		report.Removed += count
		remove = remove[count:]
	}
	return report, nil
}
