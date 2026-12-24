package site

import (
	"bytes"
	"net/url"
	"strings"

	"github.com/yuin/goldmark"
)

// Public professional details shared by HTML, JSON, structured data, and vCard.
const (
	WorkCity        = "Luxembourg"
	WorkCountry     = "Luxembourg"
	WorkCountryCode = "LU"
	SecurityEmail   = "github@fmind.dev"
)

// Languages lists spoken languages as ISO code and English label pairs.
var Languages = [][2]string{
	{"fr", "French"},
	{"en", "English"},
}

// SiteMetadata is the canonical portfolio identity.
var SiteMetadata = Metadata{
	Name:              "Médéric Hurier",
	AlternateName:     "Fmind",
	SiteName:          "Fmind",
	Title:             "Médéric Hurier (Fmind) | Freelance AI Architect",
	JobTitle:          "Freelance AI Architect",
	HeadlinePrimary:   "Freelance AI Architect • AI Agents, MLOps & Security",
	HeadlineSecondary: "PhD • VC Expert Advisor • AAIF Ambassador",
	Description:       "Médéric Hurier (Fmind), freelance AI architect based in Luxembourg. AI agents, MLOps, security, and mentoring. PhD in AI and Computer Security.",
	WorkLocation:      WorkCity,
	Keywords: []string{
		"AI",
		"Machine Learning",
		"MLOps",
		"Artificial Intelligence",
		"AI Agents",
		"Agentic AI",
		"Generative AI",
		"Agentic AI Foundation",
		"AAIF",
		"Google Cloud",
		"GCP",
		"AI Security",
		"Venture Advisory",
		"Python",
		"Freelance",
		"Luxembourg",
	},
	Email:             "contact@fmind.dev",
	CalendarURL:       "https://calendar.google.com/calendar/appointments/schedules/AcZssZ2ye3X9589PA2xmbV73Iz5J_NbFig6nN651vn6UuYAC-Cs5vBxnQ2L5db9UnAeXmUBQSW1MOobd",
	SiteURL:           "https://www.fmind.dev",
	TwitterHandle:     "@fmind_dev",
	GoogleAnalyticsID: "G-Z28QKD99V2",
	Socials: []SocialLink{
		{Name: "LinkedIn", URL: "https://www.linkedin.com/in/fmind-dev/", Icon: "linkedin"},
		{Name: "X (Twitter)", URL: "https://x.com/fmind_dev", Icon: "x"},
		{Name: "GitHub", URL: "https://github.com/fmind", Icon: "github"},
		{Name: "YouTube", URL: "https://www.youtube.com/@fmind-dev", Icon: "youtube"},
	},
}

// SameAsProfiles lists additional verified identity URLs for schema.org sameAs.
var SameAsProfiles = []string{
	"https://aaif.io/author/mederic-hurier/",
	"https://news.ycombinator.com/user?id=fmind-dev",
	"https://huggingface.co/fmind",
	"https://pypi.org/user/fmind/",
	"https://www.credly.com/users/fmind",
	"https://luma.com/user/fmind",
}

// Biography holds the homepage About paragraphs (CommonMark inline syntax).
var Biography = []string{
	"I am a **freelance AI Architect based in " + SiteMetadata.WorkLocation + "**. I help teams design and deploy **AI agents**, **MLOps platforms**, and **secure cloud infrastructure**, from architecture decisions to production operations. My background includes a **PhD in AI and Computer Security** and certification as a **Google Cloud Professional Cloud Architect**.",
	"My work includes enterprise agent platforms at **Decathlon**, fraud detection for the **European Commission**, and Android malware research with **Google**. I have also worked on AI, data, and security projects for BNP Paribas, ArcelorMittal, SFEIR, Clearstream, and the University of Luxembourg.",
	"Beyond client work, I serve on the **33N Ventures Expert Advisory Board** and support the agentic AI community as an **AAIF Ambassador** and **Luxembourg community organizer**. I also share practical tools and courses on AI agents, MLOps, and Python.",
}

