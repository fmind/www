package site

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"golang.org/x/sync/errgroup"
)

const (
	// FeedEditionLimit caps full entries in the news Atom feed and Markdown index.
	FeedEditionLimit = 30
	// RecentNewsDays sets the preview window on /news/ relative to the latest edition.
	RecentNewsDays = 7
	// NewsTopics is the canonical topic phrase reused across news pages and feeds.
	NewsTopics           = "AI agents, Python, security, Google Cloud, and engineering"
	descriptionWordLimit = 30
	titleCharLimit       = 200
)

// NewsMedia lists supported medium classifications in canonical order.
var NewsMedia = []string{"article", "video", "code", "paper", "discussion"}

// NewsCategories lists supported topic categories in canonical order.
var NewsCategories = []string{"agents", "security", "models", "cloud", "python", "engineering"}

var (
	newsLinePattern    = regexp.MustCompile(`^- \[([^\[\]]+)\]\((https://\S+?)\): (\S.*)$`)
	descMarkupPattern  = regexp.MustCompile(`[\[\]<]|://`)
	newsUpdatedPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}(?:T\d{2}:\d{2}:\d{2}Z)?$`)
	newsSlugPattern    = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})(?:-([a-z0-9]+(?:-[a-z0-9]+)*))?$`)
)

var (
	videoHosts = map[string]struct{}{
		"youtube.com": {}, "youtu.be": {}, "vimeo.com": {}, "twitch.tv": {},
	}
	paperHosts = map[string]struct{}{
		"arxiv.org": {}, "openreview.net": {}, "aclanthology.org": {}, "dl.acm.org": {},
		"ieeexplore.ieee.org": {}, "biorxiv.org": {}, "medrxiv.org": {}, "papers.ssrn.com": {}, "zenodo.org": {},
	}
	discussionHosts = map[string]struct{}{
		"x.com": {}, "twitter.com": {}, "reddit.com": {}, "news.ycombinator.com": {},
		"lobste.rs": {}, "bsky.app": {}, "linkedin.com": {}, "threads.net": {},
	}
	codeHosts = map[string]struct{}{
		"github.com": {}, "gitlab.com": {}, "codeberg.org": {}, "pypi.org": {},
		"npmjs.com": {}, "crates.io": {}, "huggingface.co": {},
	}
)

type categoryRule struct {
	name    string
	pattern *regexp.Regexp
}

var categoryRules = []categoryRule{
	{
		"agents",
		regexp.MustCompile(`(?i)\b(?:agents?|agentic|mcp|model context protocol|a2a|subagents?|antigravity|claude code|codex|copilot|langgraph|pydantic[- ]?ai|adk|tool[- ]?use|agent skills?|openclaw|cowork|cursor|windsurf|multi[- ]?agent|agent harness(?:es)?)\b`),
	},
	{
		"security",
		regexp.MustCompile(`(?i)\b(?:security|secure|securing|vulnerabilit(?:y|ies)|cve-\d+|exploits?|red[- ]?team(?:ing)?|prompt injection|sandbox(?:es|ing)?|iam|zero[- ]?day|supply[- ]?chain|breach(?:es)?|malware|phishing|ransomware|encrypt(?:ion|ed)?|tls|https|mta-sts|certificate(?:s)?|post[- ]?quantum|cryptograph(?:y|ic)|auth(?:entication|orization)?|oauth|rbac|owasp|cisa|cyber(?:security|attack|actors?)?|threat(?:s)?|jailbreak(?:s|ing)?|guardrails?|backdoor|credential(?:s)?|secret scanning|gdpr|ai act|firewall|siem|soc\b|offensive security|wiz\.io|bleepingcomputer|crowdstrike|ic3\.gov|incident response|exfiltrat(?:e|ion))\b`),
	},
	{
		"models",
		regexp.MustCompile(`(?i)\b(?:llms?|language models?|foundation models?|frontier models?|reasoning models?|world models?|open[- ]?weights?|gemini|claude|gpt-?\d|chatgpt|qwen\d*|llama\d*|gemma\d*|mistral|deepseek|kimi|glm-?\d|minimax|amazon ergo|muse\b|multimodal|benchmarks?|inference|quantiz(?:ation|ed)|fine-?tun(?:e|ing)|rlhf|vllm|tokens?|context window|diffusion|embeddings?|transformers?|gpu|gpus|tpu|tpus|nvidia|cuda)\b`),
	},
	{
		"cloud",
		regexp.MustCompile(`(?i)\b(?:google cloud|gcp|cloud run|gke|bigquery|vertex ai|aws|bedrock|azure|cloudflare|kubernetes|k8s|docker|containers?|terraform|opentofu|databricks|snowflake|serverless|google workspace|compute engine|data centers?|datacenters?|finops|cloud infrastructure|hyperscalers?|cloud\.google\.com)\b`),
	},
	{
		"python",
		regexp.MustCompile(`(?i)\b(?:python|pypi|ruff|pydantic|fastapi|litestar|pytorch|polars|duckdb|pytest|pep ?\d+|django|uv\b)\b`),
	},
	{
		"engineering",
		regexp.MustCompile(`(?i)\b(?:devops|ci/cd|github|git\b|cli\b|terminal|rust\b|golang|typescript|postgres(?:ql)?|sqlite|linux|playwright|browser|css\b|html\b|sdks?|open[- ]?source|architecture|observability|telemetry|databases?|sql\b|compilers?|ide\b|software engineering|coding|developers?|outage)\b`),
	},
}

