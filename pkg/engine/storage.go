package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"
)

var (
	indexesKey  = []byte("indexes")
	metaKey     = []byte("meta")
	docsKey     = []byte("documents")
	idsKey      = []byte("ids")
	vectorsKey  = []byte("vectors")
	postingsKey = []byte("postings")
	termsKey    = []byte("dictionary")
	lengthsKey  = []byte("dictionary_by_length")
	hashesKey   = []byte("checksums")
	versionKey  = []byte("_format")
)

var indexBuckets = [][]byte{docsKey, idsKey, vectorsKey, postingsKey, termsKey, lengthsKey, hashesKey}

// Engine is safe for concurrent use. Close after all callers have stopped.
type Engine struct{ db *bolt.DB }

// Statistics combines index counters with its in-use bbolt page bytes.
type Statistics struct {
	Index
	StorageBytes int `json:"storage_bytes"`
}

func Open(path string) (*Engine, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, fmt.Errorf("open index database (only one process can own it): %w", err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		root := tx.Bucket(indexesKey)
		if root != nil {
			if !bytes.Equal(root.Get(versionKey), key(Format)) {
				return errors.New("unsupported database format")
			}
			return nil
		}
		root, err := tx.CreateBucket(indexesKey)
		if err != nil {
			return err
		}
		return root.Put(versionKey, key(Format))
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Engine{db}, nil
}

func (e *Engine) Close() error { return e.db.Close() }

func key(id uint64) []byte { return binary.BigEndian.AppendUint64(nil, id) }
func number(data []byte) uint64 {
	if len(data) != 8 {
		return 0
	}
	return binary.BigEndian.Uint64(data)
}

func writeJSON(b *bolt.Bucket, k []byte, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return b.Put(k, data)
}

func readJSON[T any](data []byte) (T, error) {
	var value T
	if data == nil {
		return value, ErrNotFound
	}
	err := json.Unmarshal(data, &value)
	if err != nil {
		return value, fmt.Errorf("invalid stored record: %w", err)
	}
	return value, nil
}

func collection(tx *bolt.Tx, id string) (*bolt.Bucket, Index, error) {
	b := tx.Bucket(indexesKey).Bucket([]byte(id))
	if b == nil {
		return nil, Index{}, ErrNotFound
	}
	m, err := readJSON[Index](b.Get(metaKey))
	if err == nil && m.Format != Format {
		err = errors.New("unsupported index format")
	}
	for _, k := range indexBuckets {
		if b.Bucket(k) == nil {
			err = fmt.Errorf("index bucket %s is missing", k)
			break
		}
	}
	return b, m, err
}

func (e *Engine) Create(ctx context.Context, m Index) (Index, error) {
	m.ID = strings.TrimSpace(m.ID)
	if !identifier.MatchString(m.ID) {
		return Index{}, fmt.Errorf("%w: index ID requires lowercase letters, digits, underscores or hyphens", ErrInvalid)
	}
	if m.Name == "" {
		m.Name = m.ID
	}
	if len(m.Name) > 160 || len(m.Description) > 4096 {
		return Index{}, fmt.Errorf("%w: index name or description too long", ErrInvalid)
	}
	if m.Ranking == (Ranking{}) {
		m.Ranking = DefaultRanking()
	}
	if err := m.Ranking.Validate(); err != nil {
		return Index{}, err
	}
	if len(m.Searchable) == 0 {
		m.Searchable = slices.Clone(fields[:])
	}
	seen := map[string]bool{}
	for _, field := range m.Searchable {
		if fieldIndex(field) < 0 || seen[field] {
			return Index{}, fmt.Errorf("%w: invalid searchable field %q", ErrInvalid, field)
		}
		seen[field] = true
	}
	if m.Analysis.MinLength < 0 || m.Analysis.MinLength > 64 {
		return Index{}, fmt.Errorf("%w: minimum token length must be 0–64", ErrInvalid)
	}
	m.Format = Format
	m.Created = time.Now().UTC()
	m.Updated = m.Created
	m.Documents, m.Terms, m.FieldLengths = 0, 0, [3]uint64{}
	err := e.db.Update(func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := tx.Bucket(indexesKey).CreateBucket([]byte(m.ID))
		if errors.Is(err, bolt.ErrBucketExists) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		for _, k := range indexBuckets {
			if _, err := b.CreateBucket(k); err != nil {
				return err
			}
		}
		return writeJSON(b, metaKey, m)
	})
	return m, err
}

