// Package ingest extracts searchable text from bounded, untrusted inputs.
package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
	"golang.org/x/net/html"
	"search-engine/pkg/engine"
)

type Limits struct {
	FileBytes int64 `json:"file_bytes"`
	TextBytes int   `json:"text_bytes"`
	Documents int   `json:"documents"`
	Workers   int   `json:"workers"`
	Batch     int   `json:"batch"`
}

func Defaults() Limits { return Limits{10 << 20, 1 << 20, 1000, 4, 32} }
func (l Limits) Validate() error {
	if l.FileBytes < 1 || l.FileBytes > 64<<20 || l.TextBytes < 1 || l.TextBytes > 4<<20 || l.Documents < 1 || l.Documents > 100000 || l.Workers < 1 || l.Workers > 32 || l.Batch < 1 || l.Batch > 250 {
		return fmt.Errorf("%w: invalid extraction limits", engine.ErrInvalid)
	}
	return nil
}

type Mapping struct {
	Title    string   `json:"title"`
	Content  []string `json:"content"`
	Tags     string   `json:"tags"`
	Metadata []string `json:"metadata"`
}

func (m Mapping) defaults() Mapping {
	if m.Title == "" && len(m.Content) == 0 && m.Tags == "" && len(m.Metadata) == 0 {
		return Mapping{Title: "title", Content: []string{"content", "text", "description"}, Tags: "tags"}
	}
	return m
}

type Page struct {
	Title       string
	Content     string
	Language    string
	Canonical   string
	Description string
	Links       []string
}

func HTML(r io.Reader, maxText int) (Page, error) {
	tree, err := html.Parse(r)
	if err != nil {
		return Page{}, err
	}
	var page Page
	var body, main strings.Builder
	var extract func(*html.Node, bool, bool)
	appendText := func(b *strings.Builder, s string) {
		if b.Len() > maxText {
			return
		}
		s = strings.Join(strings.Fields(s), " ")
		if s != "" {
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(s)
		}
	}
	extract = func(n *html.Node, inBody, inMain bool) {
		if n.Type == html.ElementNode {
			attr := func(key string) string {
				for _, a := range n.Attr {
					if a.Key == key {
						return a.Val
					}
				}
				return ""
			}
			switch n.Data {
			case "html":
				page.Language = attr("lang")
			case "head":
				for child := n.FirstChild; child != nil; child = child.NextSibling {
					extract(child, false, false)
				}
				return
			case "title":
				if n.FirstChild != nil && page.Title == "" {
					page.Title = strings.TrimSpace(n.FirstChild.Data)
				}
				return
			case "link":
				if strings.EqualFold(attr("rel"), "canonical") {
					page.Canonical = attr("href")
				}
			case "meta":
				if strings.EqualFold(attr("name"), "description") {
					page.Description = attr("content")
				}
			case "body":
				inBody = true
			case "main", "article":
				inMain = true
			case "a":
				if link := attr("href"); link != "" && len(page.Links) < 4096 {
					page.Links = append(page.Links, link)
				}
			case "script", "style", "noscript", "template", "svg":
				return
			case "nav", "footer", "aside", "header":
				for child := n.FirstChild; child != nil; child = child.NextSibling {
					extract(child, false, false)
				}
				return
			}
		}
		if n.Type == html.TextNode && inBody {
			appendText(&body, n.Data)
			if inMain {
				appendText(&main, n.Data)
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			extract(child, inBody, inMain)
		}
	}
	extract(tree, false, false)
	page.Content = body.String()
	if main.Len() > 0 {
		page.Content = main.String()
	}
	if len(page.Content) > maxText {
		return Page{}, fmt.Errorf("%w: extracted HTML text too large", engine.ErrLimit)
	}
	return page, nil
}

func ReadLimited(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%w: file exceeds %d bytes", engine.ErrLimit, limit)
	}
	return b, nil
}

