package domain_test

import (
	"testing"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

func TestRefusedWordsIgnoreCaseAndMarksAroundTheWord(t *testing.T) {
	words := domain.RefusedWords{"Later (maybe)", "n.a.", "-", " "}
	for text, want := range map[string]bool{
		"Later (maybe)":        true,
		"**LATER (MAYBE)**":    true,
		"- [ ] ~~later (maybe": true,
		"`N.A`!":               true,
		"<n.a.>":               true,
		"-":                    true,
		"later":                false,
		"n.a. for now":         false,
		"na":                   false,
		"?":                    false,
		"":                     false,
	} {
		if got := words.Contains(text); got != want {
			t.Errorf("Contains(%q) = %t, want %t", text, got, want)
		}
	}
	if domain.RefusedWords(nil).Contains("N/A") {
		t.Error("an absent list refuses N/A")
	}
}
