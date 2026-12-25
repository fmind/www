package site

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	// BM25K1 controls term frequency saturation.
	BM25K1 = 1.2
	// BM25B controls document length normalization.
	BM25B = 0.75
	// TitleBoost weights title matches.
	TitleBoost = 3
	// TagBoost weights tag matches.
	TagBoost = 3
	// DescriptionBoost weights description matches.
	DescriptionBoost = 2
	// BodyBoost weights article body matches.
	BodyBoost = 1
	// SearchQueryLimit caps normalized query length in characters.
	SearchQueryLimit = 128
	// MinimumPluralLength is the shortest token length eligible for naive plural folding.
	MinimumPluralLength = 4
)

type searchDocument struct {
	terms map[string]int
	norm  float64
}

// FoldPlural strips a trailing 's' from words of length >= 4 except those ending in "ss" or "us".
func FoldPlural(term string) string {
	if len([]rune(term)) < MinimumPluralLength || !strings.HasSuffix(term, "s") {
		return term
	}
	if strings.HasSuffix(term, "ss") || strings.HasSuffix(term, "us") {
		return term
	}
	return term[:len(term)-1]
}

// Tokenize normalizes text with NFKC + Unicode case folding, splits on non-word runes/underscores, and folds plurals.
func Tokenize(text string) []string {
	folded := cases.Fold().String(norm.NFKC.String(text))
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, FoldPlural(cur.String()))
			cur.Reset()
		}
	}
	for _, r := range folded {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

// NormalizeSearchQuery collapses whitespace and truncates to SearchQueryLimit runes.
func NormalizeSearchQuery(query string) string {
	collapsed := strings.Join(strings.Fields(query), " ")
	runes := []rune(collapsed)
	if len(runes) > SearchQueryLimit {
		collapsed = strings.TrimRightFunc(string(runes[:SearchQueryLimit]), unicode.IsSpace)
	}
	return collapsed
}

// SearchIndex is an immutable Okapi BM25 article index.
type SearchIndex struct {
	articles          []Article
	documents         []searchDocument
	documentFrequency map[string]int
}

// NewSearchIndex builds a BM25 index over articles preserving their slice order as tie-break.
func NewSearchIndex(articles []Article) *SearchIndex {
	type rawDoc struct {
		terms  map[string]int
		length int
	}
	raw := make([]rawDoc, len(articles))
	df := make(map[string]int)
	totalLen := 0

	for i, a := range articles {
		terms := make(map[string]int)
		add := func(text string, boost int) {
			for _, tok := range Tokenize(text) {
				terms[tok] += boost
			}
		}
		add(a.Title, TitleBoost)
		add(strings.Join(a.Tags, " "), TagBoost)
		add(a.Description, DescriptionBoost)
		add(a.SearchText, BodyBoost)
		length := 0
		for tok, count := range terms {
			length += count
			df[tok]++
		}
		raw[i] = rawDoc{terms: terms, length: length}
		totalLen += length
	}

	avgLen := 1.0
	if len(raw) > 0 && totalLen > 0 {
		avgLen = float64(totalLen) / float64(len(raw))
	}
	docs := make([]searchDocument, len(raw))
	for i, d := range raw {
		docs[i] = searchDocument{
			terms: d.terms,
			norm:  1 - BM25B + BM25B*float64(d.length)/avgLen,
		}
	}
	stored := make([]Article, len(articles))
	for i, a := range articles {
		stored[i] = a.withoutBodies()
	}
	return &SearchIndex{
		articles:          stored,
		documents:         docs,
		documentFrequency: df,
	}
}

// Search ranks matching articles by Okapi BM25 descending with stable tie-breaking.
func (idx *SearchIndex) Search(query string) []Article {
	rawTerms := Tokenize(query)
	if len(rawTerms) == 0 || len(idx.documents) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(rawTerms))
	terms := make([]string, 0, len(rawTerms))
	for _, t := range rawTerms {
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		terms = append(terms, t)
	}
	slices.Sort(terms)

	docCount := float64(len(idx.documents))
	type weighted struct {
		term string
		idf  float64
	}
	weightedTerms := make([]weighted, 0, len(terms))
	for _, t := range terms {
		matches := float64(idx.documentFrequency[t])
		if matches == 0 {
			continue
		}
		idf := math.Log(1 + (docCount-matches+0.5)/(matches+0.5))
		weightedTerms = append(weightedTerms, weighted{term: t, idf: idf})
	}
	if len(weightedTerms) == 0 {
		return nil
	}

	type hit struct {
		score float64
		pos   int
	}
	var hits []hit
	for pos, doc := range idx.documents {
		score := 0.0
		for _, wt := range weightedTerms {
			if freq := float64(doc.terms[wt.term]); freq > 0 {
				score += wt.idf * (freq * (BM25K1 + 1)) / (freq + BM25K1*doc.norm)
			}
		}
		if score > 0 {
			hits = append(hits, hit{score: score, pos: pos})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int {
		return cmp.Compare(b.score, a.score)
	})
	out := make([]Article, len(hits))
	for i, h := range hits {
		out[i] = idx.articles[h.pos]
	}
	return out
}
