"""Immutable Pydantic result models and limits shared by the portfolio MCP tools."""

from pydantic import BaseModel, ConfigDict

from www.models import (
    ArticleSectionLink,
    ArticleSummary,
    CertificationBadge,
    CertificationEntry,
    ExpertiseCard,
    LeadershipRole,
    Metadata,
    Playlist,
    Project,
    ResearchPaper,
    Service,
    Thesis,
    WorkExperience,
)
from www.news import NewsEditionSummary

MCP_PROFILE_URI = "portfolio://profile.json"
DEFAULT_SEARCH_RESULTS = 10
MAXIMUM_SEARCH_RESULTS = 50
# Bound text that results echo or interpolate; a brief may paste a whole job description.
TAG_LIMIT = 64
BRIEF_LIMIT = 10_000
AUDIENCE_LIMIT = 200


class _ResultModel(BaseModel):
    model_config = ConfigDict(frozen=True)


class ProfileResult(_ResultModel):
    metadata: Metadata
    biography: tuple[str, ...]
    leadership: tuple[LeadershipRole, ...]
    expertise: tuple[ExpertiseCard, ...]


class ExperienceResult(_ResultModel):
    experience: tuple[WorkExperience, ...]


class CertificationsResult(_ResultModel):
    certifications: tuple[CertificationBadge, ...]
    specializations: tuple[CertificationEntry, ...]


class PublicationsResult(_ResultModel):
    thesis: Thesis
    papers: tuple[ResearchPaper, ...]
    articles: tuple[ArticleSummary, ...]


class ProjectsResult(_ResultModel):
    open_source: tuple[Project, ...]
    youtube_series: tuple[Playlist, ...]


class ServicesResult(_ResultModel):
    services: tuple[Service, ...]


class SearchArticlesResult(_ResultModel):
    query: str
    articles: tuple[ArticleSummary, ...]
    total: int


class ArticleResult(_ResultModel):
    article: ArticleSummary
    canonical_url: str
    markdown: str
    sections: tuple[ArticleSectionLink, ...]


class SearchNewsResult(_ResultModel):
    query: str
    editions: tuple[NewsEditionSummary, ...]
    total: int


class NewsResult(_ResultModel):
    edition: NewsEditionSummary
    canonical_url: str
    markdown: str
