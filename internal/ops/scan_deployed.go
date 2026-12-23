package ops

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// CaptureRunner runs a command with optional stdout capture and custom env.
type CaptureRunner func(ctx context.Context, args []string, capture bool, env []string) (stdout, stderr string, rc int, err error)

func defaultCaptureRunner(ctx context.Context, args []string, capture bool, env []string) (stdout, stderr string, rc int, err error) {
	cctx, cancel := context.WithTimeout(ctx, CommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, args[0], args[1:]...) //nolint:gosec // fixed gcloud/trivy/mise argv
	cmd.Stdin = nil
	if len(env) > 0 {
		cmd.Env = env
	}
	if !capture {
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		err = cmd.Run()
		if err != nil {
			if ee, ok := errors.AsType[*exec.ExitError](err); ok {
				return "", "", ee.ExitCode(), nil
			}
			return "", "", 1, err
		}
		return "", "", 0, nil
	}
	var outBuf, errBuf strings.Builder
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err = cmd.Run()
	if err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			return outBuf.String(), errBuf.String(), ee.ExitCode(), nil
		}
		return outBuf.String(), errBuf.String(), 1, err
	}
	return outBuf.String(), errBuf.String(), 0, nil
}

// ExtractServingRevisions returns sorted unique revisions receiving traffic or carrying a public tag.
func ExtractServingRevisions(serviceData map[string]any) ([]string, error) {
	status, ok := serviceData["status"].(map[string]any)
	if !ok {
		return nil, errors.New("invalid traffic format in service description")
	}
	traffic, ok := status["traffic"].([]any)
	if !ok {
		return nil, errors.New("invalid traffic format in service description")
	}
	seen := map[string]struct{}{}
	for _, raw := range traffic {
		item, ok := raw.(map[string]any)
		if !ok {
			return nil, errors.New("invalid traffic entry in service description")
		}
		pctFloat, hasPct := item["percent"].(float64)
		pct := 0
		if hasPct {
			if pctFloat != float64(int(pctFloat)) || pctFloat < 0 || pctFloat > 100 {
				return nil, errors.New("invalid traffic percentage in service description")
			}
			pct = int(pctFloat)
		}
		tag, _ := item["tag"].(string)
		if pct > 0 || tag != "" {
			name, _ := item["revisionName"].(string)
			if name == "" {
				return nil, errors.New("serving traffic entry has no revision name")
			}
			seen[name] = struct{}{}
		}
	}
	if len(seen) == 0 {
		return nil, errors.New("no serving revision receiving traffic found")
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	slices.Sort(out)
	return out, nil
}

// BuildRevisionDescribeCommand builds gcloud argv to fetch one revision's immutable digest.
func BuildRevisionDescribeCommand(revision string, t DeploymentTarget) []string {
	return []string{
		"gcloud", "run", "revisions", "describe", revision,
		"--project", t.ProjectID, "--region", t.Region,
		"--format=value(status.imageDigest)", "--quiet",
	}
}

// BuildTrivyEvidenceCommand exports unsuppressed HIGH/CRITICAL vulnerability JSON evidence.
func BuildTrivyEvidenceCommand(digest, outputPath string) []string {
	return []string{
		"trivy", "image",
		"--config", "/dev/null",
		"--disable-telemetry",
		"--skip-version-check",
		"--platform", "linux/amd64",
		"--scanners", "vuln",
		"--severity", "HIGH,CRITICAL",
		"--ignorefile", "/dev/null",
		"--format", "json",
		"--output", outputPath,
		digest,
	}
}

func envWithout(base []string, dropKey string) []string {
	prefix := dropKey + "="
	out := make([]string, 0, len(base))
	for _, entry := range base {
		if !strings.HasPrefix(entry, prefix) {
			out = append(out, entry)
		}
	}
	return out
}

func scanSingleRevision(ctx context.Context, rev, outputDir string, t DeploymentTarget, trivyEnv []string, runner CaptureRunner) (digest string, gateFailed bool, err error) {
	if !IsValidRevisionName(rev, t.ServiceName) {
		return "", false, fmt.Errorf("revision name %q does not match service pattern %q", rev, t.ServiceName+"-*")
	}
	dOut, dErr, dRC, err := runner(ctx, BuildRevisionDescribeCommand(rev, t), true, nil)
	if err != nil {
		return "", false, err
	}
	if dRC != 0 {
		return "", false, fmt.Errorf("failed to describe revision %s: %s", rev, strings.TrimSpace(dErr))
	}
	digest = strings.TrimSpace(dOut)
	if _, err := ValidateImageReference(digest, t); err != nil {
		return "", false, fmt.Errorf("revision %s serves an unexpected image: %w", rev, err)
	}
	evidencePath := filepath.Join(outputDir, rev+".json")
	_, eErr, eRC, err := runner(ctx, BuildTrivyEvidenceCommand(digest, evidencePath), true, trivyEnv)
	if err != nil {
		return "", false, err
	}
	if eRC != 0 {
		return "", false, fmt.Errorf("failed to generate advisory evidence for %s: %s", digest, strings.TrimSpace(eErr))
	}
	_, _, gRC, err := runner(ctx, []string{"mise", "run", "check:image:digest", digest}, false, trivyEnv)
	if err != nil {
		return "", false, err
	}
	return digest, gRC != 0, nil
}

// ScanDeployedRevisions resolves, records, and scans every serving or tagged Cloud Run revision.
func ScanDeployedRevisions(ctx context.Context, t DeploymentTarget, outputDir string, runner CaptureRunner) error {
	if runner == nil {
		runner = defaultCaptureRunner
	}
	if err := os.MkdirAll(outputDir, 0o750); err != nil {
		return err
	}
	trivyEnv := envWithout(os.Environ(), "TRIVY_CONFIG")

	stdout, stderr, rc, err := runner(ctx, BuildServiceDescribeCommand(t, "json(status.traffic)", false), true, nil)
	if err != nil {
		return err
	}
	if rc != 0 {
		return fmt.Errorf("failed to describe service %s: %s", t.ServiceName, strings.TrimSpace(stderr))
	}
	if err := os.WriteFile(filepath.Join(outputDir, "service.json"), []byte(stdout), 0o600); err != nil {
		return err
	}
	var serviceData map[string]any
	if err := json.Unmarshal([]byte(stdout), &serviceData); err != nil {
		return fmt.Errorf("invalid JSON received from service describe: %w", err)
	}
	revisions, err := ExtractServingRevisions(serviceData)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outputDir, "revisions.txt"), []byte(strings.Join(revisions, "\n")+"\n"), 0o600); err != nil {
		return err
	}

	var digestLines []string
	gateFailed := false
	for _, rev := range revisions {
		digest, failed, err := scanSingleRevision(ctx, rev, outputDir, t, trivyEnv, runner)
		if err != nil {
			return err
		}
		digestLines = append(digestLines, rev+" "+digest)
		if err := os.WriteFile(filepath.Join(outputDir, "digests.txt"), []byte(strings.Join(digestLines, "\n")+"\n"), 0o600); err != nil {
			return err
		}
		if failed {
			gateFailed = true
		}
	}
	if gateFailed {
		return errors.New("one or more serving revisions failed check:image:digest")
	}
	return nil
}
