package search

import (
	"strings"
	"unicode"
)

// This file lexes a query string into tokens. Lexing is total: any input
// lexes, and the parser turns anything it does not understand into a text term
// (SPEC §11.1, plan §2). The lexer only draws the boundaries — whether
// `has:attachment` is an operator or `has:` is an unknown word is the parser's
// decision, so the lexer reports every `name:value` shape as a field token and
// the parser maps the name onto the operator table.

// tokenKind is the lexical class of one token.
type tokenKind int

const (
	tokWord   tokenKind = iota // an unquoted run of non-space characters with no plausible name:
	tokPhrase                  // a "quoted phrase"
	tokField                   // name:value, value bare or quoted
	tokLParen                  // (
	tokRParen                  // )
	tokOr                      // OR
	tokMinus                   // -
)

// token is one lexed token. raw is the exact source text, which is what an
// unknown operator falls back to as a text term.
type token struct {
	kind   tokenKind
	raw    string
	field  string // lowercased operator name, tokField only
	value  string // word text, phrase text or field value
	quoted bool   // the value came from a quoted phrase
}

// lex splits s into tokens. It never fails: an unterminated quote runs to the
// end of the input, a stray `)` is its own token and a bare `-` is its own
// token, so the parser can decide what each means.
func lex(s string) []token {
	r := []rune(s)
	out := make([]token, 0, 8)

	for i := 0; i < len(r); {
		c := r[i]

		switch {
		case unicode.IsSpace(c):
			i++
		case c == '(':
			out = append(out, token{kind: tokLParen, raw: "("})
			i++
		case c == ')':
			out = append(out, token{kind: tokRParen, raw: ")"})
			i++
		case c == '-':
			out = append(out, token{kind: tokMinus, raw: "-"})
			i++
		case c == '"':
			value, end := readQuoted(r, i)
			out = append(out, token{kind: tokPhrase, raw: string(r[i:end]), value: value, quoted: true})
			i = end
		default:
			start := i
			for i < len(r) && !unicode.IsSpace(r[i]) && r[i] != '(' && r[i] != ')' && r[i] != '"' {
				i++
			}

			word := string(r[start:i])

			// Only an upper-case OR is the boolean operator; `or` stays text,
			// as in Gmail.
			if word == "OR" {
				out = append(out, token{kind: tokOr, raw: word})

				continue
			}

			// `name:"quoted value"`: the word scan stopped at the quote.
			if name, ok := trailingFieldName(word); ok && i < len(r) && r[i] == '"' {
				value, end := readQuoted(r, i)
				out = append(out, token{
					kind: tokField, raw: string(r[start:end]), field: name, value: value, quoted: true,
				})
				i = end

				continue
			}

			if name, value, ok := fieldSplit(word); ok {
				out = append(out, token{kind: tokField, raw: word, field: name, value: value})

				continue
			}

			out = append(out, token{kind: tokWord, raw: word, value: word})
		}
	}

	return out
}

// readQuoted reads a quoted string starting at the opening quote r[i]. A
// doubled quote inside the string is a literal quote (as in Gmail and the
// FTS5 grammar). An unterminated quote takes the rest of the input, and end is
// then len(r).
func readQuoted(r []rune, i int) (value string, end int) {
	var b strings.Builder

	for j := i + 1; j < len(r); {
		if r[j] != '"' {
			b.WriteRune(r[j])
			j++

			continue
		}

		if j+1 < len(r) && r[j+1] == '"' {
			b.WriteRune('"')
			j += 2

			continue
		}

		return b.String(), j + 1
	}

	return b.String(), len(r)
}

// trailingFieldName reports the operator name of a word that ends in ':', the
// shape `subject:` takes when a quoted value follows it.
func trailingFieldName(word string) (string, bool) {
	if !strings.HasSuffix(word, ":") {
		return "", false
	}

	name := word[:len(word)-1]
	if !plausibleName(name) {
		return "", false
	}

	return strings.ToLower(name), true
}

// fieldSplit splits a word of the form name:value. ok is false when the word
// holds no ':' or the part before it is not a plausible operator word, which
// makes the whole word a text term.
func fieldSplit(word string) (name, value string, ok bool) {
	i := strings.IndexByte(word, ':')
	if i <= 0 || !plausibleName(word[:i]) {
		return "", "", false
	}

	return strings.ToLower(word[:i]), word[i+1:], true
}

// plausibleName reports whether s can be an operator name: one or more letters,
// digits or underscores.
func plausibleName(s string) bool {
	if s == "" {
		return false
	}

	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			return false
		}
	}

	return true
}
