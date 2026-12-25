package site

import (
	"slices"
	"strings"
	"time"
)

const (
	// CardCoverWidth is the derived width used on archive and feed cards.
	CardCoverWidth = 800
	// NewsFeedPath is the Atom feed route for daily news editions.
	NewsFeedPath = "/news/feed.xml"
)

// DerivativeWidths lists the responsive WebP ladder widths generated for article images.
var DerivativeWidths = []int{CardCoverWidth, 1280}

// SourceExtensions lists lowercase article-image source extensions in cover preference order.
var SourceExtensions = []string{".webp", ".gif", ".png", ".jpg", ".jpeg"}

// UTCMidnight returns the UTC instant at which a calendar date starts.
func UTCMidnight(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// UTCStamp formats a UTC time as RFC 3339 with seconds and a Z suffix.
func UTCStamp(t time.Time) string {
	return t.UTC().Truncate(time.Second).Format(time.RFC3339)
}

// SocialLink describes one public profile channel.
type SocialLink struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Icon string `json:"icon"`
}

// LeadershipRole describes a community or advisory role.
type LeadershipRole struct {
	Role         string `json:"role"`
	Organization string `json:"organization"`
	Description  string `json:"description"`
	URL          string `json:"url"`
}

// Metadata holds top-level site identity and contact fields.
type Metadata struct {
	Name              string       `json:"name"`
	AlternateName     string       `json:"alternate_name"`
	SiteName          string       `json:"site_name"`
	Title             string       `json:"title"`
	JobTitle          string       `json:"job_title"`
	HeadlinePrimary   string       `json:"headline_primary"`
	HeadlineSecondary string       `json:"headline_secondary"`
	Description       string       `json:"description"`
	Keywords          []string     `json:"keywords"`
	Email             string       `json:"email"`
	CalendarURL       string       `json:"calendar_url"`
	SiteURL           string       `json:"site_url"`
	TwitterHandle     string       `json:"twitter_handle"`
	GoogleAnalyticsID string       `json:"google_analytics_id"`
	Socials           []SocialLink `json:"socials"`
	WorkLocation      string       `json:"work_location"`
}

// CertificationBadge describes a certification or ambassador credential.
type CertificationBadge struct {
	URL    string `json:"url"`
	Logo   string `json:"logo"`
	Title  string `json:"title"`
	Issuer string `json:"issuer"`
	CertID string `json:"cert_id"`
	Active bool   `json:"active"`
}

// CertificationEntry describes a completed course or specialization.
type CertificationEntry struct {
	URL           string `json:"url"`
	Logo          string `json:"logo"`
	Title         string `json:"title"`
	IssuerDetails string `json:"issuer_details"`
}

// WorkExperience describes one client or employment engagement.
type WorkExperience struct {
	Company     string   `json:"company"`
	Logo        string   `json:"logo"`
	Title       string   `json:"title"`
	BrandColor  string   `json:"brand_color"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
}

// Project describes an open-source repository or site.
type Project struct {
	Title       string `json:"title"`
	Href        string `json:"href"`
	Description string `json:"description"`
	Repo        string `json:"repo,omitempty"`
}

// Playlist describes an educational YouTube series or podcast.
type Playlist struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
	CTA         string `json:"cta"`
}

// ThesisLink links a companion repository for the PhD thesis.
type ThesisLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// Thesis describes the PhD dissertation.
type Thesis struct {
	Title              string       `json:"title"`
	URL                string       `json:"url"`
	InstitutionDetails string       `json:"institution_details"`
	Description        string       `json:"description"`
	Links              []ThesisLink `json:"links"`
}

// ResearchPaper describes a peer-reviewed academic publication.
type ResearchPaper struct {
	Title     string `json:"title"`
	URL       string `json:"url"`
	Venue     string `json:"venue"`
	Code      string `json:"code"`
	CodeLabel string `json:"code_label"`
}

// ArticleSection represents one anchored heading in an article.
type ArticleSection struct {
	Identifier string
	Label      string
}

// ArticleSectionLink links to an anchored heading for MCP outputs.
type ArticleSectionLink struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// Article represents one validated Markdown publication and its rendered HTML.
type Article struct {
	Date           time.Time
	Updated        time.Time
	HasUpdated     bool
	Markdown       string
	SearchText     string
	Description    string
	Title          string
	Slug           string
	HTML           string
	Headings       []ArticleSection
	Sections       []ArticleSection
	URL            string
	ImageURL       string
	CardImageURL   string
	ImageAlt       string
	Tags           []string
	ReadingMinutes int
	Draft          bool
}

// ModifiedDate returns Updated when set, otherwise Date.
func (a Article) ModifiedDate() time.Time {
	if a.HasUpdated && !a.Updated.IsZero() {
		return a.Updated
	}
	return a.Date
}

// Summary projects the public JSON/MCP summary of an article.
func (a Article) Summary() ArticleSummary {
	return ArticleSummary{
		Date:           UTCStamp(a.Date),
		Updated:        UTCStamp(a.ModifiedDate()),
		Title:          a.Title,
		Description:    a.Description,
		Slug:           a.Slug,
		URL:            a.URL,
		ImageURL:       a.ImageURL,
		ImageAlt:       a.ImageAlt,
		Tags:           a.Tags,
		ReadingMinutes: a.ReadingMinutes,
	}
}

// CardImagePath returns the root-relative path of the article card cover image.
func (a Article) CardImagePath() string {
	return strings.TrimPrefix(a.CardImageURL, SiteMetadata.SiteURL)
}

// MarkdownPath returns the root-relative Markdown export route.
func (a Article) MarkdownPath() string {
	return "/articles/" + a.Slug + ".md"
}

// MarkdownURL returns the canonical Markdown export URL.
func (a Article) MarkdownURL() string {
	return SiteMetadata.SiteURL + a.MarkdownPath()
}

func (a Article) withoutBodies() Article {
	a.HTML = ""
	a.Markdown = ""
	a.SearchText = ""
	return a
}

// ArticleSummary is the serialized public summary of an article.
type ArticleSummary struct {
	Date           string   `json:"date"`
	Updated        string   `json:"updated"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Slug           string   `json:"slug"`
	URL            string   `json:"url"`
	ImageURL       string   `json:"image_url"`
	ImageAlt       string   `json:"image_alt"`
	Tags           []string `json:"tags"`
	ReadingMinutes int      `json:"reading_minutes"`
}

