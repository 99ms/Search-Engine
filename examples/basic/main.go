package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"search-engine/pkg/engine"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "search-engine-example-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	e, err := engine.Open(filepath.Join(dir, "index.db"))
	if err != nil {
		return err
	}
	defer e.Close()
	if _, err = e.Create(ctx, engine.Index{ID: "notes"}); err != nil {
		return err
	}
	if _, err = e.Upsert(ctx, "notes", []engine.Document{{ExternalID: "intro", Title: "Database migration", Content: "Rehearse your rollback before deployment."}}); err != nil {
		return err
	}
	result, err := e.Search(ctx, "notes", engine.SearchOptions{Query: `title:"database migration"`, Explain: true})
	if err != nil {
		return err
	}
	for _, hit := range result.Hits {
		fmt.Printf("%0.3f  %s\n", hit.Score, hit.Document.Title)
	}
	return nil
}
