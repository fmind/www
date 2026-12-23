package site

import (
	"bytes"
	"fmt"
	"html"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const (
	// FigureSizes matches --figure-max-width in assets/css/input.css.
	FigureSizes = "(max-width: 1312px) calc(100vw - 2rem), 1280px"
	// MediaPrefix is the sole permitted root-relative prefix for article media.
	MediaPrefix = "/static/img/articles/"
)

var (
	videoImgPattern   = regexp.MustCompile(`<img src="(/static/img/articles/[^"]+\.mp4)" alt="([^"]*)"(?: [^>]*)?/?>`)
	figureImgPattern  = regexp.MustCompile(`<p>(<img src="(/static/img/articles/[^"]+)" alt="([^"]*)"(?: [^>]*)?/?>)</p>`)
	captionPattern    = regexp.MustCompile(`(?s)<figure><a ([^>]*)><img src="([^"]+)" alt="([^"]*)"([^>]*)/?></a></figure>\s*<p>(.*?)</p>`)
	articleImgPattern = regexp.MustCompile(`<img src="(/static/img/articles/[^"]+)"`)
	htmlTagPattern    = regexp.MustCompile(`<[^>]*>`)
	mdLinkPattern     = regexp.MustCompile(`(!?\[[^\]]*\]\()(\s*<?)(/[^/\s)>][^)\s>]*)(>?)`)

	templateIDs = map[string]struct{}{
		"article-author": {}, "article-sections": {}, "consent": {}, "copy-link-status": {},
		"main-content": {}, "related-articles": {}, "section-menu": {}, "section-toolbar": {},
	}
	articleMD = newArticleMarkdown()
)

// RenderedMarkdown holds derived outputs from one Markdown parse.
type RenderedMarkdown struct {
	HTML       string
	Headings   []ArticleSection
	Sections   []ArticleSection
	Media      [][2]string
	SearchText string
	Markdown   string
}

type chromaRenderer struct{}

func (r *chromaRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindFencedCodeBlock, r.renderFenced)
	reg.Register(ast.KindCodeBlock, r.renderCodeBlock)
	reg.Register(ast.KindHeading, r.renderHeading)
}

func (r *chromaRenderer) renderFenced(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	cb, ok := n.(*ast.FencedCodeBlock)
	if !ok {
		return ast.WalkContinue, nil
	}
	lang := ""
	if info := cb.Language(source); len(info) > 0 {
		lang = string(info)
	}
	var code bytes.Buffer
	lines := cb.Lines()
	for i := range lines.Len() {
		seg := lines.At(i)
		code.Write(seg.Value(source))
	}
	_, _ = w.WriteString(HighlightCode(code.String(), lang))
	return ast.WalkSkipChildren, nil
}

func (r *chromaRenderer) renderCodeBlock(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	cb, ok := n.(*ast.CodeBlock)
	if !ok {
		return ast.WalkContinue, nil
	}
	var code bytes.Buffer
	lines := cb.Lines()
	for i := range lines.Len() {
		seg := lines.At(i)
		code.Write(seg.Value(source))
	}
	_, _ = w.WriteString(HighlightCode(code.String(), ""))
	return ast.WalkSkipChildren, nil
}

func (r *chromaRenderer) renderHeading(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	h, ok := n.(*ast.Heading)
	if !ok {
		return ast.WalkContinue, nil
	}
	idRaw, _ := h.AttributeString("id")
	id, _ := idRaw.(string)
	labelRaw, _ := h.AttributeString("data-heading-label")
	label, _ := labelRaw.(string)
	if entering {
		level := strconv.Itoa(h.Level)
		if id != "" {
			textID := id + "_text"
			_, _ = w.WriteString("<h" + level + ` id="` + html.EscapeString(id) + `" aria-labelledby="` + html.EscapeString(textID) + `"><span id="` + html.EscapeString(textID) + `">`)
		} else {
			_, _ = w.WriteString("<h" + level + ">")
		}
		return ast.WalkContinue, nil
	}
	if id != "" {
		_, _ = w.WriteString(`</span><a href="#` + html.EscapeString(id) + `" class="heading-anchor" aria-label="Link to section: ` + html.EscapeString(label) + `"><svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true" focusable="false"><path d="M4 9h16M3 15h16M10 3 8 21M16 3l-2 18"/></svg></a></h` + strconv.Itoa(h.Level) + ">\n")
	} else {
		_, _ = w.WriteString("</h" + strconv.Itoa(h.Level) + ">\n")
	}
	return ast.WalkContinue, nil
}

