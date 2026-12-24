package templates

import (
	"context"
	_ "embed"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"
	xhtml "golang.org/x/net/html"

	"github.com/fmind/www/internal/site"
	"github.com/fmind/www/internal/sites"
)

// ArticleScript enhances article pages (reduced-motion video sync).
//
//go:embed js/article.js
var ArticleScript string

// CalculatorScript enhances calculator pages (cost slider explorer and partial updates).
//
//go:embed js/calculator.js
var CalculatorScript string

// SectionScript enhances the homepage section navigation rail.
//
//go:embed js/section.js
var SectionScript string

//go:embed js/consent.js
var consentScriptTemplate string

// NavLink defines one homepage section navigation link.
type NavLink struct {
	Href  string
	Label string
}

// NavLinks lists the homepage section navigation links in order.
var NavLinks = []NavLink{
	{Href: "/#about", Label: "About"},
	{Href: "/#services", Label: "Services"},
	{Href: "/#work-experience", Label: "Work Experience"},
	{Href: "/#certifications", Label: "Certifications"},
	{Href: "/#projects", Label: "Projects"},
}

var (
	unsafeFragmentElements = map[string]struct{}{
		"animate": {}, "animatemotion": {}, "animatetransform": {},
		"base": {}, "embed": {}, "foreignobject": {}, "form": {},
		"iframe": {}, "link": {}, "meta": {}, "object": {},
		"portal": {}, "script": {}, "set": {}, "style": {},
	}
	unsafeURLPrefixes = []string{"data:", "javascript:", "vbscript:"}
	urlAttributes     = map[string]struct{}{
		"action": {}, "formaction": {}, "href": {}, "poster": {}, "src": {}, "xlink:href": {},
	}
	urlIgnoredChars = regexp.MustCompile(`[\x00-\x20\x7f]+`)
	imageMIMETypes  = map[string]string{
		".gif": "image/gif", ".jpeg": "image/jpeg", ".jpg": "image/jpeg",
		".png": "image/png", ".webp": "image/webp",
	}
)

// SafeJSONLD wraps JSON-LD validated and escaped at startup for safe <script> embedding.
type SafeJSONLD struct {
	escaped string
}

// ParseSafeJSONLD validates raw JSON-LD and escapes '<' as `\u003c`.
func ParseSafeJSONLD(value string) (SafeJSONLD, error) {
	escaped, err := ValidateJSONLD(value)
	if err != nil {
		return SafeJSONLD{}, err
	}
	return SafeJSONLD{escaped: escaped}, nil
}

// Renderer holds immutable startup assets for template rendering.
type Renderer struct {
	assetHashes   map[string]string
	imageSizes    map[string]site.ImageSize
	stylesheetURL string
	clock         func() time.Time
}

// NewRenderer builds a Renderer over immutable startup assets.
func NewRenderer(assets *site.ApplicationAssets, clock func() time.Time) *Renderer {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &Renderer{
		assetHashes:   assets.Hashes,
		imageSizes:    assets.ImageSizes,
		stylesheetURL: assets.StylesheetURL(),
		clock:         clock,
	}
}

// CurrentYear returns the renderer clock's calendar year.
func (r *Renderer) CurrentYear() int {
	return r.clock().Year()
}

// StylesheetURL returns the content-addressed stylesheet URL.
func (r *Renderer) StylesheetURL() string {
	return r.stylesheetURL
}

// StaticURL appends ?v=<hash> when the static route is present in the startup inventory.
func (r *Renderer) StaticURL(p string) string {
	rooted := p
	if !strings.HasPrefix(rooted, "/") {
		rooted = "/" + rooted
	}
	if digest, ok := r.assetHashes[rooted]; ok && digest != "" {
		return rooted + "?v=" + digest
	}
	return rooted
}

func staticRoute(urlOrPath string) string {
	s := strings.TrimPrefix(urlOrPath, site.SiteMetadata.SiteURL)
	s, _, _ = strings.Cut(s, "?")
	if !strings.HasPrefix(s, "/") {
		return "/" + s
	}
	return s
}

