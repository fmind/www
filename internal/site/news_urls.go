package site

import (
	"fmt"
	"net/url"
	"strings"
)

var stripParams = map[string]struct{}{
	"_bhlid": {}, "_ga": {}, "_gl": {}, "_hsenc": {}, "_hsmi": {},
	"dclid": {}, "fbclid": {}, "feature": {}, "gbraid": {}, "gclid": {},
	"guccounter": {}, "guce_referrer": {}, "guce_referrer_sig": {},
	"igshid": {}, "is": {}, "li_fat_id": {}, "lipi": {}, "mkt_tok": {},
	"msclkid": {}, "rb_clickid": {}, "rcm": {}, "ref": {}, "s_kwcid": {},
	"share_id": {}, "si": {}, "spm": {}, "srsltid": {}, "taid": {},
	"trackingid": {}, "trk": {}, "trkinfo": {}, "ttclid": {}, "twclid": {},
	"vero_id": {}, "wbraid": {}, "wickedid": {}, "yclid": {},
}

var stripPrefixes = []string{"utm_", "ref_", "mc_", "hsa_", "gad_", "mtm_", "pk_", "oly_"}

var youtubeHosts = map[string]struct{}{
	"youtu.be":        {},
	"youtube.com":     {},
	"www.youtube.com": {},
	"m.youtube.com":   {},
}

func parsePublicURL(rawURL string) (parsed *url.URL, hostname, netloc string, err error) {
	cleaned := strings.TrimSpace(rawURL)
	for i := range len(cleaned) {
		if cleaned[i] <= 0x20 || cleaned[i] == 0x7F {
			return nil, "", "", fmt.Errorf("unsupported or invalid URL %q", rawURL)
		}
	}
	parsed, err = url.Parse(cleaned)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.Hostname() == "" {
		return nil, "", "", fmt.Errorf("unsupported or invalid URL %q", rawURL)
	}
	if parsed.User != nil {
		return nil, "", "", fmt.Errorf("URL %q carries credentials; share the public link", rawURL)
	}
	hostname = strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "mobile."), ".")
	if hostname == "" {
		return nil, "", "", fmt.Errorf("unsupported or invalid URL %q", rawURL)
	}
	switch hostname {
	case "twitter.com", "www.twitter.com", "www.x.com":
		hostname = "x.com"
	case "www.arxiv.org", "export.arxiv.org":
		hostname = "arxiv.org"
	}
	host := hostname
	if strings.Contains(hostname, ":") {
		host = "[" + hostname + "]"
	}
	netloc = host
	if port := parsed.Port(); port != "" && port != "80" && port != "443" {
		netloc = host + ":" + port
	}
	return parsed, hostname, netloc, nil
}

func youtubeVideoID(hostname, path, rawQuery string) string {
	if hostname == "youtu.be" {
		trimmed := strings.Trim(path, "/")
		first, _, _ := strings.Cut(trimmed, "/")
		v, _ := url.PathUnescape(first)
		return v
	}
	if strings.HasPrefix(path, "/live/") || strings.HasPrefix(path, "/shorts/") || strings.HasPrefix(path, "/embed/") {
		var parts []string
		for p := range strings.SplitSeq(path, "/") {
			if p != "" {
				parts = append(parts, p)
			}
		}
		if len(parts) > 1 {
			v, _ := url.PathUnescape(parts[1])
			return v
		}
		return ""
	}
	q, _ := url.ParseQuery(rawQuery)
	return q.Get("v")
}

func filterQueryParams(hostname, rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	blogger := hostname == "blogspot.com" || hostname == "googleblog.com" ||
		strings.HasSuffix(hostname, ".blogspot.com") || strings.HasSuffix(hostname, ".googleblog.com")
	var kept []string
	for pair := range strings.SplitSeq(rawQuery, "&") {
		if pair == "" {
			continue
		}
		rawKey, rawVal, hasEq := strings.Cut(pair, "=")
		key, err := url.QueryUnescape(rawKey)
		if err != nil {
			key = rawKey
		}
		val := ""
		if hasEq {
			val, err = url.QueryUnescape(rawVal)
			if err != nil {
				val = rawVal
			}
		}
		lk := strings.ToLower(key)
		if _, drop := stripParams[lk]; drop || (hostname == "x.com" && (lk == "s" || lk == "t")) || hasStripPrefix(lk) {
			continue
		}
		if blogger && lk == "m" && (val == "0" || val == "1") {
			continue
		}
		kept = append(kept, url.QueryEscape(key)+"="+url.QueryEscape(val))
	}
	return strings.Join(kept, "&")
}

// CanonicalizeURL normalizes a news URL for duplicate detection.
func CanonicalizeURL(rawURL string) (string, error) {
	parsed, hostname, netloc, err := parsePublicURL(rawURL)
	if err != nil {
		return "", err
	}
	path := parsed.Path
	if _, ok := youtubeHosts[hostname]; ok && netloc == hostname {
		if video := youtubeVideoID(hostname, path, parsed.RawQuery); video != "" {
			q := url.Values{}
			q.Set("v", video)
			return "https://www.youtube.com/watch?" + q.Encode(), nil
		}
		hostname = "www.youtube.com"
		netloc = hostname
	}
	if hostname == "arxiv.org" && netloc == hostname && (strings.HasPrefix(path, "/pdf/") || strings.HasPrefix(path, "/html/")) {
		paper := strings.TrimPrefix(strings.TrimPrefix(path, "/pdf/"), "/html/")
		paper = strings.Trim(strings.TrimSuffix(paper, ".pdf"), "/")
		if paper != "" {
			return "https://arxiv.org/abs/" + paper, nil
		}
	}
	out := &url.URL{
		Scheme:   "https",
		Host:     netloc,
		Path:     strings.TrimRight(path, "/"),
		RawQuery: filterQueryParams(hostname, parsed.RawQuery),
	}
	return out.String(), nil
}

func hasStripPrefix(key string) bool {
	for _, p := range stripPrefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}