func (e *Engine) Index(ctx context.Context, id string) (m Index, err error) {
	err = e.db.View(func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, m, err = collection(tx, id)
		return err
	})
	return
}

func (e *Engine) Statistics(ctx context.Context, id string) (Statistics, error) {
	var result Statistics
	err := e.db.View(func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, m, err := collection(tx, id)
		if err != nil {
			return err
		}
		stats := b.Stats()
		result = Statistics{Index: m, StorageBytes: stats.LeafInuse + stats.BranchInuse + stats.InlineBucketInuse}
		return ctx.Err()
	})
	return result, err
}

func (e *Engine) Indexes(ctx context.Context) ([]Index, error) {
	result := []Index{}
	err := e.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(indexesKey).ForEach(func(k, v []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if v != nil {
				return nil
			}
			_, m, err := collection(tx, string(k))
			if err == nil {
				result = append(result, m)
			}
			return err
		})
	})
	return result, err
}

func (e *Engine) Configure(ctx context.Context, id string, name, description *string, ranking *Ranking) (Index, error) {
	var m Index
	err := e.db.Update(func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, stored, err := collection(tx, id)
		if err != nil {
			return err
		}
		m = stored
		if name != nil {
			if strings.TrimSpace(*name) == "" || len(*name) > 160 {
				return fmt.Errorf("%w: invalid name", ErrInvalid)
			}
			m.Name = *name
		}
		if description != nil {
			if len(*description) > 4096 {
				return fmt.Errorf("%w: description too long", ErrInvalid)
			}
			m.Description = *description
		}
		if ranking != nil {
			if err := ranking.Validate(); err != nil {
				return err
			}
			m.Ranking = *ranking
		}
		m.Updated = time.Now().UTC()
		return writeJSON(b, metaKey, m)
	})
	return m, err
}

func (e *Engine) DeleteIndex(ctx context.Context, id string) error {
	return e.db.Update(func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, _, err := collection(tx, id); err != nil {
			return err
		}
		return tx.Bucket(indexesKey).DeleteBucket([]byte(id))
	})
}

type rankVector struct {
	ExternalID string
	Lengths    [3]uint64
}

type sortVector struct {
	rankVector
	Title    string
	Modified time.Time
	Indexed  time.Time
}

type vector struct {
	sortVector
	Terms []string
}