// ImageSize returns pixel dimensions for a local static image URL or path.
func (r *Renderer) ImageSize(urlOrPath string) (site.ImageSize, bool) {
	if urlOrPath == "" {
		return site.ImageSize{}, false
	}
	sz, ok := r.imageSizes[staticRoute(urlOrPath)]
	return sz, ok
}

// ImageMIMEType returns the MIME type for a known raster extension.
func (r *Renderer) ImageMIMEType(urlOrPath string) string {
	if urlOrPath == "" {
		return ""
	}
	route := staticRoute(urlOrPath)
	dot := strings.LastIndex(route, ".")
	if dot < 0 {
		return ""
	}
	return imageMIMETypes[strings.ToLower(route[dot:])]
}

// ValidateHTMLComponent validates an HTML fragment and wraps it as a raw templ component.
func ValidateHTMLComponent(value, boundary string) (templ.Component, error) {
	if err := ValidateFragmentHTML(value, boundary); err != nil {
		return nil, err
	}
	return templ.Raw(value), nil
}

func isUnsafeURL(value string) bool {
	normalized := strings.ToLower(urlIgnoredChars.ReplaceAllString(value, ""))
	for _, prefix := range unsafeURLPrefixes {
		if strings.HasPrefix(normalized, prefix) {
			return true
		}
	}
	return false
}

