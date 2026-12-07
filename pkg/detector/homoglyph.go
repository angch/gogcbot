package detector

import (
	"strings"
	"unicode"
)

// homoglyphMap folds visually-confusable characters into a single canonical form
// before keyword matching. Numeric homoglyphs (o/O/〇/零 -> 0, l/L -> 1) and
// common Cyrillic lookalikes are folded; NormalizeProfileName also strips
// invisible format/combining characters and folds fullwidth ASCII.
var homoglyphMap = map[rune]rune{
	'o': '0', 'O': '0', '〇': '0', '零': '0', '0': '0',
	'l': '1', 'L': '1', '1': '1',
	'а': 'a', 'А': 'A',
	'е': 'e', 'Е': 'E',
	'о': '0', 'О': '0',
	'р': 'p', 'Р': 'P',
	'с': 'c', 'С': 'C',
	'і': '1', 'І': '1',
	'х': 'x', 'Х': 'X',
	'у': 'y', 'У': 'Y',
	'В': 'B', 'К': 'K', 'М': 'M', 'Н': 'H', 'Т': 'T',
}

// NormalizeProfileName returns name lowercased with invisible characters stripped,
// fullwidth ASCII folded, and homoglyph letters folded into canonical forms.
func NormalizeProfileName(name string) string {
	return FoldHomoglyphs(strings.ToLower(FoldHomoglyphs(name)))
}

// FoldHomoglyphs strips invisible format/combining characters, folds fullwidth ASCII,
// and replaces known visual homoglyphs with their canonical characters.
func FoldHomoglyphs(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Mn, r) {
			continue
		}
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		if n, ok := homoglyphMap[r]; ok {
			b.WriteRune(n)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