// ArticleYear groups archive articles under one publication year.
type ArticleYear struct {
	Articles []Article
	Year     int
}

// ArticleIndexView drives the /articles/ archive and search page.
type ArticleIndexView struct {
	Query     string
	ActiveTag string
	Tags      []string
	Years     []ArticleYear
	Results   []Article
}

// Searching reports whether the view carries an active search query.
func (v ArticleIndexView) Searching() bool {
	return v.Query != ""
}

// PageMetadata carries SEO, social-card, and head metadata for one HTML page.
type PageMetadata struct {
	Article         *Article
	Title           string
	Description     string
	Canonical       string
	ImageURL        string
	ImageAlt        string
	Kind            string
	PreloadImage    string
	PreloadCodeFont bool
	NoIndex         bool
	IsHome          bool
	InstantScroll   bool
	FeedPath        string
	FeedTitle       string
}

// Service describes one offered professional service.
type Service struct {
	Icon        string `json:"icon"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Badge       string `json:"badge"`
	BadgeType   string `json:"badge_type"`
	CTAText     string `json:"cta_text"`
	CTAURL      string `json:"cta_url"`
}

// ExpertiseCard describes one capability card on the homepage.
type ExpertiseCard struct {
	Title       string `json:"title"`
	Emoji       string `json:"emoji"`
	Description string `json:"description"`
}

// Tag describes one member of the closed article tag vocabulary.
type Tag struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// SitePage registers one interactive decision tool under /sites/.
type SitePage struct {
	Slug         string   `json:"slug"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Audience     string   `json:"audience"`
	URL          string   `json:"url"`
	ArticleSlugs []string `json:"-"`
}

// RelatesTo reports whether this decision tool links from the given article slug.
func (s SitePage) RelatesTo(slug string) bool {
	return slices.Contains(s.ArticleSlugs, slug)
}

// Portfolio is the canonical JSON document served at /api/profile.
type Portfolio struct {
	Metadata        Metadata             `json:"metadata"`
	Biography       []string             `json:"biography"`
	Leadership      []LeadershipRole     `json:"leadership"`
	Expertise       []ExpertiseCard      `json:"expertise"`
	Experience      []WorkExperience     `json:"experience"`
	Certifications  []CertificationBadge `json:"certifications"`
	Specializations []CertificationEntry `json:"specializations"`
	Thesis          Thesis               `json:"thesis"`
	Papers          []ResearchPaper      `json:"papers"`
	Tags            []Tag                `json:"tags"`
	Articles        []ArticleSummary     `json:"articles"`
	SitePages       []SitePage           `json:"site_pages"`
	OpenSource      []Project            `json:"open_source"`
	YouTubeSeries   []Playlist           `json:"youtube_series"`
	Services        []Service            `json:"services"`
}
