package ops

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fmind/www/internal/site"
)

// CheckMainHead confirms GITHUB_SHA is still the head of main.
func CheckMainHead(ctx context.Context, getenv func(string) string, out io.Writer) error {
	return checkMainHeadWithRunner(ctx, getenv, out, func(cctx context.Context, args []string) ([]byte, error) {
		return execOutput(cctx, 30*time.Second, args...)
	})
}

func checkMainHeadWithRunner(ctx context.Context, getenv func(string) string, out io.Writer, outRunner func(context.Context, []string) ([]byte, error)) error {
	if getenv == nil {
		getenv = os.Getenv
	}
	if out == nil {
		out = os.Stdout
	}
	commit, err := ValidateCommit(getenv("GITHUB_SHA"))
	if err != nil {
		return err
	}
	repo := getenv("GITHUB_REPOSITORY")
	if !repoPattern.MatchString(repo) {
		return errors.New("GITHUB_REPOSITORY must be set to <owner>/<repo>")
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	raw, err := outRunner(cctx, []string{"gh", "api", "repos/" + repo + "/commits/main", "--jq", ".sha"})
	if err != nil {
		return fmt.Errorf("could not resolve the current head of main: %w", err)
	}
	headSHA := strings.TrimSpace(string(raw))
	if !commitPattern.MatchString(headSHA) {
		return errors.New("invalid head SHA returned by gh")
	}
	isHead := headSHA == commit
	if ghOut := getenv("GITHUB_OUTPUT"); ghOut != "" {
		f, err := os.OpenFile(ghOut, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: GitHub Actions GITHUB_OUTPUT path
		if err != nil {
			return fmt.Errorf("write GITHUB_OUTPUT: %w", err)
		}
		_, werr := fmt.Fprintf(f, "head=%t\n", isHead)
		cerr := f.Close()
		if werr != nil {
			return werr
		}
		if cerr != nil {
			return cerr
		}
	}
	if !isHead {
		if _, err := fmt.Fprintf(out, "::notice::Superseded by %s on main; skipping the deployment of %s\n", headSHA, commit); err != nil {
			return err
		}
	}
	return nil
}

// DescribeService runs read-only `gcloud run services describe` and parses typed JSON.
func DescribeService(ctx context.Context, t DeploymentTarget) (*CloudRunService, error) {
	return describeServiceWithRunner(ctx, t, func(cctx context.Context, args []string) ([]byte, error) {
		return execOutput(cctx, 60*time.Second, args...)
	})
}

func describeServiceWithRunner(ctx context.Context, t DeploymentTarget, outRunner func(context.Context, []string) ([]byte, error)) (*CloudRunService, error) {
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	args := BuildServiceDescribeCommand(t, "json", true)
	out, err := outRunner(cctx, args)
	if err != nil {
		return nil, fmt.Errorf("gcloud describe service failed: %w", err)
	}
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("service description is not a JSON object")
	}
	var doc CloudRunService
	if err := json.Unmarshal(trimmed, &doc); err != nil {
		return nil, fmt.Errorf("service description is not a valid JSON object: %w", err)
	}
	return &doc, nil
}

// DescribeRevision runs read-only `gcloud run revisions describe` and parses typed JSON.
func DescribeRevision(ctx context.Context, revision string, t DeploymentTarget) (*CloudRunRevision, error) {
	return describeRevisionWithRunner(ctx, revision, t, func(cctx context.Context, args []string) ([]byte, error) {
		return execOutput(cctx, 60*time.Second, args...)
	})
}

func describeRevisionWithRunner(ctx context.Context, revision string, t DeploymentTarget, outRunner func(context.Context, []string) ([]byte, error)) (*CloudRunRevision, error) {
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	out, err := outRunner(cctx, BuildRevisionJSONDescribeCommand(revision, t))
	if err != nil {
		return nil, fmt.Errorf("gcloud describe revision %s failed: %w", revision, err)
	}
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("revision description is not a JSON object")
	}
	var doc CloudRunRevision
	if err := json.Unmarshal(trimmed, &doc); err != nil {
		return nil, fmt.Errorf("revision description is not a valid JSON object: %w", err)
	}
	return &doc, nil
}

func hasReadyCondition(conds []CloudRunCondition) bool {
	for _, c := range conds {
		if c.Type == "Ready" && c.Status == "True" {
			return true
		}
	}
	return false
}

func getOrDefault(m map[string]string, k, def string) string {
	if v, ok := m[k]; ok {
		return v
	}
	return def
}

