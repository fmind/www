package ops

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	toml "github.com/pelletier/go-toml/v2"

	"github.com/fmind/www/internal/site"
)

const (
	// DefaultMiseConfigPath is the canonical mise config pinning npm:lighthouse.
	DefaultMiseConfigPath = "mise.toml"
	// LighthouseLocalPort is the loopback port used by --local.
	LighthouseLocalPort = 8098
	// LighthouseAuditTimeout caps each Lighthouse invocation.
	LighthouseAuditTimeout = 150 * time.Second
	// LighthouseMaxAttempts caps retries on NO_NAVSTART.
	LighthouseMaxAttempts = 2
	// LighthousePerfRuns is the median rerun count for performance-only misses.
	LighthousePerfRuns = 3
)

var (
	// LighthouseCategories lists the five required audit categories.
	LighthouseCategories = []string{"performance", "accessibility", "best-practices", "seo", "agentic-browsing"}
	// LighthouseFormFactors lists audited form factors.
	LighthouseFormFactors = []string{"desktop", "mobile"}
	// LighthousePortfolioPaths lists every audited portfolio path.
	LighthousePortfolioPaths = func() []string {
		paths := make([]string, 0, 7+len(site.SitePages))
		paths = append(paths, "/", "/connect", "/privacy", "/agents", "/articles/", "/news/", "/sites/")
		for _, p := range site.SitePages {
			paths = append(paths, "/sites/"+p.Slug+"/")
		}
		return paths
	}()
	locTagPat           = regexp.MustCompile(`<loc>\s*([^<\s]+)\s*</loc>`)
	pathKeyPat          = regexp.MustCompile(`[^a-zA-Z0-9]+`)
	lighthouseSemverPat = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
)

func extractToolVersion(raw any) string {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case map[string]any:
		s, _ := v["version"].(string)
		return strings.TrimSpace(s)
	default:
		return ""
	}
}

// PinnedLighthouseVersion reads the pinned npm:lighthouse version from mise.toml.
func PinnedLighthouseVersion(misePath string) (string, error) {
	if misePath == "" {
		misePath = DefaultMiseConfigPath
	}
	clean := filepath.Clean(misePath)
	root, err := os.OpenRoot(filepath.Dir(clean))
	if err != nil {
		return "", fmt.Errorf("open mise config directory for %q: %w", misePath, err)
	}
	defer func() { _ = root.Close() }()
	raw, err := root.ReadFile(filepath.Base(clean))
	if err != nil {
		return "", fmt.Errorf("read %q: %w", misePath, err)
	}
	var cfg struct {
		Tools map[string]any `toml:"tools"`
	}
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		return "", fmt.Errorf("parse %q: %w", misePath, err)
	}
	ver := extractToolVersion(cfg.Tools["npm:lighthouse"])
	if !lighthouseSemverPat.MatchString(ver) {
		return "", fmt.Errorf("invalid or missing npm:lighthouse version %q in %q", ver, misePath)
	}
	return ver, nil
}

// AuditSpec defines one Lighthouse audit run.
type AuditSpec struct {
	Index      int    `json:"index"`
	Path       string `json:"path"`
	URL        string `json:"url"`
	FormFactor string `json:"formFactor"`
	Artifact   string `json:"artifact"`
}

// AuditResult holds the result of one Lighthouse audit.
type AuditResult struct {
	Index             int                `json:"index"`
	Path              string             `json:"path"`
	URL               string             `json:"url"`
	FormFactor        string             `json:"formFactor"`
	Passed            bool               `json:"passed"`
	Scores            map[string]float64 `json:"scores"`
	Errors            []string           `json:"errors"`
	Artifact          string             `json:"artifact"`
	PerformanceMedian *float64           `json:"performanceMedian,omitempty"`
}

// NormalizeBaseURL validates a bare http(s) origin without credentials, path, query, or fragment.
func NormalizeBaseURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("invalid base URL %q: must be an http or https origin", raw)
	}
	if u.User != nil {
		return "", errors.New("base URL must not contain credentials")
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("base URL must be an origin without a path, query, or fragment")
	}
	return u.Scheme + "://" + u.Host, nil
}

