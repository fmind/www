package site

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// BuildIdentityGraph builds the Person and WebSite Schema.org nodes shared by every page graph.
func BuildIdentityGraph(
	metadata Metadata,
	badges []CertificationBadge,
	expertise []ExpertiseCard,
	sameAsProfiles []string,
	workCity, workCountryCode string,
	languages [][2]string,
) []map[string]any {
	personID := metadata.SiteURL + "/#person"
	websiteID := metadata.SiteURL + "/#website"

	credentials := make([]map[string]any, 0, len(badges))
	for _, badge := range badges {
		if !badge.Active {
			continue
		}
		credentials = append(credentials, map[string]any{
			"@type":              "EducationalOccupationalCredential",
			"name":               badge.Title,
			"url":                badge.URL,
			"credentialCategory": "certification",
			"recognizedBy":       map[string]any{"@type": "Organization", "name": badge.Issuer},
		})
	}

	langCodes := make([]string, len(languages))
	for i, lang := range languages {
		langCodes[i] = lang[0]
	}
	skills := make([]string, len(expertise))
	for i, card := range expertise {
		skills[i] = card.Title
	}
	sameAs := make([]string, 0, len(metadata.Socials)+len(sameAsProfiles))
	for _, s := range metadata.Socials {
		sameAs = append(sameAs, s.URL)
	}
	sameAs = append(sameAs, sameAsProfiles...)

	person := map[string]any{
		"@id":           personID,
		"@type":         "Person",
		"name":          metadata.Name,
		"alternateName": metadata.AlternateName,
		"url":           metadata.SiteURL,
		"image":         metadata.SiteURL + "/static/img/avatar.webp",
		"email":         "mailto:" + metadata.Email,
		"jobTitle":      metadata.JobTitle,
		"description":   metadata.Description,
		"nationality":   map[string]any{"@type": "Country", "name": "France"},
		"workLocation": map[string]any{
			"@type": "Place",
			"address": map[string]any{
				"@type":           "PostalAddress",
				"addressLocality": workCity,
				"addressCountry":  workCountryCode,
			},
		},
		"knowsLanguage": langCodes,
		"knowsAbout":    metadata.Keywords,
		"hasOccupation": map[string]any{
			"@type":  "Occupation",
			"name":   metadata.JobTitle,
			"skills": skills,
		},
		"alumniOf": map[string]any{
			"@type":  "CollegeOrUniversity",
			"name":   "University of Luxembourg",
			"sameAs": "https://www.uni.lu/en/",
		},
		"hasCredential": credentials,
		"affiliation": []map[string]any{
			{"@type": "Organization", "name": "Agentic AI Foundation"},
			{"@type": "Organization", "name": "33N Ventures", "sameAs": "https://33n.vc/"},
		},
		"sameAs": sameAs,
	}

	website := map[string]any{
		"@id":   websiteID,
		"@type": "WebSite",
		"name":  metadata.SiteName,
		"alternateName": []string{
			metadata.Name,
			metadata.Name + " (" + metadata.AlternateName + ")",
			strings.TrimPrefix(metadata.SiteURL, "https://"),
		},
		"url":         metadata.SiteURL,
		"description": metadata.Description,
		"author":      map[string]any{"@id": personID},
	}
	return []map[string]any{person, website}
}

// JSONLD serializes a Schema.org graph as compact JSON without HTML-escaping &, <, or >.
func JSONLD(graph []map[string]any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(map[string]any{
		"@context": "https://schema.org",
		"@graph":   graph,
	}); err != nil {
		panic(fmt.Sprintf("marshal json-ld: %v", err))
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

// BuildHomeStructuredData returns the homepage Person/WebSite/ProfilePage JSON-LD graph.
func BuildHomeStructuredData(metadata Metadata, identityGraph []map[string]any) string {
	personID := metadata.SiteURL + "/#person"
	profileID := metadata.SiteURL + "/#profile"
	websiteID := metadata.SiteURL + "/#website"
	graph := make([]map[string]any, 0, len(identityGraph)+1)
	graph = append(graph, identityGraph...)
	graph = append(graph, map[string]any{
		"@id":         profileID,
		"@type":       "ProfilePage",
		"url":         metadata.SiteURL + "/",
		"name":        metadata.Title,
		"description": metadata.Description,
		"mainEntity":  map[string]any{"@id": personID},
		"isPartOf":    map[string]any{"@id": websiteID},
	})
	return JSONLD(graph)
}