func newArticleMarkdown() goldmark.Markdown {
	return goldmark.New(
		goldmark.WithExtensions(
			extension.Strikethrough,
			extension.Table,
			extension.Footnote,
			extension.Typographer,
		),
		goldmark.WithRendererOptions(
			renderer.WithNodeRenderers(util.Prioritized(&chromaRenderer{}, 100)),
		),
	)
}

// HeadingSlug matches the published ASCII-only heading ID algorithm.
func HeadingSlug(raw string) string {
	trimmed := strings.Trim(raw, " \t\r\n")
	var out strings.Builder
	for i := range len(trimmed) {
		b := trimmed[i]
		switch {
		case b >= 'A' && b <= 'Z':
			out.WriteByte(b + 32)
		case (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9'):
			out.WriteByte(b)
		case b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '-' || b == '_':
			out.WriteByte('-')
		}
	}
	if out.Len() == 0 {
		return "heading"
	}
	return out.String()
}

func nodePlainText(n ast.Node, source []byte) string {
	var b strings.Builder
	_ = ast.Walk(n, func(cur ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := cur.(type) {
		case *ast.Text:
			b.Write(t.Segment.Value(source))
			if t.SoftLineBreak() || t.HardLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.CodeSpan:
			for c := t.FirstChild(); c != nil; c = c.NextSibling() {
				if txt, ok := c.(*ast.Text); ok {
					b.Write(txt.Segment.Value(source))
				}
			}
			return ast.WalkSkipChildren, nil
		case *ast.String:
			b.Write(t.Value)
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

func collectMarkdownElements(doc ast.Node, source []byte) (headingNodes []*ast.Heading, searchParts []string, media [][2]string) {
	appendLines := func(lines interface {
		Len() int
		At(int) text.Segment
	},
	) {
		for i := range lines.Len() {
			seg := lines.At(i)
			searchParts = append(searchParts, string(seg.Value(source)))
		}
	}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := n.(type) {
		case *ast.Heading:
			headingNodes = append(headingNodes, t)
		case *ast.Image:
			src := string(t.Destination)
			alt := strings.Join(strings.Fields(nodePlainText(t, source)), " ")
			media = append(media, [2]string{src, alt})
			if alt != "" {
				searchParts = append(searchParts, alt)
			}
		case *ast.Text:
			searchParts = append(searchParts, string(t.Segment.Value(source)))
		case *ast.CodeSpan:
			searchParts = append(searchParts, nodePlainText(t, source))
		case *ast.FencedCodeBlock:
			if info := t.Language(source); len(info) > 0 {
				searchParts = append(searchParts, string(info))
			}
			appendLines(t.Lines())
		case *ast.CodeBlock:
			appendLines(t.Lines())
		case *east.Strikethrough:
		}
		return ast.WalkContinue, nil
	})
	return headingNodes, searchParts, media
}

func normalizeHeadingLevels(headingNodes []*ast.Heading) {
	if len(headingNodes) == 0 {
		return
	}
	shallowest := headingNodes[0].Level
	for _, h := range headingNodes[1:] {
		shallowest = min(shallowest, h.Level)
	}
	if shallowest == 2 {
		return
	}
	shift := 2 - shallowest
	for _, h := range headingNodes {
		h.Level = min(6, h.Level+shift)
	}
}

// RenderMarkdown parses an article body once and derives HTML, headings, media, search text, and Markdown export.
func RenderMarkdown(markdown string) (RenderedMarkdown, error) {
	source := []byte(markdown)
	doc := articleMD.Parser().Parse(text.NewReader(source), parser.WithContext(parser.NewContext()))
	headingNodes, searchParts, media := collectMarkdownElements(doc, source)
	normalizeHeadingLevels(headingNodes)

	seen := make(map[string]int)
	identifiers := make(map[string]struct{}, len(templateIDs)+len(headingNodes)*2)
	for id := range templateIDs {
		identifiers[id] = struct{}{}
	}
	headings := make([]ArticleSection, 0, len(headingNodes))
	var sections []ArticleSection
	for _, h := range headingNodes {
		rawLabel := nodePlainText(h, source)
		base := HeadingSlug(rawLabel)
		count := seen[base]
		id := base
		if count != 0 {
			id = fmt.Sprintf("%s-%d", base, count)
		}
		for {
			if _, dup := identifiers[id]; !dup {
				break
			}
			count++
			id = fmt.Sprintf("%s-%d", base, count)
		}
		seen[base] = count + 1
		textID := id + "_text"
		identifiers[id] = struct{}{}
		identifiers[textID] = struct{}{}
		label := strings.Join(strings.Fields(rawLabel), " ")
		h.SetAttributeString("id", id)
		h.SetAttributeString("data-heading-label", label)
		sec := ArticleSection{Identifier: id, Label: label}
		headings = append(headings, sec)
		if h.Level == 2 {
			sections = append(sections, sec)
		}
	}

	var buf bytes.Buffer
	if err := articleMD.Renderer().Render(&buf, source, doc); err != nil {
		return RenderedMarkdown{}, fmt.Errorf("render markdown: %w", err)
	}
	// Strip self-closing slashes on <img> to match HTML5 expectations, and use <del>.
	rendered := strings.ReplaceAll(buf.String(), "<s>", "<del>")
	rendered = strings.ReplaceAll(rendered, "</s>", "</del>")

	return RenderedMarkdown{
		HTML:       rendered,
		Headings:   headings,
		Sections:   sections,
		Media:      media,
		SearchText: strings.Join(searchParts, " "),
		Markdown:   RewriteMarkdownLinks(markdown, SiteMetadata.SiteURL),
	}, nil
}

// RewriteMarkdownLinks makes root-relative Markdown link and image destinations absolute outside code fences.
func RewriteMarkdownLinks(text, siteURL string) string {
	if text == "" {
		return text
	}
	lines := strings.Split(text, "\n")
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0
	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
			ch := trimmed[0]
			n := 0
			for n < len(trimmed) && trimmed[n] == ch {
				n++
			}
			if n >= 3 {
				if !inFence {
					inFence = true
					fenceChar = ch
					fenceLen = n
				} else if ch == fenceChar && n >= fenceLen {
					inFence = false
				}
				continue
			}
		}
		if inFence || !strings.Contains(line, "[") {
			continue
		}
		lines[i] = mdLinkPattern.ReplaceAllString(line, "${1}${2}"+siteURL+"${3}${4}")
	}
	return strings.Join(lines, "\n")
}

func captionText(fragment string) string {
	stripped := htmlTagPattern.ReplaceAllString(fragment, "")
	unescaped := html.UnescapeString(stripped)
	return strings.Join(strings.Fields(strings.ReplaceAll(unescaped, "\ufeff", " ")), " ")
}

func foldCaptions(body string) string {
	return captionPattern.ReplaceAllStringFunc(body, func(match string) string {
		m := captionPattern.FindStringSubmatch(match)
		if len(m) != 6 {
			return match
		}
		link, src, alt, extra, caption := m[1], m[2], m[3], m[4], m[5]
		if captionText(alt) == "" || captionText(caption) != captionText(alt) {
			return match
		}
		extra = strings.TrimRight(extra, " /")
		return `<figure><a ` + link + `><img src="` + src + `" alt=""` + extra + `></a><figcaption>` + caption + `</figcaption></figure>`
	})
}

func assetPathForMedia(staticDir, source string) (string, error) {
	if !strings.HasPrefix(source, "/static/") {
		return "", fmt.Errorf("body image is outside the static asset tree: %q", source)
	}
	root, err := filepath.Abs(staticDir)
	if err != nil {
		return "", err
	}
	joined := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(source, "/static/")))
	abs, err := filepath.Abs(joined)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("body image escapes the static asset tree: %q", source)
	}
	return abs, nil
}