// Leadership lists community and advisory appointments.
var Leadership = []LeadershipRole{
	{
		Role:         "Agentic AI Foundation Ambassador",
		Organization: "The Linux Foundation",
		Description:  "Supporting the open agentic AI community as an AAIF Ambassador.",
		URL:          "https://www.credly.com/badges/aaf051e1-202f-4b0f-bfc6-a23a3ef2e2a2",
	},
	{
		Role:         "Expert Advisory Board Member",
		Organization: "33N Ventures",
		Description:  "Advising 33N Ventures on AI agents, MLOps, and security.",
		URL:          "https://33n.vc/team",
	},
	{
		Role:         "Local Community Organizer",
		Organization: "AAIF Community Luxembourg",
		Description:  "Bringing practitioners together in Luxembourg through agentic AI community events.",
		URL:          "https://luma.com/aaif-luxembourg",
	},
}

// Expertise lists the six capability cards.
var Expertise = []ExpertiseCard{
	{Title: "Agentic Orchestration", Emoji: "🤖", Description: "Designing AI agents, tool integrations, and workflows for production use."},
	{Title: "Production MLOps", Emoji: "🚀", Description: "Deploying and operating ML platforms on Google Cloud, AWS, Azure, and Databricks."},
	{Title: "Security-First AI", Emoji: "🛡️", Description: "Applying AI and computer security research to system design and implementation."},
	{Title: "Technical Strategy", Emoji: "🧭", Description: "Turning AI requirements into architecture decisions and delivery plans."},
	{Title: "Data Science & ML", Emoji: "📊", Description: "Developing machine learning models and data pipelines for business applications."},
	{Title: "Python Development", Emoji: "🐍", Description: "Building maintainable Python applications, libraries, and developer tools."},
}

// Badges lists current and past professional certifications.
var Badges = []CertificationBadge{
	{
		URL:    "https://www.credly.com/badges/aaf051e1-202f-4b0f-bfc6-a23a3ef2e2a2",
		Logo:   "aaif.webp",
		Title:  "Agentic AI Foundation Ambassador",
		Issuer: "The Linux Foundation",
		CertID: "2026",
		Active: true,
	},
	{
		URL:    "https://www.credly.com/badges/8a633d9e-f873-441d-afac-2a8c4d1363b0",
		Logo:   "google.webp",
		Title:  "Professional Cloud Architect",
		Issuer: "Google Cloud",
		CertID: "f86b41ffd74d4b50947e69876a9274af",
		Active: true,
	},
	{
		URL:    "https://www.credly.com/badges/6d8416f5-c128-4e25-8557-8ac2289753dd/",
		Logo:   "google.webp",
		Title:  "Professional ML Engineer",
		Issuer: "Google Cloud",
		CertID: "84c1e188f1054fb8bd53af78060df688",
		Active: false,
	},
	{
		URL:    "https://credentials.databricks.com/787af897-9bfd-40a2-af97-554bf5a52b74#gs.hfzizp",
		Logo:   "databricks.webp",
		Title:  "Machine Learning Associate",
		Issuer: "Databricks",
		CertID: "61461287",
		Active: false,
	},
	{
		URL:    "https://www.credly.com/badges/90e76f14-61b9-45eb-a9d6-0b95c424c6dd",
		Logo:   "microsoft.webp",
		Title:  "Data Scientist Associate",
		Issuer: "Microsoft Azure",
		CertID: "992564946",
		Active: false,
	},
	{
		URL:    "https://graphacademy.neo4j.com/c/cd64002c-63a3-4968-87dd-d6cca204a5cd/",
		Logo:   "neo4j.webp",
		Title:  "Graph Data Science",
		Issuer: "Neo4j",
		CertID: "cd64002c-63a3-4968-87dd-d6cca204a5cd",
		Active: false,
	},
}

