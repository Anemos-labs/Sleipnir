package codeindex

import (
	"fmt"
	"sort"
	"strings"
)

// Bounds of an answer.
const (
	snippetLines = 8   // lines of a hit's chunk the answer shows
	snippetWidth = 160 // runes of one of them
)

// Text is the answer an agent reads: the hits by path and lines with the start of each, then how they were ranked, what this
// search embedded and what it left out.
func (r *Result) Text() string {
	var b strings.Builder
	how := "by keyword"
	switch {
	case r.Semantic && r.Reranked:
		how = "by meaning and a reranker"
	case r.Semantic:
		how = "by meaning"
	case r.Reranked:
		how = "by keyword and a reranker"
	}
	if len(r.Hits) == 0 {
		fmt.Fprintf(&b, "no code matches (searched %d files, %d chunks, ranked %s)\n", r.Files, r.Chunks, how)
	} else {
		fmt.Fprintf(&b, "%d found in %d files (%d chunks), ranked %s:\n", len(r.Hits), r.Files, r.Chunks, how)
		for i, h := range r.Hits {
			fmt.Fprintf(&b, "%d. %s:%d-%d\n", i+1, h.Path, h.Start, h.End)
			shown := 0
			for _, l := range strings.Split(h.Text, "\n") {
				if strings.TrimSpace(l) == "" {
					continue
				}
				if shown == snippetLines {
					b.WriteString("   …\n")
					break
				}
				if rs := []rune(l); len(rs) > snippetWidth {
					l = string(rs[:snippetWidth]) + "…"
				}
				b.WriteString("   " + l + "\n")
				shown++
			}
		}
		b.WriteString("Read a hit with read(file_path, offset, limit).\n")
	}
	if r.Semantic {
		fmt.Fprintf(&b, "index: %d of %d chunks have a vector", r.Indexed, r.Chunks)
		if r.Embedded > 0 {
			fmt.Fprintf(&b, "; this search embedded %d (%s)", r.Embedded, sizeText(r.EmbeddedBytes))
		}
		if r.Budget {
			b.WriteString("; the embedding budget of a search was reached: the rest are ranked by keyword until later searches embed them")
		}
		b.WriteString("\n")
	}
	if r.Partial {
		fmt.Fprintf(&b, "only part of the tree was read (at most %d files and %s per search)\n", MaxFiles, sizeText(MaxTotalBytes))
	}
	if len(r.Skipped) > 0 {
		var parts []string
		for why, n := range r.Skipped {
			parts = append(parts, fmt.Sprintf("%d %s", n, why))
		}
		sort.Strings(parts)
		b.WriteString("left out: " + strings.Join(parts, ", ") + "\n")
	}
	if r.Fallback != "" {
		b.WriteString("(" + r.Fallback + ")\n")
	}
	if r.SaveErr != "" {
		b.WriteString("(the vectors could not be kept for later searches: " + r.SaveErr + ")\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// sizeText is n bytes for a person: B, KB or MB.
func sizeText(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d B", n)
}
