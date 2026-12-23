package site

import (
	"cmp"
	"slices"
)

// Tags is the closed, display-ordered article tag vocabulary.
var Tags = []Tag{
	{Name: "Agent", Description: "AI agents, agent platforms, and agent protocols."},
	{Name: "Coding", Description: "Coding agents, agentic development workflows, and developer tooling."},
	{Name: "LLM", Description: "Language models, prompting, multimodality, and model serving."},
	{Name: "RAG", Description: "Retrieval and context strategies for grounding model answers."},
	{Name: "MLOps", Description: "Pipelines, packaging, monitoring, and the practice of shipping ML."},
	{Name: "Cloud", Description: "Google Cloud, Vertex AI, Kubernetes, and platform infrastructure."},
	{Name: "Python", Description: "Python tooling, packaging, and code design."},
	{Name: "Project", Description: "Open-source tools and products released to the community."},
	{Name: "Demo", Description: "Hands-on builds, experiments, and end-to-end walkthroughs."},
	{Name: "Guide", Description: "Courses, tutorials, and principles for practitioners."},
}

var tagOrder = func() map[string]int {
	m := make(map[string]int, len(Tags))
	for i, tag := range Tags {
		m[tag.Name] = i
	}
	return m
}()

// TagNames returns the canonical tag names in display order.
func TagNames() []string {
	names := make([]string, len(Tags))
	for i, tag := range Tags {
		names[i] = tag.Name
	}
	return names
}

// IsTag reports whether name belongs to the closed tag vocabulary.
func IsTag(name string) bool {
	_, ok := tagOrder[name]
	return ok
}

// SortTags orders tags by the canonical vocabulary order, then lexicographically.
func SortTags(tags []string) []string {
	out := slices.Clone(tags)
	slices.SortFunc(out, func(a, b string) int {
		ai, aok := tagOrder[a]
		if !aok {
			ai = len(Tags)
		}
		bi, bok := tagOrder[b]
		if !bok {
			bi = len(Tags)
		}
		if c := cmp.Compare(ai, bi); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
	return out
}