// Specializations lists completed online courses and specializations.
var Specializations = []CertificationEntry{
	{URL: "https://www.coursera.org/account/accomplishments/specialization/certificate/WLU4DBPSQ4B5", Logo: "google.webp", Title: "Architecting with GKE", IssuerDetails: "Google • WLU4DBPSQ4B5"},
	{URL: "https://www.coursera.org/account/accomplishments/specialization/certificate/EPZ3WQFC423E", Logo: "google.webp", Title: "Cloud Data Engineering", IssuerDetails: "Google • EPZ3WQFC423E"},
	{URL: "https://www.coursera.org/account/accomplishments/specialization/certificate/YSNPABSMV6JL", Logo: "google.webp", Title: "Machine Learning for Trading", IssuerDetails: "Google • YSNPABSMV6JL"},
	{URL: "https://www.coursera.org/account/accomplishments/specialization/certificate/V492QQ4JJKEB", Logo: "google.webp", Title: "Advanced Machine Learning", IssuerDetails: "Google • V492QQ4JJKEB"},
	{URL: "https://www.udemy.com/certificate/UC-XALJEH7G/", Logo: "udemy.webp", Title: "AI: Reinforcement Learning", IssuerDetails: "Udemy • UC-XALJEH7G"},
	{URL: "https://www.udemy.com/certificate/UC-5FM0CC9S/", Logo: "udemy.webp", Title: "Advanced AI: Deep RL", IssuerDetails: "Udemy • UC-5FM0CC9S"},
	{URL: "https://www.coursera.org/account/accomplishments/specialization/certificate/LQ4GHWJ6URBS", Logo: "deeplearning.webp", Title: "TensorFlow Developer", IssuerDetails: "DeepLearning • LQ4GHWJ6URBS"},
	{URL: "https://www.udacity.com/certificate/PV7A7EAA", Logo: "udacity.webp", Title: "Artificial Intelligence", IssuerDetails: "Google (Udacity) • PV7A7EAA"},
	{URL: "https://www.coursera.org/learn/machine-learning", Logo: "stanford.webp", Title: "Machine Learning", IssuerDetails: "Stanford (Coursera)"},
}

// Experiences lists selected work engagements.
var Experiences = []WorkExperience{
	{
		Company:     "Decathlon",
		Logo:        "decathlon.webp",
		Title:       "AI/ML Architect",
		BrandColor:  "#3643BA",
		Description: "Design and implement enterprise AI agent and MLOps platforms for production use.",
		Tags:        []string{"AI/ML", "Agents", "Gen AI", "MLOps"},
	},
	{
		Company:     "European Commission",
		Logo:        "european-commission.webp",
		Title:       "AI/ML Engineer",
		BrandColor:  "#004494",
		Description: "Contributed to Arachne, the European Commission's data-mining and risk-scoring tool for fraud prevention.",
		Tags:        []string{"AI/ML", "Fraud Detection", "Public Sector"},
	},
	{
		Company:     "ArcelorMittal",
		Logo:        "arcelor-mittal.webp",
		Title:       "Data Scientist",
		BrandColor:  "#F47D30",
		Description: "Trained and optimized AI/ML models for steel price recommendations in industrial markets.",
		Tags:        []string{"AI/ML", "Data", "Forecasting", "Industry"},
	},
	{
		Company:     "BNP Paribas",
		Logo:        "bgl-bnp-paribas.webp",
		Title:       "Project Manager",
		BrandColor:  "#00915E",
		Description: "Supervised the development of transformer models for banking applications.",
		Tags:        []string{"NLP", "Finance", "Project Management"},
	},
	{
		Company:     "Google",
		Logo:        "google.webp",
		Title:       "Research Partner",
		BrandColor:  "#4285F4",
		Description: "Collaborated with the Android Security team to enhance malware detection and characterization.",
		Tags:        []string{"AI/ML", "Security", "Big Data", "Android"},
	},
	{
		Company:     "SFEIR",
		Logo:        "sfeir.webp",
		Title:       "Data Engineer",
		BrandColor:  "#000000",
		Description: "Delivered data engineering, technical consulting, recruitment, and pre-sales.",
		Tags:        []string{"Data Engineering", "Consulting", "GCP"},
	},
	{
		Company:     "University of Luxembourg",
		Logo:        "uni-lu.webp",
		Title:       "Researcher & Teacher",
		BrandColor:  "#E3000F",
		Description: "Conducted AI security research and taught AI/ML, Big Data, and Android development.",
		Tags:        []string{"AI", "Security", "Research", "Teaching"},
	},
	{
		Company:     "Clearstream",
		Logo:        "clearstream.webp",
		Title:       "Security Engineer",
		BrandColor:  "#008C95",
		Description: "Selected and configured a scalable SIEM solution to detect and respond to security incidents.",
		Tags:        []string{"Big Data", "Security", "Banking", "SIEM"},
	},
}