// BuildAuditPlan expands every portfolio path across desktop and mobile.
func BuildAuditPlan(baseURL string) []AuditSpec {
	specs := make([]AuditSpec, 0, len(LighthousePortfolioPaths)*len(LighthouseFormFactors))
	for _, p := range LighthousePortfolioPaths {
		key := "home"
		if p != "/" {
			key = strings.ToLower(pathKeyPat.ReplaceAllString(strings.Trim(p, "/"), "-"))
		}
		for _, ff := range LighthouseFormFactors {
			idx := len(specs) + 1
			specs = append(specs, AuditSpec{
				Index:      idx,
				Path:       p,
				URL:        baseURL + p,
				FormFactor: ff,
				Artifact:   fmt.Sprintf("reports/%03d-%s-%s.json", idx, key, ff),
			})
		}
	}
	return specs
}

// LighthouseRuntimeError captures a Lighthouse runtimeError object.
type LighthouseRuntimeError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// LighthouseCategory captures one Lighthouse category score.
type LighthouseCategory struct {
	Score *float64 `json:"score"`
}

// LighthouseReport captures the subset of a Lighthouse JSON report checked by the gate.
type LighthouseReport struct {
	LighthouseVersion string                        `json:"lighthouseVersion"`
	RuntimeError      *LighthouseRuntimeError       `json:"runtimeError"`
	RequestedURL      string                        `json:"requestedUrl"`
	FinalDisplayedURL string                        `json:"finalDisplayedUrl"`
	FinalURL          string                        `json:"finalUrl"`
	Categories        map[string]LighthouseCategory `json:"categories"`
}

// InspectReport validates a Lighthouse JSON report requires score 1.0 in every category.
func InspectReport(report *LighthouseReport, audit AuditSpec, baseURL, expectedVersion string) ([]string, map[string]float64) {
	var errs []string
	scores := map[string]float64{}
	if report == nil {
		return []string{"report is missing"}, scores
	}
	if report.LighthouseVersion != expectedVersion {
		errs = append(errs, fmt.Sprintf("report Lighthouse version is %q, want %q", report.LighthouseVersion, expectedVersion))
	}
	if report.RuntimeError != nil {
		raw, err := json.Marshal(report.RuntimeError, json.Deterministic(true))
		if err != nil {
			errs = append(errs, "Lighthouse runtime error")
		} else {
			errs = append(errs, "Lighthouse runtime error: "+string(raw))
		}
	}
	expected, _ := url.Parse(audit.URL)
	origin, _ := url.Parse(baseURL)
	reqURL, _ := url.Parse(report.RequestedURL)
	if reqURL == nil || reqURL.String() != expected.String() {
		errs = append(errs, "report requested URL does not match "+expected.String())
	}
	finalStr := report.FinalDisplayedURL
	if finalStr == "" {
		finalStr = report.FinalURL
	}
	finalURL, _ := url.Parse(finalStr)
	if finalURL == nil || finalURL.Scheme != origin.Scheme || finalURL.Host != origin.Host ||
		finalURL.Path != expected.Path || finalURL.RawQuery != expected.RawQuery || finalURL.Fragment != "" {
		errs = append(errs, "report final URL escaped or changed the audited page: "+finalStr)
	}
	if report.Categories == nil {
		return append(errs, "report categories are missing or invalid"), scores
	}
	for name := range report.Categories {
		if !slices.Contains(LighthouseCategories, name) {
			errs = append(errs, "unexpected category: "+name)
		}
	}
	for _, name := range LighthouseCategories {
		catObj, exists := report.Categories[name]
		if !exists {
			errs = append(errs, "expected category is missing: "+name)
			continue
		}
		if catObj.Score == nil {
			errs = append(errs, name+" score is missing, expected 1")
			continue
		}
		scores[name] = *catObj.Score
		if *catObj.Score != 1.0 {
			errs = append(errs, fmt.Sprintf("%s score is %v, expected 1", name, *catObj.Score))
		}
	}
	return errs, scores
}

