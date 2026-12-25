package ops

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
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

// BuildTrivyImageGateCommand builds the direct Trivy HIGH/CRITICAL vuln+secret gate argv matching mise.toml trivy_image_gate.
func BuildTrivyImageGateCommand(imageRef string) []string {
	return []string{
		"trivy", "image",
		"--platform", "linux/amd64",
		"--config", "trivy.yaml",
		"--skip-dirs", "",
		"--severity", "HIGH,CRITICAL",
		"--scanners", "vuln,secret",
		imageRef,
	}
}

// BuildGateCommands returns the external digest gates CI runs before deployment.
func BuildGateCommands(imageRef string) [][]string {
	return [][]string{
		BuildTrivyImageGateCommand(imageRef),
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

func streamCmdRunner(stdout, stderr io.Writer) CmdRunner {
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	return func(ctx context.Context, args []string) int {
		res, err := runExec(ctx, execSpec{
			name:    args[0],
			args:    args[1:],
			stdout:  stdout,
			stderr:  stderr,
			timeout: CommandTimeout,
		})
		if res.timedOut {
			_, _ = fmt.Fprintf(stderr, "deploy: %s timed out after %s\n", strings.Join(args[:min(4, len(args))], " "), CommandTimeout)
			return TimeoutExit
		}
		if err != nil {
			return res.exitCode
		}
		return 0
	}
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
	amd64Smoke := func(cctx context.Context, ref string) error {
		return smokeImageForPlatform(cctx, ref, "linux/amd64")
	}
	return deployWithDeps(ctx, imageRef, commit, target, runner, amd64Smoke, DescribeService, Probe, ProbePublicOrigin, stderr)
}

func runDeployGates(ctx context.Context, imageRef string, runner CmdRunner, smokeFn func(context.Context, string) error) error {
	for _, gate := range BuildGateCommands(imageRef) {
		if rc := runner(ctx, gate); rc != 0 {
			label := strings.Join(gate[:min(2, len(gate))], " ")
			return fmt.Errorf("image gate %s failed (exit %d); nothing was deployed", label, rc)
		}
	}
	if smokeFn != nil {
		if err := smokeFn(ctx, imageRef); err != nil {
			return fmt.Errorf("image gate test:image failed: %w; nothing was deployed", err)
		}
	}
	return nil
}

func deployWithDeps(
	ctx context.Context,
	imageRef, commit string,
	target DeploymentTarget,
	runner CmdRunner,
	smokeFn func(context.Context, string) error,
	describeFn func(context.Context, DeploymentTarget) (*CloudRunService, error),
	probeFn func(context.Context, string, time.Duration) error,
	probePublicFn func(context.Context) error,
	stderr io.Writer,
) error {
	if stderr == nil {
		stderr = os.Stderr
	}
	if runner == nil {
		runner = streamCmdRunner(os.Stdout, stderr)
	}
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	prefix := "manual-"
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		prefix = "ci-"
	}
	suffix := prefix + hex.EncodeToString(rnd[:])
	commands, err := BuildDeployCommands(imageRef, commit, target, suffix)
	if err != nil {
		return err
	}
	if err := runDeployGates(ctx, imageRef, runner, smokeFn); err != nil {
		return err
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
	if out == nil {
		out = os.Stdout
	}
	if runner == nil {
		runner = streamCmdRunner(out, os.Stderr)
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
	if err := checkRollbackRevisionScalingAnnotations(revDoc.Metadata.Annotations); err != nil {
		return err
	}
	if rc := runner(ctx, cmd); rc != 0 {
		return fmt.Errorf("traffic rollback to %s failed (exit %d)", revision, rc)
	}
	svc, err := describeSvcFn(ctx, target)
	if err != nil {
		return fmt.Errorf("rollback verification describe failed: %w", err)
	}
	if err := VerifyServingRevision(svc, revision); err != nil {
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