// OpenSource lists published open-source projects.
var OpenSource = []Project{
	{
		Title:       "mlops-python-package",
		Href:        "https://github.com/fmind/mlops-python-package",
		Description: "A Python package example for structuring, testing, and maintaining MLOps projects.",
	},
	{
		Title:       "cookiecutter-mlops-package",
		Href:        "https://github.com/fmind/cookiecutter-mlops-package",
		Description: "A Cookiecutter template for building and deploying MLOps Python packages and Docker images.",
	},
	{
		Title:       "MLOps Coding Course",
		Href:        "https://mlops-coding-course.fmind.dev/",
		Description: "Learn to build, test, and maintain an MLOps codebase.",
		Repo:        "https://github.com/fmind/mlops-coding-course",
	},
}

// YouTubeSeries lists video courses and podcasts.
var YouTubeSeries = []Playlist{
	{
		Title:       "Bleeding Agent | The Anatomy of Autonomy",
		URL:         "https://www.youtube.com/playlist?list=PLPCnNL6Y2PbTckW80gDLnznFMDEz18HBS",
		Description: "A 20-minute technical podcast that takes AI agents apart: the protocols, standards, and system design under the demos.",
		CTA:         "View Podcast",
	},
	{
		Title:       "AI Agents in a Nut$SHELL",
		URL:         "https://www.youtube.com/playlist?list=PLPCnNL6Y2PbT1aKOx2fMFBpicTRzeMS6f",
		Description: "One AI agent protocol or standard explained in about five minutes from its specifications and primary sources.",
		CTA:         "View Playlist",
	},
	{
		Title:       "MLOps Coding Course",
		URL:         "https://www.youtube.com/playlist?list=PLPCnNL6Y2PbQplCczUFhtQpCznEXqDZnh",
		Description: "Hands-on lessons for taking Python AI/ML code from notebooks to production.",
		CTA:         "View Course",
	},
}

// PhDThesis describes the doctoral thesis.
var PhDThesis = Thesis{
	Title:              "Creating better ground truth to further understand Android malware",
	URL:                "https://github.com/fmind/thesis",
	InstitutionDetails: "University of Luxembourg (SNT) & Google, 2019",
	Description:        "AI/ML models are only as good as the data they learn from — yet Android malware ground truths are notoriously unreliable. This thesis tackles the problem by benchmarking antivirus engines, harmonizing their conflicting labels, and mining large-scale datasets to characterize malicious behavior.",
	Links: []ThesisLink{
		{Label: "Servalx — Android Malware Processing", URL: "https://github.com/fmind/servalx"},
		{Label: "APKWorkers — Distributed Android Analysis", URL: "https://github.com/fmind/apkworkers"},
	},
}