func discoverLighthouseToolchain(ctx context.Context, expectedVersion string) (pwVersion, chromePath string, err error) {
	lhOut, err := execOutput(ctx, 30*time.Second, "lighthouse", "--version")
	if err != nil {
		return "", "", fmt.Errorf("lighthouse --version failed: %w", err)
	}
	if ver := strings.TrimSpace(string(lhOut)); ver != expectedVersion {
		return "", "", fmt.Errorf("lighthouse %s is required, got %q", expectedVersion, ver)
	}
	pwRootOut, err := execOutput(ctx, 30*time.Second, "mise", "where", "npm:playwright")
	if err != nil {
		return "", "", fmt.Errorf("mise where npm:playwright failed: %w", err)
	}
	pwRoot := strings.TrimSpace(string(pwRootOut))
	pkgBytes, err := os.ReadFile(filepath.Join(pwRoot, "node_modules", "playwright", "package.json")) //nolint:gosec // G304: path resolved from pinned mise tool
	if err != nil {
		return "", "", err
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(pkgBytes, &pkg); err != nil || pkg.Version == "" {
		return "", "", errors.New("playwright package version is missing")
	}
	nodeRes, err := runExec(ctx, execSpec{
		name:    "node",
		args:    []string{"-e", `console.log(require("playwright").chromium.executablePath())`},
		env:     append(os.Environ(), "NODE_PATH="+filepath.Join(pwRoot, "node_modules")),
		timeout: 30 * time.Second,
	})
	if err != nil {
		return "", "", fmt.Errorf("resolve Playwright Chromium failed: %w", err)
	}
	chromePath = strings.TrimSpace(string(nodeRes.stdout))
	if !filepath.IsAbs(chromePath) {
		return "", "", errors.New("pinned Playwright Chromium is not installed; run `mise run install:browser`")
	}
	if info, statErr := os.Stat(chromePath); statErr != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return "", "", errors.New("pinned Playwright Chromium executable is missing; run `mise run install:browser`")
	}
	return pkg.Version, chromePath, nil
}

func requireSitemapPaths(ctx context.Context, baseURL string) error {
	client := &http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/sitemap.xml", http.NoBody)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("could not fetch sitemap: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("sitemap returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return err
	}
	listed := map[string]struct{}{}
	for _, m := range locTagPat.FindAllStringSubmatch(string(body), -1) {
		if u, err := url.Parse(m[1]); err == nil {
			listed[u.Path] = struct{}{}
		}
	}
	for _, p := range LighthousePortfolioPaths {
		if _, ok := listed[p]; !ok {
			return fmt.Errorf("required path is missing from sitemap: %s", p)
		}
	}
	return nil
}

type lighthouseRunEnv struct {
	baseURL         string
	outputDir       string
	chromePath      string
	expectedVersion string
}

func runSingleLighthouse(ctx context.Context, audit AuditSpec, artifact string, env lighthouseRunEnv) AuditResult {
	reportPath := filepath.Join(env.outputDir, artifact)
	tempPath := reportPath + ".tmp"
	args := []string{
		audit.URL,
		"--output=json",
		"--output-path=" + tempPath,
		"--only-categories=" + strings.Join(LighthouseCategories, ","),
		"--chrome-flags=--headless=new",
		"--no-enable-error-reporting",
		"--disable-full-page-screenshot",
		"--locale=en-US",
		"--max-wait-for-load=45000",
	}
	if audit.FormFactor == "desktop" {
		args = append(args, "--preset=desktop")
	}
	res := AuditResult{Index: audit.Index, Path: audit.Path, URL: audit.URL, FormFactor: audit.FormFactor, Artifact: artifact}
	for range LighthouseMaxAttempts {
		_ = os.Remove(reportPath)
		_ = os.Remove(tempPath)
		resExec, runErr := runExec(ctx, execSpec{
			name:         "lighthouse",
			args:         args,
			env:          append(os.Environ(), "CHROME_PATH="+env.chromePath, "FORCE_COLOR=0", "NO_COLOR=1"),
			timeout:      LighthouseAuditTimeout,
			processGroup: true,
		})
		raw, readErr := os.ReadFile(tempPath) //nolint:gosec // G304: report path inside ignored tmp/lighthouse
		if readErr != nil {
			res.Errors = []string{fmt.Sprintf("Lighthouse did not produce JSON (%v): %s", runErr, strings.TrimSpace(string(resExec.stderr)))}
			return res
		}
		var report LighthouseReport
		if err := json.Unmarshal(raw, &report); err != nil {
			res.Errors = []string{fmt.Sprintf("invalid Lighthouse JSON: %v", err)}
			return res
		}
		if err := os.Rename(tempPath, reportPath); err != nil {
			res.Errors = []string{fmt.Sprintf("save Lighthouse report: %v", err)}
			return res
		}
		errs, scores := InspectReport(&report, audit, env.baseURL, env.expectedVersion)
		if runErr != nil {
			errs = append([]string{fmt.Sprintf("lighthouse exited: %v", runErr)}, errs...)
		}
		res.Scores = scores
		res.Errors = errs
		res.Passed = len(errs) == 0
		if res.Passed {
			return res
		}
		if report.RuntimeError == nil || report.RuntimeError.Code != "NO_NAVSTART" {
			return res
		}
	}
	return res
}

