package site_test

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/fmind/www/internal/site"
)

func FuzzTokenizeAndFoldPlural(f *testing.F) {
	f.Add("Building Go Agents", "agents")
	f.Add("foo_bar__baz", "class")
	f.Add("Cloud Run & MCP!", "status")
	f.Add("", "a")
	f.Add("cafés Résumés", "go")

	f.Fuzz(func(t *testing.T, input, word string) {
		toks1 := site.Tokenize(input)
		toks2 := site.Tokenize(input)
		if !slices.Equal(toks1, toks2) {
			t.Fatalf("Tokenize not deterministic for %q", input)
		}
		for _, tok := range toks1 {
			if tok == "" {
				t.Fatalf("Tokenize emitted empty token for %q", input)
			}
			if strings.Contains(tok, "_") {
				t.Fatalf("Tokenize kept underscore in %q", tok)
			}
		}

		folded := site.FoldPlural(word)
		if len([]rune(word)) < site.MinimumPluralLength && folded != word {
			t.Fatalf("short word %q was folded to %q", word, folded)
		}
		if (strings.HasSuffix(word, "ss") || strings.HasSuffix(word, "us")) && folded != word {
			t.Fatalf("protected suffix word %q was folded to %q", word, folded)
		}
		if !strings.HasSuffix(folded, "s") && site.FoldPlural(folded) != folded {
			t.Fatalf("FoldPlural not idempotent for %q -> %q", word, folded)
		}
	})
}

func FuzzNormalizeAndSearchIndex(f *testing.F) {
	articles := []site.Article{
		{Slug: "go-agents", Title: "Building Go Agents", Tags: []string{"go", "ai"}, Description: "Static agents"},
		{Slug: "sec-review", Title: "Security Review Guide", Tags: []string{"security"}, Description: "Hardening APIs"},
		{Slug: "cloud-run", Title: "Cloud Run Operations", Tags: []string{"gcp"}, Description: "Scaling Go APIs"},
	}
	idx := site.NewSearchIndex(articles)

	f.Add("go agents")
	f.Add("  security   review  ")
	f.Add("")
	f.Add(strings.Repeat("a ", 200))

	f.Fuzz(func(t *testing.T, q string) {
		norm := site.NormalizeSearchQuery(q)
		if utf8.RuneCountInString(norm) > site.SearchQueryLimit {
			t.Fatalf("normalized query exceeded limit: %d", utf8.RuneCountInString(norm))
		}
		if strings.Contains(norm, "  ") || strings.TrimSpace(norm) != norm {
			t.Fatalf("normalized query has uncollapsed whitespace: %q", norm)
		}
		r1 := idx.Search(q)
		r2 := idx.Search(q)
		if len(r1) != len(r2) {
			t.Fatalf("Search length not deterministic for %q", q)
		}
		for i := range r1 {
			if r1[i].Slug != r2[i].Slug {
				t.Fatalf("Search order not deterministic at %d for %q", i, q)
			}
		}
	})
}
