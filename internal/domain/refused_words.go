package domain

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
)

type RefusedWords []string

func (w RefusedWords) Contains(text string) bool {
	return slices.ContainsFunc(w, func(word string) bool {
		return strings.EqualFold(trimMarks(word), trimMarks(text))
	})
}

func trimMarks(text string) string {
	return cmp.Or(strings.TrimFunc(text, isMark), text)
}

func isMark(r rune) bool {
	return unicode.IsPunct(r) || unicode.IsSymbol(r) || unicode.IsSpace(r)
}