func checkRevisionScalingAnnotations(revAnn map[string]string) error {
	if getOrDefault(revAnn, "autoscaling.knative.dev/minScale", "0") != "0" ||
		getOrDefault(revAnn, "autoscaling.knative.dev/maxScale", "") != "5" ||
		getOrDefault(revAnn, "run.googleapis.com/cpu-throttling", "true") != "true" {
		return errors.New("deployed scaling or CPU policy differs from the runtime contract")
	}
	return nil
}

func checkRollbackRevisionScalingAnnotations(revAnn map[string]string) error {
	if getOrDefault(revAnn, "autoscaling.knative.dev/minScale", "0") != "0" ||
		getOrDefault(revAnn, "run.googleapis.com/cpu-throttling", "true") != "true" {
		return errors.New("rollback revision scaling or CPU policy differs from scale-to-zero contract")
	}
	rawMax := getOrDefault(revAnn, "autoscaling.knative.dev/maxScale", "")
	maxScale, err := strconv.Atoi(rawMax)
	if err != nil || maxScale < 1 {
		return errors.New("rollback revision maxScale must be a positive integer")
	}
	return nil
}

func checkServiceScalingAnnotations(svcAnn, revAnn map[string]string) error {
	if getOrDefault(svcAnn, "run.googleapis.com/minScale", "0") != "0" ||
		getOrDefault(svcAnn, "run.googleapis.com/maxScale", "") != "5" {
		return errors.New("deployed scaling or CPU policy differs from the runtime contract")
	}
	return checkRevisionScalingAnnotations(revAnn)
}

func verifyLatestRevision(service *CloudRunService, image, commit string) (string, error) {
	if service == nil {
		return "", errors.New("service description is missing")
	}
	rev := service.Status.LatestReadyRevisionName
	if rev == "" || rev != service.Status.LatestCreatedRevisionName {
		return "", errors.New("latest revision is not ready")
	}
	if !hasReadyCondition(service.Status.Conditions) {
		return "", errors.New("service is not ready")
	}
	if service.Metadata.Generation == nil || service.Status.ObservedGeneration == nil || *service.Metadata.Generation != *service.Status.ObservedGeneration {
		return "", errors.New("latest service configuration has not been observed")
	}
	if len(service.Spec.Template.Spec.Containers) == 0 {
		return "", errors.New("service template has no container")
	}
	if service.Spec.Template.Spec.Containers[0].Image != image {
		return "", errors.New("deployed image differs from qualified digest")
	}
	if service.Spec.Template.Metadata.Labels[CommitLabel] != commit {
		return "", errors.New("deployed commit differs from qualified commit")
	}
	if err := checkServiceScalingAnnotations(service.Metadata.Annotations, service.Spec.Template.Metadata.Annotations); err != nil {
		return "", err
	}
	return rev, nil
}

// VerifyService confirms the expected latest revision owns 100% of ready traffic.
func VerifyService(service *CloudRunService, image, commit string) (string, error) {
	rev, err := verifyLatestRevision(service, image, commit)
	if err != nil {
		return "", err
	}
	total := 0
	for _, item := range service.Status.Traffic {
		total += item.Percent
		if item.Percent > 0 && item.RevisionName != rev {
			return "", errors.New("expected revision does not own all traffic")
		}
	}
	if total != 100 {
		return "", errors.New("expected revision does not own all traffic")
	}
	return rev, nil
}

// VerifyServingRevision confirms a specific ready revision owns 100% of traffic during rollback without requiring it to be the latest created revision.
func VerifyServingRevision(service *CloudRunService, revision string) error {
	if service == nil {
		return errors.New("service description is missing")
	}
	if !hasReadyCondition(service.Status.Conditions) {
		return errors.New("service is not ready")
	}
	if service.Metadata.Generation == nil || service.Status.ObservedGeneration == nil || *service.Metadata.Generation != *service.Status.ObservedGeneration {
		return errors.New("latest service configuration has not been observed")
	}
	total := 0
	for _, item := range service.Status.Traffic {
		total += item.Percent
		if item.Percent > 0 && item.RevisionName != revision {
			return errors.New("expected revision does not own all traffic")
		}
	}
	if total != 100 {
		return errors.New("expected revision does not own all traffic")
	}
	return nil
}

