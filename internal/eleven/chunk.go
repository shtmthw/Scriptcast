// Package eleven talks to ElevenLabs. This file splits a script into
// text-to-speech requests.
package eleven

import (
	"strings"
	"unicode"
)

// MaxChunkChars caps every request at 5,000 characters (code points) for
// steadier calls, whatever the model allows (docs/PLAN.md, step 2).
const MaxChunkChars = 5000

// ChunkLimit returns the characters per request for a model whose own limit
// is modelMax. A modelMax of zero or less means unknown.
func ChunkLimit(modelMax int) int {
	if modelMax <= 0 || modelMax > MaxChunkChars {
		return MaxChunkChars
	}
	return modelMax
}

// Split cuts text into chunks of at most limit code points (limit <= 0 means
// MaxChunkChars). Each chunk is as long as possible and ends, in order of
// preference, at a paragraph break (a blank line), a sentence end (. ! ? …,
// the danda । or ॥, or a line break), or a space. A single word longer than
// limit is cut, but never just before a combining mark. Chunks carry no
// leading or trailing whitespace, and text inside a chunk is unchanged.
func Split(text string, limit int) []string {
	if limit <= 0 {
		limit = MaxChunkChars
	}
	rs := []rune(strings.TrimSpace(text))
	var chunks []string
	for p := 0; p < len(rs); {
		if len(rs)-p <= limit {
			chunks = append(chunks, string(rs[p:]))
			break
		}
		cut := bestCut(rs, p, p+limit)
		chunks = append(chunks, string(rs[p:cut]))
		for p = cut; p < len(rs) && unicode.IsSpace(rs[p]); p++ {
		}
	}
	return chunks
}

// bestCut returns where the chunk starting at p (a non-space) should end:
// an index in (p, end], where end-p is the limit and end < len(rs).
func bestCut(rs []rune, p, end int) int {
	para, sentence, word := -1, -1, -1
	for i := p; i <= end; i++ {
		r := rs[i]
		switch {
		case unicode.IsSpace(r) && !unicode.IsSpace(rs[i-1]):
			// A whitespace run starting at i: the chunk would be rs[p:i].
			newlines, j := 0, i
			for ; j < len(rs) && unicode.IsSpace(rs[j]); j++ {
				if rs[j] == '\n' {
					newlines++
				}
			}
			switch {
			case newlines >= 2:
				para = i
			case newlines == 1:
				sentence = i
			}
			word = i
			i = j - 1
		case isSentenceEnd(r):
			// Take any further end marks and closing quotes or brackets, so
			// `"Stop."` and `?!` stay whole, then cut after them.
			j := i + 1
			for j < len(rs) && (isSentenceEnd(rs[j]) || isCloser(rs[j])) {
				j++
			}
			// "." "!" "?" end a sentence only before whitespace, so 3.14 and
			// URLs stay whole. A danda needs no space after it.
			if j <= end && (j == len(rs) || unicode.IsSpace(rs[j]) || isDanda(rs[j-1]) || isDanda(r)) {
				sentence = j
			}
			i = j - 1
		}
	}
	switch {
	case para > p:
		return para
	case sentence > p:
		return sentence
	case word > p:
		return word
	}
	// One word longer than the limit: cut it, but keep vowel signs, viramas
	// and other combining marks with the letter before them.
	cut := end
	for cut > p+1 && unicode.Is(unicode.M, rs[cut]) {
		cut--
	}
	return cut
}

func isSentenceEnd(r rune) bool {
	switch r {
	case '.', '!', '?', '…', '।', '॥':
		return true
	}
	return false
}

func isDanda(r rune) bool { return r == '।' || r == '॥' }

func isCloser(r rune) bool {
	switch r {
	case '"', '\'', ')', ']', '}', '”', '’', '»', '›':
		return true
	}
	return false
}
