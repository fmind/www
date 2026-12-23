package site

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// ConnectURL is the canonical /connect page URL.
var ConnectURL = SiteMetadata.SiteURL + "/connect"

// LinkedInURL is the configured LinkedIn social profile URL.
var LinkedInURL = func() string {
	for _, s := range SiteMetadata.Socials {
		if s.Name == "LinkedIn" {
			return s.URL
		}
	}
	return ""
}()

func vcardText(value string) string {
	s := strings.ReplaceAll(value, `\`, `\\`)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\n", `\n`)
	s = strings.ReplaceAll(s, ";", `\;`)
	s = strings.ReplaceAll(s, ",", `\,`)
	return s
}

func vcardURI(value string) (string, error) {
	for i := range len(value) {
		if value[i] <= 32 || value[i] == 127 {
			return "", errors.New("public contact URL must not contain whitespace or control characters")
		}
	}
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.User != nil {
		return "", errors.New("public contact URL must be an absolute HTTP(S) URL without credentials")
	}
	return value, nil
}

func vcardPortrait(staticDir string) (string, error) {
	root, err := os.OpenRoot(staticDir)
	if err != nil {
		return "", fmt.Errorf("open static root %s: %w", staticDir, err)
	}
	defer func() { _ = root.Close() }()
	rel := filepath.Join("img", "avatar-vcard.jpg")
	payload, err := root.ReadFile(rel)
	if err != nil {
		return "", fmt.Errorf("read public contact portrait %s: run `mise run build:branding`: %w", filepath.Join(staticDir, rel), err)
	}
	if len(payload) < 4 || !bytes.HasPrefix(payload, []byte{0xff, 0xd8}) || !bytes.HasSuffix(payload, []byte{0xff, 0xd9}) {
		return "", fmt.Errorf("invalid public contact portrait %s: run `mise run build:branding`", filepath.Join(staticDir, rel))
	}
	return base64.StdEncoding.EncodeToString(payload), nil
}

// RenderContactCard serializes a UTF-8 vCard 3.0 with CRLF and 75-octet rune-safe folding.
func RenderContactCard(staticDir string) ([]byte, error) {
	if staticDir == "" {
		staticDir = "static"
	}
	portrait, err := vcardPortrait(staticDir)
	if err != nil {
		return nil, err
	}
	idx := strings.LastIndex(SiteMetadata.Name, " ")
	given, family := "", SiteMetadata.Name
	if idx >= 0 {
		given = SiteMetadata.Name[:idx]
		family = SiteMetadata.Name[idx+1:]
	}

	type labeledURL struct{ label, url string }
	publicLinks := make([]labeledURL, 0, len(SiteMetadata.Socials)+3)
	publicLinks = append(publicLinks, labeledURL{"Website", SiteMetadata.SiteURL})
	for _, s := range SiteMetadata.Socials {
		publicLinks = append(publicLinks, labeledURL{s.Name, s.URL})
	}
	publicLinks = append(publicLinks,
		labeledURL{"Book a session", SiteMetadata.CalendarURL},
		labeledURL{"Connect", ConnectURL},
	)

	langNames := make([]string, len(Languages))
	for i, l := range Languages {
		langNames[i] = l[1]
	}
	expTitles := make([]string, len(Expertise))
	for i, e := range Expertise {
		expTitles[i] = e.Title
	}
	roleLines := make([]string, len(Leadership))
	for i, r := range Leadership {
		roleLines[i] = r.Role + " — " + r.Organization
	}
	var credLines []string
	for _, b := range Badges {
		if b.Active {
			credLines = append(credLines, b.Title+" — "+b.Issuer)
		}
	}
	linkLines := make([]string, len(publicLinks))
	for i, l := range publicLinks {
		linkLines[i] = l.label + ": " + l.url
	}

	note := strings.Join([]string{
		SiteMetadata.Description,
		"Languages: " + strings.Join(langNames, ", "),
		"Expertise: " + strings.Join(expTitles, "; "),
		"Leadership and community:\n" + strings.Join(roleLines, "\n"),
		"Current credentials:\n" + strings.Join(credLines, "\n"),
		"Public links:\n" + strings.Join(linkLines, "\n"),
	}, "\n\n")

	siteURI, err := vcardURI(SiteMetadata.SiteURL)
	if err != nil {
		return nil, err
	}
	lines := []string{
		"BEGIN:VCARD",
		"VERSION:3.0",
		"UID:" + vcardText(SiteMetadata.SiteURL) + "/#person",
		"SOURCE:" + siteURI + "/connect.vcf",
		"FN:" + vcardText(SiteMetadata.Name),
		"N:" + vcardText(family) + ";" + vcardText(given) + ";;;",
		"NICKNAME:" + vcardText(SiteMetadata.AlternateName),
		"TITLE:" + vcardText(SiteMetadata.JobTitle),
		"EMAIL;TYPE=INTERNET,WORK:" + vcardText(SiteMetadata.Email),
		"ADR;TYPE=WORK:;;;" + vcardText(WorkCity) + ";;;" + vcardText(WorkCountry),
	}
	for _, l := range publicLinks {
		u, uErr := vcardURI(l.url)
		if uErr != nil {
			return nil, uErr
		}
		lines = append(lines, "URL:"+u)
	}
	escapedCats := make([]string, len(Expertise))
	for i, e := range Expertise {
		escapedCats[i] = vcardText(e.Title)
	}
	lines = append(lines,
		"CATEGORIES:"+strings.Join(escapedCats, ","),
		"NOTE:"+vcardText(note),
		"PHOTO;ENCODING=b;TYPE=JPEG:"+portrait,
		"END:VCARD",
	)

	var folded []string
	for _, line := range lines {
		var part strings.Builder
		for _, r := range line {
			rs := string(r)
			if part.Len()+len(rs) > 75 {
				folded = append(folded, part.String())
				part.Reset()
				part.WriteByte(' ')
			}
			part.WriteString(rs)
		}
		folded = append(folded, part.String())
	}
	return []byte(strings.Join(folded, "\r\n") + "\r\n"), nil
}
