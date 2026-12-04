package codeindex

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Bounds of a chunk. A chunk is a run of whole lines of one file: long enough to hold a function or a type with its comment, short
// enough that one embedding stands for one idea and that the embedding of its text is not cut (lessons embeds 2000 runes of a text).
const (
	chunkMinLines = 12   // a chunk is not cut at a declaration before this many lines
	chunkMaxLines = 80   // nor allowed past this many
	chunkMaxBytes = 1800 // nor past this many bytes (a single longer line is a chunk of its own)
)

// span is one chunk of a file: lines [start, end), 0-based.
type span struct{ start, end int }

// chunkLines cuts the lines of a file into chunks. A chunk ends before a line that starts a top-level declaration (a line that
// starts in the first column after a blank line, and does not close a block) once it has chunkMinLines lines, and is cut at its
// last blank line, or where it is, when it would pass chunkMaxLines or chunkMaxBytes. Chunks of blank lines alone are dropped.
func chunkLines(lines []string) []span {
	var out []span
	start, size, lastBlank := 0, 0, -1
	emit := func(end int) {
		if end <= start {
			return
		}
		for i := start; i < end; i++ {
			if strings.TrimSpace(lines[i]) != "" {
				out = append(out, span{start, end})
				break
			}
		}
		start, size, lastBlank = end, 0, -1
	}
	for i := 0; i < len(lines); i++ {
		n := i - start
		l := lines[i]
		switch {
		case n >= chunkMinLines && topLevel(lines, i):
			emit(i)
		case n > 0 && (n >= chunkMaxLines || size+len(l)+1 > chunkMaxBytes):
			if lastBlank > start+chunkMinLines/2 {
				cut := lastBlank + 1
				emit(cut)
				for j := cut; j < i; j++ { // the lines after the blank one start the next chunk
					size += len(lines[j]) + 1
					if strings.TrimSpace(lines[j]) == "" {
						lastBlank = j
					}
				}
			} else {
				emit(i)
			}
		}
		size += len(l) + 1
		if strings.TrimSpace(l) == "" {
			lastBlank = i
		}
	}
	emit(len(lines))
	return out
}

// topLevel says whether line i starts a top-level declaration: it follows a blank line (or a comment that does) and starts in the
// first column with something other than a closing bracket.
func topLevel(lines []string, i int) bool {
	if i == 0 || strings.TrimSpace(lines[i-1]) != "" {
		return false
	}
	l := lines[i]
	if l == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(l)
	if unicode.IsSpace(r) {
		return false
	}
	switch r {
	case '}', ')', ']':
		return false
	}
	return true
}

// splitLines splits text into lines without their line ends ("\n" or "\r\n"); a final line end makes no empty last line.
func splitLines(text string) []string {
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}
