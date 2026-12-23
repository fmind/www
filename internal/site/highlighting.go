package site

import (
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

type chromaRule struct {
	comment      string
	selector     string
	declarations string
}

var chromaCSSRules = []chromaRule{
	{"PreWrapper", ".chroma", "color: #202124; background-color: #f1f3f4; -webkit-text-size-adjust: none"},
	{"Error", ".chroma .err", "color: #a50e0e; font-weight: bold"},
	{"Selection", ".chroma ::selection", "color: inherit; background-color: #d2e3fc"},
	{"GenericOutput", ".chroma .go", "color: #595d62"},
	{"GenericPrompt", ".chroma .gp", "color: #174ea6"},
	{"Line", ".chroma .line", "display: flex"},
	{"Keyword", ".chroma .k", "color: #174ea6; font-weight: bold"},
	{"KeywordConstant", ".chroma .kc", "color: #934900; font-weight: bold"},
	{"KeywordDeclaration", ".chroma .kd", "color: #174ea6; font-weight: bold"},
	{"KeywordNamespace", ".chroma .kn", "color: #174ea6; font-weight: bold"},
	{"KeywordPseudo", ".chroma .kp", "color: #174ea6; font-weight: bold"},
	{"KeywordReserved", ".chroma .kr", "color: #174ea6; font-weight: bold"},
	{"KeywordType", ".chroma .kt", "color: #681da8"},
	{"NameAttribute", ".chroma .na", "color: #681da8"},
	{"NameClass", ".chroma .nc", "color: #681da8"},
	{"NameConstant", ".chroma .no", "color: #934900; font-weight: bold"},
	{"NameDecorator", ".chroma .nd", "color: #681da8"},
	{"NameException", ".chroma .ne", "color: #a50e0e; font-weight: bold"},
	{"NameNamespace", ".chroma .nn", "color: #681da8"},
	{"NameTag", ".chroma .nt", "color: #174ea6; font-weight: bold"},
	{"NameBuiltin", ".chroma .nb", "color: #681da8"},
	{"NameBuiltinPseudo", ".chroma .bp", "color: #681da8"},
	{"NameFunction", ".chroma .nf", "color: #174ea6"},
	{"NameFunctionMagic", ".chroma .fm", "color: #174ea6"},
	{"LiteralString", ".chroma .s", "color: #0d652d"},
	{"LiteralStringAffix", ".chroma .sa", "color: #0d652d"},
	{"LiteralStringBacktick", ".chroma .sb", "color: #0d652d"},
	{"LiteralStringChar", ".chroma .sc", "color: #0d652d"},
	{"LiteralStringDoc", ".chroma .sd", "color: #0d652d"},
	{"LiteralStringDouble", ".chroma .s2", "color: #0d652d"},
	{"LiteralStringEscape", ".chroma .se", "color: #174ea6"},
	{"LiteralStringHeredoc", ".chroma .sh", "color: #0d652d"},
	{"LiteralStringInterpol", ".chroma .si", "color: #174ea6"},
	{"LiteralStringOther", ".chroma .sx", "color: #0d652d"},
	{"LiteralStringRegex", ".chroma .sr", "color: #174ea6"},
	{"LiteralStringSingle", ".chroma .s1", "color: #0d652d"},
	{"LiteralStringSymbol", ".chroma .ss", "color: #0d652d"},
	{"LiteralNumber", ".chroma .m", "color: #934900"},
	{"LiteralNumberBin", ".chroma .mb", "color: #934900"},
	{"LiteralNumberFloat", ".chroma .mf", "color: #934900"},
	{"LiteralNumberHex", ".chroma .mh", "color: #934900"},
	{"LiteralNumberInteger", ".chroma .mi", "color: #934900"},
	{"LiteralNumberIntegerLong", ".chroma .il", "color: #934900"},
	{"LiteralNumberOct", ".chroma .mo", "color: #934900"},
	{"OperatorWord", ".chroma .ow", "color: #174ea6; font-weight: bold"},
	{"Comment", ".chroma .c", "color: #595d62"},
	{"CommentHashbang", ".chroma .ch", "color: #595d62"},
	{"CommentMultiline", ".chroma .cm", "color: #595d62"},
	{"CommentSingle", ".chroma .c1", "color: #595d62"},
	{"CommentSpecial", ".chroma .cs", "color: #595d62"},
	{"CommentPreproc", ".chroma .cp", "color: #681da8"},
	{"CommentPreprocFile", ".chroma .cpf", "color: #681da8"},
	{"GenericDeleted", ".chroma .gd", "color: #a50e0e; background-color: #fad2cf"},
	{"GenericEmph", ".chroma .ge", "color: #681da8"},
	{"GenericError", ".chroma .gr", "color: #a50e0e; font-weight: bold"},
	{"GenericHeading", ".chroma .gh", "color: #174ea6"},
	{"GenericInserted", ".chroma .gi", "color: #0d652d; background-color: #ceead6"},
	{"GenericStrong", ".chroma .gs", "font-weight: bold"},
	{"GenericSubheading", ".chroma .gu", "color: #174ea6; font-weight: bold"},
	{"GenericTraceback", ".chroma .gt", "color: #a50e0e"},
}

var (
	chromaCSS = func() string {
		var b strings.Builder
		for _, r := range chromaCSSRules {
			b.WriteString("/* ")
			b.WriteString(r.comment)
			b.WriteString(" */ ")
			b.WriteString(r.selector)
			b.WriteString(" { ")
			b.WriteString(r.declarations)
			b.WriteString(" }")
		}
		return b.String()
	}()
	styledClasses = func() map[string]struct{} {
		m := make(map[string]struct{}, len(chromaCSSRules))
		for _, r := range chromaCSSRules {
			if cls, ok := strings.CutPrefix(r.selector, ".chroma ."); ok {
				m[cls] = struct{}{}
			}
		}
		return m
	}()
)

func tokenClass(tt chroma.TokenType) string {
	for _, candidate := range []chroma.TokenType{tt, tt.Category(), tt.SubCategory()} {
		if cls, ok := chroma.StandardTypes[candidate]; ok {
			if _, styled := styledClasses[cls]; styled {
				return cls
			}
		}
	}
	return ""
}

// HighlightCode renders server-side class-based syntax highlighting using the Fmind light palette.
func HighlightCode(code, language string) string {
	var lexer chroma.Lexer
	if language != "" {
		lexer = lexers.Get(language)
	}
	if lexer == nil {
		lexer = lexers.Fallback
	}
	lexer = chroma.Coalesce(lexer)

	it, err := lexer.Tokenise(nil, code)
	if err != nil {
		return `<pre class="chroma" tabindex="0"><code><span class="line"><span class="cl">` + escapeCodeText(code) + `</span></span></code></pre>`
	}

	type piece struct {
		cls   string
		value string
	}
	var lines [][]piece
	var cur []piece
	for tok := it(); tok != chroma.EOF; tok = it() {
		if tok.Value == "" {
			continue
		}
		cls := tokenClass(tok.Type)
		rem := tok.Value
		for {
			idx := strings.IndexByte(rem, '\n')
			if idx < 0 {
				break
			}
			cur = append(cur, piece{cls: cls, value: rem[:idx+1]})
			lines = append(lines, cur)
			cur = nil
			rem = rem[idx+1:]
		}
		if rem != "" {
			cur = append(cur, piece{cls: cls, value: rem})
		}
	}
	if len(cur) > 0 {
		lines = append(lines, cur)
	}

	var b strings.Builder
	b.WriteString(`<pre class="chroma" tabindex="0"><code>`)
	for _, line := range lines {
		b.WriteString(`<span class="line"><span class="cl">`)
		for _, p := range line {
			if p.cls != "" {
				b.WriteString(`<span class="`)
				b.WriteString(p.cls)
				b.WriteString(`">`)
				b.WriteString(escapeCodeText(p.value))
				b.WriteString(`</span>`)
			} else {
				b.WriteString(escapeCodeText(p.value))
			}
		}
		b.WriteString(`</span></span>`)
	}
	b.WriteString(`</code></pre>`)
	return b.String()
}

func escapeCodeText(s string) string {
	// Match Python html.escape(value, quote=False): escape &, <, > only.
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}

// HighlightCSS returns the static Fmind light-palette .chroma stylesheet.
func HighlightCSS() string {
	return chromaCSS
}