type prepared struct {
	doc      Document
	vector   vector
	postings map[string]posting
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func prepare(d Document, m Index) (prepared, error) {
	if len(d.Content) > 4<<20 || len(d.Title) > 4096 || len(d.Source) > 8192 || len(d.ExternalID) > 8192 || len(d.ID) > 128 || len(d.SourceType) > 128 || len(d.ContentType) > 255 || len(d.Language) > 64 || len(d.Tags) > 128 || len(d.Metadata) > 128 {
		return prepared{}, fmt.Errorf("%w: document fields exceed limits", ErrLimit)
	}
	for _, value := range []string{d.Content, d.Title, d.Source, d.ExternalID, d.ID, d.SourceType, d.ContentType, d.Language} {
		if !utf8.ValidString(value) {
			return prepared{}, fmt.Errorf("%w: document fields require UTF-8", ErrInvalid)
		}
	}
	for _, tag := range d.Tags {
		if len(tag) > 256 {
			return prepared{}, fmt.Errorf("%w: tag too long", ErrLimit)
		}
		if !utf8.ValidString(tag) {
			return prepared{}, fmt.Errorf("%w: tag requires UTF-8", ErrInvalid)
		}
	}
	for k, v := range d.Metadata {
		if len(k) > 128 {
			return prepared{}, fmt.Errorf("%w: metadata name too long", ErrLimit)
		}
		if !utf8.ValidString(k) {
			return prepared{}, fmt.Errorf("%w: metadata names require UTF-8", ErrInvalid)
		}
		switch v := v.(type) {
		case string:
			if len(v) > 8192 {
				return prepared{}, fmt.Errorf("%w: metadata value too long", ErrLimit)
			}
			if !utf8.ValidString(v) {
				return prepared{}, fmt.Errorf("%w: metadata value requires UTF-8", ErrInvalid)
			}
		case float64, float32, json.Number:
			if _, err := json.Marshal(v); err != nil {
				return prepared{}, fmt.Errorf("%w: invalid metadata number", ErrInvalid)
			}
		case bool, int, int64, uint64, nil:
		default:
			return prepared{}, fmt.Errorf("%w: metadata values must be scalar", ErrInvalid)
		}
	}
	if strings.TrimSpace(d.Title) == "" && strings.TrimSpace(d.Content) == "" && len(d.Tags) == 0 {
		return prepared{}, fmt.Errorf("%w: document has no text", ErrInvalid)
	}
	d.IndexID = m.ID
	text := d.Content
	if text == "" {
		text = d.Title + "\n" + strings.Join(d.Tags, "\n")
	}
	d.Checksum = digest([]byte(text))
	if d.ID == "" {
		source := d.ExternalID
		if source == "" {
			source = d.Source
		}
		if source == "" {
			source = d.Checksum
		}
		d.ID = digest([]byte(d.SourceType + "\x00" + source))
	}
	if strings.ContainsAny(d.ID, "/\\") || strings.IndexFunc(d.ID, unicode.IsControl) >= 0 || d.ID == "." || d.ID == ".." {
		return prepared{}, fmt.Errorf("%w: invalid document ID", ErrInvalid)
	}
	p := prepared{doc: d, postings: map[string]posting{}}
	for _, field := range m.Searchable {
		i := fieldIndex(field)
		if i < 0 {
			return prepared{}, fmt.Errorf("unknown stored field %q", field)
		}
		for _, token := range Analyze(d.field(i), d.Language, m.Analysis) {
			positions := p.postings[token.Term]
			positions[i] = append(positions[i], token.Position)
			p.postings[token.Term] = positions
			if rankedTerm(token.Term, m.Analysis) {
				p.vector.Lengths[i]++
			}
		}
	}
	for term := range p.postings {
		p.vector.Terms = append(p.vector.Terms, term)
	}
	slices.Sort(p.vector.Terms)
	return p, nil
}

func (e *Engine) Upsert(ctx context.Context, id string, docs []Document) ([]Mutation, error) {
	return e.writeDocuments(ctx, id, docs, false)
}

// Replace requires an existing ID and preserves provenance in the write transaction.
func (e *Engine) Replace(ctx context.Context, id string, doc Document) ([]Mutation, error) {
	if doc.ID == "" {
		return nil, ErrInvalid
	}
	return e.writeDocuments(ctx, id, []Document{doc}, true)
}

func (e *Engine) writeDocuments(ctx context.Context, id string, docs []Document, replace bool) ([]Mutation, error) {
	if len(docs) > 250 {
		return nil, fmt.Errorf("%w: at most 250 documents per transaction", ErrLimit)
	}
	m, err := e.Index(ctx, id)
	if err != nil {
		return nil, err
	}
	batch := make([]prepared, len(docs))
	for i, d := range docs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		batch[i], err = prepare(d, m)
		if err != nil {
			return nil, err
		}
	}
	result := make([]Mutation, 0, len(batch))
	err = e.db.Update(func(tx *bolt.Tx) error {
		b, current, err := collection(tx, id)
		if err != nil {
			return err
		}
		if current.Created != m.Created {
			return ErrConflict
		}
		for _, p := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			mutation, err := upsert(b, &current, p, replace)
			if err != nil {
				return err
			}
			result = append(result, mutation)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return writeJSON(b, metaKey, current)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func lengthKey(term string) []byte {
	return append(binary.BigEndian.AppendUint16(nil, uint16(len([]rune(term)))), term...)
}

func adjustCount(b *bolt.Bucket, k []byte, delta int) (uint64, error) {
	n := number(b.Get(k))
	if delta < 0 {
		if n == 0 {
			return 0, errors.New("counter underflow")
		}
		n--
	} else {
		n++
	}
	if n == 0 {
		return 0, b.Delete(k)
	}
	return n, b.Put(k, key(n))
}

func addPostings(b *bolt.Bucket, m *Index, k []byte, p prepared) error {
	for _, term := range p.vector.Terms {
		tk := []byte(term)
		postings, err := b.Bucket(postingsKey).CreateBucketIfNotExists(tk)
		if err != nil {
			return err
		}
		if err = postings.Put(k, encodePosting(p.postings[term])); err != nil {
			return err
		}
		count, err := adjustCount(b.Bucket(termsKey), tk, 1)
		if err != nil {
			return err
		}
		if count == 1 {
			if err = b.Bucket(lengthsKey).Put(lengthKey(term), []byte{1}); err != nil {
				return err
			}
			m.Terms++
		}
	}
	for i, n := range p.vector.Lengths {
		m.FieldLengths[i] += n
	}
	return writeJSON(b.Bucket(vectorsKey), k, p.vector)
}

func removePostings(b *bolt.Bucket, m *Index, k []byte) error {
	v, err := readJSON[vector](b.Bucket(vectorsKey).Get(k))
	if err != nil {
		return err
	}
	for _, term := range v.Terms {
		tk := []byte(term)
		p := b.Bucket(postingsKey).Bucket(tk)
		if p == nil || p.Get(k) == nil {
			return errors.New("missing posting for forward term")
		}
		if err := p.Delete(k); err != nil {
			return err
		}
		count, err := adjustCount(b.Bucket(termsKey), tk, -1)
		if err != nil {
			return err
		}
		if count == 0 {
			if err = b.Bucket(postingsKey).DeleteBucket(tk); err != nil {
				return err
			}
			if err = b.Bucket(lengthsKey).Delete(lengthKey(term)); err != nil {
				return err
			}
			m.Terms--
		}
	}
	for i, n := range v.Lengths {
		if n > m.FieldLengths[i] {
			return errors.New("field length counter underflow")
		}
		m.FieldLengths[i] -= n
	}
	return b.Bucket(vectorsKey).Delete(k)
}

func upsert(b *bolt.Bucket, m *Index, p prepared, replace bool) (Mutation, error) {
	d := p.doc
	ids, documents, hashes := b.Bucket(idsKey), b.Bucket(docsKey), b.Bucket(hashesKey)
	k := ids.Get([]byte(d.ID))
	mutation := Mutation{ID: d.ID, Status: "added", Duplicate: number(hashes.Get([]byte(d.Checksum))) > 0}
	if replace && k == nil {
		return mutation, ErrNotFound
	}
	now := time.Now().UTC()
	if k != nil {
		k = bytes.Clone(k)
		previous, err := readJSON[Document](documents.Get(k))
		if err != nil {
			return mutation, err
		}
		if replace {
			d.ExternalID, d.Source, d.SourceType = previous.ExternalID, previous.Source, previous.SourceType
			d.Created = previous.Created
		}
		if d.Created.IsZero() {
			d.Created = previous.Created
		}
		if d.Modified.IsZero() {
			d.Modified = previous.Modified
		}
		d.Indexed = previous.Indexed
		candidate, err := json.Marshal(d)
		if err != nil {
			return mutation, err
		}
		if bytes.Equal(candidate, documents.Get(k)) {
			mutation.Status = "unchanged"
			mutation.Duplicate = number(hashes.Get([]byte(d.Checksum))) > 1
			return mutation, nil
		}
		if previous.Checksum == d.Checksum {
			mutation.Duplicate = number(hashes.Get([]byte(d.Checksum))) > 1
		}
		if p.doc.Modified.IsZero() {
			d.Modified = now
		}
		if err = removePostings(b, m, k); err != nil {
			return mutation, err
		}
		if _, err = adjustCount(hashes, []byte(previous.Checksum), -1); err != nil {
			return mutation, err
		}
		mutation.Status = "updated"
	} else {
		seq, err := documents.NextSequence()
		if err != nil {
			return mutation, err
		}
		k = key(seq)
		if err = ids.Put([]byte(d.ID), k); err != nil {
			return mutation, err
		}
		m.Documents++
	}
	if d.Created.IsZero() {
		d.Created = now
	}
	if d.Modified.IsZero() {
		d.Modified = now
	}
	d.Indexed = now
	p.vector.ExternalID = d.ID
	p.vector.Title = strings.ToLower(d.Title)
	p.vector.Modified, p.vector.Indexed = d.Modified, d.Indexed
	if err := addPostings(b, m, k, p); err != nil {
		return mutation, err
	}
	if _, err := adjustCount(hashes, []byte(d.Checksum), 1); err != nil {
		return mutation, err
	}
	m.Updated = now
	return mutation, writeJSON(documents, k, d)
}

func (e *Engine) Delete(ctx context.Context, id string, ids ...string) error {
	if len(ids) > 250 {
		return ErrLimit
	}
	return e.db.Update(func(tx *bolt.Tx) error {
		b, m, err := collection(tx, id)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err = ctx.Err(); err != nil {
				return err
			}
			k := bytes.Clone(b.Bucket(idsKey).Get([]byte(id)))
			d, err := readJSON[Document](b.Bucket(docsKey).Get(k))
			if err != nil {
				return err
			}
			if err = removePostings(b, &m, k); err != nil {
				return err
			}
			if err = b.Bucket(idsKey).Delete([]byte(id)); err != nil {
				return err
			}
			if err = b.Bucket(docsKey).Delete(k); err != nil {
				return err
			}
			if _, err = adjustCount(b.Bucket(hashesKey), []byte(d.Checksum), -1); err != nil {
				return err
			}
			m.Documents--
		}
		m.Updated = time.Now().UTC()
		return writeJSON(b, metaKey, m)
	})
}

func (e *Engine) Document(ctx context.Context, id, document string) (d Document, err error) {
	err = e.db.View(func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, _, err := collection(tx, id)
		if err != nil {
			return err
		}
		d, err = readJSON[Document](b.Bucket(docsKey).Get(b.Bucket(idsKey).Get([]byte(document))))
		return err
	})
	return
}

func (e *Engine) Documents(ctx context.Context, id, source string, offset, limit int) ([]Document, error) {
	if offset < 0 || limit < 1 || limit > 250 {
		return nil, ErrInvalid
	}
	result := []Document{}
	err := e.db.View(func(tx *bolt.Tx) error {
		b, _, err := collection(tx, id)
		if err != nil {
			return err
		}
		cursor := b.Bucket(docsKey).Cursor()
		for k, v := cursor.First(); k != nil && len(result) < limit; k, v = cursor.Next() {
			if err := ctx.Err(); err != nil {
				return err
			}
			d, err := readJSON[Document](v)
			if err != nil {
				return err
			}
			if source != "" && !strings.HasPrefix(d.Source, source) {
				continue
			}
			if offset > 0 {
				offset--
				continue
			}
			d.Content = ""
			result = append(result, d)
		}
		return nil
	})
	return result, err
}

func (e *Engine) Backup(ctx context.Context, path string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = e.db.View(func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := tx.WriteTo(file)
		return err
	})
	err = errors.Join(err, file.Close())
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

// State stores small application records outside search collections.
func (e *Engine) SaveState(namespace, id string, data []byte) error {
	return e.db.Update(func(tx *bolt.Tx) error {
		root, err := tx.CreateBucketIfNotExists([]byte("state:" + namespace))
		if err != nil {
			return err
		}
		if data == nil {
			return root.Delete([]byte(id))
		}
		return root.Put([]byte(id), data)
	})
}

func (e *Engine) State(namespace string) (map[string][]byte, error) {
	result := map[string][]byte{}
	err := e.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("state:" + namespace))
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, v []byte) error { result[string(k)] = bytes.Clone(v); return nil })
	})
	return result, err
}

func (e *Engine) Size() int64 {
	var size int64
	_ = e.db.View(func(tx *bolt.Tx) error { size = tx.Size(); return nil })
	return size
}
