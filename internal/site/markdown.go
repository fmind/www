package site

import (
	"bufio"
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
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	gmhtml "github.com/yuin/goldmark/renderer/html"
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
	mdLinkPattern = regexp.MustCompile(`(!?\[[^\]]*\]\()(\s*<?)(/[^/\s)>][^)\s>]*)(>?)`)

	templateIDs = map[string]struct{}{
		"article-author": {}, "article-sections": {}, "consent": {}, "copy-link-status": {},
		"main-content": {}, "related-articles": {}, "section-menu": {}, "section-toolbar": {},
	}

	kindArticleVideo  = ast.NewNodeKind("ArticleVideo")
	kindArticleImage  = ast.NewNodeKind("ArticleImage")
	kindArticleFigure = ast.NewNodeKind("ArticleFigure")

	articleMD = newArticleMarkdown()
)

// MediaOptions configures article media validation and AST image/video enrichment.
type MediaOptions struct {
	StaticDir   string
	ImageSizes  map[string]ImageSize
	StaticFiles map[string]string
}

// RenderedMarkdown holds derived outputs from one Markdown parse.
type RenderedMarkdown struct {
	HTML       string
	Headings   []ArticleSection
	Sections   []ArticleSection
	Media      [][2]string
	SearchText string
	Markdown   string
}

type articleVideoNode struct {
	ast.BaseInline

	src     string
	altHTML string
	width   int
	height  int
}

func (n *articleVideoNode) Kind() ast.NodeKind { return kindArticleVideo }

func (n *articleVideoNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, map[string]string{"Src": n.src}, nil)
}

type articleImageNode struct {
	ast.BaseInline

	src     string
	altHTML string
	title   []byte
	width   int
	height  int
	srcset  string
	sizes   string
	lazy    bool
}

func (n *articleImageNode) Kind() ast.NodeKind { return kindArticleImage }

func (n *articleImageNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, map[string]string{"Src": n.src}, nil)
}

type articleFigureNode struct {
	ast.BaseBlock

	src           string
	linkLabelHTML string
	image         *articleImageNode
	hasCaption    bool
}

func (n *articleFigureNode) Kind() ast.NodeKind { return kindArticleFigure }

func (n *articleFigureNode) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, map[string]string{"Src": n.src}, nil)
}

type articleNodeRenderer struct{}

func (r *articleNodeRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindFencedCodeBlock, r.renderFenced)
	reg.Register(ast.KindCodeBlock, r.renderCodeBlock)
	reg.Register(ast.KindHeading, r.renderHeading)
	reg.Register(kindArticleVideo, r.renderVideo)
	reg.Register(kindArticleImage, r.renderImage)
	reg.Register(kindArticleFigure, r.renderFigure)
}

func writeEscapedAttr(w util.BufWriter, value string) {
	_, _ = w.Write(util.EscapeHTML([]byte(value)))
}

func writeArticleImageHTML(w util.BufWriter, img *articleImageNode) {
	_, _ = w.WriteString("<img")
	if img.lazy {
		_, _ = w.WriteString(` loading="lazy"`)
	}
	_, _ = fmt.Fprintf(w, ` decoding="async" width="%d" height="%d"`, img.width, img.height)
	if img.srcset != "" {
		_, _ = w.WriteString(` srcset="`)
		writeEscapedAttr(w, img.srcset)
		_, _ = w.WriteString(`" sizes="`)
		writeEscapedAttr(w, img.sizes)
		_ = w.WriteByte('"')
	}
	_, _ = w.WriteString(` src="`)
	_, _ = w.WriteString(html.EscapeString(img.src))
	_, _ = w.WriteString(`" alt="`)
	_, _ = w.WriteString(img.altHTML)
	_ = w.WriteByte('"')
	if len(img.title) > 0 {
		_, _ = w.WriteString(` title="`)
		gmhtml.DefaultWriter.Write(w, img.title)
		_ = w.WriteByte('"')
	}
	_ = w.WriteByte('>')
}

