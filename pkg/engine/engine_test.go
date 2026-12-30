package engine

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func openTest(t testing.TB) *Engine {
	t.Helper()
	e, err := Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	})
	return e
}

func createTest(t testing.TB, e *Engine, id string) {
	t.Helper()
	if _, err := e.Create(context.Background(), Index{ID: id, Analysis: Analysis{StopWords: true}}); err != nil {
		t.Fatal(err)
	}
}

func putTest(t testing.TB, e *Engine, id string, docs ...Document) []Mutation {
	t.Helper()
	mutations, err := e.Upsert(context.Background(), id, docs)
	if err != nil {
		t.Fatal(err)
	}
	return mutations
}

func TestAnalyzer(t *testing.T) {
	input := "  Café Cafe\u0301 HTTP API FastAPI PostgreSQL C++ snake_case kebab-case, 42! the the " + strings.Repeat("a", 300) + " after"
	tokens := Analyze(input, "en", Analysis{})
	want := []string{"café", "café", "http", "api", "fastapi", "postgresql", "c++", "snake_case", "kebab-case", "42", "the", "the", "after"}
	for i, v := range want {
		if tokens[i].Term != v || tokens[i].Start >= tokens[i].End {
			t.Fatalf("token %d = %#v", i, tokens[i])
		}
	}
	if len(tokens) != len(want) || tokens[len(tokens)-1].Position != 13 {
		t.Fatalf("unexpected positions: %#v", tokens)
	}
	if got := Analyze("running runners", "en-US", Analysis{Stemming: true}); got[0].Term != "run" {
		t.Fatal(got)
	}
	if got := Analyze("running", "fr", Analysis{Stemming: true}); got[0].Term != "running" {
		t.Fatal(got)
	}
	if Analyze(" \n\t", "en", Analysis{}) != nil {
		t.Fatal("whitespace yielded tokens")
	}
	if rankedTerm("the", Analysis{StopWords: true}) || rankedTerm("x", Analysis{MinLength: 2}) {
		t.Fatal("ranking rules ignored")
	}
}

func TestPostingEncodingAndSets(t *testing.T) {
	original := posting{{0, 2, 900}, nil, {1, 9}}
	raw := encodePosting(original)
	restored, err := decodePosting(raw)
	if err != nil {
		t.Fatal(err)
	}
	for i := range original {
		if !slices.Equal(original[i], restored[i]) {
			t.Fatal(restored)
		}
	}
	frequencies, err := postingFrequencies(raw)
	if err != nil || frequencies != (fieldFrequencies{3, 0, 2}) {
		t.Fatalf("frequencies = %v, error = %v", frequencies, err)
	}
	for _, invalid := range [][]byte{nil, {255}, {1, 0}, {0, 0, 0}, append(slices.Clone(raw), 0)} {
		if _, err := postingFrequencies(invalid); !errors.Is(err, errInvalidPosting) {
			t.Fatalf("accepted invalid posting framing %v, error = %v", invalid, err)
		}
	}
	for _, invalid := range [][]byte{nil, {255}, {1, 0}, {2, 0, 0, 0, 0}, append(raw, 0)} {
		if _, err := decodePosting(invalid); err == nil {
			t.Fatalf("accepted invalid record %v", invalid)
		}
	}
	a, b := []uint64{1, 4, 7, 9}, []uint64{2, 4, 8, 9}
	if !slices.Equal(intersect(a, b), []uint64{4, 9}) || !slices.Equal(union(a, b), []uint64{1, 2, 4, 7, 8, 9}) || !slices.Equal(difference(a, b), []uint64{1, 7}) {
		t.Fatal("invalid merge")
	}
}

