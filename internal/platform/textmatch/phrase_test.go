package textmatch_test

import (
	"testing"

	"github.com/loomarr/loomarr/internal/platform/textmatch"
)

func TestContainsPhraseMatchesWordsAcrossPunctuationWithoutSubstringLeakage(t *testing.T) {
	if !textmatch.ContainsPhrase("A start-to-finish marathon", "start to finish") {
		t.Fatal("phrase separated by punctuation did not match")
	}
	if textmatch.ContainsPhrase("Classical concerts", "classic") {
		t.Fatal("cue matched inside another word")
	}
}

// Plain ASCII text takes a shorter path than the rest. Every ASCII character must mean the same on
// both: here each one stands between two words, once in ASCII text and once in text that a trailing
// non-ASCII word sends the long way.
func TestContainsPhraseReadsASCIITheSameBesideOtherText(t *testing.T) {
	for c := range rune(128) {
		text := "Santa" + string(c) + "CLAUS 1987"
		for _, phrase := range []string{"santa claus", "santa", "claus 1987", "santa" + string(c) + "claus", string(c)} {
			alone, beside := textmatch.ContainsPhrase(text, phrase), textmatch.ContainsPhrase(text+" é", phrase)
			if alone != beside {
				t.Errorf("%q in %q = %v, but %v beside a non-ASCII word", phrase, text, alone, beside)
			}
		}
	}
}

func TestContainsPhraseMatchesCanonicalUnicodeEquivalents(t *testing.T) {
	if !textmatch.ContainsPhrase("Café Noël", "Café Noël") {
		t.Fatal("canonically equivalent composed and decomposed phrases did not match")
	}
}

func TestContainsPhraseUsesUnicodeCaseFolding(t *testing.T) {
	if !textmatch.ContainsPhrase("Die Straße", "STRASSE") {
		t.Fatal("non-ASCII case-fold equivalent phrase did not match")
	}
}

func TestContainsPhraseFoldsCompatibilityDecomposition(t *testing.T) {
	for _, text := range []string{"Ⓐ holiday", "ᴬ holiday"} {
		if !textmatch.ContainsPhrase(text, "a holiday") {
			t.Fatalf("compatibility decomposition in %q introduced an unmatched capital letter", text)
		}
	}
}

func TestContainsPhraseOutsidePreservesOccurrenceBoundaries(t *testing.T) {
	for _, tt := range []struct {
		text, phrase, excluded string
		want                   bool
	}{
		{"Santa visits Santa’s Little Helper", "santa", "Santa's Little Helper", true},
		{"Santa's Little Helper Santa's Little Helper", "santa", "Santa's Little Helper", false},
		{"Santa's Little Helpers", "santa", "Santa's Little Helper", true},
		{"A dog holiday", "a holiday", "dog", false},
		{"ᴬ holiday", "a holiday", "", true},
		{"Café Noël", "Café Noël", "", true},
		{"A holiday", "", "dog", false},
	} {
		if got := textmatch.ContainsPhraseOutside(tt.text, tt.phrase, tt.excluded); got != tt.want {
			t.Errorf("ContainsPhraseOutside(%q,%q,%q) = %v", tt.text, tt.phrase, tt.excluded, got)
		}
	}
}

func TestContainsPhraseOutsideMasksEveryExcludedPhrase(t *testing.T) {
	excluded := []string{"Santa's Little Helper", "Santa Clarita"}
	for _, tt := range []struct {
		text string
		want bool
	}{
		{"Santa Clarita meets Santa's Little Helper", false},
		{"Santa Clarita meets Santa", true},
		{"Santa", true},
	} {
		if got := textmatch.ContainsPhraseOutside(tt.text, "santa", excluded...); got != tt.want {
			t.Errorf("ContainsPhraseOutside(%q, santa, %v) = %v, want %v", tt.text, excluded, got, tt.want)
		}
	}
}