func assetExists(staticDir, source string, staticFiles map[string]string) bool {
	if staticFiles != nil {
		_, ok := staticFiles[source]
		return ok
	}
	p, err := assetPathForMedia(staticDir, source)
	if err != nil {
		return false
	}
	_, err = filepath.EvalSymlinks(p)
	return err == nil
}

// ValidateBodyMedia rejects external, missing, or alt-less article media.
func ValidateBodyMedia(staticDir string, media [][2]string, staticFiles map[string]string) error {
	for _, m := range media {
		src, alt := m[0], m[1]
		if !strings.HasPrefix(src, MediaPrefix) {
			return fmt.Errorf("body media %q must be a file under %s", src, MediaPrefix)
		}
		if !assetExists(staticDir, src, staticFiles) {
			return fmt.Errorf("missing body media %q", src)
		}
		if strings.TrimSpace(alt) == "" {
			return fmt.Errorf("body media %q needs alt text", src)
		}
	}
	return nil
}

func buildSourceSet(staticDir, source string, sourceWidth int, staticFiles map[string]string) (srcset, sizes string) {
	dir := path.Dir(source)
	base := path.Base(source)
	stem := strings.TrimSuffix(base, path.Ext(base))
	var candidates []string
	for _, w := range DerivativeWidths {
		if w >= sourceWidth {
			continue
		}
		deriv := path.Join(dir, fmt.Sprintf("%s-%d.webp", stem, w))
		if assetExists(staticDir, deriv, staticFiles) {
			candidates = append(candidates, fmt.Sprintf("%s %dw", deriv, w))
		}
	}
	if len(candidates) == 0 {
		return "", ""
	}
	candidates = append(candidates, fmt.Sprintf("%s %dw", source, sourceWidth))
	return strings.Join(candidates, ", "), FigureSizes
}

