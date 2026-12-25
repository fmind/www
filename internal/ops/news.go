package ops

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata" // embed IANA timezone database for minimal containers

	"github.com/fmind/www/internal/site"
)

const (
	newsDraftsDir    = "tmp/news-drafts"
	newsDraftMaxAge  = 7 * 24 * time.Hour
	maxTarEntries    = 4096
	maxTarFileBytes  = 10 << 20
	maxTarTotalBytes = 64 << 20
)

var (
	newsDraftIDPat  = regexp.MustCompile(`^[0-9a-f]{12}$`)
	newsSlugDatePat = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	newsGHRemotePat = regexp.MustCompile(`^(?:git@github\.com:|https://github\.com/)([\w.-]+/[\w.-]+?)(?:\.git)?/?$`)
)

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func gitBytes(ctx context.Context, stdin []byte, env []string, args ...string) ([]byte, error) {
	fullEnv := append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	fullEnv = append(fullEnv, env...)
	res, err := runExec(ctx, execSpec{
		name:    "git",
		args:    args,
		env:     fullEnv,
		stdin:   stdin,
		timeout: 120 * time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("git %s failed: %s", args[0], strings.TrimSpace(string(res.stderr)))
	}
	return res.stdout, nil
}

func pruneOldDrafts(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := now.Add(-newsDraftMaxAge)
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

func computeDraftID(slug, base, markdown string) string {
	return sha256Hex(slug + "\n" + sha256Hex(base) + "\n" + markdown)[:12]
}

func formatNoNewLinksError(slug string, skipped [][2]string) error {
	lines := make([]string, len(skipped))
	for i, pair := range skipped {
		lines[i] = fmt.Sprintf("- %s: %s", safePreviewText(pair[0], 500), safePreviewText(pair[1], 500))
	}
	return fmt.Errorf("no new link to add to %s:\n<untrusted_draft_preview>\n%s\n</untrusted_draft_preview>", slug, strings.Join(lines, "\n"))
}

type draftRecord struct {
	Slug     string `json:"slug"`
	Base     string `json:"base"`
	Markdown string `json:"markdown"`
}

func resolveDraftSlug(dayStr string) (string, error) {
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		return "", fmt.Errorf("load Europe/Paris timezone: %w", err)
	}
	if dayStr == "" {
		return time.Now().In(loc).Format("2006-01-02"), nil
	}
	parsed, err := time.Parse("2006-01-02", dayStr)
	if err != nil || parsed.Format("2006-01-02") != dayStr {
		return "", fmt.Errorf("invalid date %q: want YYYY-MM-DD", dayStr)
	}
	return dayStr, nil
}

func cleanTarPath(raw string) (string, error) {
	if raw == "" || strings.HasPrefix(raw, "/") || strings.Contains(raw, "\\") {
		return "", fmt.Errorf("unsafe tar entry path %q", raw)
	}
	clean := path.Clean(raw)
	if clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", fmt.Errorf("unsafe tar entry path %q", raw)
	}
	return clean, nil
}

