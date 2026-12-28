// Package engine implements an embedded, transactional lexical search engine.
package engine

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
)

const Format = 1

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("already exists")
	ErrInvalid  = errors.New("invalid input")
	ErrLimit    = errors.New("resource limit exceeded")
)

var identifier = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,63}$")
var fields = [3]string{"title", "content", "tags"}

type Analysis struct {
	StopWords bool `json:"stop_words"`
	Stemming  bool `json:"stemming"`
	MinLength int  `json:"min_length"`
}

type Ranking struct {
	K1      float64    `json:"k1"`
	B       float64    `json:"b"`
	Weights [3]float64 `json:"weights"`
}

func DefaultRanking() Ranking {
	return Ranking{K1: 1.2, B: .75, Weights: [3]float64{3, 1, 2}}
}

func (r Ranking) Validate() error {
	if math.IsNaN(r.K1) || r.K1 <= 0 || r.K1 > 10 || math.IsNaN(r.B) || r.B < 0 || r.B > 1 {
		return fmt.Errorf("%w: k1 must be in (0,10] and b in [0,1]", ErrInvalid)
	}
	for _, w := range r.Weights {
		if math.IsNaN(w) || w < 0 || w > 100 {
			return fmt.Errorf("%w: weights must be in [0,100]", ErrInvalid)
		}
	}
	return nil
}

type Index struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	Created      time.Time `json:"created"`
	Updated      time.Time `json:"updated"`
	Documents    uint64    `json:"documents"`
	Terms        uint64    `json:"terms"`
	FieldLengths [3]uint64 `json:"field_lengths"`
	Searchable   []string  `json:"searchable"`
	Analysis     Analysis  `json:"analysis"`
	Ranking      Ranking   `json:"ranking"`
	Format       int       `json:"format"`
}

type Document struct {
	ID          string         `json:"id"`
	ExternalID  string         `json:"external_id,omitempty"`
	IndexID     string         `json:"index_id"`
	Title       string         `json:"title"`
	Content     string         `json:"content"`
	SourceType  string         `json:"source_type,omitempty"`
	Source      string         `json:"source,omitempty"`
	ContentType string         `json:"content_type,omitempty"`
	Language    string         `json:"language,omitempty"`
	Tags        []string       `json:"tags,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	Checksum    string         `json:"checksum"`
	Created     time.Time      `json:"created"`
	Modified    time.Time      `json:"modified"`
	Indexed     time.Time      `json:"indexed"`
}

func (d Document) field(i int) string {
	switch i {
	case 0:
		return d.Title
	case 1:
		return d.Content
	default:
		return strings.Join(d.Tags, " ")
	}
}

type Mutation struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	Duplicate bool   `json:"duplicate"`
}

func fieldIndex(s string) int {
	for i, field := range fields {
		if s == field {
			return i
		}
	}
	return -1
}
