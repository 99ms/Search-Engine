package engine

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Expression struct {
	Kind     string      `json:"kind"`
	Value    string      `json:"value,omitempty"`
	Field    string      `json:"field,omitempty"`
	Distance int         `json:"distance,omitempty"`
	Left     *Expression `json:"left,omitempty"`
	Right    *Expression `json:"right,omitempty"`
}

type lexeme struct {
	kind, text string
	offset     int
}

func lex(query string) ([]lexeme, error) {
	if len(query) > 4096 || !utf8.ValidString(query) {
		return nil, fmt.Errorf("%w: query must be UTF-8 and at most 4096 bytes", ErrInvalid)
	}
	var tokens []lexeme
	for i := 0; i < len(query); {
		r, n := utf8.DecodeRuneInString(query[i:])
		if unicode.IsSpace(r) {
			i += n
			continue
		}
		if unicode.IsControl(r) {
			return nil, syntax(i, "unexpected control character")
		}
		start := i
		switch r {
		case '(', ')', ':':
			tokens = append(tokens, lexeme{string(r), string(r), i})
			i++
		case '"':
			i++
			var phrase strings.Builder
			for i < len(query) && query[i] != '"' {
				if query[i] == '\\' {
					i++
					if i == len(query) || (query[i] != '"' && query[i] != '\\') {
						return nil, syntax(i, "invalid phrase escape")
					}
				}
				phrase.WriteByte(query[i])
				i++
			}
			if i == len(query) {
				return nil, syntax(start, "unclosed phrase")
			}
			tokens = append(tokens, lexeme{"phrase", phrase.String(), start})
			i++
		default:
			for i < len(query) {
				r, n = utf8.DecodeRuneInString(query[i:])
				if unicode.IsSpace(r) || strings.ContainsRune("():\"", r) {
					break
				}
				if unicode.IsControl(r) || r == '\\' {
					return nil, syntax(i, "unexpected character")
				}
				i += n
			}
			value := query[start:i]
			kind := "term"
			switch value {
			case "AND", "OR", "NOT":
				kind = value
			}
			tokens = append(tokens, lexeme{kind, value, start})
		}
		if len(tokens) > 128 {
			return nil, fmt.Errorf("%w: query exceeds 128 tokens", ErrLimit)
		}
	}
	return append(tokens, lexeme{"end", "", len(query)}), nil
}

func syntax(offset int, message string) error {
	return fmt.Errorf("%w: query byte %d: %s", ErrInvalid, offset, message)
}

type parser struct {
	tokens  []lexeme
	current int
	all     bool
}

func Parse(query string, all bool) (*Expression, error) {
	tokens, err := lex(query)
	if err != nil {
		return nil, err
	}
	p := parser{tokens: tokens, all: all}
	if p.peek() == "end" {
		return nil, syntax(0, "enter a search query")
	}
	expr, err := p.parse(1, 0)
	if err == nil && p.peek() != "end" {
		err = syntax(p.tokens[p.current].offset, "unexpected token")
	}
	return expr, err
}

func (p *parser) peek() string { return p.tokens[p.current].kind }

func (p *parser) parse(minimum, depth int) (*Expression, error) {
	if depth > 24 {
		return nil, fmt.Errorf("%w: query nesting exceeds 24", ErrLimit)
	}
	item := p.tokens[p.current]
	if item.kind == "end" {
		return nil, syntax(item.offset, "expected a term")
	}
	p.current++
	var left *Expression
	var err error
	switch item.kind {
	case "NOT":
		left = &Expression{Kind: "not"}
		left.Left, err = p.parse(3, depth+1)
	case "(":
		left, err = p.parse(1, depth+1)
		if err == nil {
			if p.peek() != ")" {
				return nil, syntax(p.tokens[p.current].offset, "expected closing parenthesis")
			}
			p.current++
		}
	case "term", "phrase":
		if item.kind == "term" && p.peek() == ":" {
			if fieldIndex(item.text) < 0 {
				return nil, syntax(item.offset, "unknown searchable field")
			}
			p.current++
			left = &Expression{Kind: "field", Field: item.text}
			left.Left, err = p.parse(3, depth+1)
		} else {
			left, err = leaf(item)
		}
	default:
		return nil, syntax(item.offset, "expected a term")
	}
	if err != nil {
		return nil, err
	}
	for {
		op, precedence, explicit := "or", 1, false
		switch p.peek() {
		case "OR":
			explicit = true
		case "AND":
			op, precedence, explicit = "and", 2, true
		case "NOT":
			op, precedence = "and", 2
		case "term", "phrase", "(":
			if p.all {
				op, precedence = "and", 2
			}
		default:
			return left, nil
		}
		if precedence < minimum {
			return left, nil
		}
		if explicit {
			p.current++
		}
		right, err := p.parse(precedence+1, depth+1)
		if err != nil {
			return nil, err
		}
		left = &Expression{Kind: op, Left: left, Right: right}
	}
}

func leaf(item lexeme) (*Expression, error) {
	expr := &Expression{Kind: item.kind, Value: item.text}
	if strings.TrimSpace(item.text) == "" {
		return nil, syntax(item.offset, "empty phrase")
	}
	if item.kind == "phrase" {
		return expr, nil
	}
	switch {
	case strings.HasSuffix(item.text, "*"):
		expr.Kind, expr.Value = "prefix", strings.TrimSuffix(item.text, "*")
	case strings.HasSuffix(item.text, "~1"), strings.HasSuffix(item.text, "~2"):
		expr.Kind, expr.Value, expr.Distance = "fuzzy", item.text[:len(item.text)-2], int(item.text[len(item.text)-1]-'0')
	}
	if strings.ContainsAny(expr.Value, "*~") || expr.Value == "" {
		return nil, syntax(item.offset, "expected a term, trailing *, or ~1/~2")
	}
	return expr, nil
}
