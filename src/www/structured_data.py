"""Schema.org JSON-LD identity graph and structured-data serialization."""

import json
from collections.abc import Mapping, Sequence

from www.models import CertificationBadge, ExpertiseCard, Metadata


def build_identity_graph(
    metadata: Metadata,
    badges: tuple[CertificationBadge, ...],
    expertise: tuple[ExpertiseCard, ...],
    same_as_profiles: tuple[str, ...],
    *,
    work_city: str,
    work_country_code: str,
    languages: tuple[tuple[str, str], ...],
) -> tuple[dict[str, object], ...]:
    """Return the Person and WebSite nodes every page graph connects to."""
    person_id = f"{metadata.site_url}/#person"
    website_id = f"{metadata.site_url}/#website"
    credentials = [
        {
            "@type": "EducationalOccupationalCredential",
            "name": badge.title,
            "url": badge.url,
            "credentialCategory": "certification",
            "recognizedBy": {"@type": "Organization", "name": badge.issuer},
        }
        for badge in badges
        # The page labels the others "Past credential"; structured data claims only current ones.
        if badge.active
    ]
    person: dict[str, object] = {
        "@id": person_id,
        "@type": "Person",
        "name": metadata.name,
        "alternateName": metadata.alternate_name,
        "url": metadata.site_url,
        "image": f"{metadata.site_url}/static/img/avatar.webp",
        "email": f"mailto:{metadata.email}",
        "jobTitle": metadata.job_title,
        "description": metadata.description,
        "nationality": {"@type": "Country", "name": "France"},
        "workLocation": {
            "@type": "Place",
            "address": {"@type": "PostalAddress", "addressLocality": work_city, "addressCountry": work_country_code},
        },
        "knowsLanguage": [code for code, _ in languages],
        "knowsAbout": list(metadata.keywords),
        "hasOccupation": {
            "@type": "Occupation",
            "name": metadata.job_title,
            "skills": [card.title for card in expertise],
        },
        "alumniOf": {
            "@type": "CollegeOrUniversity",
            "name": "University of Luxembourg",
            "sameAs": "https://www.uni.lu/en/",
        },
        "hasCredential": credentials,
        "affiliation": [
            {"@type": "Organization", "name": "Agentic AI Foundation"},
            {"@type": "Organization", "name": "33N Ventures", "sameAs": "https://33n.vc/"},
        ],
        "sameAs": [*(social.url for social in metadata.socials), *same_as_profiles],
    }
    website: dict[str, object] = {
        "@id": website_id,
        "@type": "WebSite",
        "name": metadata.site_name,
        "alternateName": [
            metadata.name,
            f"{metadata.name} ({metadata.alternate_name})",
            metadata.site_url.removeprefix("https://"),
        ],
        "url": metadata.site_url,
        "description": metadata.description,
        "author": {"@id": person_id},
    }
    return (person, website)


def json_ld(graph: Sequence[Mapping[str, object]]) -> str:
    return json.dumps(
        {"@context": "https://schema.org", "@graph": list(graph)}, ensure_ascii=False, separators=(",", ":")
    )


def build_home_structured_data(metadata: Metadata, identity_graph: Sequence[Mapping[str, object]]) -> str:
    """Build the connected Person/WebSite/ProfilePage graph for the homepage."""
    person_id = f"{metadata.site_url}/#person"
    profile_id = f"{metadata.site_url}/#profile"
    website_id = f"{metadata.site_url}/#website"
    graph: list[Mapping[str, object]] = [
        *identity_graph,
        {
            "@id": profile_id,
            "@type": "ProfilePage",
            "url": f"{metadata.site_url}/",
            "name": metadata.title,
            "description": metadata.description,
            "mainEntity": {"@id": person_id},
            "isPartOf": {"@id": website_id},
        },
    ]
    return json_ld(graph)