// EnhanceBodyImages promotes MP4 syntax to <video>, wraps images in <figure>, folds captions, and adds srcset/dimensions.
func EnhanceBodyImages(body, staticDir string, imageSizes map[string]ImageSize, staticFiles map[string]string) (string, error) {
	body = videoImgPattern.ReplaceAllStringFunc(body, func(match string) string {
		m := videoImgPattern.FindStringSubmatch(match)
		src, alt := m[1], m[2]
		sizeAttrs := ""
		if dims, ok := imageSizes[src]; ok && dims.Width > 0 && dims.Height > 0 {
			sizeAttrs = fmt.Sprintf(` width="%d" height="%d"`, dims.Width, dims.Height)
		} else if p, err := assetPathForMedia(staticDir, src); err == nil {
			if dims, ok := VideoDimensions(p); ok {
				sizeAttrs = fmt.Sprintf(` width="%d" height="%d"`, dims.Width, dims.Height)
			}
		}
		return `<video` + sizeAttrs + ` muted loop playsinline data-autoplay controls aria-label="` + alt + `"><source src="` + src + `" type="video/mp4">Your browser does not support embedded video.</video>`
	})

	body = figureImgPattern.ReplaceAllStringFunc(body, func(match string) string {
		m := figureImgPattern.FindStringSubmatch(match)
		imgTag, src, alt := m[1], m[2], m[3]
		imgTag = strings.Replace(imgTag, " />", ">", 1)
		imgTag = strings.Replace(imgTag, "/>", ">", 1)
		return `<figure><a href="` + src + `" target="_blank" rel="noopener" aria-label="` + alt + ` (opens the full-resolution image in a new tab)">` + imgTag + `</a></figure>`
	})

	body = foldCaptions(body)

	var firstErr error
	pos := 0
	body = articleImgPattern.ReplaceAllStringFunc(body, func(match string) string {
		if firstErr != nil {
			return match
		}
		m := articleImgPattern.FindStringSubmatch(match)
		src := m[1]
		dims, ok := imageSizes[src]
		if !ok {
			p, err := assetPathForMedia(staticDir, src)
			if err != nil {
				firstErr = err
				return match
			}
			dims, err = ImageDimensions(p)
			if err != nil {
				firstErr = fmt.Errorf("decode body image %q: %w", strings.TrimPrefix(src, "/"), err)
				return match
			}
		}
		srcset, sizes := buildSourceSet(staticDir, src, dims.Width, staticFiles)
		loading := ""
		if pos > 0 {
			loading = ` loading="lazy"`
		}
		pos++
		resp := ""
		if srcset != "" {
			resp = ` srcset="` + srcset + `" sizes="` + sizes + `"`
		}
		return fmt.Sprintf(`<img%s decoding="async" width="%d" height="%d"%s src="`, loading, dims.Width, dims.Height, resp) + html.EscapeString(src) + `"`
	})
	if firstErr != nil {
		return "", firstErr
	}
	return body, nil
}
