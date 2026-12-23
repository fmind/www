package site

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

//go:embed agent_skills/fmind-research/SKILL.md
var embeddedSkillBody []byte

// AgentSkillPath is the public discovery route for the packaged visitor skill.
const AgentSkillPath = "/.well-known/agent-skills/fmind-research/SKILL.md"

// AgentLinks is the RFC 8288 Link header value advertised on agent discovery surfaces.
const AgentLinks = `</.well-known/api-catalog>; rel="api-catalog"; type="application/linkset+json", </agents>; rel="service-doc"; type="text/html", </llms.txt>; rel="describedby"; type="text/plain"`

var acceptQualityPattern = regexp.MustCompile(`^(?:0(?:\.[0-9]{0,3})?|1(?:\.0{0,3})?)$`)

func marshalPrettyJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// RenderAPICatalog renders the RFC 9727 Linkset discovery document.
func RenderAPICatalog() ([]byte, error) {
	origin := SiteMetadata.SiteURL
	doc := map[string]any{
		"linkset": []map[string]any{
			{
				"anchor": origin + "/.well-known/api-catalog",
				"item": []map[string]string{
					{"href": origin + "/api/profile"},
					{"href": origin + "/api/news"},
					{"href": origin + "/mcp"},
				},
			},
			{
				"anchor": origin + "/api/profile",
				"describedby": []map[string]string{
					{"href": origin + "/api/profile/schema.json", "type": "application/schema+json"},
				},
				"service-doc": []map[string]string{{"href": origin + "/agents#http", "type": "text/html"}},
				"status":      []map[string]string{{"href": origin + "/health", "type": "application/json"}},
			},
			{
				"anchor": origin + "/api/news",
				"describedby": []map[string]string{
					{"href": origin + "/api/news/schema.json", "type": "application/schema+json"},
				},
				"service-doc": []map[string]string{{"href": origin + "/agents#http", "type": "text/html"}},
				"status":      []map[string]string{{"href": origin + "/health", "type": "application/json"}},
			},
			{
				"anchor": origin + "/mcp",
				"service-desc": []map[string]string{
					{"href": origin + "/.well-known/mcp/server-card.json", "type": "application/mcp-server-card+json"},
				},
				"service-doc": []map[string]string{{"href": origin + "/agents#mcp", "type": "text/html"}},
				"status":      []map[string]string{{"href": origin + "/health", "type": "application/json"}},
			},
		},
	}
	return marshalPrettyJSON(doc)
}

// PublicSkill returns the exact embedded SKILL.md bytes and its SHA-256 discovery index.
func PublicSkill() (skillBody, indexJSON []byte, err error) {
	body := embeddedSkillBody
	text := string(body)
	if !strings.HasPrefix(text, "---\n") {
		return nil, nil, errors.New("public skill is missing YAML frontmatter")
	}
	closing := strings.Index(text[4:], "\n---\n")
	if closing < 0 {
		return nil, nil, errors.New("public skill is missing YAML frontmatter")
	}
	description := ""
	for line := range strings.SplitSeq(text[4:4+closing], "\n") {
		if after, ok := strings.CutPrefix(line, "description: "); ok {
			raw := strings.TrimSpace(after)
			if len(raw) >= 2 && raw[0] == raw[len(raw)-1] && (raw[0] == '\'' || raw[0] == '"') {
				raw = raw[1 : len(raw)-1]
			}
			description = raw
			break
		}
	}
	sum := sha256.Sum256(body)
	index := map[string]any{
		"$schema": "https://schemas.agentskills.io/discovery/0.2.0/schema.json",
		"skills": []map[string]string{
			{
				"name":        "fmind-research",
				"type":        "skill-md",
				"description": description,
				"url":         SiteMetadata.SiteURL + AgentSkillPath,
				"digest":      "sha256:" + hex.EncodeToString(sum[:]),
			},
		},
	}
	indexBytes, err := marshalPrettyJSON(index)
	if err != nil {
		return nil, nil, err
	}
	return body, indexBytes, nil
}

func parseAcceptEntry(entry string) (media string, q float64, charsetSpecific, ok bool) {
	parts := strings.Split(entry, ";")
	media = strings.TrimSpace(parts[0])
	q = 1.0
	seenQ := false
	for _, rawParam := range parts[1:] {
		key, val, _ := strings.Cut(strings.TrimSpace(rawParam), "=")
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if key == "q" {
			if seenQ || !acceptQualityPattern.MatchString(val) {
				return "", 0, false, false
			}
			parsed, err := strconv.ParseFloat(val, 64)
			if err != nil {
				return "", 0, false, false
			}
			q = parsed
			seenQ = true
		} else if !seenQ && !charsetSpecific && key == "charset" && (val == "utf-8" || val == `"utf-8"`) {
			charsetSpecific = true
		} else {
			return "", 0, false, false
		}
	}
	return media, q, charsetSpecific, true
}

// PrefersMarkdown chooses Markdown only when its effective RFC 9110 quality strictly exceeds HTML's.
func PrefersMarkdown(accept string) bool {
	type score struct {
		spec int
		q    float64
	}
	qualities := map[string]score{
		"text/html":     {spec: -1, q: 0},
		"text/markdown": {spec: -1, q: 0},
	}
	for entry := range strings.SplitSeq(strings.ToLower(accept), ",") {
		media, q, charsetSpecific, ok := parseAcceptEntry(entry)
		if !ok {
			continue
		}
		for rep, prev := range qualities {
			spec := -1
			switch media {
			case rep:
				spec = 2
			case "text/*":
				spec = 1
			case "*/*":
				spec = 0
			}
			if spec >= 0 {
				spec *= 2
				if charsetSpecific {
					spec++
				}
				cand := score{spec: spec, q: q}
				if cand.spec > prev.spec || (cand.spec == prev.spec && cand.q > prev.q) {
					qualities[rep] = cand
				}
			}
		}
	}
	return qualities["text/markdown"].q > qualities["text/html"].q
}
