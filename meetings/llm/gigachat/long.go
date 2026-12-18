package gigachat

import (
	_ "embed"
	"iter"
	"unicode/utf8"
)

// В более длинных текстах модель пропускала поручения из середины встречи.
const defaultPartBytes = 96 << 10

//go:embed prompts/notes.txt
var notesPrompt string

//go:embed prompts/merge.txt
var mergePrompt string

func transcriptParts(text string, partBytes int) iter.Seq[string] {
	return func(yield func(string) bool) {
		yieldParts(text, partBytes, yield)
	}
}

func yieldParts(text string, partBytes int, yield func(string) bool) bool {
	if len(text) <= partBytes {
		return yield(text)
	}
	left, right := splitTranscript(text)
	return yieldParts(left, partBytes, yield) && yieldParts(right, partBytes, yield)
}

// Слева от середины ищем конец предложения, затем границу слова.
// В крайнем случае делим текст между символами UTF-8.
func splitTranscript(text string) (string, string) {
	mid := len(text) / 2
	space := 0
	for i := mid; i > mid/2; i-- {
		switch text[i-1] {
		case '\n':
			return text[:i], text[i:]
		case ' ', '\t':
			if i > 1 && (text[i-2] == '.' || text[i-2] == '!' || text[i-2] == '?') {
				return text[:i], text[i:]
			}
			if space == 0 {
				space = i
			}
		}
	}
	if space > 0 {
		return text[:space], text[space:]
	}
	for !utf8.RuneStart(text[mid]) {
		mid--
	}
	return text[:mid], text[mid:]
}
