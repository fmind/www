package site

import (
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

// styledClasses mirrors the .chroma token classes defined in assets/css/input.css.
var styledClasses = func() map[string]struct{} {
	types := []chroma.TokenType{
		chroma.Error, chroma.GenericOutput, chroma.GenericPrompt,
		chroma.Keyword, chroma.KeywordConstant, chroma.KeywordDeclaration, chroma.KeywordNamespace, chroma.KeywordPseudo, chroma.KeywordReserved, chroma.KeywordType,
		chroma.NameAttribute, chroma.NameClass, chroma.NameConstant, chroma.NameDecorator, chroma.NameException, chroma.NameNamespace, chroma.NameTag, chroma.NameBuiltin, chroma.NameBuiltinPseudo, chroma.NameFunction, chroma.NameFunctionMagic,
		chroma.String, chroma.StringAffix, chroma.StringBacktick, chroma.StringChar, chroma.StringDoc, chroma.StringDouble, chroma.StringEscape, chroma.StringHeredoc, chroma.StringInterpol, chroma.StringOther, chroma.StringRegex, chroma.StringSingle, chroma.StringSymbol,
		chroma.Number, chroma.NumberBin, chroma.NumberFloat, chroma.NumberHex, chroma.NumberInteger, chroma.NumberIntegerLong, chroma.NumberOct,
		chroma.OperatorWord,
		chroma.Comment, chroma.CommentHashbang, chroma.CommentMultiline, chroma.CommentSingle, chroma.CommentSpecial, chroma.CommentPreproc, chroma.CommentPreprocFile,
		chroma.GenericDeleted, chroma.GenericEmph, chroma.GenericError, chroma.GenericHeading, chroma.GenericInserted, chroma.GenericStrong, chroma.GenericSubheading, chroma.GenericTraceback,
	}
	m := make(map[string]struct{}, len(types))
	for _, tt := range types {
		if cls := chroma.StandardTypes[tt]; cls != "" {
			m[cls] = struct{}{}
		}
	}
	return m
}()

func tokenClass(tt chroma.TokenType) string {
	for _, candidate := range [3]chroma.TokenType{tt, tt.SubCategory(), tt.Category()} {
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

var codeTextReplacer = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func escapeCodeText(s string) string {
	// Escape &, <, and > for text nodes inside highlighted <code> spans.
	return codeTextReplacer.Replace(s)
}
