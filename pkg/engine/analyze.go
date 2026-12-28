package engine

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kljensen/snowball"
	"golang.org/x/text/unicode/norm"
)

type Token struct {
	Term     string
	Position uint32
	Start    int
	End      int
}

var stopWords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true,
	"be": true, "by": true, "for": true, "from": true, "in": true, "is": true,
	"it": true, "of": true, "on": true, "or": true, "that": true, "the": true,
	"to": true, "was": true, "with": true,
}

func word(r rune) bool      { return unicode.IsLetter(r) || unicode.IsNumber(r) }
func connector(r rune) bool { return r == '_' || r == '-' }

func english(lang string) bool {
	lang = strings.ToLower(lang)
	return lang == "" || lang == "en" || strings.HasPrefix(lang, "en-")
}

// Analyze returns positional tokens and byte offsets in the original input.
// Stop words and short terms remain available for phrase evaluation.
func Analyze(input, language string, a Analysis) []Token {
	var tokens []Token
	var position uint32
	for offset := 0; offset < len(input); {
		first, size := utf8.DecodeRuneInString(input[offset:])
		if !word(first) {
			offset += size
			continue
		}
		start := offset
		offset += size
		for offset < len(input) {
			r, n := utf8.DecodeRuneInString(input[offset:])
			if word(r) || unicode.IsMark(r) {
				offset += n
				continue
			}
			if connector(r) {
				next, _ := utf8.DecodeRuneInString(input[offset+n:])
				if word(next) {
					offset += n
					continue
				}
			}
			if r == '+' && strings.EqualFold(input[start:offset], "c") && strings.HasPrefix(input[offset:], "++") {
				offset += 2
			}
			break
		}
		if offset-start <= 256 {
			term := strings.ToLower(norm.NFKC.String(input[start:offset]))
			if a.Stemming && english(language) && !stopWords[term] && strings.IndexFunc(term, func(r rune) bool { return r < 'a' || r > 'z' }) < 0 {
				if root, err := snowball.Stem(term, "english", true); err == nil {
					term = root
				}
			}
			if term != "" {
				tokens = append(tokens, Token{term, position, start, offset})
			}
		}
		position++
	}
	return tokens
}

func rankedTerm(term string, a Analysis) bool {
	return utf8.RuneCountInString(term) >= max(1, a.MinLength) && !(a.StopWords && stopWords[term])
}
