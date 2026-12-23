package site

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// WordsPerMinute estimates article reading duration.
const WordsPerMinute = 200

var (
	slugPattern      = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	isoDatePattern   = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	knownFrontmatter = map[string]struct{}{
		"title": {}, "description": {}, "date": {}, "updated": {}, "slug": {}, "tags": {}, "draft": {},
	}
)

// ArticleCollection holds all loaded articles in reverse-chronological order.
type ArticleCollection struct {
	All    []Article
	BySlug map[string]Article
}

// SplitFrontmatter splits a TOML +++ header from the Markdown body.
func SplitFrontmatter(data []byte) (frontmatter, body []byte, err error) {
	if !bytes.HasPrefix(data, []byte("+++\n")) {
		return nil, nil, errors.New(`frontmatter must start with "+++" on line 1`)
	}
	rem := data[4:]
	before, after, ok := bytes.Cut(rem, []byte("\n+++\n"))
	if !ok {
		return nil, nil, errors.New(`frontmatter opened on line 1 has no closing "+++" line`)
	}
	header := before
	md := bytes.TrimSpace(after)
	if len(md) == 0 {
		return nil, nil, errors.New("article body is empty")
	}
	return header, md, nil
}

func coverPath(slug string, staticFiles map[string]string) (string, error) {
	prefix := "/static/img/articles/" + slug + "/cover."
	var candidates []string
	for route := range staticFiles {
		if !strings.HasPrefix(route, prefix) {
			continue
		}
		if strings.Contains(strings.TrimPrefix(route, prefix), "/") {
			continue
		}
		base := path.Base(route)
		stem := strings.TrimSuffix(base, path.Ext(base))
		if stem == "cover" {
			candidates = append(candidates, route)
		}
	}
	slices.Sort(candidates)
	for _, ext := range SourceExtensions {
		for _, c := range candidates {
			if strings.ToLower(path.Ext(c)) == ext {
				return c, nil
			}
		}
	}
	expected := make([]string, len(SourceExtensions))
	for i, ext := range SourceExtensions {
		expected[i] = "cover" + ext
	}
	return "", fmt.Errorf("missing article cover under \"static/img/articles/%s\": expected one of %s", slug, strings.Join(expected, ", "))
}

func cardCoverPath(slug string, staticFiles map[string]string) (string, error) {
	route := "/static/img/articles/" + slug + "/cover-800.webp"
	if _, ok := staticFiles[route]; !ok {
		return "", fmt.Errorf("missing card cover %q: run `mise run build:images`", strings.TrimPrefix(route, "/"))
	}
	return route, nil
}

func parseArticleDate(field, value string) (time.Time, error) {
	if !isoDatePattern.MatchString(value) {
		return time.Time{}, fmt.Errorf("%s %q: expected YYYY-MM-DD", field, value)
	}
	t, err := time.Parse("2006-01-02", value)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s %q: %w", field, value, err)
	}
	return t.UTC(), nil
}

type articleMeta struct {
	title, desc, slug string
	tags              []string
	draft             bool
	published         time.Time
	updated           time.Time
	hasUpdated        bool
}

func parseArticleTags(raw any, exists bool) ([]string, error) {
	if !exists {
		return nil, errors.New("at least one tag is required")
	}
	tagSlice, ok := raw.([]any)
	if !ok {
		return nil, errors.New("tags must be an array of strings")
	}
	if len(tagSlice) == 0 {
		return nil, errors.New("at least one tag is required")
	}
	tags := make([]string, 0, len(tagSlice))
	for _, rt := range tagSlice {
		t, isStr := rt.(string)
		if !isStr {
			return nil, errors.New("tags must be an array of strings")
		}
		if !IsTag(t) {
			return nil, fmt.Errorf("unknown tag %q (allowed: %s)", t, strings.Join(TagNames(), ", "))
		}
		if slices.Contains(tags, t) {
			return nil, fmt.Errorf("duplicate tag %q", t)
		}
		tags = append(tags, t)
	}
	return tags, nil
}