func normalizeNewsHost(rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Hostname() == "" {
		return "", fmt.Errorf("invalid URL %q", rawURL)
	}
	return strings.TrimPrefix(strings.TrimSuffix(strings.ToLower(parsed.Hostname()), "."), "www."), nil
}

// ClassifyMedium derives a deterministic medium from URL host/path without network I/O.
func ClassifyMedium(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "article"
	}
	host := strings.TrimPrefix(strings.TrimSuffix(strings.ToLower(parsed.Hostname()), "."), "www.")
	p := strings.ToLower(parsed.Path)
	if _, ok := videoHosts[host]; ok || strings.HasSuffix(host, ".youtube.com") {
		return "video"
	}
	if _, ok := paperHosts[host]; ok || (host == "huggingface.co" && strings.HasPrefix(p, "/papers/")) || strings.HasSuffix(p, ".pdf") {
		return "paper"
	}
	if _, ok := discussionHosts[host]; ok || strings.HasSuffix(host, ".reddit.com") || (host == "github.com" && strings.Contains(p, "/discussions/")) {
		return "discussion"
	}
	if host == "huggingface.co" && strings.HasPrefix(p, "/blog") {
		return "article"
	}
	if _, ok := codeHosts[host]; ok {
		return "code"
	}
	return "article"
}

// ClassifyCategories derives deterministic lowercase topic slugs.
func ClassifyCategories(title, description, domain string) []string {
	haystack := title + " " + description + " " + domain
	var out []string
	for _, r := range categoryRules {
		if r.pattern.MatchString(haystack) {
			out = append(out, r.name)
		}
	}
	return out
}

// NewsItemSummary is the serialized public summary of a single curated link.
type NewsItemSummary struct {
	Title       string   `json:"title"`
	URL         string   `json:"url"`
	Domain      string   `json:"domain"`
	Description string   `json:"description"`
	Medium      string   `json:"medium"`
	Categories  []string `json:"categories"`
}

// NewsEditionSummary is the serialized public summary of a daily/special edition.
type NewsEditionSummary struct {
	Slug        string            `json:"slug"`
	Date        string            `json:"date"`
	Updated     string            `json:"updated"`
	Title       string            `json:"title"`
	Topic       string            `json:"topic"`
	Description string            `json:"description"`
	URL         string            `json:"url"`
	MarkdownURL string            `json:"markdown_url"`
	Items       []NewsItemSummary `json:"items"`
}

// NewsArchive is the canonical JSON document served at /api/news.
type NewsArchive struct {
	Title       string               `json:"title"`
	Description string               `json:"description"`
	URL         string               `json:"url"`
	FeedURL     string               `json:"feed_url"`
	Updated     string               `json:"updated"`
	Total       int                  `json:"total"`
	Limit       *int                 `json:"limit,omitempty"`
	Offset      *int                 `json:"offset,omitempty"`
	Editions    []NewsEditionSummary `json:"editions"`
}

// NewsItem holds one parsed curated link and its derived metadata.
type NewsItem struct {
	Title       string
	URL         string
	Description string
	Domain      string
	Medium      string
	Categories  []string
}

// Summary projects NewsItem to its JSON/MCP representation.
func (i NewsItem) Summary() NewsItemSummary {
	cats := i.Categories
	if cats == nil {
		cats = []string{}
	}
	return NewsItemSummary{
		Title:       i.Title,
		URL:         i.URL,
		Domain:      i.Domain,
		Description: i.Description,
		Medium:      i.Medium,
		Categories:  cats,
	}
}