func validateTagAttrs(tok xhtml.Token, boundary string) error {
	for _, attr := range tok.Attr {
		name := strings.ToLower(attr.Key)
		if strings.HasPrefix(name, "on") || name == "ping" || name == "srcdoc" || name == "style" {
			return fmt.Errorf("%s contains unsafe attribute %q", boundary, attr.Key)
		}
		if _, isURL := urlAttributes[name]; isURL && isUnsafeURL(attr.Val) {
			return fmt.Errorf("%s contains unsafe URL in %q", boundary, attr.Key)
		}
		if name == "srcset" {
			if err := validateSrcset(attr.Val, boundary); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateSrcset(val, boundary string) error {
	for part := range strings.SplitSeq(val, ",") {
		u, _, _ := strings.Cut(strings.TrimSpace(part), " ")
		if isUnsafeURL(u) {
			return fmt.Errorf("%s contains unsafe URL in 'srcset'", boundary)
		}
	}
	return nil
}

// ValidateFragmentHTML rejects active elements, event/style attrs, and unsafe URL schemes.
func ValidateFragmentHTML(fragment, boundary string) error {
	z := xhtml.NewTokenizer(strings.NewReader(fragment))
	for {
		tt := z.Next()
		switch tt {
		case xhtml.ErrorToken:
			if errors.Is(z.Err(), io.EOF) {
				return nil
			}
			return fmt.Errorf("%s parse error: %w", boundary, z.Err())
		case xhtml.DoctypeToken:
			return fmt.Errorf("%s must not contain document declarations", boundary)
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			tok := z.Token()
			tag := strings.ToLower(tok.Data)
			if _, bad := unsafeFragmentElements[tag]; bad {
				return fmt.Errorf("%s must not contain <%s> elements", boundary, tag)
			}
			if err := validateTagAttrs(tok, boundary); err != nil {
				return err
			}
		case xhtml.EndTagToken:
			tag := strings.ToLower(z.Token().Data)
			if _, bad := unsafeFragmentElements[tag]; bad {
				return fmt.Errorf("%s must not contain <%s> elements", boundary, tag)
			}
		case xhtml.TextToken, xhtml.CommentToken:
		}
	}
}

// ValidateJSONLD ensures value is valid JSON and replaces '<' with `\u003c`.
func ValidateJSONLD(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if !jsontext.Value(value).IsValid() {
		return "", errors.New("structured_data must be valid JSON")
	}
	return strings.ReplaceAll(value, "<", `\u003c`), nil
}

// PageProps holds shared shell fields for every HTML document.
type PageProps struct {
	Renderer      *Renderer
	Page          site.PageMetadata
	Nonce         string
	JSONLDScript  string
	InlineScript  string
	CurrentYear   int
	Metadata      site.Metadata
	StylesheetURL string
}

// BuildPagePropsWithJSONLD prepares shared page shell props using startup-validated JSON-LD.
func (r *Renderer) BuildPagePropsWithJSONLD(page site.PageMetadata, safeLD SafeJSONLD, nonce, inlineScript string) (PageProps, error) {
	if nonce == "" {
		return PageProps{}, errors.New("nonce must not be empty")
	}
	return PageProps{
		Renderer:      r,
		Page:          page,
		Nonce:         nonce,
		JSONLDScript:  safeLD.escaped,
		InlineScript:  inlineScript,
		CurrentYear:   r.CurrentYear(),
		Metadata:      site.SiteMetadata,
		StylesheetURL: r.StylesheetURL(),
	}, nil
}

// RenderComponent renders a templ component into w with ctx.
func RenderComponent(ctx context.Context, w io.Writer, c templ.Component) error {
	return c.Render(ctx, w)
}

var defaultConsentScript = buildConsentScript(site.SiteMetadata.GoogleAnalyticsID)

func buildConsentScript(gaID string) string {
	encoded, err := json.Marshal(gaID, jsontext.EscapeForHTML(true))
	if err != nil {
		panic(fmt.Errorf("marshal GA ID: %w", err))
	}
	return strings.Replace(consentScriptTemplate, "__GA_ID__", string(encoded), 1)
}

func consentScript(gaID string) string {
	if gaID == site.SiteMetadata.GoogleAnalyticsID {
		return defaultConsentScript
	}
	return buildConsentScript(gaID)
}

func jsonLDScriptTag(escapedJSON string) templ.Component {
	return templ.Raw(`<script type="application/ld+json">` + escapedJSON + `</script>`)
}

func nonceScriptTag(nonce, script string) templ.Component {
	return templ.Raw(`<script nonce="` + templ.EscapeString(nonce) + `">` + script + `</script>`)
}

func modelSize(m sites.FrontierModel) string {
	var base string
	if m.ParametersB >= 1000 {
		base = strings.TrimSuffix(sites.FormatUngrouped(m.ParametersB/1000, 1), ".0") + "T"
	} else {
		base = strings.TrimSuffix(sites.FormatUngrouped(m.ParametersB, 1), ".0") + "B"
	}
	if m.ActiveParameters < m.ParametersB {
		return base + " / " + strings.TrimSuffix(sites.FormatUngrouped(m.ActiveParameters, 1), ".0") + "B active"
	}
	return base
}

func defaultPlanLabel(p sites.DemandPreset) string {
	if p.APIMode == sites.APIModeBatch {
		return "Flex-start or on-demand"
	}
	return "on-demand"
}

func splitOnce(s, sep string) (before, matched, after string) {
	b, a, ok := strings.Cut(s, sep)
	if !ok {
		return "", "", s
	}
	return b, sep, a
}

func rsplitOnce(s, sep string) (before, matched, after string) {
	b, a, ok := strings.CutLast(s, sep)
	if !ok {
		return "", "", s
	}
	return b, sep, a
}

func serviceAvailabilityText(badge string) string {
	_, _, rest := splitOnce(badge, " ")
	return rest
}

func splitPrefix(s, sep string) string {
	before, _, _ := strings.Cut(s, sep)
	return before
}

func linkCountLabel(count int) string {
	if count == 1 {
		return "1 link"
	}
	return fmt.Sprintf("%d links", count)
}

func resultCountLabel(count int) string {
	if count == 1 {
		return "1 result"
	}
	return fmt.Sprintf("%d results", count)
}

func articleIsActive(page site.PageMetadata, prefix string) bool {
	return strings.HasPrefix(page.Canonical, site.SiteMetadata.SiteURL+prefix)
}

func navCurrentAttr(page site.PageMetadata, href string) string {
	if page.IsHome || page.Canonical == site.SiteMetadata.SiteURL+href {
		return "page"
	}
	return "true"
}

func formatInt(v int) string {
	return strconv.Itoa(v)
}