// Papers lists peer-reviewed academic publications.
var Papers = []ResearchPaper{
	{
		Title:     "Euphony: Harmonious Unification of Cacophonous Anti-Virus Vendor Labels",
		URL:       "https://doi.org/10.1109/MSR.2017.57",
		Venue:     "MSR 2017 • Mining Software Repositories",
		Code:      "https://github.com/fmind/euphony",
		CodeLabel: "Euphony — Label Unification",
	},
	{
		Title:     "On the Lack of Consensus in Anti-Virus Decisions",
		URL:       "https://doi.org/10.1007/978-3-319-40667-1_8",
		Venue:     "DIMVA 2016 • Detection of Intrusions and Malware",
		Code:      "https://github.com/fmind/stase",
		CodeLabel: "STASE — Statistical Metrics",
	},
}

// SitePages registers every server-rendered decision tool under /sites/.
var SitePages = []SitePage{
	{
		Slug:         "llm-self-hosting",
		ArticleSlugs: []string{"the-affordable-ai-agents", "cag-vs-rag-choosing-the-right-strategy-for-your-ai-application"},
		Title:        "LLM self-hosting on GKE",
		Description:  "Compare open-weight LLM infrastructure budgets on GKE with managed APIs, using typical workloads, adjustable volume, and transparent assumptions.",
		Audience:     "Teams comparing managed APIs with controlled model serving",
		URL:          SiteMetadata.SiteURL + "/sites/llm-self-hosting/",
	},
	{
		Slug:         "mcp-context-cost",
		ArticleSlugs: nil,
		Title:        "MCP context-cost calculator",
		Description:  "See how many tokens real MCP servers add to every model request, their context-window share, and their input cost per month across managed APIs.",
		Audience:     "Teams budgeting tool context in AI agents",
		URL:          SiteMetadata.SiteURL + "/sites/mcp-context-cost/",
	},
}

// Services lists offered advisory and mentoring services.
var Services = []Service{
	{
		Icon:        "🏢",
		Title:       "AI Architecture & Advisory",
		Description: "Get help assessing and designing AI agent platforms, MLOps infrastructure, and security, with a plan for delivery and operations.",
		Badge:       "🔴 Not available for new missions",
		BadgeType:   "error",
		CTAText:     "Send Email",
		CTAURL:      "mailto:" + SiteMetadata.Email,
	},
	{
		Icon:        "🎓",
		Title:       "Mentoring",
		Description: "Book a paid one-hour session for an architecture review, project advice, or career mentoring in AI and MLOps.",
		Badge:       "💰 Paid session — 1 hour",
		BadgeType:   "info",
		CTAText:     "Book Mentoring",
		CTAURL:      SiteMetadata.CalendarURL,
	},
}

// ArticleFilterURL constructs an /articles/ URL preserving optional tag and query parameters.
func ArticleFilterURL(tag, query string) string {
	values := url.Values{}
	if tag != "" {
		values.Set("tag", tag)
	}
	if query != "" {
		values.Set("q", query)
	}
	if len(values) == 0 {
		return "/articles/"
	}
	return "/articles/?" + values.Encode()
}

var inlineMD = goldmark.New()

// MarkdownToHTML renders inline CommonMark copy with raw HTML disabled.
func MarkdownToHTML(text string) string {
	var buf bytes.Buffer
	if err := inlineMD.Convert([]byte(text), &buf); err != nil {
		return ""
	}
	rendered := strings.TrimSuffix(buf.String(), "\n")
	if strings.HasPrefix(rendered, "<p>") && strings.HasSuffix(rendered, "</p>") {
		return rendered[3 : len(rendered)-4]
	}
	return rendered
}

// IdentityGraph returns the shared Person and WebSite Schema.org nodes.
func IdentityGraph() []map[string]any {
	return BuildIdentityGraph(
		SiteMetadata,
		Badges,
		Expertise,
		SameAsProfiles,
		WorkCity,
		WorkCountryCode,
		Languages,
	)
}

// GetStructuredData returns the homepage Person/WebSite/ProfilePage JSON-LD graph.
func GetStructuredData() string {
	return BuildHomeStructuredData(SiteMetadata, IdentityGraph())
}