// NewsEdition holds one parsed news edition and precomputed search term counts.
type NewsEdition struct {
	Slug        string
	Date        time.Time
	Topic       string
	Items       []NewsItem
	Source      string
	Updated     time.Time
	headerTerms map[string]int
	itemTerms   []map[string]int
}

// Categories returns the distinct categories present in this edition in canonical order.
func (e NewsEdition) Categories() []string {
	present := make(map[string]struct{})
	for _, item := range e.Items {
		for _, c := range item.Categories {
			present[c] = struct{}{}
		}
	}
	var out []string
	for _, c := range NewsCategories {
		if _, ok := present[c]; ok {
			out = append(out, c)
		}
	}
	return out
}

// URL returns the canonical edition URL.
func (e NewsEdition) URL() string {
	return SiteMetadata.SiteURL + "/news/" + e.Slug + "/"
}

// Path returns the root-relative edition path.
func (e NewsEdition) Path() string {
	return "/news/" + e.Slug + "/"
}

// MarkdownPath returns the root-relative Markdown export route.
func (e NewsEdition) MarkdownPath() string {
	return "/news/" + e.Slug + ".md"
}

// MarkdownURL returns the canonical Markdown export URL.
func (e NewsEdition) MarkdownURL() string {
	return SiteMetadata.SiteURL + e.MarkdownPath()
}

// DateLabel formats the edition date like "December 22, 2026".
func (e NewsEdition) DateLabel() string {
	return fmt.Sprintf("%s %d, %d", e.Date.Month().String(), e.Date.Day(), e.Date.Year())
}

// Title returns the display title of the edition.
func (e NewsEdition) Title() string {
	if e.Topic != "" {
		return e.Topic + ": " + e.DateLabel()
	}
	return e.DateLabel()
}

// Description returns the concise summary sentence for the edition.
func (e NewsEdition) Description() string {
	noun := "links"
	if len(e.Items) == 1 {
		noun = "link"
	}
	return fmt.Sprintf("%d curated %s on %s, selected by %s.", len(e.Items), noun, NewsTopics, SiteMetadata.Name)
}

// Published returns UTC midnight on the edition date.
func (e NewsEdition) Published() time.Time {
	return UTCMidnight(e.Date.Year(), e.Date.Month(), e.Date.Day())
}

// Modified returns the edition's last updated timestamp.
func (e NewsEdition) Modified() time.Time {
	return e.Updated
}

// Summary projects NewsEdition (or a filtered subset of its items) to its JSON/MCP representation.
func (e NewsEdition) Summary(items []NewsItem) NewsEditionSummary {
	selected := e.Items
	if items != nil {
		selected = items
	}
	sums := make([]NewsItemSummary, len(selected))
	for i, item := range selected {
		sums[i] = item.Summary()
	}
	return NewsEditionSummary{
		Slug:        e.Slug,
		Date:        e.Date.Format("2006-01-02"),
		Updated:     UTCStamp(e.Updated),
		Title:       e.Title(),
		Topic:       e.Topic,
		Description: e.Description(),
		URL:         e.URL(),
		MarkdownURL: e.MarkdownURL(),
		Items:       sums,
	}
}

func splitNewsFrontmatter(slug, text string, editionDate time.Time) (time.Time, string, int, error) {
	published := UTCMidnight(editionDate.Year(), editionDate.Month(), editionDate.Day())
	if !strings.HasPrefix(text, "+++\n") {
		return published, text, 1, nil
	}
	usage := `front matter holds only updated = "YYYY-MM-DD" or "YYYY-MM-DDTHH:MM:SSZ"`
	rest := text[4:]
	if strings.HasPrefix(rest, "+++\n") {
		return time.Time{}, "", 0, fmt.Errorf("%s: %s", slug, usage)
	}
	header, body, ok := strings.Cut(rest, "\n+++\n")
	if !ok {
		return time.Time{}, "", 0, fmt.Errorf("%s: front matter opened on line 1 has no closing '+++' line", slug)
	}
	var meta map[string]any
	if err := toml.Unmarshal([]byte(header), &meta); err != nil {
		return time.Time{}, "", 0, fmt.Errorf("%s: %s: %w", slug, usage, err)
	}
	val, ok := meta["updated"].(string)
	if len(meta) != 1 || !ok || !newsUpdatedPattern.MatchString(val) {
		return time.Time{}, "", 0, fmt.Errorf("%s: %s", slug, usage)
	}
	ts := val
	if !strings.Contains(ts, "T") {
		ts += "T00:00:00Z"
	}
	updated, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return time.Time{}, "", 0, fmt.Errorf("%s: updated %q is not a calendar date", slug, val)
	}
	if updated.Before(published) {
		return time.Time{}, "", 0, fmt.Errorf("%s: updated %s precedes the edition date", slug, val)
	}
	return updated.UTC(), body, strings.Count(header, "\n") + 4, nil
}

