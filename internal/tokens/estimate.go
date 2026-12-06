package tokens

import (
	"math"
	"unicode"
	"unicode/utf8"
)

// IsCJK reports whether r is a Hangul, Han (CJK), or Kana rune.
func IsCJK(r rune) bool {
	return (r >= 0xAC00 && r <= 0xD7A3) || // Hangul Syllables
		(r >= 0x1100 && r <= 0x11FF) || // Hangul Jamo
		(r >= 0x3130 && r <= 0x318F) || // Hangul Compatibility Jamo
		(r >= 0x4E00 && r <= 0x9FFF) || // CJK Unified Ideographs
		(r >= 0x3400 && r <= 0x4DBF) || // CJK Extension A
		(r >= 0x3040 && r <= 0x30FF) || // Hiragana & Katakana
		(r >= 0xFF00 && r <= 0xFFEF) // Fullwidth forms
}

// ContainsCJK reports whether s contains at least one CJK/Hangul rune.
func ContainsCJK(s string) bool {
	for _, r := range s {
		if IsCJK(r) {
			return true
		}
	}
	return false
}

// Estimate returns a conservative, CJK-calibrated LLM token count estimate.
// English/ASCII averages ~4 chars per token, while Hangul/CJK syllables
// typically consume ~1.1-1.3 tokens per character across modern BPE tokenizers.
func Estimate(s string) int {
	if len(s) == 0 {
		return 0
	}
	var cjk, other, nonSpace int
	for _, r := range s {
		if !unicode.IsSpace(r) {
			nonSpace++
		}
		if IsCJK(r) {
			cjk++
		} else {
			other++
		}
	}
	if nonSpace == 0 {
		return 0
	}
	est := float64(cjk)*1.2 + float64(other)/4.0
	n := int(math.Ceil(est))
	if n < 1 {
		return 1
	}
	return n
}

// TruncateRunes truncates s to at most maxRunes runes, appending "..." if trimmed.
func TruncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}
