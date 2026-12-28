// Package demo supplies original demonstration collections and labelled queries.
package demo

import (
	"context"
	"errors"

	"search-engine/pkg/engine"
)

type Collection struct {
	ID        string
	Name      string
	Documents []engine.Document
}

var Collections = []Collection{
	{"software", "Software Engineering Documentation", []engine.Document{
		{ID: "migration", Title: "Database migration and rollback", Content: "A database migration changes the schema in a controlled release. Validate reversible steps, use transactional DDL where supported, and rehearse rollback on a staging snapshot.", Tags: []string{"database", "deployment"}},
		{ID: "pool", Title: "Connection pooling", Content: "A bounded database connection pool limits concurrent sessions. Set acquisition timeouts, measure contention, and release connections when a transaction finishes.", Tags: []string{"database", "performance"}},
		{ID: "http", Title: "HTTP API design", Content: "Use idempotent PUT requests for replacement and return structured HTTP errors. Document retry semantics, pagination and authentication for API clients.", Tags: []string{"api", "networking"}},
		{ID: "workers", Title: "Backpressure in Go worker pools", Content: "A bounded channel slows the producer when workers are busy. Use context cancellation and join workers during shutdown. Measure queue depth before increasing concurrency.", Tags: []string{"golang", "performance"}},
		{ID: "micro", Title: "Microservice deployment", Content: "Deploy a microservice using staged rollouts, readiness checks and durable configuration. Fail fast when a required database connection is unavailable.", Tags: []string{"deployment"}},
		{ID: "tests", Title: "Testing persistent systems", Content: "Integration tests reopen a temporary database and verify that readers see either the old or new transaction. Fuzz parsers and use the race detector for concurrent test scenarios.", Tags: []string{"testing"}},
		{ID: "network", Title: "Network request deadlines", Content: "Budget time for name resolution, connection setup and the application response. Propagate request cancellation so slow downstream calls release resources.", Tags: []string{"networking", "performance"}},
		{ID: "storage", Title: "Storage indexing essentials", Content: "Sorted posting lists map index terms to documents. A positional inverted index supports phrases, intersections and relevance ranking.", Tags: []string{"storage", "search"}},
	}},
	{"catalogue", "Product Catalogue", []engine.Document{
		{ID: "microphone", Title: "USB Cardioid Microphone", Content: "A compact desktop microphone with a mute switch and direct monitor output.", Tags: []string{"audio", "usb"}, Metadata: map[string]any{"category": "audio", "price": 79.0, "in_stock": true}},
		{ID: "keyboard", Title: "Compact Mechanical Keyboard", Content: "A wired mechanical keyboard with quiet tactile switches and a detachable cable.", Tags: []string{"accessories", "usb"}, Metadata: map[string]any{"category": "accessories", "price": 98.0, "in_stock": true}},
		{ID: "ssd", Title: "Portable Solid State Drive", Content: "A pocket-sized storage drive with a rugged case and USB-C connection.", Tags: []string{"storage", "usb"}, Metadata: map[string]any{"category": "storage", "price": 129.0, "in_stock": false}},
	}},
	{"knowledge", "Technical Knowledge Base", []engine.Document{
		{ID: "port", Title: "Server port already in use", Content: "Check which process owns the listen address. Stop it if appropriate or configure another port, then relaunch the service.", Tags: []string{"troubleshooting", "networking"}},
		{ID: "install", Title: "Install the standalone binary", Content: "Extract the release archive, add the executable to your PATH and run the version command. Create an administrator key before starting the server.", Tags: []string{"installation"}},
		{ID: "locked", Title: "Database file is locked", Content: "Only one process can own the embedded database. Use the server API while the service is running, or stop the service before running local maintenance.", Tags: []string{"troubleshooting", "database"}},
	}},
}

func Load(ctx context.Context, e *engine.Engine) error {
	for _, collection := range Collections {
		_, err := e.Create(ctx, engine.Index{ID: collection.ID, Name: collection.Name, Description: "Original synthetic demonstration collection"})
		if errors.Is(err, engine.ErrConflict) {
			continue
		}
		if err != nil {
			return err
		}
		documents := append([]engine.Document(nil), collection.Documents...)
		for i := range documents {
			documents[i].SourceType = "demo"
			documents[i].Source = "demo/" + collection.ID + "/" + documents[i].ID
		}
		if _, err = e.Upsert(ctx, collection.ID, documents); err != nil {
			return err
		}
	}
	return nil
}
