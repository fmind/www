package ops

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fmind/www/internal/site"
)

const (
	// CommitLabel stamps the revision commit SHA for release verification.
	CommitLabel = "commit-sha"
	// MaxProbeBytes caps verification response bodies at 1 MiB.
	MaxProbeBytes = 1_048_576
	// CommandTimeout caps individual gcloud/mise commands during rollout.
	CommandTimeout = 600 * time.Second
	// TimeoutExit matches GNU coreutils timeout exit code.
	TimeoutExit = 124
)

var (
	digestPattern      = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	commitPattern      = regexp.MustCompile(`^[0-9a-f]{40}$`)
	configValuePattern = regexp.MustCompile(`^[a-z][a-z0-9-]*[a-z0-9]$`)
	repoPattern        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	configNames        = []string{"REGION", "PROJECT_ID", "REPOSITORY", "SERVICE_NAME"}
	// ProbePaths lists the public verification endpoints.
	ProbePaths = []string{"/health", "/api/profile", "/.well-known/mcp/server-card.json"}
)

// CloudRunCondition captures a Knative/Cloud Run readiness condition.
type CloudRunCondition struct {
	Type   string `json:"type"`
	Status string `json:"status"`
}

// CloudRunContainer captures one container image reference.
type CloudRunContainer struct {
	Image string `json:"image"`
}