func TestSearchDecodesPositionsOnlyForPhraseCandidates(t *testing.T) {
	e := openTest(t)
	createTest(t, e, "docs")
	putTest(t, e, "docs",
		Document{ID: "a", Content: "database database"},
		Document{ID: "b", Content: "database migration database"},
	)
	ctx := t.Context()
	repeated, err := e.Search(ctx, "docs", SearchOptions{Query: `content:"database database"`})
	if err != nil || repeated.Total != 1 || repeated.Hits[0].Document.ID != "a" {
		t.Fatalf("repeated phrase: %+v, error = %v", repeated, err)
	}
	// Keep a valid frequency and varint framing but repeat a position in "a".
	// A query should only encounter that invalid delta when matching its positions.
	err = e.db.Update(func(tx *bolt.Tx) error {
		b, _, err := collection(tx, "docs")
		if err != nil {
			return err
		}
		id := b.Bucket(idsKey).Get([]byte("a"))
		return b.Bucket(postingsKey).Bucket([]byte("database")).Put(id, []byte{0, 2, 0, 0, 0})
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"content:database", "data*", "databse~1", "database AND NOT absent"} {
		result, err := e.Search(ctx, "docs", SearchOptions{Query: query, Explain: true})
		if err != nil || result.Total != 2 || result.Hits[0].Document.ID != "a" || result.Hits[0].Explanation[0].Frequency != 2 {
			t.Fatalf("%q: %+v, error = %v", query, result, err)
		}
	}
	result, err := e.Search(ctx, "docs", SearchOptions{Query: `content:"database migration"`})
	if err != nil || result.Total != 1 || result.Hits[0].Document.ID != "b" {
		t.Fatalf("selective phrase: %+v, error = %v", result, err)
	}
	if _, err := e.Search(ctx, "docs", SearchOptions{Query: `"database database"`}); !errors.Is(err, errInvalidPosting) {
		t.Fatalf("expected phrase candidate decoding error, got %v", err)
	}
}

func TestQueryParser(t *testing.T) {
	expr, err := Parse(`title:(database OR cache) AND NOT content:"bad \"word\""`, false)
	if err != nil || expr.Kind != "and" || expr.Left.Left.Kind != "or" || expr.Right.Left.Left.Value != `bad "word"` {
		t.Fatalf("%#v %v", expr, err)
	}
	expr, err = Parse("a OR b AND c NOT d", false)
	if err != nil || expr.Kind != "or" || expr.Right.Kind != "and" || expr.Right.Right.Kind != "not" {
		t.Fatalf("%#v %v", expr, err)
	}
	for _, input := range []string{"", "()", "a OR", "a b)", `"unfinished`, "a~3", "*", "a**", "bad:x", "a\x00b", strings.Repeat("(", 25) + "a" + strings.Repeat(")", 25)} {
		if _, err := Parse(input, false); err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
}

func TestBM25AndDistance(t *testing.T) {
	expected := math.Log1p(3.5/2.5) * (2 * 2.2) / (2 + 1.2*(.25+.75*2))
	if got := bm25(5, 2, 2, 20, 10, 1.2, .75); math.Abs(got-expected) > 1e-12 {
		t.Fatalf("got %v expected %v", got, expected)
	}
	if bm25(0, 0, 0, 0, 0, 1.2, .75) != 0 || bm25(5, 1, 1, 10, 10, 1.2, .75) <= bm25(5, 4, 1, 10, 10, 1.2, .75) {
		t.Fatal("incorrect IDF")
	}
	for _, tc := range []struct {
		a, b        string
		limit, want int
	}{
		{"databse", "database", 1, 1}, {"database", "data", 2, 3}, {"ca", "café", 2, 2}, {"café", "cafe", 1, 1}, {"abc", "axc", 1, 1}, {"", "xyz", 2, 3}, {"abc", "acb", 2, 2}, {"abc", "abc", 0, 0},
	} {
		if got := levenshtein([]rune(tc.a), []rune(tc.b), tc.limit); got != tc.want {
			t.Fatalf("%q %q = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestSearchWorkflow(t *testing.T) {
	ctx := context.Background()
	e := openTest(t)
	createTest(t, e, "main")
	createTest(t, e, "other")
	putTest(t, e, "main",
		Document{ID: "a", Title: "Database migration", Content: "Café database of database", Tags: []string{"backend"}, Metadata: map[string]any{"price": 15}},
		Document{ID: "b", Title: "Operations", Content: "database storage migration mysql microservice database"},
		Document{ID: "c", Title: "Café", Content: "<img src=x> microphone database the database"},
	)
	putTest(t, e, "other", Document{ID: "d", Title: "Database migration"})
	cases := []struct {
		query string
		want  []string
	}{
		{"database AND migration", []string{"a", "b"}},
		{"database NOT mysql", []string{"a", "c"}},
		{`"database migration"`, []string{"a"}},
		{`content:"database the database"`, []string{"c"}},
		{`content:"database database"`, nil},
		{"micro*", []string{"b", "c"}},
		{"databse~1", []string{"a", "b", "c"}},
		{"title:database", []string{"a"}},
		{"(micro* OR title:database) AND NOT mysql", []string{"a", "c"}},
		{"NOT NOT migration", []string{"a", "b"}},
	}
	for _, tc := range cases {
		r, err := e.Search(ctx, "main", SearchOptions{Query: tc.query})
		if err != nil {
			t.Fatal(tc.query, err)
		}
		var ids []string
		for _, hit := range r.Hits {
			ids = append(ids, hit.Document.ID)
		}
		slices.Sort(ids)
		if !slices.Equal(ids, tc.want) || r.Total != len(tc.want) {
			t.Fatalf("%s: %v (want %v)", tc.query, ids, tc.want)
		}
	}
	min := 10.
	result, err := e.Search(ctx, "main", SearchOptions{Query: "database", Explain: true, Filters: []Filter{{Field: "metadata.price", Min: &min}}})
	if err != nil || result.Total != 1 || result.Hits[0].Document.ID != "a" || len(result.Hits[0].Explanation) < 2 {
		t.Fatalf("%+v %v", result, err)
	}
	result, err = e.Search(ctx, "main", SearchOptions{Query: "database", Limit: 1})
	if err != nil || result.Total != 3 || result.Hits[0].Document.ID != "a" {
		t.Fatalf("%+v %v", result, err)
	}
	result, err = e.Search(ctx, "main", SearchOptions{Query: "database", Limit: 1, Offset: 1, Sort: "title"})
	if err != nil || len(result.Hits) != 1 || result.Hits[0].Document.ID != "a" {
		t.Fatalf("%+v %v", result, err)
	}
	if _, err = e.Search(ctx, "main", SearchOptions{Query: "database OR NOT mysql"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	suggestions, err := e.Suggest(ctx, "main", "databse", true, 5)
	if err != nil || len(suggestions) != 1 || suggestions[0].Term != "database" {
		t.Fatal(suggestions, err)
	}
}

func TestIncrementalBackupAndRebuild(t *testing.T) {
	ctx := context.Background()
	e := openTest(t)
	createTest(t, e, "test")
	a := Document{Source: "a.txt", SourceType: "file", Title: "First", Content: "the old database"}
	b := Document{Source: "b.txt", SourceType: "file", Title: "Second", Content: a.Content}
	writes := putTest(t, e, "test", a, b)
	if writes[0].Duplicate || !writes[1].Duplicate {
		t.Fatal(writes)
	}
	if write := putTest(t, e, "test", a)[0]; write.Status != "unchanged" || write.ID != writes[0].ID || !write.Duplicate {
		t.Fatal(write)
	}
	a.Content = "new storage"
	if write := putTest(t, e, "test", a)[0]; write.Status != "updated" || write.ID != writes[0].ID {
		t.Fatal(write)
	}
	if _, err := e.Upsert(ctx, "test", []Document{{ID: "invalid", Content: "valid"}, {}}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := e.Document(ctx, "test", "invalid"); !errors.Is(err, ErrNotFound) {
		t.Fatal("part of failed batch was written")
	}
	if err := e.Delete(ctx, "test", writes[1].ID, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := e.Document(ctx, "test", writes[1].ID); err != nil {
		t.Fatal("failed deletion did not roll back", err)
	}
	if err := e.Delete(ctx, "test", writes[1].ID); err != nil {
		t.Fatal(err)
	}
	if err := e.Verify(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	before, err := e.Search(ctx, "test", SearchOptions{Query: "storage OR database"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Rebuild(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	if err := e.Verify(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "backup.db")
	if err := e.Backup(ctx, backup); err != nil {
		t.Fatal(err)
	}
	snapshot, err := Open(backup)
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	after, err := snapshot.Search(ctx, "test", SearchOptions{Query: "storage OR database"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.Hits, after.Hits) {
		t.Fatalf("rebuild and restore changed hits")
	}
	if err := snapshot.DeleteIndex(ctx, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err = snapshot.Index(ctx, "test"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err = e.Replace(ctx, "test", Document{ID: "missing", Title: "Replacement"}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestConcurrentIndexSnapshots(t *testing.T) {
	ctx := context.Background()
	e := openTest(t)
	createTest(t, e, "stress")
	expected := Document{ID: "hot", Title: "database", Content: "database"}
	putTest(t, e, "stress", expected)
	var workers sync.WaitGroup
	for range 4 {
		workers.Go(func() {
			for range 25 {
				r, err := e.Search(ctx, "stress", SearchOptions{Query: "database OR cache"})
				if err != nil || r.Total > 1 || len(r.Hits) != r.Total {
					t.Errorf("inconsistent result: %+v %v", r, err)
					return
				}
			}
		})
	}
	workers.Go(func() {
		for i := range 25 {
			if i%5 == 0 {
				if err := e.Delete(ctx, "stress", "hot"); err != nil {
					t.Error(err)
					return
				}
			}
			d := expected
			if i%2 == 0 {
				d.Title, d.Content = "cache", "cache"
			}
			if _, err := e.Upsert(ctx, "stress", []Document{d}); err != nil {
				t.Error(err)
				return
			}
		}
	})
	workers.Go(func() {
		for range 4 {
			if err := e.Rebuild(ctx, "stress"); err != nil {
				t.Error(err)
				return
			}
		}
	})
	workers.Wait()
	if err := e.Verify(ctx, "stress"); err != nil {
		t.Fatal(err)
	}
}

func TestUnicodeSnippet(t *testing.T) {
	text := strings.Repeat("é ", 40) + "<b>Cafe\u0301</b> " + strings.Repeat("世界 ", 40)
	got := snippet(text, "en", Analysis{}, map[string]bool{"café": true}, 35)
	var matched string
	for _, segment := range got {
		if segment.Match {
			matched = segment.Text
		}
	}
	if matched != "Cafe\u0301" {
		t.Fatalf("lost original spelling: %v", got)
	}
}

func TestVerifyDetectsCorruptionAndRebuildRepairsDerivedData(t *testing.T) {
	e := openTest(t)
	createTest(t, e, "docs")
	putTest(t, e, "docs", Document{ID: "a", Content: "persistent database"})
	if err := e.db.Update(func(tx *bolt.Tx) error {
		b, _, err := collection(tx, "docs")
		if err != nil {
			return err
		}
		postings := b.Bucket(postingsKey).Bucket([]byte("database"))
		return postings.Put(key(1), []byte{255})
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.Verify(t.Context(), "docs"); err == nil {
		t.Fatal("verification accepted corrupt posting")
	}
	if err := e.Rebuild(t.Context(), "docs"); err != nil {
		t.Fatal(err)
	}
	if err := e.Verify(t.Context(), "docs"); err != nil {
		t.Fatal(err)
	}
}

func TestPrefixExpansionLimit(t *testing.T) {
	e := openTest(t)
	createTest(t, e, "docs")
	var text strings.Builder
	for i := range 65 {
		text.WriteString("prefix")
		text.WriteRune(rune('一' + i))
		text.WriteByte(' ')
	}
	putTest(t, e, "docs", Document{ID: "expansion", Content: text.String()})
	if _, err := e.Search(t.Context(), "docs", SearchOptions{Query: "pre*"}); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
}

func FuzzQuery(f *testing.F) {
	for _, s := range []string{"(a OR b) AND NOT c", `title:"the river"`, "a~2", "\xff", strings.Repeat("(", 100)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { _, _ = Parse(s, false) })
}
func FuzzAnalyze(f *testing.F) {
	f.Add("C++ café \xff")
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 1<<16 {
			t.Skip()
		}
		for _, token := range Analyze(s, "en", Analysis{Stemming: true}) {
			if token.Start < 0 || token.End > len(s) || token.Start >= token.End {
				t.Fatal(token)
			}
		}
	})
}
func FuzzPosting(f *testing.F) {
	f.Add(encodePosting(posting{{0, 127}, nil, {3}}))
	f.Add([]byte{255, 255})
	f.Fuzz(func(t *testing.T, s []byte) {
		if len(s) > 1<<16 {
			t.Skip()
		}
		frequencies, framingErr := postingFrequencies(s)
		if p, err := decodePosting(s); err == nil {
			if framingErr != nil || frequencies != (fieldFrequencies{uint32(len(p[0])), uint32(len(p[1])), uint32(len(p[2]))}) {
				t.Fatalf("frequency scan disagrees with full decoder: %v, %v", frequencies, framingErr)
			}
			if _, err := decodePosting(encodePosting(p)); err != nil {
				t.Fatal(err)
			}
		}
	})
}
func FuzzSnippet(f *testing.F) {
	f.Add("Some Café content")
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 1<<16 {
			t.Skip()
		}
		_ = snippet(s, "en", Analysis{}, map[string]bool{"café": true}, 64)
	})
}

func FuzzFilter(f *testing.F) {
	f.Add("metadata.price", "1")
	f.Add("tag", "backend")
	f.Fuzz(func(t *testing.T, field, value string) {
		o := SearchOptions{Filters: []Filter{{Field: field, Equals: value}}}
		if validateSearch(&o) == nil {
			_ = filtersMatch(Document{Tags: []string{"backend"}, Metadata: map[string]any{"price": 1.}}, o.Filters)
		}
	})
}

func BenchmarkAnalyze(b *testing.B) {
	input := strings.Repeat("A database migration updates the schema in a bounded transaction. Café HTTP C++ snake_case. ", 100)
	b.ReportAllocs()
	for b.Loop() {
		_ = Analyze(input, "en", Analysis{})
	}
}
func BenchmarkPostingIntersection(b *testing.B) {
	a, c := make([]uint64, 10000), make([]uint64, 10000)
	for i := range a {
		a[i] = uint64(i * 2)
		c[i] = uint64(i * 3)
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = intersect(a, c)
	}
}
func BenchmarkPostingUnion(b *testing.B) {
	a, c := make([]uint64, 10000), make([]uint64, 10000)
	for i := range a {
		a[i] = uint64(i * 2)
		c[i] = uint64(i * 3)
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = union(a, c)
	}
}
func BenchmarkPostingCodec(b *testing.B) {
	p := posting{nil, {1, 3, 250, 4096, 8000}, {1}}
	b.ReportAllocs()
	for b.Loop() {
		_, _ = decodePosting(encodePosting(p))
	}
}
func BenchmarkBM25(b *testing.B) {
	for b.Loop() {
		_ = bm25(50000, 500, 5, 120, 150, 1.2, .75)
	}
}
func BenchmarkParse(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		_, _ = Parse(`(title:database OR storage) AND "version migration" NOT redis`, false)
	}
}
func BenchmarkEditDistance(b *testing.B) {
	a, c := []rune("documentation"), []rune("documntatoin")
	b.ReportAllocs()
	for b.Loop() {
		_ = levenshtein(a, c, 2)
	}
}
func BenchmarkPhrase(b *testing.B) {
	e := openTest(b)
	createTest(b, e, "bench")
	putTest(b, e, "bench", Document{ID: "doc", Content: strings.Repeat("database and storage transactions ", 300)})
	b.ReportAllocs()
	for b.Loop() {
		if _, err := e.Search(context.Background(), "bench", SearchOptions{Query: `"database and storage"`}); err != nil {
			b.Fatal(err)
		}
	}
}
func BenchmarkIncremental(b *testing.B) {
	e := openTest(b)
	createTest(b, e, "bench")
	b.ReportAllocs()
	var i int
	for b.Loop() {
		i++
		putTest(b, e, "bench", Document{ID: "changing", Content: "database and storage transactions " + strings.Repeat(" text", i%5)})
	}
}

func BenchmarkTopK(b *testing.B) {
	var candidates [10000]scored
	for i := range candidates {
		candidates[i] = scored{id: uint64(i), score: float64(i * 71 % 997)}
	}
	b.ReportAllocs()
	for b.Loop() {
		best := &ranked{values: make([]scored, 0, 20)}
		for _, candidate := range candidates {
			if best.Len() < cap(best.values) {
				heap.Push(best, candidate)
			} else if best.better(candidate, best.values[0]) {
				best.values[0] = candidate
				heap.Fix(best, 0)
			}
		}
	}
}

func BenchmarkBatchIndex(b *testing.B) {
	e := openTest(b)
	createTest(b, e, "bench")
	documents := make([]Document, 100)
	for i := range documents {
		documents[i] = Document{ID: string(rune('一' + i)), Title: "Storage notes", Content: strings.Repeat("a database transaction updates field statistics ", 40)}
	}
	b.ReportAllocs()
	var i int
	for b.Loop() {
		for j := range documents {
			documents[j].Title = []string{"Storage maintenance", "Storage reference"}[i%2]
		}
		putTest(b, e, "bench", documents...)
		i++
	}
}

func BenchmarkStoredDocument(b *testing.B) {
	e := openTest(b)
	createTest(b, e, "bench")
	putTest(b, e, "bench", Document{ID: "one", Content: strings.Repeat("a database transaction updates field statistics ", 40)})
	b.ReportAllocs()
	for b.Loop() {
		if _, err := e.Document(context.Background(), "bench", "one"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCommonSearch(b *testing.B) {
	e := openTest(b)
	createTest(b, e, "bench")
	for offset := 0; offset < 2000; offset += 100 {
		batch := make([]Document, 100)
		for i := range batch {
			batch[i] = Document{
				ID: fmt.Sprintf("doc-%04d", offset+i), Title: "Schema documentation",
				Content: "Database migration changes storage schemas and maintains backward compatibility. A controlled rollout records metrics and failures, and database snapshots preserve page contents.",
			}
		}
		putTest(b, e, "bench", batch...)
	}
	options := SearchOptions{Query: "database migration", Limit: 20}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := e.Search(context.Background(), "bench", options); err != nil {
			b.Fatal(err)
		}
	}
}