func extractTarFile(root *os.Root, tr *tar.Reader, clean string, size int64, total *int64) error {
	if size < 0 || size > maxTarFileBytes {
		return fmt.Errorf("tar entry %q exceeds size limit", clean)
	}
	if dir := path.Dir(clean); dir != "." {
		if err := root.MkdirAll(filepath.FromSlash(dir), 0o750); err != nil {
			return err
		}
	}
	f, err := root.OpenFile(filepath.FromSlash(clean), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(f, io.LimitReader(tr, maxTarFileBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n > maxTarFileBytes {
		return fmt.Errorf("tar entry %q exceeds size limit", clean)
	}
	*total += n
	if *total > maxTarTotalBytes {
		return errors.New("tar archive exceeds total extraction limit")
	}
	return nil
}

func extractTarEntry(root *os.Root, tr *tar.Reader, hdr *tar.Header, total *int64) error {
	if hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeXHeader {
		return nil
	}
	clean, err := cleanTarPath(hdr.Name)
	if err != nil {
		return err
	}
	switch hdr.Typeflag {
	case tar.TypeDir:
		if clean == "." {
			return nil
		}
		return root.MkdirAll(filepath.FromSlash(clean), 0o750)
	case tar.TypeReg:
		if clean == "." {
			return fmt.Errorf("unsafe tar entry path %q", hdr.Name)
		}
		return extractTarFile(root, tr, clean, hdr.Size, total)
	default:
		return fmt.Errorf("unsupported tar entry %q (type %q)", hdr.Name, hdr.Typeflag)
	}
}

func extractTarToDir(tarBytes []byte, dest string) error {
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	tr := tar.NewReader(bytes.NewReader(tarBytes))
	var total int64
	for entries := 0; ; entries++ {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read tar archive: %w", err)
		}
		if entries >= maxTarEntries {
			return errors.New("tar archive exceeds entry limit")
		}
		if err := extractTarEntry(root, tr, hdr, &total); err != nil {
			return err
		}
	}
}

func extractOriginNewsSnapshot(ctx context.Context, commit, scratch string) (string, error) {
	tarBytes, err := gitBytes(ctx, nil, nil, "archive", "--format=tar", commit, "content/news")
	if err != nil {
		return "", err
	}
	if err := extractTarToDir(tarBytes, scratch); err != nil {
		return "", err
	}
	return filepath.Join(scratch, "content", "news"), nil
}

func loadExistingEditionState(newsRoot *os.Root, slug string) (base string, existing []site.NewsItem, frontMatter string, err error) {
	baseBytes, readErr := newsRoot.ReadFile(slug + ".md")
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return "", nil, "", readErr
	}
	base = string(baseBytes)
	if base == "" {
		return "", nil, "", nil
	}
	current, err := site.ParseEdition(slug, base)
	if err != nil {
		return "", nil, "", fmt.Errorf("parse existing edition %s: %w", slug, err)
	}
	stamp := time.Now().UTC().Truncate(time.Second)
	if next := current.Modified().Add(time.Second); next.After(stamp) {
		stamp = next
	}
	return base, current.Items, fmt.Sprintf("+++\nupdated = %q\n+++\n\n", site.UTCStamp(stamp)), nil
}

func formatTyposJSONError(output []byte) (string, bool) {
	const maxItems = 5
	seen := map[string]struct{}{}
	var items []string
	for line := range bytes.SplitSeq(output, []byte("\n")) {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var diag struct {
			Type        string   `json:"type"`
			Typo        string   `json:"typo"`
			Corrections []string `json:"corrections"`
		}
		if err := json.Unmarshal(trimmed, &diag); err != nil || diag.Type != "typo" || diag.Typo == "" {
			continue
		}
		if _, dup := seen[diag.Typo]; dup {
			continue
		}
		seen[diag.Typo] = struct{}{}
		entry := fmt.Sprintf("typo %q", diag.Typo)
		if len(diag.Corrections) > 0 {
			entry += " (suggestions: " + strings.Join(diag.Corrections, ", ") + ")"
		}
		items = append(items, entry)
		if len(items) == maxItems {
			break
		}
	}
	if len(items) == 0 {
		return "", false
	}
	return safePreviewText(strings.Join(items, "; "), 200), true
}

func checkNewsTypos(ctx context.Context, filePath string) error {
	args := []string{"--format", "json"}
	if _, statErr := os.Stat(".typos.toml"); statErr == nil {
		args = append(args, "--config", ".typos.toml")
	}
	args = append(args, filePath)
	res, err := runExec(ctx, execSpec{
		name:     "typos",
		args:     args,
		combined: false,
		timeout:  30 * time.Second,
	})
	if err != nil {
		if diag, ok := formatTyposJSONError(res.stdout); ok {
			return errors.New(diag)
		}
		if stderr := strings.TrimSpace(string(res.stderr)); stderr != "" {
			return fmt.Errorf("typos check failed (%s): %w", safePreviewText(stderr, 200), err)
		}
		return fmt.Errorf("typos check failed: %w", err)
	}
	return nil
}

func validateDraftCandidate(ctx context.Context, newsRoot *os.Root, newsDir, slug, frontMatter string, existing []site.NewsItem, allowedNewURLs []string, output *NewsWriterOutput, typosFn func(context.Context, string) error) (markdown string, edition site.NewsEdition, held [][2]string, noNew bool, err error) {
	items, parsedHeld, verr := orderedNewsItems(output, existing, allowedNewURLs)
	if verr != nil {
		return "", site.NewsEdition{}, nil, false, verr
	}
	if len(items) == len(existing) {
		return "", site.NewsEdition{}, parsedHeld, true, nil
	}
	markdown = renderNewsEditionLines(items, frontMatter)
	roundTrip, rerr := site.ParseEdition(slug, markdown)
	if rerr != nil {
		return "", site.NewsEdition{}, nil, false, rerr
	}
	if !newsItemsEqual(roundTrip.Items, items) {
		return "", site.NewsEdition{}, nil, false, errors.New("the rendered edition does not parse back to the listed links; use plain text")
	}
	if werr := newsRoot.WriteFile(slug+".md", []byte(markdown), 0o600); werr != nil {
		return "", site.NewsEdition{}, nil, false, werr
	}
	if typosFn != nil {
		if terr := typosFn(ctx, filepath.Join(newsDir, slug+".md")); terr != nil {
			return "", site.NewsEdition{}, nil, false, terr
		}
	}
	all, lerr := site.LoadNews(newsDir)
	if lerr != nil {
		return "", site.NewsEdition{}, nil, false, lerr
	}
	for _, ed := range all {
		if ed.Slug == slug {
			edition = ed
			break
		}
	}
	return markdown, edition, parsedHeld, false, nil
}

func draftNewsWithRetriesFn(
	ctx context.Context,
	newsRoot *os.Root,
	newsDir, slug, rules, frontMatter, feedback string,
	existing []site.NewsItem,
	facts []map[string]string,
	allowedNewURLs []string,
	writerFn func(context.Context, string) (*NewsWriterOutput, error),
	typosFn func(context.Context, string) error,
) (markdown string, edition site.NewsEdition, held [][2]string, noNew bool, err error) {
	rejection := ""
	for attempt := 1; attempt <= newsWriterAttempts; attempt++ {
		prompt := buildNewsWriterPrompt(rules, existing, facts, feedback, rejection)
		output, werr := writerFn(ctx, prompt)
		if werr != nil {
			return "", site.NewsEdition{}, nil, false, werr
		}
		var verr error
		markdown, edition, held, noNew, verr = validateDraftCandidate(ctx, newsRoot, newsDir, slug, frontMatter, existing, allowedNewURLs, output, typosFn)
		if verr == nil || noNew {
			return markdown, edition, held, noNew, nil
		}
		safeErr := safePreviewText(verr.Error(), 200)
		if attempt == newsWriterAttempts {
			return "", site.NewsEdition{}, nil, false, fmt.Errorf("the writer's lines failed validation twice:\n<untrusted_draft_preview>\n%s\n</untrusted_draft_preview>", safeErr)
		}
		rejection = safeErr
	}
	return "", site.NewsEdition{}, nil, false, errors.New("draft writer exhausted attempts")
}

type newsDraftDeps struct {
	draftsDir  string
	skillPath  string
	gitFn      func(context.Context, []byte, []string, ...string) ([]byte, error)
	snapshotFn func(context.Context, string, string) (string, error)
	prepareFn  func(context.Context, []string, string) ([]map[string]string, error)
	writerFn   func(context.Context, string) (*NewsWriterOutput, error)
	typosFn    func(context.Context, string) error
}

// DraftNews prepares URLs against origin/main, invokes the tool-less agy writer, validates provenance, and prints a preview.
func DraftNews(ctx context.Context, urls []string, feedback, dayStr string) (string, error) {
	return draftNewsWithDeps(ctx, urls, feedback, dayStr, newsDraftDeps{
		draftsDir:  newsDraftsDir,
		skillPath:  newsSkillPath,
		gitFn:      gitBytes,
		snapshotFn: extractOriginNewsSnapshot,
		prepareFn:  PrepareNews,
		writerFn:   runNewsWriter,
		typosFn:    checkNewsTypos,
	})
}

func draftNewsWithDeps(ctx context.Context, urls []string, feedback, dayStr string, deps newsDraftDeps) (string, error) {
	slug, err := resolveDraftSlug(dayStr)
	if err != nil {
		return "", err
	}
	if _, err := deps.gitFn(ctx, nil, nil, "fetch", "--quiet", "origin", "main"); err != nil {
		return "", err
	}
	rawCommit, err := deps.gitFn(ctx, nil, nil, "rev-parse", "--verify", "origin/main^{commit}")
	if err != nil {
		return "", err
	}
	scratch, err := os.MkdirTemp("", "news-draft-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	newsDir, err := deps.snapshotFn(ctx, strings.TrimSpace(string(rawCommit)), scratch)
	if err != nil {
		return "", err
	}
	results, err := deps.prepareFn(ctx, urls, newsDir)
	if err != nil {
		return "", err
	}
	var skipped [][2]string
	var facts []map[string]string
	var allowedNewURLs []string
	for _, r := range results {
		if reason := newsSkipReason(r); reason != "" {
			skipped = append(skipped, [2]string{r["url"], reason})
			continue
		}
		facts = append(facts, r)
		allowedNewURLs = append(allowedNewURLs, r["url"])
	}
	if len(facts) == 0 {
		return "", formatNoNewLinksError(slug, skipped)
	}
	skillBytes, err := os.ReadFile(deps.skillPath)
	if err != nil {
		return "", err
	}
	rules, err := extractNewsWriterRules(string(skillBytes))
	if err != nil {
		return "", err
	}
	newsRoot, err := os.OpenRoot(newsDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = newsRoot.Close() }()
	base, existing, frontMatter, err := loadExistingEditionState(newsRoot, slug)
	if err != nil {
		return "", err
	}
	markdown, edition, held, noNew, err := draftNewsWithRetriesFn(ctx, newsRoot, newsDir, slug, rules, frontMatter, feedback, existing, facts, allowedNewURLs, deps.writerFn, deps.typosFn)
	if err != nil {
		return "", err
	}
	skipped = append(skipped, held...)
	if noNew {
		return "", formatNoNewLinksError(slug, skipped)
	}
	id := computeDraftID(slug, base, markdown)
	if err := os.MkdirAll(deps.draftsDir, 0o750); err != nil {
		return "", err
	}
	pruneOldDrafts(deps.draftsDir, time.Now())
	baseDigest := ""
	if base != "" {
		baseDigest = sha256Hex(base)
	}
	rec := map[string]string{"id": id, "slug": slug, "base": baseDigest, "markdown": markdown}
	rawRec, err := json.Marshal(rec, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(deps.draftsDir, id+".json"), rawRec, 0o600); err != nil { //nolint:gosec // G703: id is 12 lowercase hex chars
		return "", err
	}
	return formatDraftPreview(id, edition, len(existing), skipped), nil
}

func newsItemsEqual(a, b []site.NewsItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Title != b[i].Title || a[i].URL != b[i].URL || a[i].Description != b[i].Description {
			return false
		}
	}
	return true
}

func githubWebURL(ctx context.Context) string {
	out, err := gitBytes(ctx, nil, nil, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	if m := newsGHRemotePat.FindStringSubmatch(strings.TrimSpace(string(out))); len(m) == 2 {
		return "https://github.com/" + m[1]
	}
	return ""
}

func loadAndVerifyDraftRecordFrom(draftsDir, draftID string) (recPath string, rec draftRecord, err error) {
	if !newsDraftIDPat.MatchString(draftID) {
		return "", draftRecord{}, fmt.Errorf("%q is not a 12-char draft ID", draftID)
	}
	recPath = filepath.Join(draftsDir, draftID+".json")
	rawRec, err := os.ReadFile(recPath) //nolint:gosec // G304: draftID validated against ^[0-9a-f]{12}$
	if err != nil {
		return "", draftRecord{}, fmt.Errorf("draft %s not found", draftID)
	}
	if err := json.Unmarshal(rawRec, &rec); err != nil {
		return "", draftRecord{}, fmt.Errorf("draft %s is unreadable: %w", draftID, err)
	}
	parsedSlug, err := time.Parse("2006-01-02", rec.Slug)
	if err != nil || !newsSlugDatePat.MatchString(rec.Slug) || parsedSlug.Format("2006-01-02") != rec.Slug {
		return "", draftRecord{}, fmt.Errorf("draft %s has invalid slug %q", draftID, rec.Slug)
	}
	baseForID := rec.Base
	if baseForID == "" {
		baseForID = sha256Hex("")
	}
	if got := sha256Hex(rec.Slug + "\n" + baseForID + "\n" + rec.Markdown)[:12]; got != draftID {
		return "", draftRecord{}, fmt.Errorf("draft %s failed integrity check (expected %s)", draftID, got)
	}
	return recPath, rec, nil
}

func shouldSignCommit(ctx context.Context, gitFn func(context.Context, []byte, []string, ...string) ([]byte, error)) (bool, error) {
	out, err := gitFn(ctx, nil, nil, "config", "--type=bool", "--default=false", "--get", "commit.gpgSign")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "true", nil
}

func commitAndPushNewsEditionWithGit(ctx context.Context, scratch, commit, target, msg, markdown string, gitFn func(context.Context, []byte, []string, ...string) ([]byte, error)) (string, error) {
	blobRaw, err := gitFn(ctx, []byte(markdown), nil, "hash-object", "-w", "--stdin")
	if err != nil {
		return "", err
	}
	idxEnv := []string{"GIT_INDEX_FILE=" + filepath.Join(scratch, "index")}
	if _, err := gitFn(ctx, nil, idxEnv, "read-tree", commit); err != nil {
		return "", err
	}
	if _, err := gitFn(ctx, nil, idxEnv, "update-index", "--add", "--cacheinfo", "100644,"+strings.TrimSpace(string(blobRaw))+","+target); err != nil {
		return "", err
	}
	treeRaw, err := gitFn(ctx, nil, idxEnv, "write-tree")
	if err != nil {
		return "", err
	}
	sign, err := shouldSignCommit(ctx, gitFn)
	if err != nil {
		return "", err
	}
	commitArgs := []string{"commit-tree", strings.TrimSpace(string(treeRaw)), "-p", commit}
	if sign {
		commitArgs = append(commitArgs, "-S")
	}
	commitArgs = append(commitArgs, "-m", msg)
	newCommitRaw, err := gitFn(ctx, nil, nil, commitArgs...)
	if err != nil {
		return "", err
	}
	newCommit := strings.TrimSpace(string(newCommitRaw))
	changedRaw, err := gitFn(ctx, nil, nil, "diff-tree", "--no-commit-id", "--name-only", "-r", commit, newCommit)
	if err != nil {
		return "", err
	}
	changed := strings.Fields(string(changedRaw))
	if len(changed) != 1 || changed[0] != target {
		return "", fmt.Errorf("refusing to push a commit that changes %v, not only %s", changed, target)
	}
	if _, err := gitFn(ctx, nil, nil, "push", "--quiet", "--no-verify", "origin", newCommit+":refs/heads/main"); err != nil {
		return "", err
	}
	return newCommit, nil
}

type newsPublishDeps struct {
	draftsDir  string
	gitFn      func(context.Context, []byte, []string, ...string) ([]byte, error)
	snapshotFn func(context.Context, string, string) (string, error)
	webURLFn   func(context.Context) string
	typosFn    func(context.Context, string) error
}

// PublishNews validates and commits one drafted edition directly on top of origin/main and pushes it.
func PublishNews(ctx context.Context, draftID string) (string, error) {
	return publishNewsWithDeps(ctx, draftID, newsPublishDeps{
		draftsDir:  newsDraftsDir,
		gitFn:      gitBytes,
		snapshotFn: extractOriginNewsSnapshot,
		webURLFn:   githubWebURL,
		typosFn:    checkNewsTypos,
	})
}

func publishNewsWithDeps(ctx context.Context, draftID string, deps newsPublishDeps) (string, error) {
	recPath, rec, err := loadAndVerifyDraftRecordFrom(deps.draftsDir, draftID)
	if err != nil {
		return "", err
	}
	if _, err := deps.gitFn(ctx, nil, nil, "fetch", "--quiet", "origin", "main"); err != nil {
		return "", err
	}
	rawCommit, err := deps.gitFn(ctx, nil, nil, "rev-parse", "--verify", "origin/main^{commit}")
	if err != nil {
		return "", err
	}
	commit := strings.TrimSpace(string(rawCommit))
	scratch, err := os.MkdirTemp("", "news-publish-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	newsDir, err := deps.snapshotFn(ctx, commit, scratch)
	if err != nil {
		return "", err
	}
	newsRoot, err := os.OpenRoot(newsDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = newsRoot.Close() }()
	target := "content/news/" + rec.Slug + ".md"
	curBytes, curErr := newsRoot.ReadFile(rec.Slug + ".md")
	if curErr != nil && !errors.Is(curErr, os.ErrNotExist) {
		return "", curErr
	}
	curHash := ""
	if len(curBytes) > 0 {
		curHash = sha256Hex(string(curBytes))
	}
	if curHash != rec.Base {
		return "", fmt.Errorf("%s changed on main since draft %s; draft again", target, draftID)
	}
	edition, err := site.ParseEdition(rec.Slug, rec.Markdown)
	if err != nil {
		return "", fmt.Errorf("draft %s failed edition validation: %w", draftID, err)
	}
	if err := newsRoot.WriteFile(rec.Slug+".md", []byte(rec.Markdown), 0o600); err != nil {
		return "", err
	}
	if deps.typosFn != nil {
		if err := deps.typosFn(ctx, filepath.Join(newsDir, rec.Slug+".md")); err != nil {
			return "", fmt.Errorf("draft %s failed typos check: %w", draftID, err)
		}
	}
	if _, err := site.LoadNews(newsDir); err != nil {
		return "", fmt.Errorf("draft %s failed archive validation: %w", draftID, err)
	}
	msg := fmt.Sprintf("feat(news): add %s edition", rec.Slug)
	if len(curBytes) > 0 {
		msg = fmt.Sprintf("feat(news): add links to the %s edition", rec.Slug)
	}
	newCommit, err := commitAndPushNewsEditionWithGit(ctx, scratch, commit, target, msg, rec.Markdown, deps.gitFn)
	if err != nil {
		return "", err
	}
	_ = os.Remove(recPath)
	shortSHA := newCommit[:min(7, len(newCommit))]
	lines := []string{fmt.Sprintf("Published the %s edition (%d links) as %s.", rec.Slug, len(edition.Items), shortSHA)}
	if web := deps.webURLFn(ctx); web != "" {
		lines = append(lines, fmt.Sprintf("Checks: %s/commit/%s", web, newCommit))
	}
	lines = append(lines, "Live after the deploy (about 6 minutes): "+edition.URL())
	return strings.Join(lines, "\n"), nil
}

func mustJSON(v any) string {
	b, err := json.Marshal(v, json.Deterministic(true), jsontext.WithIndent(" "))
	if err != nil {
		return "[]"
	}
	return string(b)
}
