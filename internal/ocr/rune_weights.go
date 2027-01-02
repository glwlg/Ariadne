package ocr

import "unicode"

// ComputeRuneAdvances returns a cumulative normalized visual advance slice of length
// len(runes)+1 in [0..1], weighting narrow ASCII punctuation, standard Latin glyphs,
// wide ASCII letters, and full-width CJK characters proportionally so OCR sub-line
// selection and auto-redaction bounding boxes align accurately with rendered glyphs.
func ComputeRuneAdvances(runes []rune) []float64 {
	adv := make([]float64, len(runes)+1)
	if len(runes) == 0 {
		return adv
	}
	total := 0.0
	for i, r := range runes {
		total += RuneVisualWeight(r)
		adv[i+1] = total
	}
	if total <= 0 {
		for i := range runes {
			adv[i+1] = float64(i+1) / float64(len(runes))
		}
		return adv
	}
	for i := 1; i < len(adv)-1; i++ {
		adv[i] /= total
	}
	adv[len(adv)-1] = 1.0
	return adv
}

// RuneVisualWeight returns the relative horizontal advance weight of r.
func RuneVisualWeight(r rune) float64 {
	switch r {
	case ' ', '\t':
		return 0.35
	case 'i', 'l', 'I', '1', '.', ',', ':', ';', '!', '|', '\'', '`':
		return 0.34
	case 'f', 'j', 'r', 't', '(', ')', '[', ']', '{', '}', '-', '/', '\\':
		return 0.42
	case 'm', 'w', 'M', 'W', '@', '%':
		return 0.78
	}
	if r >= 0x21 && r <= 0x7E {
		return 0.56
	}
	if isWideRune(r) {
		return 1.00
	}
	return 0.75
}

func isWideRune(r rune) bool {
	if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
		return true
	}
	// CJK punctuation and fullwidth ASCII variants.
	return (r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFFEF)
}