func parseArticleDates(getStr func(string, bool) (string, error)) (published, updated time.Time, hasUpdated bool, err error) {
	dateStr, err := getStr("date", true)
	if err != nil {
		return time.Time{}, time.Time{}, false, err
	}
	published, err = parseArticleDate("date", dateStr)
	if err != nil {
		return time.Time{}, time.Time{}, false, err
	}
	updatedStr, err := getStr("updated", false)
	if err != nil {
		return time.Time{}, time.Time{}, false, err
	}
	updated = published
	if updatedStr != "" {
		updated, err = parseArticleDate("updated", updatedStr)
		if err != nil {
			return time.Time{}, time.Time{}, false, err
		}
		hasUpdated = true
	}
	if updated.Before(published) {
		return time.Time{}, time.Time{}, false, errors.New("updated date must not precede publish date")
	}
	return published, updated, hasUpdated, nil
}

func getMetaString(meta map[string]any, field string, required bool) (string, error) {
	v, ok := meta[field]
	if !ok {
		if required {
			return "", fmt.Errorf("%s is required", field)
		}
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string", field)
	}
	if required && s == "" {
		return "", fmt.Errorf("%s is required", field)
	}
	return s, nil
}

func parseArticleDraft(meta map[string]any) (bool, error) {
	rawDraft, exists := meta["draft"]
	if !exists {
		return false, nil
	}
	b, isBool := rawDraft.(bool)
	if !isBool {
		return false, errors.New("draft must be a boolean")
	}
	return b, nil
}

func validateArticleMetaIdentity(name, slug, desc string) error {
	if !slugPattern.MatchString(slug) {
		return fmt.Errorf("invalid slug %q", slug)
	}
	if trimmedDesc := strings.TrimRight(desc, " \t\r\n"); strings.HasSuffix(trimmedDesc, "…") || strings.HasSuffix(trimmedDesc, "...") {
		return errors.New("description must end with a complete sentence, not an ellipsis")
	}
	if stem := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name)); stem != slug {
		return fmt.Errorf("filename must match slug %q", slug)
	}
	return nil
}

func parseArticleMeta(name string, header []byte) (articleMeta, error) {
	var meta map[string]any
	if err := toml.Unmarshal(header, &meta); err != nil {
		return articleMeta{}, fmt.Errorf("frontmatter: %w", err)
	}
	for k := range meta {
		if _, ok := knownFrontmatter[k]; !ok {
			return articleMeta{}, fmt.Errorf("frontmatter: unknown key %q", k)
		}
	}
	getStr := func(field string, required bool) (string, error) {
		return getMetaString(meta, field, required)
	}
	title, err := getStr("title", true)
	if err != nil {
		return articleMeta{}, err
	}
	desc, err := getStr("description", true)
	if err != nil {
		return articleMeta{}, err
	}
	slug, err := getStr("slug", true)
	if err != nil {
		return articleMeta{}, err
	}
	if err := validateArticleMetaIdentity(name, slug, desc); err != nil {
		return articleMeta{}, err
	}
	rawTags, hasTags := meta["tags"]
	tags, err := parseArticleTags(rawTags, hasTags)
	if err != nil {
		return articleMeta{}, err
	}
	draft, err := parseArticleDraft(meta)
	if err != nil {
		return articleMeta{}, err
	}
	published, updated, hasUpdated, err := parseArticleDates(getStr)
	if err != nil {
		return articleMeta{}, err
	}
	return articleMeta{title: title, desc: desc, slug: slug, tags: tags, draft: draft, published: published, updated: updated, hasUpdated: hasUpdated}, nil
}