func Extract(ctx context.Context, name, source, sourceType string, r io.Reader, l Limits, m Mapping) ([]engine.Document, error) {
	if err := l.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := ReadLimited(r, l.FileBytes)
	if err != nil {
		return nil, err
	}
	ext := strings.ToLower(filepath.Ext(name))
	title := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	base := engine.Document{Title: title, Source: source, SourceType: sourceType, ContentType: mime.TypeByExtension(ext)}
	if media, _, err := mime.ParseMediaType(base.ContentType); err == nil {
		base.ContentType = media
	}
	if ext != ".pdf" && !utf8.Valid(data) {
		return nil, fmt.Errorf("%w: expected UTF-8 text", engine.ErrInvalid)
	}
	switch ext {
	case ".txt":
		base.Content = string(data)
	case ".md", ".markdown":
		base.Content = string(data)
		for _, line := range strings.Split(base.Content, "\n") {
			if title, ok := strings.CutPrefix(line, "# "); ok && strings.TrimSpace(title) != "" {
				base.Title = strings.TrimSpace(title)
				break
			}
		}
		base.ContentType = "text/markdown"
	case ".html", ".htm":
		page, err := HTML(bytes.NewReader(data), l.TextBytes)
		if err != nil {
			return nil, err
		}
		base.Content, base.Language = page.Content, page.Language
		if page.Title != "" {
			base.Title = page.Title
		}
		if page.Description != "" {
			base.Metadata = map[string]any{"description": page.Description}
		}
	case ".json":
		return fromJSON(data, base, l, m.defaults())
	case ".pdf":
		base.Content, err = pdfText(data, l.TextBytes)
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%w: unsupported extension %q", engine.ErrInvalid, ext)
	}
	if len(base.Content) > l.TextBytes {
		return nil, fmt.Errorf("%w: extracted text exceeds %d bytes", engine.ErrLimit, l.TextBytes)
	}
	if strings.TrimSpace(base.Content) == "" {
		return nil, fmt.Errorf("%w: no extractable text", engine.ErrInvalid)
	}
	return []engine.Document{base}, ctx.Err()
}

func pdfText(data []byte, limit int) (text string, err error) {
	defer func() {
		if recover() != nil {
			err = fmt.Errorf("%w: malformed PDF", engine.ErrInvalid)
		}
	}()
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("%w: PDF parsing failed: %v", engine.ErrInvalid, err)
	}
	if reader.NumPage() > 1000 {
		return "", fmt.Errorf("%w: PDF page limit exceeded", engine.ErrLimit)
	}
	textReader, err := reader.GetPlainText()
	if err != nil {
		return "", fmt.Errorf("%w: PDF extraction failed: %v", engine.ErrInvalid, err)
	}
	extracted, err := ReadLimited(textReader, int64(limit))
	if err != nil {
		return "", err
	}
	text = strings.ToValidUTF8(string(extracted), "�")
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("%w: PDF has no extractable text and may require OCR", engine.ErrInvalid)
	}
	return text, nil
}

func fromJSON(data []byte, base engine.Document, l Limits, m Mapping) ([]engine.Document, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	array := len(bytes.TrimSpace(data)) > 0 && bytes.TrimSpace(data)[0] == '['
	if array {
		if _, err := decoder.Token(); err != nil {
			return nil, err
		}
	}
	result := []engine.Document{}
	for !array || decoder.More() {
		if len(result) >= l.Documents {
			return nil, engine.ErrLimit
		}
		var values map[string]any
		if err := decoder.Decode(&values); err != nil {
			return nil, fmt.Errorf("%w: invalid JSON document: %v", engine.ErrInvalid, err)
		}
		d := base
		if title, ok := values[m.Title].(string); ok {
			d.Title = title
		}
		if array {
			external, ok := values["id"].(string)
			if !ok {
				external = fmt.Sprint(len(result))
			}
			d.ExternalID = base.Source + "#" + external
		}
		var content []string
		for _, field := range m.Content {
			if value, ok := values[field].(string); ok {
				content = append(content, value)
			}
		}
		d.Content = strings.Join(content, "\n")
		if tags, ok := values[m.Tags].([]any); ok {
			for _, tag := range tags {
				if tag, ok := tag.(string); ok {
					d.Tags = append(d.Tags, tag)
				}
			}
		}
		for _, field := range m.Metadata {
			switch value := values[field].(type) {
			case string, bool, json.Number:
				if d.Metadata == nil {
					d.Metadata = map[string]any{}
				}
				d.Metadata[field] = value
			}
		}
		if len(d.Content) > l.TextBytes {
			return nil, engine.ErrLimit
		}
		if strings.TrimSpace(d.Content) == "" && len(d.Tags) == 0 && d.Title == base.Title {
			return nil, fmt.Errorf("%w: mapped JSON fields contain no text", engine.ErrInvalid)
		}
		result = append(result, d)
		if !array {
			break
		}
	}
	if array {
		if _, err := decoder.Token(); err != nil {
			return nil, err
		}
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: unexpected trailing JSON", engine.ErrInvalid)
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("%w: no JSON documents", engine.ErrInvalid)
	}
	return result, nil
}

func Supported(name string) bool {
	return slices.Contains([]string{".txt", ".md", ".markdown", ".html", ".htm", ".json", ".pdf"}, strings.ToLower(filepath.Ext(name)))
}
