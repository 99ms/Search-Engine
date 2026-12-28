package ingest

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"search-engine/pkg/engine"
)

func TestPDFExtraction(t *testing.T) {
	pdf := func(pageContent string) []byte {
		var output bytes.Buffer
		output.WriteString("%PDF-1.4\n")
		objects := []string{
			"<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>",
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(pageContent), pageContent),
			"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		}
		var offsets []int
		for i, object := range objects {
			offsets = append(offsets, output.Len())
			fmt.Fprintf(&output, "%d 0 obj\n%s\nendobj\n", i+1, object)
		}
		xref := output.Len()
		fmt.Fprintf(&output, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
		for _, offset := range offsets {
			fmt.Fprintf(&output, "%010d 00000 n \n", offset)
		}
		fmt.Fprintf(&output, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
		return output.Bytes()
	}
	docs, err := Extract(t.Context(), "sample.pdf", "sample.pdf", "upload", bytes.NewReader(pdf("BT /F1 12 Tf 72 720 Td (Database migration) Tj ET")), Defaults(), Mapping{})
	if err != nil || len(docs) != 1 || !strings.Contains(docs[0].Content, "Database migration") {
		t.Fatal(docs, err)
	}
	_, err = Extract(t.Context(), "blank.pdf", "blank.pdf", "upload", bytes.NewReader(pdf("q Q")), Defaults(), Mapping{})
	if err == nil || !strings.Contains(err.Error(), "OCR") {
		t.Fatalf("missing OCR diagnostic: %v", err)
	}
}

func TestMappedJSON(t *testing.T) {
	docs, err := Extract(context.Background(), "data.json", "data.json", "upload", strings.NewReader(`[{"id":"1","name":"One","overview":"test notes","secret":"pin","price":42}]`), Defaults(), Mapping{Title: "name", Content: []string{"overview"}, Metadata: []string{"price"}})
	if err != nil || len(docs) != 1 || docs[0].Content != "test notes" || docs[0].ExternalID != "data.json#1" || len(docs[0].Metadata) != 1 {
		t.Fatal(docs, err)
	}
}

func TestDirectorySyncAndLimits(t *testing.T) {
	ctx := context.Background()
	e, err := engine.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if _, err = e.Create(ctx, engine.Index{ID: "docs"}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	files := map[string]string{"notes.txt": "database migration", ".hidden.txt": "secret", "ignored.txt": "hidden notes"}
	for name, value := range files {
		if err = os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	options := DirectoryOptions{Recursive: true, Exclude: []string{"ignored*"}}
	report, err := Directory(ctx, e, "docs", dir, Defaults(), Mapping{}, options, nil)
	if err != nil || report.Added != 1 {
		t.Fatal(report, err)
	}
	report, err = Directory(ctx, e, "docs", dir, Defaults(), Mapping{}, options, nil)
	if err != nil || report.Unchanged != 1 {
		t.Fatal(report, err)
	}
	if err = os.Remove(filepath.Join(dir, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	report, err = Directory(ctx, e, "docs", dir, Defaults(), Mapping{}, options, nil)
	if err != nil || report.Removed != 0 {
		t.Fatal(report, err)
	}
	options.Sync = true
	report, err = Directory(ctx, e, "docs", dir, Defaults(), Mapping{}, options, nil)
	if err != nil || report.Removed != 1 {
		t.Fatal(report, err)
	}
	result, err := e.Search(ctx, "docs", engine.SearchOptions{Query: "database"})
	if err != nil || result.Total != 0 {
		t.Fatal(result, err)
	}
}

func TestHTMLExtraction(t *testing.T) {
	page, err := HTML(strings.NewReader(`<html lang="en"><title>Title</title><body><nav><a href="/next">Navigation</a></nav><article>Useful <em>content</em><script>ignored</script></article></body></html>`), 1024)
	if err != nil || page.Title != "Title" || page.Content != "Useful content" || page.Language != "en" || len(page.Links) != 1 {
		t.Fatal(page, err)
	}
}

func FuzzJSONImport(f *testing.F) {
	f.Add(`{"title":"Notes","content":"Document"}`)
	f.Add(`[[{"invalid":true}]]`)
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 32768 {
			t.Skip()
		}
		_, _ = Extract(context.Background(), "data.json", "data.json", "test", strings.NewReader(input), Defaults(), Mapping{})
	})
}
