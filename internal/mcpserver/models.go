package mcpserver

import "github.com/fmind/www/internal/site"

const (
	// MCPProfileURI is the read-only resource URI serving the full portfolio JSON.
	MCPProfileURI = "portfolio://profile.json"
	// DefaultSearchResults is the default limit for search_articles and search_news.
	DefaultSearchResults = 10
	// MaximumSearchResults caps pagination limits for search tools.
	MaximumSearchResults = 50
	// TagLimit bounds tag, category, and medium filter strings.
	TagLimit = 64
	// BriefLimit bounds the assess_fit brief prompt argument.
	BriefLimit = 10_000
	// AudienceLimit bounds the brief_me audience prompt argument.
	AudienceLimit = 200
	// MCPCacheTTLMS sets the public client-side cache hint in milliseconds (1 hour).
	MCPCacheTTLMS = 3_600_000
)

// ProfileResult is the structured payload for get_profile.
type ProfileResult struct {
	Metadata   site.Metadata         `json:"metadata"`
	Biography  []string              `json:"biography"`
	Leadership []site.LeadershipRole `json:"leadership"`
	Expertise  []site.ExpertiseCard  `json:"expertise"`
}

// ExperienceResult is the structured payload for list_experience.
type ExperienceResult struct {
	Experience []site.WorkExperience `json:"experience"`
}

// CertificationsResult is the structured payload for list_certifications.
type CertificationsResult struct {
	Certifications  []site.CertificationBadge `json:"certifications"`
	Specializations []site.CertificationEntry `json:"specializations"`
}

// PublicationsResult is the structured payload for list_publications.
type PublicationsResult struct {
	Thesis   site.Thesis           `json:"thesis"`
	Papers   []site.ResearchPaper  `json:"papers"`
	Articles []site.ArticleSummary `json:"articles"`
}

// ProjectsResult is the structured payload for list_projects.
type ProjectsResult struct {
	OpenSource    []site.Project  `json:"open_source"`
	YouTubeSeries []site.Playlist `json:"youtube_series"`
}

// ServicesResult is the structured payload for get_services.
type ServicesResult struct {
	Services []site.Service `json:"services"`
}

// SearchArticlesResult is the structured payload for search_articles.
type SearchArticlesResult struct {
	Query    string                `json:"query"`
	Articles []site.ArticleSummary `json:"articles"`
	Total    int                   `json:"total"`
}

// ArticleResult is the structured payload for get_article.
type ArticleResult struct {
	Article      site.ArticleSummary       `json:"article"`
	CanonicalURL string                    `json:"canonical_url"`
	Markdown     string                    `json:"markdown"`
	Sections     []site.ArticleSectionLink `json:"sections"`
}

// SearchNewsResult is the structured payload for search_news.
type SearchNewsResult struct {
	Query    string                    `json:"query"`
	Editions []site.NewsEditionSummary `json:"editions"`
	Total    int                       `json:"total"`
}

// NewsResult is the structured payload for get_news.
type NewsResult struct {
	Edition      site.NewsEditionSummary `json:"edition"`
	CanonicalURL string                  `json:"canonical_url"`
	Markdown     string                  `json:"markdown"`
}