func titleCaseTopic(slugTopic string) string {
	if slugTopic == "" {
		return ""
	}
	words := strings.Split(slugTopic, "-")
	for i, w := range words {
		if w != "" {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " ")
}

// ParseEdition parses and validates one news edition Markdown file.
func ParseEdition(slug, text string) (NewsEdition, error) {
	m := newsSlugPattern.FindStringSubmatch(slug)
	if m == nil {
		return NewsEdition{}, fmt.Errorf("%s: file name must be YYYY-MM-DD or YYYY-MM-DD-topic", slug)
	}
	editionDate, err := time.Parse("2006-01-02", m[1])
	if err != nil {
		return NewsEdition{}, fmt.Errorf("%s: %s is not a calendar date", slug, m[1])
	}
	editionDate = editionDate.UTC()
	updated, body, firstLine, err := splitNewsFrontmatter(slug, text, editionDate)
	if err != nil {
		return NewsEdition{}, err
	}
	var items []NewsItem
	lines := strings.Split(body, "\n")
	for i, raw := range lines {
		num := firstLine + i
		stripped := strings.TrimSpace(raw)
		if stripped == "" {
			continue
		}
		entry := newsLinePattern.FindStringSubmatch(stripped)
		if entry == nil {
			return NewsEdition{}, fmt.Errorf("%s:%d: expected '- [Title](https://...): Description'", slug, num)
		}
		title := strings.TrimSpace(entry[1])
		if title == "" || len([]rune(title)) > titleCharLimit {
			return NewsEdition{}, fmt.Errorf("%s:%d: title must be non-empty and at most %d characters", slug, num, titleCharLimit)
		}
		desc := strings.TrimSpace(entry[3])
		if descMarkupPattern.MatchString(desc) {
			return NewsEdition{}, fmt.Errorf("%s:%d: description must be plain text, without links, brackets, or HTML", slug, num)
		}
		if words := len(strings.Fields(desc)); words > descriptionWordLimit {
			return NewsEdition{}, fmt.Errorf("%s:%d: description has %d words; keep it to %d", slug, num, words, descriptionWordLimit)
		}
		domain, err := normalizeNewsHost(entry[2])
		if err != nil {
			return NewsEdition{}, fmt.Errorf("%s:%d: %w", slug, num, err)
		}
		items = append(items, NewsItem{
			Title:       title,
			URL:         entry[2],
			Description: desc,
			Domain:      domain,
			Medium:      ClassifyMedium(entry[2]),
			Categories:  ClassifyCategories(title, desc, domain),
		})
	}
	if len(items) == 0 {
		return NewsEdition{}, fmt.Errorf("%s: edition has no links", slug)
	}
	topic := titleCaseTopic(m[2])
	ed := NewsEdition{
		Slug:    slug,
		Date:    editionDate,
		Topic:   topic,
		Items:   items,
		Source:  body,
		Updated: updated,
	}
	headerTerms := make(map[string]int)
	for _, tok := range Tokenize(ed.Slug + " " + ed.Title() + " " + ed.Topic) {
		headerTerms[tok]++
	}
	itemTerms := make([]map[string]int, len(items))
	for i, item := range items {
		terms := make(map[string]int)
		add := func(s string, boost int) {
			for _, tok := range Tokenize(s) {
				terms[tok] += boost
			}
		}
		add(item.Title, 3)
		add(item.Domain, 3)
		add(item.Description, 2)
		add(strings.Join(item.Categories, " "), 2)
		add(item.Medium, 1)
		add(item.URL, 1)
		itemTerms[i] = terms
	}
	ed.headerTerms = headerTerms
	ed.itemTerms = itemTerms
	return ed, nil
}

// LoadNews reads all editions under directory, rejects duplicate canonical URLs, and sorts newest first.
func LoadNews(directory string) ([]NewsEdition, error) {
	if directory == "" {
		directory = "content/news"
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, fmt.Errorf("%s: cannot list editions: %w", directory, err)
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, fmt.Errorf("%s: cannot list editions: %w", directory, err)
	}
	defer func() { _ = root.Close() }()
	editions, err := loadNewsFiles(root, directory, entries)
	if err != nil {
		return nil, err
	}
	if err := checkDuplicateNewsURLs(editions); err != nil {
		return nil, err
	}
	slices.SortFunc(editions, func(a, b NewsEdition) int {
		if a.Date.After(b.Date) {
			return -1
		}
		if a.Date.Before(b.Date) {
			return 1
		}
		return strings.Compare(b.Slug, a.Slug)
	})
	return editions, nil
}

func loadNewsFiles(root *os.Root, directory string, entries []os.DirEntry) ([]NewsEdition, error) {
	for _, entry := range entries {
		name := entry.Name()
		if filepath.Ext(name) != ".md" {
			return nil, fmt.Errorf("%s: an edition must be a YYYY-MM-DD.md Markdown file", filepath.Join(directory, name))
		}
	}
	editions := make([]NewsEdition, len(entries))
	workers := max(1, min(runtime.GOMAXPROCS(0), 4))
	var g errgroup.Group
	g.SetLimit(workers)
	for i, entry := range entries {
		name := entry.Name()
		g.Go(func() error {
			data, readErr := root.ReadFile(name)
			if readErr != nil {
				return fmt.Errorf("%s: cannot read edition: %w", filepath.Join(directory, name), readErr)
			}
			ed, parseErr := ParseEdition(strings.TrimSuffix(name, ".md"), string(data))
			if parseErr != nil {
				return parseErr
			}
			editions[i] = ed
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return editions, nil
}

func checkDuplicateNewsURLs(editions []NewsEdition) error {
	seen := make(map[string]string)
	for _, ed := range editions {
		for i, item := range ed.Items {
			canonical, canonErr := CanonicalizeURL(item.URL)
			if canonErr != nil {
				return fmt.Errorf("%s:%d: %w", ed.Slug, i+1, canonErr)
			}
			loc := fmt.Sprintf("%s:%d", ed.Slug, i+1)
			if prev, dup := seen[canonical]; dup {
				return fmt.Errorf("%s: duplicate link %s (already in %s)", loc, canonical, prev)
			}
			seen[canonical] = loc
		}
	}
	return nil
}

// EditionNeighbours holds adjacent (older, newer) editions.
type EditionNeighbours struct {
	Older *NewsEdition
	Newer *NewsEdition
}

// AdjacentEditions maps each slug to its older and newer neighbors in a newest-first slice.
func AdjacentEditions(editions []NewsEdition) map[string]EditionNeighbours {
	out := make(map[string]EditionNeighbours, len(editions))
	var newer *NewsEdition
	for i := range editions {
		var older *NewsEdition
		if i+1 < len(editions) {
			older = &editions[i+1]
		}
		out[editions[i].Slug] = EditionNeighbours{Older: older, Newer: newer}
		newer = &editions[i]
	}
	return out
}

// NewsArchiveGroup groups older editions under a month heading.
type NewsArchiveGroup struct {
	Month    string
	Editions []NewsEdition
}

// NewsIndex splits editions into latest, recent week, and month-grouped archive.
type NewsIndex struct {
	Latest  *NewsEdition
	Recent  []NewsEdition
	Archive []NewsArchiveGroup
}

// SplitNewsIndex groups newest-first editions relative to the latest edition's date.
func SplitNewsIndex(editions []NewsEdition) NewsIndex {
	if len(editions) == 0 {
		return NewsIndex{}
	}
	latest := &editions[0]
	rest := editions[1:]
	start := latest.Date.AddDate(0, 0, -(RecentNewsDays - 1))
	var recent []NewsEdition
	idx := 0
	for idx < len(rest) && !rest[idx].Date.Before(start) {
		recent = append(recent, rest[idx])
		idx++
	}
	var groups []NewsArchiveGroup
	pos := make(map[string]int)
	for _, ed := range rest[idx:] {
		label := fmt.Sprintf("%s %d", ed.Date.Month().String(), ed.Date.Year())
		gi, ok := pos[label]
		if !ok {
			gi = len(groups)
			pos[label] = gi
			groups = append(groups, NewsArchiveGroup{Month: label})
		}
		groups[gi].Editions = append(groups[gi].Editions, ed)
	}
	return NewsIndex{Latest: latest, Recent: recent, Archive: groups}
}
