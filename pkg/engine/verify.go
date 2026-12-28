package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Verify validates stored records, references, postings, and aggregate counters.
func (e *Engine) Verify(ctx context.Context, id string) error {
	return e.db.View(func(tx *bolt.Tx) error {
		b, m, err := collection(tx, id)
		if err != nil {
			return err
		}
		var documents, terms, expectedPostings, actualPostings uint64
		var totals [3]uint64
		hashes := map[string]uint64{}
		if err = b.Bucket(docsKey).ForEach(func(k, v []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			d, err := readJSON[Document](v)
			if err != nil {
				return err
			}
			stored, err := readJSON[vector](b.Bucket(vectorsKey).Get(k))
			if err != nil {
				return err
			}
			p, err := prepare(d, m)
			if err != nil {
				return err
			}
			if number(k) == 0 || d.IndexID != id || d.Checksum != p.doc.Checksum || !bytes.Equal(b.Bucket(idsKey).Get([]byte(d.ID)), k) || !slices.Equal(stored.Terms, p.vector.Terms) || stored.Lengths != p.vector.Lengths || stored.ExternalID != d.ID || stored.Title != strings.ToLower(d.Title) || !stored.Modified.Equal(d.Modified) || !stored.Indexed.Equal(d.Indexed) {
				return fmt.Errorf("document %s has inconsistent identity, checksum or vector", d.ID)
			}
			for _, term := range stored.Terms {
				bucket := b.Bucket(postingsKey).Bucket([]byte(term))
				if bucket == nil || !bytes.Equal(bucket.Get(k), encodePosting(p.postings[term])) {
					return fmt.Errorf("document %s has an invalid posting for %q", d.ID, term)
				}
				expectedPostings++
			}
			for i, len := range stored.Lengths {
				totals[i] += len
			}
			hashes[d.Checksum]++
			documents++
			return nil
		}); err != nil {
			return err
		}
		if err = b.Bucket(postingsKey).ForEach(func(k, v []byte) error {
			if v != nil {
				return errors.New("expected posting bucket")
			}
			var frequency uint64
			err := b.Bucket(postingsKey).Bucket(k).ForEach(func(id, encoded []byte) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				if b.Bucket(docsKey).Get(id) == nil {
					return errors.New("posting references a missing document")
				}
				if _, err := decodePosting(encoded); err != nil {
					return err
				}
				frequency++
				return nil
			})
			if err != nil {
				return err
			}
			if frequency == 0 || frequency != number(b.Bucket(termsKey).Get(k)) || b.Bucket(lengthsKey).Get(lengthKey(string(k))) == nil {
				return fmt.Errorf("dictionary mismatch for %q", k)
			}
			actualPostings += frequency
			terms++
			return nil
		}); err != nil {
			return err
		}
		if err = b.Bucket(hashesKey).ForEach(func(k, v []byte) error {
			if hashes[string(k)] == 0 || hashes[string(k)] != number(v) {
				return errors.New("checksum counter mismatch")
			}
			delete(hashes, string(k))
			return nil
		}); err != nil {
			return err
		}
		if documents != m.Documents || terms != m.Terms || totals != m.FieldLengths || actualPostings != expectedPostings || len(hashes) > 0 {
			return errors.New("collection counters do not match stored records")
		}
		for _, check := range []struct {
			k []byte
			n uint64
		}{{idsKey, documents}, {vectorsKey, documents}, {termsKey, terms}, {lengthsKey, terms}} {
			if uint64(b.Bucket(check.k).Stats().KeyN) != check.n {
				return fmt.Errorf("unexpected records in %s", check.k)
			}
		}
		return nil
	})
}

// Rebuild regenerates derived data from stored documents in one transaction.
func (e *Engine) Rebuild(ctx context.Context, id string) error {
	return e.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(indexesKey).Bucket([]byte(id))
		if b == nil {
			return ErrNotFound
		}
		m, err := readJSON[Index](b.Get(metaKey))
		if err != nil {
			return err
		}
		if m.Format != Format {
			return errors.New("unsupported index format")
		}
		if b.Bucket(docsKey) == nil {
			return errors.New("document records are unavailable")
		}
		for _, k := range indexBuckets {
			if bytes.Equal(k, docsKey) {
				continue
			}
			if b.Bucket(k) != nil {
				if err := b.DeleteBucket(k); err != nil {
					return err
				}
			}
			if _, err := b.CreateBucket(k); err != nil {
				return err
			}
		}
		m.Terms, m.Documents, m.FieldLengths = 0, 0, [3]uint64{}
		if err = b.Bucket(docsKey).ForEach(func(k, value []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			d, err := readJSON[Document](value)
			if err != nil {
				return err
			}
			p, err := prepare(d, m)
			if err != nil {
				return err
			}
			if number(k) == 0 || d.ID == "" || d.IndexID != id || d.Checksum != p.doc.Checksum || b.Bucket(idsKey).Get([]byte(d.ID)) != nil {
				return fmt.Errorf("cannot rebuild invalid document %s", d.ID)
			}
			if err = b.Bucket(idsKey).Put([]byte(d.ID), k); err != nil {
				return err
			}
			p.vector.Title = strings.ToLower(d.Title)
			p.vector.ExternalID = d.ID
			p.vector.Modified, p.vector.Indexed = d.Modified, d.Indexed
			if err = addPostings(b, &m, k, p); err != nil {
				return err
			}
			if _, err = adjustCount(b.Bucket(hashesKey), []byte(d.Checksum), 1); err != nil {
				return err
			}
			m.Documents++
			return nil
		}); err != nil {
			return err
		}
		m.Updated = time.Now().UTC()
		return writeJSON(b, metaKey, m)
	})
}