// CloudRunObjectMeta captures metadata fields checked against the runtime contract.
type CloudRunObjectMeta struct {
	Generation  *int64            `json:"generation"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
}

// CloudRunTemplateSpec captures container specs inside a service revision template.
type CloudRunTemplateSpec struct {
	Containers []CloudRunContainer `json:"containers"`
}

// CloudRunTemplate captures a Cloud Run service template.
type CloudRunTemplate struct {
	Metadata CloudRunObjectMeta   `json:"metadata"`
	Spec     CloudRunTemplateSpec `json:"spec"`
}

// CloudRunServiceSpec captures the Cloud Run service spec subset we inspect.
type CloudRunServiceSpec struct {
	Template CloudRunTemplate `json:"template"`
}

// CloudRunTrafficTarget captures one status.traffic entry.
type CloudRunTrafficTarget struct {
	RevisionName string `json:"revisionName"`
	Percent      int    `json:"percent"`
	Tag          string `json:"tag"`
	URL          string `json:"url"`
}

// CloudRunServiceStatus captures the Cloud Run service status subset we inspect.
type CloudRunServiceStatus struct {
	LatestReadyRevisionName   string                  `json:"latestReadyRevisionName"`
	LatestCreatedRevisionName string                  `json:"latestCreatedRevisionName"`
	ObservedGeneration        *int64                  `json:"observedGeneration"`
	Conditions                []CloudRunCondition     `json:"conditions"`
	Traffic                   []CloudRunTrafficTarget `json:"traffic"`
}

// CloudRunService captures the typed JSON returned by `gcloud run services describe --format=json`.
type CloudRunService struct {
	Metadata CloudRunObjectMeta    `json:"metadata"`
	Spec     CloudRunServiceSpec   `json:"spec"`
	Status   CloudRunServiceStatus `json:"status"`
}

// CloudRunRevisionStatus captures a revision's readiness and resolved image digest.
type CloudRunRevisionStatus struct {
	Conditions  []CloudRunCondition `json:"conditions"`
	ImageDigest string              `json:"imageDigest"`
}

// CloudRunRevision captures the typed JSON returned by `gcloud run revisions describe --format=json`.
type CloudRunRevision struct {
	Metadata CloudRunObjectMeta     `json:"metadata"`
	Spec     CloudRunTemplateSpec   `json:"spec"`
	Status   CloudRunRevisionStatus `json:"status"`
}

// DeploymentTarget holds Cloud Run and Artifact Registry coordinates.
type DeploymentTarget struct {
	Region      string
	ProjectID   string
	Repository  string
	ServiceName string
}

// TargetFromEnv reads and validates REGION, PROJECT_ID, REPOSITORY, and SERVICE_NAME.
func TargetFromEnv(getenv func(string) string) (DeploymentTarget, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	t := DeploymentTarget{
		Region:      getenv("REGION"),
		ProjectID:   getenv("PROJECT_ID"),
		Repository:  getenv("REPOSITORY"),
		ServiceName: getenv("SERVICE_NAME"),
	}
	if err := t.Validate(); err != nil {
		return DeploymentTarget{}, err
	}
	return t, nil
}

// Validate checks every coordinate matches the Cloud Run naming contract.
func (t DeploymentTarget) Validate() error {
	vals := []string{t.Region, t.ProjectID, t.Repository, t.ServiceName}
	for i, v := range vals {
		if !configValuePattern.MatchString(v) {
			return fmt.Errorf("%s is missing or invalid", configNames[i])
		}
	}
	return nil
}

// ImageRepository returns the full Artifact Registry image repository path.
func (t DeploymentTarget) ImageRepository() string {
	return fmt.Sprintf("%s-docker.pkg.dev/%s/%s/%s", t.Region, t.ProjectID, t.Repository, t.ServiceName)
}

// ValidateImageReference accepts only an immutable sha256 digest in this service's repository.
func ValidateImageReference(imageRef string, t DeploymentTarget) (string, error) {
	repo, digest, ok := strings.Cut(imageRef, "@")
	if !ok || strings.Contains(digest, "@") || repo != t.ImageRepository() || !digestPattern.MatchString(digest) {
		return "", fmt.Errorf("image must match %s@sha256:<64 lowercase hex>", t.ImageRepository())
	}
	return imageRef, nil
}

// ValidateCommit accepts only a full lowercase 40-char Git commit SHA.
func ValidateCommit(commit string) (string, error) {
	if !commitPattern.MatchString(commit) {
		return "", errors.New("commit must be a full 40-character lowercase SHA")
	}
	return commit, nil
}

// IsValidRevisionName checks Cloud Run `<service>-<suffix>` naming.
func IsValidRevisionName(revision, serviceName string) bool {
	pat, err := regexp.Compile(`^` + regexp.QuoteMeta(serviceName) + `-[a-z0-9-]+$`)
	if err != nil {
		return false
	}
	return pat.MatchString(revision)
}

// BuildServiceDescribeCommand builds a fixed read-only gcloud describe argv.
func BuildServiceDescribeCommand(t DeploymentTarget, formatSpec string, includeBilling bool) []string {
	if formatSpec == "" {
		formatSpec = "json"
	}
	args := []string{"gcloud", "run", "services", "describe", t.ServiceName, "--project", t.ProjectID}
	if includeBilling {
		args = append(args, "--billing-project", t.ProjectID)
	}
	return append(args, "--region", t.Region, "--format="+formatSpec, "--quiet")
}

// BuildRevisionJSONDescribeCommand builds a fixed read-only gcloud revision JSON describe argv.
func BuildRevisionJSONDescribeCommand(revision string, t DeploymentTarget) []string {
	return []string{
		"gcloud", "run", "revisions", "describe", revision,
		"--project", t.ProjectID, "--billing-project", t.ProjectID,
		"--region", t.Region, "--format=json", "--quiet",
	}
}

// BuildGateCommands returns the digest gates CI runs before deployment.
func BuildGateCommands(imageRef string) [][]string {
	return [][]string{
		{"mise", "run", "check:image:digest", imageRef},
		{"mise", "run", "test:image", imageRef},
	}
}

// BuildDeployCommands returns create-candidate, promote, and remove-tag gcloud commands.
func BuildDeployCommands(imageRef, commit string, t DeploymentTarget, revisionSuffix string) ([][]string, error) {
	if _, err := ValidateImageReference(imageRef, t); err != nil {
		return nil, err
	}
	if _, err := ValidateCommit(commit); err != nil {
		return nil, err
	}
	revision := t.ServiceName + "-" + revisionSuffix
	if !configValuePattern.MatchString(revisionSuffix) || len(revision) > 63 {
		return nil, errors.New("revision suffix must produce a valid revision name of at most 63 characters")
	}
	scope := []string{
		t.ServiceName,
		"--project", t.ProjectID,
		"--billing-project", t.ProjectID,
		"--region", t.Region,
	}
	create := append([]string{"gcloud", "run", "services", "update"}, scope...)
	create = append(create,
		"--image", imageRef,
		"--update-labels="+CommitLabel+"="+commit,
		"--revision-suffix="+revisionSuffix,
		"--no-traffic",
		"--tag="+revisionSuffix,
		"--quiet",
	)
	promote := append([]string{"gcloud", "run", "services", "update-traffic"}, scope...)
	promote = append(promote, "--to-revisions="+revision+"=100", "--remove-tags="+revisionSuffix, "--quiet")
	cleanup := append([]string{"gcloud", "run", "services", "update-traffic"}, scope...)
	cleanup = append(cleanup, "--remove-tags="+revisionSuffix, "--quiet")
	return [][]string{create, promote, cleanup}, nil
}

// BuildRollbackCommand builds the gcloud command shifting 100% traffic to an existing revision.
func BuildRollbackCommand(revision string, t DeploymentTarget) ([]string, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	if !IsValidRevisionName(revision, t.ServiceName) {
		return nil, fmt.Errorf("revision name %q does not match service pattern %q", revision, t.ServiceName+"-*")
	}
	return []string{
		"gcloud", "run", "services", "update-traffic", t.ServiceName,
		"--project", t.ProjectID, "--billing-project", t.ProjectID, "--region", t.Region,
		"--to-revisions=" + revision + "=100", "--quiet",
	}, nil
}

// CmdRunner abstracts subprocess execution for unit testing.
type CmdRunner func(ctx context.Context, args []string) int

func defaultCmdRunner(ctx context.Context, args []string) int {
	cctx, cancel := context.WithTimeout(ctx, CommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, args[0], args[1:]...) //nolint:gosec // validated argv only
	cmd.Stdin = nil
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err := cmd.Run()
	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		fmt.Fprintf(os.Stderr, "deploy: %s timed out after %s\n", strings.Join(args[:min(4, len(args))], " "), CommandTimeout)
		return TimeoutExit
	}
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			return exitErr.ExitCode()
		}
		return 1
	}
	return 0
}

// CheckMainHead confirms GITHUB_SHA is still the head of main.
func CheckMainHead(ctx context.Context, getenv func(string) string, out io.Writer) error {
	return checkMainHeadWithRunner(ctx, getenv, out, func(cctx context.Context, args []string) ([]byte, error) {
		return exec.CommandContext(cctx, args[0], args[1:]...).Output() //nolint:gosec // validated repo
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

func currentServingRevision(svc *CloudRunService) string {
	if svc == nil {
		return ""
	}
	var winner string
	total := 0
	for _, t := range svc.Status.Traffic {
		total += t.Percent
		if t.Percent == 100 {
			winner = t.RevisionName
		}
	}
	if total == 100 {
		return winner
	}
	return ""
}

// Deploy runs gates, creates a no-traffic candidate, verifies it, promotes it, and verifies production.
func Deploy(ctx context.Context, imageRef, commit string, target DeploymentTarget, runner CmdRunner, stderr io.Writer) error {
	return deployWithDeps(ctx, imageRef, commit, target, runner, DescribeService, Probe, ProbePublicOrigin, stderr)
}

func deployWithDeps(
	ctx context.Context,
	imageRef, commit string,
	target DeploymentTarget,
	runner CmdRunner,
	describeFn func(context.Context, DeploymentTarget) (*CloudRunService, error),
	probeFn func(context.Context, string, time.Duration) error,
	probePublicFn func(context.Context) error,
	stderr io.Writer,
) error {
	if runner == nil {
		runner = defaultCmdRunner
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	suffix := "manual-" + hex.EncodeToString(rnd[:])
	commands, err := BuildDeployCommands(imageRef, commit, target, suffix)
	if err != nil {
		return err
	}
	for _, gate := range BuildGateCommands(imageRef) {
		if rc := runner(ctx, gate); rc != 0 {
			return fmt.Errorf("image gate %s failed (exit %d); nothing was deployed", gate[2], rc)
		}
	}
	var priorRev string
	if describeFn != nil {
		if prevSvc, prevErr := describeFn(ctx, target); prevErr == nil {
			priorRev = currentServingRevision(prevSvc)
		}
	}
	runCleanup := func() int {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
		defer cancel()
		return runner(cleanCtx, commands[2])
	}
	expectedRevision := target.ServiceName + "-" + suffix
	if rc := runner(ctx, commands[0]); rc != 0 {
		_ = runCleanup()
		return fmt.Errorf("candidate deploy failed (exit %d)", rc)
	}
	if err := verifyCandidateLive(ctx, target, imageRef, commit, expectedRevision, suffix, describeFn, probeFn); err != nil {
		if rrc := runCleanup(); rrc != 0 {
			_, _ = fmt.Fprintf(stderr, "removing tag %s failed; remove it manually\n", suffix)
		}
		return fmt.Errorf("candidate verification failed: %w; traffic was not promoted", err)
	}
	if rc := runner(ctx, commands[1]); rc != 0 {
		if rrc := runCleanup(); rrc != 0 {
			_, _ = fmt.Fprintf(stderr, "removing tag %s failed; remove it manually\n", suffix)
		}
		return fmt.Errorf("traffic promotion failed (exit %d)", rc)
	}
	desc, err := describeFn(ctx, target)
	if err != nil {
		return fmt.Errorf("promoted verification describe failed: %w", err)
	}
	rev, err := VerifyService(desc, imageRef, commit)
	if err != nil {
		return fmt.Errorf("promoted release invalid: %w", err)
	}
	if rev != expectedRevision {
		return fmt.Errorf("promoted release replaced: got %q, want %q", rev, expectedRevision)
	}
	if err := probePublicFn(ctx); err != nil {
		if priorRev != "" && priorRev != expectedRevision {
			return fmt.Errorf("%w (rollback with: mise run rollback %s)", err, priorRev)
		}
		return err
	}
	return nil
}

// Rollback shifts 100% traffic directly to an existing ready revision without HEAD build/Trivy gates.
func Rollback(ctx context.Context, revision string, target DeploymentTarget, runner CmdRunner, out io.Writer) error {
	return rollbackWithDeps(ctx, revision, target, runner, DescribeRevision, DescribeService, ProbePublicOrigin, out)
}

func rollbackWithDeps(
	ctx context.Context,
	revision string,
	target DeploymentTarget,
	runner CmdRunner,
	describeRevFn func(context.Context, string, DeploymentTarget) (*CloudRunRevision, error),
	describeSvcFn func(context.Context, DeploymentTarget) (*CloudRunService, error),
	probePublicFn func(context.Context) error,
	out io.Writer,
) error {
	if runner == nil {
		runner = defaultCmdRunner
	}
	if out == nil {
		out = os.Stdout
	}
	cmd, err := BuildRollbackCommand(revision, target)
	if err != nil {
		return err
	}
	revDoc, err := describeRevFn(ctx, revision, target)
	if err != nil {
		return err
	}
	if !hasReadyCondition(revDoc.Status.Conditions) {
		return fmt.Errorf("revision %s is not ready", revision)
	}
	if len(revDoc.Spec.Containers) == 0 {
		return fmt.Errorf("revision %s has no container", revision)
	}
	image := revDoc.Spec.Containers[0].Image
	if _, err := ValidateImageReference(image, target); err != nil {
		image = revDoc.Status.ImageDigest
		if _, err := ValidateImageReference(image, target); err != nil {
			return fmt.Errorf("revision %s image is invalid: %w", revision, err)
		}
	}
	if err := checkRevisionScalingAnnotations(revDoc.Metadata.Annotations); err != nil {
		return err
	}
	if rc := runner(ctx, cmd); rc != 0 {
		return fmt.Errorf("traffic rollback to %s failed (exit %d)", revision, rc)
	}
	svc, err := describeSvcFn(ctx, target)
	if err != nil {
		return fmt.Errorf("rollback verification describe failed: %w", err)
	}
	if err := VerifyServingRevision(svc, revision, image); err != nil {
		return fmt.Errorf("rollback verification failed: %w", err)
	}
	if err := probePublicFn(ctx); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Rolled back %s to %s (%s, 100%% traffic, public health/discovery/MCP)\n", target.ServiceName, revision, image)
	return err
}

func verifyCandidateLive(
	ctx context.Context,
	target DeploymentTarget,
	image, commit, expectedRev, tag string,
	describeFn func(context.Context, DeploymentTarget) (*CloudRunService, error),
	probeFn func(context.Context, string, time.Duration) error,
) error {
	desc, err := describeFn(ctx, target)
	if err != nil {
		return err
	}
	rev, url, err := VerifyCandidate(desc, image, commit, tag, target.ServiceName)
	if err != nil {
		return err
	}
	if rev != expectedRev {
		return errors.New("candidate revision was replaced by another deployment")
	}
	return probeFn(ctx, url, 65*time.Second)
}

// DescribeService runs read-only `gcloud run services describe` and parses typed JSON.
func DescribeService(ctx context.Context, t DeploymentTarget) (*CloudRunService, error) {
	return describeServiceWithRunner(ctx, t, func(cctx context.Context, args []string) ([]byte, error) {
		return exec.CommandContext(cctx, args[0], args[1:]...).Output() //nolint:gosec // validated argv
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
		return exec.CommandContext(cctx, args[0], args[1:]...).Output() //nolint:gosec // validated argv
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
func VerifyServingRevision(service *CloudRunService, revision, _ string) error {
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+p, nil)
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