// ParseArticle parses and validates one TOML-frontmatter Markdown article.
func ParseArticle(name string, data []byte, staticDir string, imageSizes map[string]ImageSize, staticFiles map[string]string) (Article, error) {
	wrap := func(err error) (Article, error) {
		return Article{}, fmt.Errorf("parse %q: %w", name, err)
	}
	header, mdBytes, err := SplitFrontmatter(data)
	if err != nil {
		return wrap(err)
	}
	parsed, err := parseArticleMeta(name, header)
	if err != nil {
		return wrap(err)
	}
	title, desc, slug, tags, draft, published, updated, hasUpdated := parsed.title, parsed.desc, parsed.slug, parsed.tags, parsed.draft, parsed.published, parsed.updated, parsed.hasUpdated
	if staticFiles == nil {
		staticFiles, err = listStaticFiles(staticDir)
		if err != nil {
			return wrap(err)
		}
	}
	imgPath, err := coverPath(slug, staticFiles)
	if err != nil {
		return wrap(err)
	}
	cardImgPath, err := cardCoverPath(slug, staticFiles)
	if err != nil {
		return wrap(err)
	}
	md := string(mdBytes)
	rendered, err := RenderMarkdown(md)
	if err != nil {
		return wrap(err)
	}
	if err := ValidateBodyMedia(staticDir, rendered.Media, staticFiles); err != nil {
		return wrap(err)
	}
	coverPrefix := MediaPrefix + slug + "/cover."
	coverAlt := ""
	for _, m := range rendered.Media {
		if strings.HasPrefix(m[0], coverPrefix) {
			coverAlt = strings.Join(strings.Fields(m[1]), " ")
			break
		}
	}
	if coverAlt == "" {
		coverAlt = title
	}
	body, err := EnhanceBodyImages(rendered.HTML, staticDir, imageSizes, staticFiles)
	if err != nil {
		return wrap(err)
	}
	words := len(strings.Fields(md))
	mins := max(1, (words+WordsPerMinute-1)/WordsPerMinute)
	return Article{
		Date:           published,
		Updated:        updated,
		HasUpdated:     hasUpdated,
		Markdown:       rendered.Markdown,
		SearchText:     rendered.SearchText,
		Description:    desc,
		Title:          title,
		Slug:           slug,
		HTML:           body,
		Headings:       rendered.Headings,
		Sections:       rendered.Sections,
		URL:            SiteMetadata.SiteURL + "/articles/" + slug + "/",
		ImageURL:       SiteMetadata.SiteURL + imgPath,
		CardImageURL:   SiteMetadata.SiteURL + cardImgPath,
		ImageAlt:       coverAlt,
		Tags:           tags,
		ReadingMinutes: mins,
		Draft:          draft,
	}, nil
}

// LoadArticles reads and validates every *.md article under contentDir sorted newest first.
func LoadArticles(contentDir, staticDir string, imageSizes map[string]ImageSize, staticFiles map[string]string) (ArticleCollection, error) {
	if contentDir == "" {
		contentDir = "content/articles"
	}
	if staticDir == "" {
		staticDir = "static"
	}
	matches, err := filepath.Glob(filepath.Join(contentDir, "*.md"))
	if err != nil {
		return ArticleCollection{}, fmt.Errorf("list articles: %w", err)
	}
	slices.Sort(matches)
	if len(matches) == 0 {
		return ArticleCollection{}, fmt.Errorf(`list articles: no files match "%s/*.md"`, contentDir)
	}
	if staticFiles == nil {
		staticFiles, err = listStaticFiles(staticDir)
		if err != nil {
			return ArticleCollection{}, err
		}
	}
	root, err := os.OpenRoot(contentDir)
	if err != nil {
		return ArticleCollection{}, fmt.Errorf("open articles root %q: %w", contentDir, err)
	}
	defer func() { _ = root.Close() }()
	articles := make([]Article, len(matches))
	errs := make([]error, len(matches))
	workers := max(1, min(runtime.GOMAXPROCS(0), 4))
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i, p := range matches {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			data, readErr := root.ReadFile(filepath.Base(p))
			if readErr != nil {
				errs[i] = fmt.Errorf("read article %q: %w", p, readErr)
				return
			}
			a, parseErr := ParseArticle(filepath.ToSlash(p), data, staticDir, imageSizes, staticFiles)
			if parseErr != nil {
				errs[i] = parseErr
				return
			}
			articles[i] = a
		})
	}
	wg.Wait()
	for _, parseErr := range errs {
		if parseErr != nil {
			return ArticleCollection{}, parseErr
		}
	}
	bySlug := make(map[string]Article, len(articles))
	for _, a := range articles {
		bySlug[a.Slug] = a
	}
	slices.SortFunc(articles, func(a, b Article) int {
		if a.Date.After(b.Date) {
			return -1
		}
		if a.Date.Before(b.Date) {
			return 1
		}
		return strings.Compare(a.Slug, b.Slug)
	})
	return ArticleCollection{All: articles, BySlug: bySlug}, nil
}

// VisibleArticles filters out draft articles unless includeDrafts is true.
func VisibleArticles(articles []Article, includeDrafts bool) []Article {
	if includeDrafts {
		return slices.Clone(articles)
	}
	out := make([]Article, 0, len(articles))
	for _, a := range articles {
		if !a.Draft {
			out = append(out, a)
		}
	}
	return out
}

// ArticleSummaries projects public JSON/MCP summaries for every article.
func ArticleSummaries(articles []Article) []ArticleSummary {
	out := make([]ArticleSummary, len(articles))
	for i, a := range articles {
		out[i] = a.Summary()
	}
	return out
}