// VerifyCandidate confirms the no-traffic candidate revision and returns its run.app tag URL.
func VerifyCandidate(service *CloudRunService, image, commit, tag, serviceName string) (revision, url string, err error) {
	rev, err := verifyLatestRevision(service, image, commit)
	if err != nil {
		return "", "", err
	}
	var matches []CloudRunTrafficTarget
	for _, item := range service.Status.Traffic {
		if item.Tag == tag {
			matches = append(matches, item)
		}
		if item.RevisionName == rev && item.Percent > 0 {
			return "", "", errors.New("candidate already receives production traffic")
		}
	}
	if len(matches) != 1 || matches[0].RevisionName != rev {
		return "", "", errors.New("candidate tag does not address the latest ready revision")
	}
	rawURL := matches[0].URL
	pat, err := regexp.Compile(`^https://` + regexp.QuoteMeta(tag) + `---` + regexp.QuoteMeta(serviceName) + `-[a-z0-9-]+(?:\.[a-z0-9-]+)*\.run\.app$`)
	if err != nil || !pat.MatchString(rawURL) {
		return "", "", errors.New("candidate tag has no run.app URL for this service")
	}
	if !IsValidRevisionName(rev, serviceName) {
		return "", "", errors.New("candidate revision name does not belong to this service")
	}
	return rev, rawURL, nil
}

func readBoundedJSON(resp *http.Response, label string) (map[string]any, error) {
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s returned HTTP %d", label, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxProbeBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > MaxProbeBytes {
		return nil, fmt.Errorf("response at %s exceeds %d bytes", label, MaxProbeBytes)
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil || doc == nil {
		return nil, fmt.Errorf("invalid JSON response at %s", label)
	}
	return doc, nil
}

func probeOnePath(ctx context.Context, client *http.Client, origin, p string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+p, http.NoBody)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	doc, err := readBoundedJSON(resp, p)
	if err != nil {
		return err
	}
	if p == "/health" && doc["status"] != "ok" {
		return errors.New("health check is not healthy")
	}
	return nil
}

// Probe verifies /health, /api/profile, and server card on one origin.
func Probe(ctx context.Context, origin string, timeout time.Duration) error {
	client := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	for _, p := range ProbePaths {
		if err := probeOnePath(ctx, client, origin, p); err != nil {
			return err
		}
	}
	return nil
}

// ProbeMCP sends one finite MCP initialize request to origin/mcp.
func ProbeMCP(ctx context.Context, origin string, timeout time.Duration) error {
	versions := mcp.SupportedProtocolVersions()
	protocolVersion := "2025-11-25"
	if len(versions) > 0 {
		protocolVersion = versions[0]
	}
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "verify-deployment", "version": "1.0"},
		},
	})
	if err != nil {
		return err
	}
	client := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/mcp", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	doc, err := readBoundedJSON(resp, "/mcp")
	if err != nil {
		return err
	}
	result, _ := doc["result"].(map[string]any)
	info, _ := result["serverInfo"].(map[string]any)
	if info["name"] != "www" {
		return errors.New("MCP initialize did not return the www server")
	}
	return nil
}

// ProbePublicOrigin verifies the canonical production site after promotion.
func ProbePublicOrigin(ctx context.Context) error {
	if err := Probe(ctx, site.SiteMetadata.SiteURL, 65*time.Second); err != nil {
		return err
	}
	return ProbeMCP(ctx, site.SiteMetadata.SiteURL, 15*time.Second)
}

// VerifyDeployment checks IMAGE_REF and GITHUB_SHA own ready traffic and serve public health/MCP.
func VerifyDeployment(ctx context.Context, getenv func(string) string, out io.Writer) error {
	return verifyDeploymentWithDeps(ctx, getenv, DescribeService, ProbePublicOrigin, out)
}

func verifyDeploymentWithDeps(
	ctx context.Context,
	getenv func(string) string,
	describeFn func(context.Context, DeploymentTarget) (*CloudRunService, error),
	probePublicFn func(context.Context) error,
	out io.Writer,
) error {
	if getenv == nil {
		getenv = os.Getenv
	}
	if out == nil {
		out = os.Stdout
	}
	target, err := TargetFromEnv(getenv)
	if err != nil {
		return err
	}
	image, err := ValidateImageReference(getenv("IMAGE_REF"), target)
	if err != nil {
		return err
	}
	commit, err := ValidateCommit(getenv("GITHUB_SHA"))
	if err != nil {
		return err
	}
	desc, err := describeFn(ctx, target)
	if err != nil {
		return err
	}
	rev, err := VerifyService(desc, image, commit)
	if err != nil {
		return err
	}
	if err := probePublicFn(ctx); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Verified %s: %s, %s, 100%% traffic, scale-to-zero, public health/discovery/MCP\n", rev, commit, image)
	return err
}
