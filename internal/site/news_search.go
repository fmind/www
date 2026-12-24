package site

import (
	"cmp"
	"slices"
)

func matchesNewsFilters(item NewsItem, category, medium string) bool {
	if category != "" && !slices.Contains(item.Categories, category) {
		return false
	}
	if medium != "" && item.Medium != medium {
		return false
	}
	return true
}

type newsSearchHit struct {
	score    int
	pos      int
	edition  NewsEdition
	selected []NewsItem
}

func uniqueQueryTerms(query string) []string {
	rawTerms := Tokenize(query)
	seen := make(map[string]struct{}, len(rawTerms))
	terms := make([]string, 0, len(rawTerms))
	for _, t := range rawTerms {
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		terms = append(terms, t)
	}
	return terms
}

func matchNewsItems(cands []newsCand, headerTerms map[string]int, terms []string) ([]NewsItem, int) {
	var matched []NewsItem
	score := 0
	for _, c := range cands {
		ok := true
		for _, t := range terms {
			if headerTerms[t] == 0 && c.counts[t] == 0 {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		matched = append(matched, c.item)
		for _, t := range terms {
			score += c.counts[t]
		}
	}
	return matched, score
}

type newsCand struct {
	item   NewsItem
	counts map[string]int
}

func scoreNewsEdition(ed NewsEdition, pos int, terms []string, category, medium string, filtered bool) (newsSearchHit, bool) {
	var cands []newsCand
	for i, item := range ed.Items {
		if matchesNewsFilters(item, category, medium) {
			cands = append(cands, newsCand{item: item, counts: ed.itemTerms[i]})
		}
	}
	if len(cands) == 0 {
		return newsSearchHit{}, false
	}
	headerMatches := true
	score := 0
	for _, t := range terms {
		if ed.headerTerms[t] == 0 {
			headerMatches = false
			score = 0
			break
		}
		score += ed.headerTerms[t] * 3
	}
	matchedItems, itemScore := matchNewsItems(cands, ed.headerTerms, terms)
	score += itemScore
	if headerMatches {
		var sel []NewsItem
		if filtered {
			sel = make([]NewsItem, len(cands))
			for i, c := range cands {
				sel[i] = c.item
			}
		}
		return newsSearchHit{score: score, pos: pos, edition: ed, selected: sel}, true
	}
	if len(matchedItems) > 0 {
		return newsSearchHit{score: score, pos: pos, edition: ed, selected: matchedItems}, true
	}
	return newsSearchHit{}, false
}

// SearchNewsPage searches or filters news editions with pagination.
func SearchNewsPage(editions []NewsEdition, query *string, category, medium string, offset, limit int) ([]NewsEditionSummary, int) {
	if query == nil {
		type filteredEdition struct {
			edition NewsEdition
			items   []NewsItem
		}
		var matched []filteredEdition
		for _, ed := range editions {
			var items []NewsItem
			for _, item := range ed.Items {
				if matchesNewsFilters(item, category, medium) {
					items = append(items, item)
				}
			}
			if len(items) > 0 {
				matched = append(matched, filteredEdition{edition: ed, items: items})
			}
		}
		page := sliceWindow(matched, offset, limit)
		summaries := make([]NewsEditionSummary, len(page))
		for i, m := range page {
			summaries[i] = m.edition.Summary(m.items)
		}
		return summaries, len(matched)
	}
	terms := uniqueQueryTerms(*query)
	if len(terms) == 0 || len(editions) == 0 {
		return []NewsEditionSummary{}, 0
	}
	filtered := category != "" || medium != ""
	var hits []newsSearchHit
	for pos, ed := range editions {
		if h, ok := scoreNewsEdition(ed, pos, terms, category, medium, filtered); ok {
			hits = append(hits, h)
		}
	}
	slices.SortStableFunc(hits, func(a, b newsSearchHit) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		return cmp.Compare(a.pos, b.pos)
	})
	page := sliceWindow(hits, offset, limit)
	summaries := make([]NewsEditionSummary, len(page))
	for i, h := range page {
		summaries[i] = h.edition.Summary(h.selected)
	}
	return summaries, len(hits)
}

func sliceWindow[T any](items []T, offset, limit int) []T {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(items) {
		return []T{}
	}
	if limit < 0 {
		return items[offset:]
	}
	end := min(len(items), offset+limit)
	return items[offset:end]
}
