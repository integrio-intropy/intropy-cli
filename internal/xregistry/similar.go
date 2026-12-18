package xregistry

import "sort"

// SimilarMessages returns up to limit message ids close to ref by edit
// distance, closest first: the "did you mean" for a reference the registry
// does not list. A typo in a dotted id is a few edits; anything further is
// another message, not a suggestion.
func SimilarMessages(doc *Export, ref string, limit int) []string {
	type candidate struct {
		id   string
		dist int
	}
	threshold := max(3, len(ref)/5)
	var out []candidate
	for _, g := range doc.MessageGroups {
		for id := range g.Messages {
			if d := editDistance(ref, id); d <= threshold {
				out = append(out, candidate{id, d})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].dist != out[j].dist {
			return out[i].dist < out[j].dist
		}
		return out[i].id < out[j].id
	})
	ids := make([]string, 0, min(limit, len(out)))
	for i := 0; i < len(out) && i < limit; i++ {
		ids = append(ids, out[i].id)
	}
	return ids
}

// editDistance is the Levenshtein distance over bytes; message ids are ASCII.
func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}
