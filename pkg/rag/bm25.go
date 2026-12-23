package rag

import (
	"errors"
	"strings"
	"unicode"
)

// Split Han characters before unicode61 tokenization. Quoted runs preserve
// character order and adjacency while allowing substring matches in Chinese.
func tokenize(s string) string {
	var out strings.Builder
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			out.WriteByte(' ')
			out.WriteRune(r)
			out.WriteByte(' ')
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

// Quote every term. The input cannot introduce SQLite MATCH operators.
func expression(q string) (string, error) {
	var terms []string
	quoted := false
	for i, part := range strings.Split(q, "\"") {
		quoted = i%2 == 1
		words := []string{part}
		if !quoted {
			words = strings.Fields(part)
		}
		for _, w := range words {
			if strings.IndexFunc(w, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) < 0 {
				continue
			}
			terms = append(terms, "\""+tokenize(w)+"\"")
		}
	}
	if quoted || len(terms) == 0 || len(terms) > 64 {
		return "", errors.New("use 1..64 search terms with balanced quotes")
	}
	return strings.Join(terms, " OR "), nil
}
