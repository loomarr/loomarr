// Package textmatch owns deterministic, Unicode-aware whole-word phrase matching.
package textmatch

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// ContainsPhrase reports whether phrase occurs in text as a whole normalized
// word sequence. Punctuation and repeated whitespace are separators, so
// "start-to-finish" matches "start to finish", while "classic" does not match
// "classical".
func ContainsPhrase(text, phrase string) bool {
	text = normalize(text)
	phrase = normalize(phrase)
	return phrase != "" && strings.Contains(" "+text+" ", " "+phrase+" ")
}

func normalize(text string) string {
	if out, ok := normalizeASCII(text); ok {
		return out
	}
	// Compatibility decomposition can introduce cased letters (for example ᴬ -> A),
	// so normalize before folding. Normalize once more afterward to keep the folded
	// representation canonical for whole-phrase comparison.
	text = norm.NFKC.String(cases.Fold().String(norm.NFKC.String(text)))
	return strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	}), " ")
}

// normalizeASCII is normalize for text that is all ASCII, where the Unicode forms change nothing
// and folding is lower-casing; ok is false for any other text. Scheduling asks about every holiday
// phrase in every episode's overview, and most of that text is ASCII.
func normalizeASCII(text string) (out string, ok bool) {
	words := make([]byte, 0, len(text))
	gap := false
	for i := range len(text) {
		c := text[i]
		switch {
		case c >= utf8.RuneSelf:
			return "", false
		case 'A' <= c && c <= 'Z':
			c += 'a' - 'A'
		case 'a' <= c && c <= 'z', '0' <= c && c <= '9':
		default:
			gap = true
			continue
		}
		if gap && len(words) > 0 {
			words = append(words, ' ')
		}
		gap = false
		words = append(words, c)
	}
	return string(words), true
}

// ContainsPhraseOutside matches a whole normalized phrase outside occurrences of
// any excluded phrase. Excluded spans remain separators, so masking never joins words
// into new matching phrases. It uses the same Unicode rules as ContainsPhrase.
func ContainsPhraseOutside(text, phrase string, excludedPhrases ...string) bool {
	text = " " + normalize(text) + " "
	phrase = normalize(phrase)
	if !strings.Contains(text, " "+phrase+" ") {
		return false // masking only takes matches away
	}
	for _, excludedPhrase := range excludedPhrases {
		excludedPhrase = normalize(excludedPhrase)
		if excludedPhrase == "" {
			continue
		}
		excluded := " " + excludedPhrase + " "
		for strings.Contains(text, excluded) {
			text = strings.ReplaceAll(text, excluded, " \x00 ")
		}
	}
	return phrase != "" && strings.Contains(text, " "+phrase+" ")
}
