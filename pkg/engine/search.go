package engine

import (
	"bytes"
	"container/heap"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"
)

type Filter struct {
	Field  string     `json:"field"`
	Equals any        `json:"equals,omitempty"`
	Min    *float64   `json:"min,omitempty"`
	Max    *float64   `json:"max,omitempty"`
	Since  *time.Time `json:"since,omitempty"`
	Until  *time.Time `json:"until,omitempty"`
}

type SearchOptions struct {
	// Baseline selects an offline evaluation ranker. It is ignored by JSON decoders.
	Baseline      string   `json:"-"`
	Query         string   `json:"query"`
	All           bool     `json:"all,omitempty"`
	Explain       bool     `json:"explain,omitempty"`
	Offset        int      `json:"offset,omitempty"`
	Limit         int      `json:"limit,omitempty"`
	SnippetLength int      `json:"snippet_length,omitempty"`
	Sort          string   `json:"sort,omitempty"`
	Filters       []Filter `json:"filters,omitempty"`
}

type Contribution struct {
	Term              string  `json:"term"`
	Field             string  `json:"field"`
	Frequency         int     `json:"frequency"`
	DocumentFrequency uint64  `json:"document_frequency"`
	FieldLength       uint64  `json:"field_length"`
	AverageLength     float64 `json:"average_length"`
	Weight            float64 `json:"weight"`
	MatchWeight       float64 `json:"match_weight"`
	Score             float64 `json:"score"`
}

type Segment struct {
	Text  string `json:"text"`
	Match bool   `json:"match,omitempty"`
}

type Hit struct {
	Document     Document       `json:"document"`
	Score        float64        `json:"score"`
	Snippet      []Segment      `json:"snippet"`
	SnippetField string         `json:"snippet_field"`
	Explanation  []Contribution `json:"explanation,omitempty"`
}

type Result struct {
	Hits       []Hit       `json:"hits"`
	Total      int         `json:"total"`
	Offset     int         `json:"offset"`
	Limit      int         `json:"limit"`
	DurationMS float64     `json:"duration_ms"`
	Candidates int         `json:"candidates,omitempty"`
	Expression *Expression `json:"expression,omitempty"`
	Normalized []string    `json:"normalized,omitempty"`
	Expansions []string    `json:"expansions,omitempty"`
}

type matchSet struct {
	ids      []uint64
	negative bool
}

func combine(a, b matchSet, and bool) matchSet {
	if !and {
		a.negative = !a.negative
		b.negative = !b.negative
	}
	var result matchSet
	switch {
	case a.negative && b.negative:
		result = matchSet{union(a.ids, b.ids), true}
	case a.negative:
		result = matchSet{difference(b.ids, a.ids), false}
	case b.negative:
		result = matchSet{difference(a.ids, b.ids), false}
	default:
		result = matchSet{intersect(a.ids, b.ids), false}
	}
	if !and {
		result.negative = !result.negative
	}
	return result
}

type termMatch struct {
	term  string
	field int
}

type postingRecord struct {
	frequencies fieldFrequencies
	encoded     []byte
}

type termData struct {
	ids     []uint64
	records map[uint64]postingRecord
	df      uint64
}

type evaluator struct {
	baseline     string
	ctx          context.Context
	bucket       *bolt.Bucket
	index        Index
	terms        map[string]*termData
	scoring      map[termMatch]float64
	highlight    map[termMatch]bool
	expansions   map[string]bool
	normalized   map[string]bool
	postingCount int
}