func (r *articleNodeRenderer) renderVideo(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	v, ok := n.(*articleVideoNode)
	if !ok {
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString("<video")
	if v.width > 0 && v.height > 0 {
		_, _ = fmt.Fprintf(w, ` width="%d" height="%d"`, v.width, v.height)
	}
	_, _ = w.WriteString(` muted loop playsinline data-autoplay controls aria-label="`)
	_, _ = w.WriteString(v.altHTML)
	_, _ = w.WriteString(`"><source src="`)
	writeEscapedAttr(w, v.src)
	_, _ = w.WriteString(`" type="video/mp4">Your browser does not support embedded video.</video>`)
	return ast.WalkSkipChildren, nil
}

func (r *articleNodeRenderer) renderImage(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	img, ok := n.(*articleImageNode)
	if !ok {
		return ast.WalkContinue, nil
	}
	writeArticleImageHTML(w, img)
	return ast.WalkSkipChildren, nil
}

func (r *articleNodeRenderer) renderFigure(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	fig, ok := n.(*articleFigureNode)
	if !ok {
		return ast.WalkContinue, nil
	}
	if entering {
		_, _ = w.WriteString(`<figure><a href="`)
		writeEscapedAttr(w, fig.src)
		_, _ = w.WriteString(`" target="_blank" rel="noopener" aria-label="`)
		_, _ = w.WriteString(fig.linkLabelHTML)
		_, _ = w.WriteString(` (opens the full-resolution image in a new tab)">`)
		writeArticleImageHTML(w, fig.image)
		_, _ = w.WriteString(`</a>`)
		if fig.hasCaption {
			_, _ = w.WriteString(`<figcaption>`)
		}
		return ast.WalkContinue, nil
	}
	if fig.hasCaption {
		_, _ = w.WriteString(`</figcaption>`)
	}
	_, _ = w.WriteString("</figure>\n")
	return ast.WalkContinue, nil
}

func (r *articleNodeRenderer) renderFenced(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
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

func (r *articleNodeRenderer) renderCodeBlock(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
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

func (r *articleNodeRenderer) renderHeading(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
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
			renderer.WithNodeRenderers(util.Prioritized(&articleNodeRenderer{}, 100)),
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
		case *ast.AutoLink:
			b.Write(t.Label(source))
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

func writeInlineHTMLText(w util.BufWriter, n ast.Node, source []byte) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch t := c.(type) {
		case *ast.String:
			if t.IsCode() {
				// Preserve typographer HTML entities (e.g. &rsquo;) while blocking attribute/tag breakout.
				safe := strings.NewReplacer(`"`, "&quot;", "<", "&lt;", ">", "&gt;").Replace(string(t.Value))
				_, _ = w.WriteString(safe)
			} else if t.IsRaw() {
				gmhtml.DefaultWriter.RawWrite(w, t.Value)
			} else {
				gmhtml.DefaultWriter.Write(w, t.Value)
			}
		case *ast.Text:
			value := t.Segment.Value(source)
			if t.IsRaw() {
				gmhtml.DefaultWriter.RawWrite(w, value)
			} else {
				gmhtml.DefaultWriter.Write(w, value)
				if t.HardLineBreak() || t.SoftLineBreak() {
					_ = w.WriteByte('\n')
				}
			}
		case *ast.AutoLink:
			_, _ = w.Write(util.EscapeHTML(t.Label(source)))
		default:
			writeInlineHTMLText(w, c, source)
		}
	}
}

func renderInlineHTMLText(n ast.Node, source []byte) string {
	var buf bytes.Buffer
	bw := bufio.NewWriter(&buf)
	writeInlineHTMLText(bw, n, source)
	_ = bw.Flush()
	return buf.String()
}

func normalizedPlainText(n ast.Node, source []byte) string {
	unescaped := html.UnescapeString(renderInlineHTMLText(n, source))
	return strings.Join(strings.Fields(strings.ReplaceAll(unescaped, "\ufeff", " ")), " ")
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
			alt := normalizedPlainText(t, source)
			media = append(media, [2]string{src, alt})
			if alt != "" {
				searchParts = append(searchParts, alt)
			}
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			searchParts = append(searchParts, string(t.Segment.Value(source)))
		case *ast.String:
			if decoded := html.UnescapeString(string(t.Value)); decoded != "" {
				searchParts = append(searchParts, decoded)
			}
		case *ast.CodeSpan:
			searchParts = append(searchParts, nodePlainText(t, source))
			return ast.WalkSkipChildren, nil
		case *ast.FencedCodeBlock:
			if info := t.Language(source); len(info) > 0 {
				searchParts = append(searchParts, string(info))
			}
			appendLines(t.Lines())
		case *ast.CodeBlock:
			appendLines(t.Lines())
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

func resolveArticleVideoDimensions(src string, opts MediaOptions) (width, height int) {
	if dims, ok := opts.ImageSizes[src]; ok && dims.Width > 0 && dims.Height > 0 {
		return dims.Width, dims.Height
	}
	if p, err := assetPathForMedia(opts.StaticDir, src); err == nil {
		if dims, ok := VideoDimensions(p); ok {
			return dims.Width, dims.Height
		}
	}
	return 0, 0
}

func resolveArticleImageDimensions(src string, opts MediaOptions) (ImageSize, error) {
	if dims, ok := opts.ImageSizes[src]; ok {
		return dims, nil
	}
	p, err := assetPathForMedia(opts.StaticDir, src)
	if err != nil {
		return ImageSize{}, err
	}
	dims, err := ImageDimensions(p)
	if err != nil {
		return ImageSize{}, fmt.Errorf("decode body image %q: %w", strings.TrimPrefix(src, "/"), err)
	}
	return dims, nil
}

func replaceImageInAST(img *ast.Image, source []byte, opts MediaOptions, imgIdx *int) error {
	src := string(img.Destination)
	if !strings.HasPrefix(src, MediaPrefix) {
		return nil
	}
	altHTML := renderInlineHTMLText(img, source)
	parent := img.Parent()
	if parent == nil {
		return nil
	}
	if strings.HasSuffix(src, ".mp4") {
		w, h := resolveArticleVideoDimensions(src, opts)
		parent.ReplaceChild(parent, img, &articleVideoNode{
			src:     src,
			altHTML: altHTML,
			width:   w,
			height:  h,
		})
		return nil
	}
	dims, err := resolveArticleImageDimensions(src, opts)
	if err != nil {
		return err
	}
	srcset, sizes := buildSourceSet(opts.StaticDir, src, dims.Width, opts.StaticFiles)
	imgNode := &articleImageNode{
		src:     src,
		altHTML: altHTML,
		title:   img.Title,
		width:   dims.Width,
		height:  dims.Height,
		srcset:  srcset,
		sizes:   sizes,
		lazy:    *imgIdx > 0,
	}
	*imgIdx++

	para, isPara := parent.(*ast.Paragraph)
	if !isPara || para.ChildCount() != 1 || para.Parent() == nil {
		parent.ReplaceChild(parent, img, imgNode)
		return nil
	}

	fig := &articleFigureNode{
		src:           src,
		linkLabelHTML: altHTML,
		image:         imgNode,
	}
	altNorm := normalizedPlainText(img, source)
	if next, ok := para.NextSibling().(*ast.Paragraph); ok && altNorm != "" && normalizedPlainText(next, source) == altNorm {
		imgNode.altHTML = ""
		fig.hasCaption = true
		for child := next.FirstChild(); child != nil; {
			sibling := child.NextSibling()
			next.RemoveChild(next, child)
			fig.AppendChild(fig, child)
			child = sibling
		}
		if nextParent := next.Parent(); nextParent != nil {
			nextParent.RemoveChild(nextParent, next)
		}
	}
	paraParent := para.Parent()
	paraParent.ReplaceChild(paraParent, para, fig)
	return nil
}

func transformArticleMedia(doc ast.Node, source []byte, opts MediaOptions) error {
	var images []*ast.Image
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			if img, ok := n.(*ast.Image); ok {
				images = append(images, img)
			}
		}
		return ast.WalkContinue, nil
	})
	imgIdx := 0
	for _, img := range images {
		if err := replaceImageInAST(img, source, opts, &imgIdx); err != nil {
			return err
		}
	}
	return nil
}

// RenderMarkdown parses an article body once and derives HTML, headings, media, search text, and Markdown export.
// When mediaOpts is non-nil, article media is validated and transformed in the Goldmark AST before rendering.
func RenderMarkdown(markdown string, mediaOpts *MediaOptions) (RenderedMarkdown, error) {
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
		label := normalizedPlainText(h, source)
		base := HeadingSlug(label)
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
		h.SetAttributeString("id", id)
		h.SetAttributeString("data-heading-label", label)
		sec := ArticleSection{Identifier: id, Label: label}
		headings = append(headings, sec)
		if h.Level == 2 {
			sections = append(sections, sec)
		}
	}

	if mediaOpts != nil {
		if err := ValidateBodyMedia(mediaOpts.StaticDir, media, mediaOpts.StaticFiles); err != nil {
			return RenderedMarkdown{}, err
		}
		if err := transformArticleMedia(doc, source, *mediaOpts); err != nil {
			return RenderedMarkdown{}, err
		}
	}

	var buf bytes.Buffer
	if err := articleMD.Renderer().Render(&buf, source, doc); err != nil {
		return RenderedMarkdown{}, fmt.Errorf("render markdown: %w", err)
	}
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