func isPerfOnlyMiss(res AuditResult) bool {
	if len(res.Errors) != 1 {
		return false
	}
	perf, ok := res.Scores["performance"]
	if !ok || perf >= 1.0 {
		return false
	}
	for _, cat := range LighthouseCategories {
		if cat != "performance" && res.Scores[cat] != 1.0 {
			return false
		}
	}
	return true
}

func median3(vals []float64) float64 {
	cp := slices.Clone(vals)
	slices.Sort(cp)
	return cp[len(cp)/2]
}

func startLocalLighthouseServer(ctx context.Context, stdout, stderr io.Writer) (baseURL string, cleanup func(), err error) {
	bin := filepath.Join("tmp", "www-lighthouse")
	if _, err := runExec(ctx, execSpec{
		name:   "go",
		args:   []string{"build", "-o", bin, "./cmd/www"},
		stdout: stdout,
		stderr: stderr,
	}); err != nil {
		return "", nil, fmt.Errorf("build local www binary: %w", err)
	}
	srvCmd := exec.CommandContext(ctx, bin, "--host", "127.0.0.1", "--port", strconv.Itoa(LighthouseLocalPort), "--environment", "production") //nolint:gosec // local temp binary
	srvCmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	srvCmd.Cancel = func() error {
		if srvCmd.Process != nil {
			return syscall.Kill(-srvCmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	srvCmd.WaitDelay = 5 * time.Second
	var stderrBuf bytes.Buffer
	srvCmd.Stderr = &stderrBuf
	if err := srvCmd.Start(); err != nil {
		_ = os.Remove(bin)
		return "", nil, fmt.Errorf("start local server: %w", err)
	}
	srvDone := make(chan struct{})
	waitErrCh := make(chan error, 1)
	go func() {
		waitErrCh <- srvCmd.Wait()
		close(srvDone)
	}()
	stop := func() {
		if srvCmd.Process != nil {
			_ = syscall.Kill(-srvCmd.Process.Pid, syscall.SIGTERM)
		}
		select {
		case <-srvDone:
		case <-time.After(5 * time.Second):
			if srvCmd.Process != nil {
				_ = syscall.Kill(-srvCmd.Process.Pid, syscall.SIGKILL)
			}
			<-srvDone
		}
		_ = os.Remove(bin)
	}
	origin := fmt.Sprintf("http://127.0.0.1:%d", LighthouseLocalPort)
	if err := waitLocalHealth(ctx, origin+"/health", srvDone, waitErrCh, &stderrBuf); err != nil {
		stop()
		return "", nil, err
	}
	return origin, stop, nil
}

func runAuditWithMedianFn(
	ctx context.Context,
	audit AuditSpec,
	env lighthouseRunEnv,
	runOne func(context.Context, AuditSpec, string, lighthouseRunEnv) AuditResult,
) AuditResult {
	res := runOne(ctx, audit, audit.Artifact, env)
	if res.Passed || !isPerfOnlyMiss(res) {
		return res
	}
	perfScores := []float64{res.Scores["performance"]}
	valid := true
	for i := 2; i <= LighthousePerfRuns; i++ {
		art := strings.TrimSuffix(audit.Artifact, ".json") + fmt.Sprintf("-performance-run-%d.json", i)
		rerun := runOne(ctx, audit, art, env)
		if !rerun.Passed && !isPerfOnlyMiss(rerun) {
			valid = false
			res.Errors = append(res.Errors, rerun.Errors...)
		} else {
			perfScores = append(perfScores, rerun.Scores["performance"])
		}
	}
	if valid && len(perfScores) == LighthousePerfRuns {
		med := median3(perfScores)
		res.PerformanceMedian = &med
		res.Scores["performance"] = med
		if med == 1.0 {
			res.Passed = true
			res.Errors = nil
		} else {
			res.Errors = []string{fmt.Sprintf("performance median is %v over runs %v, expected 1", med, perfScores)}
		}
	}
	return res
}

type lighthouseDeps struct {
	outDir        string
	misePath      string
	stdout        io.Writer
	stderr        io.Writer
	startLocalFn  func(context.Context) (string, func(), error)
	discoverFn    func(context.Context, string) (string, string, error)
	sitemapFn     func(context.Context, string) error
	runSingleFunc func(context.Context, AuditSpec, string, lighthouseRunEnv) AuditResult
}

// RunLighthouse executes the Lighthouse matrix against baseURL (or a local Go server when local=true).
func RunLighthouse(ctx context.Context, baseURL string, local bool, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	return runLighthouseWithDeps(ctx, baseURL, local, lighthouseDeps{
		outDir:   filepath.Join("tmp", "lighthouse"),
		misePath: DefaultMiseConfigPath,
		stdout:   stdout,
		stderr:   stderr,
		startLocalFn: func(cctx context.Context) (string, func(), error) {
			return startLocalLighthouseServer(cctx, stdout, stderr)
		},
		discoverFn:    discoverLighthouseToolchain,
		sitemapFn:     requireSitemapPaths,
		runSingleFunc: runSingleLighthouse,
	})
}

func runLighthouseWithDeps(ctx context.Context, baseURL string, local bool, deps lighthouseDeps) error {
	stdout := deps.stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := deps.stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	if local {
		origin, stop, err := deps.startLocalFn(ctx)
		if err != nil {
			return err
		}
		defer stop()
		baseURL = origin
	}
	origin, err := NormalizeBaseURL(baseURL)
	if err != nil {
		return err
	}
	lhVersion, err := PinnedLighthouseVersion(deps.misePath)
	if err != nil {
		return err
	}
	pwVersion, chromePath, err := deps.discoverFn(ctx, lhVersion)
	if err != nil {
		return err
	}
	if err := deps.sitemapFn(ctx, origin); err != nil {
		return err
	}
	outDir := deps.outDir
	reportsDir := filepath.Join(outDir, "reports")
	_ = os.RemoveAll(reportsDir)
	if err := os.MkdirAll(reportsDir, 0o750); err != nil {
		return err
	}
	audits := BuildAuditPlan(origin)
	runEnv := lighthouseRunEnv{
		baseURL:         origin,
		outputDir:       outDir,
		chromePath:      chromePath,
		expectedVersion: lhVersion,
	}
	results := make([]AuditResult, 0, len(audits))
	failed := 0
	for _, audit := range audits {
		_, _ = fmt.Fprintf(stdout, "[%d/%d] %s: %s\n", audit.Index, len(audits), audit.FormFactor, audit.Path)
		res := runAuditWithMedianFn(ctx, audit, runEnv, deps.runSingleFunc)
		if !res.Passed {
			failed++
		}
		results = append(results, res)
	}
	status := "passed"
	if failed > 0 {
		status = "failed"
	}
	summary := map[string]any{
		"schemaVersion":     1,
		"status":            status,
		"baseUrl":           origin,
		"lighthouseVersion": lhVersion,
		"playwrightVersion": pwVersion,
		"chromiumPath":      chromePath,
		"plannedAudits":     len(audits),
		"completedAudits":   len(results),
		"passedAudits":      len(results) - failed,
		"failedAudits":      failed,
		"results":           results,
	}
	summaryBytes, err := json.Marshal(summary, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return fmt.Errorf("marshal lighthouse summary: %w", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "summary.json"), append(summaryBytes, '\n'), 0o600); err != nil {
		return fmt.Errorf("write lighthouse summary: %w", err)
	}
	if failed > 0 {
		for _, r := range results {
			if !r.Passed {
				_, _ = fmt.Fprintf(stderr, "lighthouse: failed %d %s %s: %v\n", r.Index, r.FormFactor, r.Path, r.Errors)
			}
		}
		return fmt.Errorf("strict Lighthouse qualification failed in %d audit(s)", failed)
	}
	_, err = fmt.Fprintf(stdout, "Lighthouse qualification passed: %d/%d audits passed.\n", len(results), len(audits))
	return err
}

func waitLocalHealth(ctx context.Context, healthURL string, srvDone <-chan struct{}, waitErrCh <-chan error, stderrBuf *bytes.Buffer) error {
	deadline := time.Now().Add(120 * time.Second)
	client := &http.Client{Timeout: 2 * time.Second}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-srvDone:
			var err error
			select {
			case err = <-waitErrCh:
			default:
			}
			return fmt.Errorf("local server exited before becoming healthy (%w): %s", err, strings.TrimSpace(stderrBuf.String()))
		case <-timer.C:
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, http.NoBody)
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("local server did not become healthy on %s within 120s", healthURL)
		}
		timer.Reset(250 * time.Millisecond)
	}
}