func (e *evaluator) load(term string) (*termData, error) {
	if data, ok := e.terms[term]; ok {
		return data, nil
	}
	data := &termData{records: map[uint64]postingRecord{}, df: number(e.bucket.Bucket(termsKey).Get([]byte(term)))}
	b := e.bucket.Bucket(postingsKey).Bucket([]byte(term))
	if b != nil {
		err := b.ForEach(func(k, v []byte) error {
			if err := e.ctx.Err(); err != nil {
				return err
			}
			e.postingCount++
			if e.postingCount > 1_000_000 {
				return fmt.Errorf("%w: posting scan exceeds one million records", ErrLimit)
			}
			id := number(k)
			if id == 0 {
				return fmt.Errorf("invalid posting document key")
			}
			frequencies, err := postingFrequencies(v)
			if err != nil {
				return err
			}
			// bbolt owns v for the lifetime of this search's read transaction.
			data.records[id] = postingRecord{frequencies: frequencies, encoded: v}
			data.ids = append(data.ids, id)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	e.terms[term] = data
	return data, nil
}

func idsInField(data *termData, field int) []uint64 {
	if field < 0 {
		return data.ids
	}
	ids := make([]uint64, 0, len(data.ids))
	for _, id := range data.ids {
		if data.records[id].frequencies[field] > 0 {
			ids = append(ids, id)
		}
	}
	return ids
}

func (e *evaluator) evaluate(expr *Expression, field int, positive bool) (matchSet, error) {
	if err := e.ctx.Err(); err != nil {
		return matchSet{}, err
	}
	switch expr.Kind {
	case "not":
		set, err := e.evaluate(expr.Left, field, !positive)
		set.negative = !set.negative
		return set, err
	case "and", "or":
		a, err := e.evaluate(expr.Left, field, positive)
		if err != nil {
			return matchSet{}, err
		}
		b, err := e.evaluate(expr.Right, field, positive)
		if err != nil {
			return matchSet{}, err
		}
		return combine(a, b, expr.Kind == "and"), nil
	case "field":
		next := fieldIndex(expr.Field)
		if field >= 0 && field != next {
			return matchSet{}, nil
		}
		return e.evaluate(expr.Left, next, positive)
	}
	settings := e.index.Analysis
	if expr.Kind == "prefix" || expr.Kind == "fuzzy" {
		settings.Stemming = false
	}
	tokens := Analyze(expr.Value, "en", settings)
	if len(tokens) == 0 {
		return matchSet{}, fmt.Errorf("%w: expression has no searchable tokens", ErrInvalid)
	}
	for _, t := range tokens {
		e.normalized[t.Term] = true
	}
	if expr.Kind == "phrase" {
		return e.phrase(tokens, field, positive)
	}
	if expr.Kind == "prefix" || expr.Kind == "fuzzy" {
		if len(tokens) != 1 {
			return matchSet{}, fmt.Errorf("%w: expansion expects one token", ErrInvalid)
		}
		term := tokens[0].Term
		candidates, err := expand(e.ctx, e.bucket, term, expr.Distance, 64)
		if err != nil {
			return matchSet{}, err
		}
		var ids []uint64
		for _, candidate := range candidates {
			e.expansions[candidate.Term] = true
			if len(e.expansions) > 128 {
				return matchSet{}, fmt.Errorf("%w: too many expanded terms", ErrLimit)
			}
			data, err := e.load(candidate.Term)
			if err != nil {
				return matchSet{}, err
			}
			ids = union(ids, idsInField(data, field))
			if positive {
				e.addScore(candidate.Term, field, 1/float64(candidate.Distance+1))
			}
		}
		return matchSet{ids: ids}, nil
	}
	var ids []uint64
	for _, tok := range tokens {
		if !rankedTerm(tok.Term, e.index.Analysis) {
			continue
		}
		data, err := e.load(tok.Term)
		if err != nil {
			return matchSet{}, err
		}
		ids = union(ids, idsInField(data, field))
		if positive {
			e.addScore(tok.Term, field, 1)
		}
	}
	return matchSet{ids: ids}, nil
}

func (e *evaluator) addScore(term string, field int, weight float64) {
	k := termMatch{term: term, field: field}
	e.scoring[k] = max(e.scoring[k], weight)
	e.highlight[k] = true
}

func (e *evaluator) phrase(tokens []Token, field int, positive bool) (matchSet, error) {
	terms := make([]*termData, 0, len(tokens))
	slots := make(map[*termData]int, len(tokens))
	order := make([]int, len(tokens))
	sets := make([][]uint64, len(tokens))
	for i, t := range tokens {
		if t.Position != uint32(i) {
			return matchSet{}, fmt.Errorf("%w: phrase contains an oversized token", ErrInvalid)
		}
		data, err := e.load(t.Term)
		if err != nil {
			return matchSet{}, err
		}
		slot, ok := slots[data]
		if !ok {
			slot = len(terms)
			slots[data] = slot
			terms = append(terms, data)
		}
		order[i] = slot
		sets[i] = idsInField(data, field)
	}
	sort.Slice(sets, func(i, j int) bool { return len(sets[i]) < len(sets[j]) })
	ids := sets[0]
	for _, s := range sets[1:] {
		ids = intersect(ids, s)
	}
	matches := make([]uint64, 0, len(ids))
	positions := make([]posting, len(terms))
	for _, id := range ids {
		if err := e.ctx.Err(); err != nil {
			return matchSet{}, err
		}
		for i, term := range terms {
			p, err := decodePostingInto(term.records[id].encoded, positions[i])
			if err != nil {
				return matchSet{}, err
			}
			positions[i] = p
		}
		if phraseMatches(positions, order, field) {
			matches = append(matches, id)
		}
	}
	if positive {
		for _, t := range tokens {
			e.highlight[termMatch{term: t.Term, field: field}] = true
			if rankedTerm(t.Term, e.index.Analysis) {
				e.addScore(t.Term, field, 1)
			}
		}
	}
	return matchSet{ids: matches}, nil
}

func phraseMatches(postings []posting, order []int, field int) bool {
	for f := range fields {
		if field >= 0 && f != field {
			continue
		}
		for _, start := range postings[order[0]][f] {
			found := true
			for i, slot := range order[1:] {
				if _, ok := slices.BinarySearch(postings[slot][f], start+uint32(i+1)); !ok {
					found = false
					break
				}
			}
			if found {
				return true
			}
		}
	}
	return false
}

func bm25(n, df uint64, tf int, length uint64, average, k1, b float64) float64 {
	if tf == 0 || n == 0 || df == 0 || df > n || average <= 0 {
		return 0
	}
	idf := math.Log1p((float64(n-df) + .5) / (float64(df) + .5))
	f := float64(tf)
	return idf * f * (k1 + 1) / (f + k1*(1-b+b*float64(length)/average))
}

func (e *evaluator) score(id uint64, lengths [3]uint64, terms []termMatch, explain bool) (float64, []Contribution) {
	var score float64
	var explanation []Contribution
	for _, entry := range terms {
		data := e.terms[entry.term]
		for f, frequency := range data.records[id].frequencies {
			if frequency == 0 || (entry.field >= 0 && entry.field != f) {
				continue
			}
			if entry.field >= 0 && e.scoring[termMatch{term: entry.term, field: -1}] >= e.scoring[entry] {
				continue
			}
			r := e.index.Ranking
			avg := float64(e.index.FieldLengths[f]) / float64(e.index.Documents)
			weight := e.scoring[entry]
			if entry.field < 0 {
				weight = max(weight, e.scoring[termMatch{term: entry.term, field: f}])
			} else if e.scoring[termMatch{term: entry.term, field: -1}] > 0 {
				continue
			}
			fieldWeight := r.Weights[f]
			if e.baseline == "bm25" || e.baseline == "tf" {
				fieldWeight = 1
			}
			value := weight * fieldWeight * bm25(e.index.Documents, data.df, int(frequency), lengths[f], avg, r.K1, r.B)
			if e.baseline == "tf" {
				value = weight * float64(frequency)
			}
			score += value
			if explain {
				explanation = append(explanation, Contribution{entry.term, fields[f], int(frequency), data.df, lengths[f], avg, fieldWeight, weight, value})
			}
		}
	}
	return score, explanation
}

type scored struct {
	id     uint64
	score  float64
	vector sortVector
}
type ranked struct {
	values []scored
	order  string
}

func (h ranked) Len() int           { return len(h.values) }
func (h ranked) Less(i, j int) bool { return h.better(h.values[j], h.values[i]) }
func (h ranked) Swap(i, j int)      { h.values[i], h.values[j] = h.values[j], h.values[i] }
func (h *ranked) Push(x any)        { h.values = append(h.values, x.(scored)) }
func (h *ranked) Pop() any {
	n := len(h.values) - 1
	x := h.values[n]
	h.values[n] = scored{}
	h.values = h.values[:n]
	return x
}
func (h ranked) better(a, b scored) bool {
	switch h.order {
	case "title":
		if a.vector.Title != b.vector.Title {
			return a.vector.Title < b.vector.Title
		}
	case "modified":
		if !a.vector.Modified.Equal(b.vector.Modified) {
			return a.vector.Modified.After(b.vector.Modified)
		}
	case "indexed":
		if !a.vector.Indexed.Equal(b.vector.Indexed) {
			return a.vector.Indexed.After(b.vector.Indexed)
		}
	default:
		if a.score != b.score {
			return a.score > b.score
		}
	}
	return a.vector.ExternalID < b.vector.ExternalID
}

func validateSearch(o *SearchOptions) error {
	if o.Limit == 0 {
		o.Limit = 20
	}
	if o.SnippetLength == 0 {
		o.SnippetLength = 240
	}
	if o.Limit < 1 || o.Limit > 100 || o.Offset < 0 || o.Offset > 1000-o.Limit || o.SnippetLength < 32 || o.SnippetLength > 1024 || len(o.Filters) > 16 {
		return ErrLimit
	}
	switch o.Sort {
	case "", "relevance", "title", "modified", "indexed":
	default:
		return fmt.Errorf("%w: unknown sort", ErrInvalid)
	}
	for _, f := range o.Filters {
		switch f.Field {
		case "source_type", "content_type", "source", "language", "tag":
			if _, ok := f.Equals.(string); !ok || f.Min != nil || f.Max != nil || f.Since != nil || f.Until != nil {
				return fmt.Errorf("%w: string equality required", ErrInvalid)
			}
		case "modified", "indexed":
			if f.Equals != nil || f.Min != nil || f.Max != nil || (f.Since == nil && f.Until == nil) || (f.Since != nil && f.Until != nil && f.Since.After(*f.Until)) {
				return fmt.Errorf("%w: date range required", ErrInvalid)
			}
		default:
			if !strings.HasPrefix(f.Field, "metadata.") || len(f.Field) == len("metadata.") || f.Since != nil || f.Until != nil {
				return fmt.Errorf("%w: unknown filter field", ErrInvalid)
			}
			if f.Equals != nil {
				switch f.Equals.(type) {
				case string, bool:
				default:
					return fmt.Errorf("%w: metadata equality requires string or boolean", ErrInvalid)
				}
				if f.Min != nil || f.Max != nil {
					return ErrInvalid
				}
			} else if (f.Min == nil && f.Max == nil) || (f.Min != nil && f.Max != nil && *f.Min > *f.Max) {
				return ErrInvalid
			}
		}
	}
	return nil
}

func filtersMatch(d Document, filters []Filter) bool {
	for _, f := range filters {
		switch f.Field {
		case "source_type":
			if d.SourceType != f.Equals {
				return false
			}
		case "content_type":
			if d.ContentType != f.Equals {
				return false
			}
		case "source":
			if d.Source != f.Equals {
				return false
			}
		case "language":
			if d.Language != f.Equals {
				return false
			}
		case "tag":
			if !slices.Contains(d.Tags, f.Equals.(string)) {
				return false
			}
		case "modified", "indexed":
			date := d.Modified
			if f.Field == "indexed" {
				date = d.Indexed
			}
			if (f.Since != nil && date.Before(*f.Since)) || (f.Until != nil && date.After(*f.Until)) {
				return false
			}
		default:
			value := d.Metadata[strings.TrimPrefix(f.Field, "metadata.")]
			if f.Equals != nil {
				if value != f.Equals {
					return false
				}
				continue
			}
			n, ok := value.(float64)
			if !ok || (f.Min != nil && n < *f.Min) || (f.Max != nil && n > *f.Max) {
				return false
			}
		}
	}
	return true
}

func sortedKeys(m map[string]bool) []string {
	values := make([]string, 0, len(m))
	for k := range m {
		values = append(values, k)
	}
	slices.Sort(values)
	return values
}

func (e *Engine) Search(ctx context.Context, id string, o SearchOptions) (Result, error) {
	start := time.Now()
	if err := validateSearch(&o); err != nil {
		return Result{}, err
	}
	expr, err := Parse(o.Query, o.All)
	if err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result := Result{Hits: []Hit{}, Offset: o.Offset, Limit: o.Limit}
	err = e.db.View(func(tx *bolt.Tx) error {
		b, m, err := collection(tx, id)
		if err != nil {
			return err
		}
		ev := evaluator{
			baseline: o.Baseline, ctx: ctx, bucket: b, index: m,
			terms: map[string]*termData{}, scoring: map[termMatch]float64{},
			highlight: map[termMatch]bool{}, expansions: map[string]bool{}, normalized: map[string]bool{},
		}
		set, err := ev.evaluate(expr, -1, true)
		if err != nil {
			return err
		}
		if set.negative {
			return fmt.Errorf("%w: query can match the whole index; constrain exclusions with AND", ErrInvalid)
		}
		terms := make([]termMatch, 0, len(ev.scoring))
		for t := range ev.scoring {
			terms = append(terms, t)
		}
		sort.Slice(terms, func(i, j int) bool {
			if terms[i].term == terms[j].term {
				return terms[i].field < terms[j].field
			}
			return terms[i].term < terms[j].term
		})
		if o.Explain {
			result.Expression = expr
			result.Candidates = len(set.ids)
			result.Normalized = sortedKeys(ev.normalized)
			result.Expansions = sortedKeys(ev.expansions)
		}
		best := &ranked{order: o.Sort}
		rankOnly := o.Sort == "" || o.Sort == "relevance"
		vectors := b.Bucket(vectorsKey)
		for _, id := range set.ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			k := key(id)
			if len(o.Filters) > 0 {
				d, err := readJSON[Document](b.Bucket(docsKey).Get(k))
				if err != nil {
					return err
				}
				if !filtersMatch(d, o.Filters) {
					continue
				}
			}
			result.Total++
			var v sortVector
			var err error
			if rankOnly {
				v.rankVector, err = readJSON[rankVector](vectors.Get(k))
			} else {
				v, err = readJSON[sortVector](vectors.Get(k))
			}
			if err != nil {
				return err
			}
			score, _ := ev.score(id, v.Lengths, terms, false)
			entry := scored{id, score, v}
			if best.Len() < o.Offset+o.Limit {
				heap.Push(best, entry)
			} else if best.better(entry, best.values[0]) {
				best.values[0] = entry
				heap.Fix(best, 0)
			}
		}
		sort.Slice(best.values, func(i, j int) bool { return best.better(best.values[i], best.values[j]) })
		for _, top := range best.values[min(o.Offset, best.Len()):] {
			if err := ctx.Err(); err != nil {
				return err
			}
			d, err := readJSON[Document](b.Bucket(docsKey).Get(key(top.id)))
			if err != nil {
				return err
			}
			var matched [3]map[string]bool
			for match := range ev.highlight {
				for f, frequency := range ev.terms[match.term].records[top.id].frequencies {
					if frequency == 0 || (match.field >= 0 && match.field != f) {
						continue
					}
					if matched[f] == nil {
						matched[f] = map[string]bool{}
					}
					matched[f][match.term] = true
				}
			}
			f := 1
			if len(matched[1]) == 0 {
				if len(matched[0]) > 0 {
					f = 0
				} else if len(matched[2]) > 0 {
					f = 2
				}
			}
			excerpt := snippet(d.field(f), d.Language, m.Analysis, matched[f], o.SnippetLength)
			d.Content = ""
			hit := Hit{Document: d, Score: top.score, Snippet: excerpt, SnippetField: fields[f]}
			if o.Explain {
				_, hit.Explanation = ev.score(top.id, top.vector.Lengths, terms, true)
			}
			result.Hits = append(result.Hits, hit)
		}
		return nil
	})
	result.DurationMS = float64(time.Since(start)) / float64(time.Millisecond)
	return result, err
}

type Suggestion struct {
	Term      string `json:"term"`
	Frequency uint64 `json:"frequency"`
	Distance  int    `json:"distance"`
}

func expand(ctx context.Context, b *bolt.Bucket, term string, distance, limit int) ([]Suggestion, error) {
	size := utf8.RuneCountInString(term)
	if size < 2 || size > 64 {
		return nil, fmt.Errorf("%w: expansion terms must be 2–64 characters", ErrInvalid)
	}
	dict := b.Bucket(termsKey)
	result := []Suggestion{}
	scanned := 0
	collect := func(token string, edits int) error {
		result = append(result, Suggestion{token, number(dict.Get([]byte(token))), edits})
		if len(result) > limit {
			return fmt.Errorf("%w: expansion exceeds %d matching terms", ErrLimit, limit)
		}
		return nil
	}
	if distance == 0 {
		cursor := dict.Cursor()
		prefix := []byte(term)
		for k, _ := cursor.Seek(prefix); bytes.HasPrefix(k, prefix); k, _ = cursor.Next() {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := collect(string(k), 0); err != nil {
				return nil, err
			}
		}
		return result, nil
	}
	runes := []rune(term)
	cursor := b.Bucket(lengthsKey).Cursor()
	for length := max(1, size-distance); length <= size+distance; length++ {
		prefix := binary.BigEndian.AppendUint16(nil, uint16(length))
		for k, _ := cursor.Seek(prefix); bytes.HasPrefix(k, prefix); k, _ = cursor.Next() {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			scanned++
			if scanned > 25000 {
				return nil, fmt.Errorf("%w: fuzzy dictionary scan exceeds 25000 candidates", ErrLimit)
			}
			if edits := levenshtein(runes, []rune(string(k[2:])), distance); edits <= distance {
				if err := collect(string(k[2:]), edits); err != nil {
					return nil, err
				}
			}
		}
	}
	return result, nil
}

func levenshtein(a, b []rune, maxDistance int) int {
	if len(a)-len(b) > maxDistance || len(b)-len(a) > maxDistance {
		return maxDistance + 1
	}
	high := maxDistance + 1
	prev := make([]int, len(b)+1)
	row := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = min(j, high)
	}
	for i, x := range a {
		start, end := max(1, i+1-maxDistance), min(len(b), i+1+maxDistance)
		row[0] = min(i+1, high)
		if start > 1 {
			row[start-1] = high
		}
		for j := start; j <= end; j++ {
			substitution := 0
			if x != b[j-1] {
				substitution = 1
			}
			row[j] = min(prev[j]+1, row[j-1]+1, prev[j-1]+substitution)
		}
		if end < len(b) {
			row[end+1] = high
		}
		prev, row = row, prev
	}
	return min(high, prev[len(b)])
}

func (e *Engine) Suggest(ctx context.Context, id, input string, typo bool, limit int) ([]Suggestion, error) {
	if limit < 1 || limit > 30 || len(input) > 256 {
		return nil, ErrLimit
	}
	inputTokens := Analyze(input, "en", Analysis{})
	if len(inputTokens) == 0 {
		return []Suggestion{}, nil
	}
	value := inputTokens[len(inputTokens)-1].Term
	if len([]rune(value)) < 2 {
		return []Suggestion{}, nil
	}
	var result []Suggestion
	err := e.db.View(func(tx *bolt.Tx) error {
		b, _, err := collection(tx, id)
		if err != nil {
			return err
		}
		distance := 0
		if typo {
			if b.Bucket(termsKey).Get([]byte(value)) != nil {
				result = []Suggestion{}
				return nil
			}
			distance = 2
		}
		result, err = expand(ctx, b, value, distance, 1024)
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(result, func(i, j int) bool {
		a, b := result[i], result[j]
		if a.Distance != b.Distance {
			return a.Distance < b.Distance
		}
		if a.Frequency != b.Frequency {
			return a.Frequency > b.Frequency
		}
		return a.Term < b.Term
	})
	return result[:min(len(result), limit)], nil
}

func snippet(text, lang string, a Analysis, terms map[string]bool, limit int) []Segment {
	tokens := Analyze(text, lang, a)
	start, end := 0, len(text)
	if len(text) > limit {
		for _, t := range tokens {
			if terms[t.Term] {
				start = max(0, t.Start-limit/4)
				break
			}
		}
		for start < len(text) && !utf8.RuneStart(text[start]) {
			start++
		}
		for _, t := range tokens {
			if t.Start >= start && t.Start-start < limit/6 {
				start = t.Start
				break
			}
		}
		runes := 0
		for delta, r := range text[start:] {
			if runes >= limit {
				end = start + delta
				if !unicode.IsSpace(r) {
					for i := len(tokens) - 1; i >= 0; i-- {
						if tokens[i].End <= end && tokens[i].End > start+delta*3/4 {
							end = tokens[i].End
							break
						}
					}
				}
				break
			}
			runes++
		}
	}
	var result []Segment
	if start > 0 {
		result = append(result, Segment{Text: "…"})
	}
	offset := start
	for _, t := range tokens {
		if t.Start < start || t.End > end || !terms[t.Term] {
			continue
		}
		if t.Start > offset {
			result = append(result, Segment{Text: text[offset:t.Start]})
		}
		result = append(result, Segment{Text: text[t.Start:t.End], Match: true})
		offset = t.End
	}
	if offset < end {
		result = append(result, Segment{Text: text[offset:end]})
	}
	if end < len(text) {
		result = append(result, Segment{Text: "…"})
	}
	return result
}
