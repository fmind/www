package ops

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// CaptureRunner runs a command with optional stdout capture and custom env.
type CaptureRunner func(ctx context.Context, args []string, capture bool, env []string) (stdout, stderr string, rc int, err error)

func captureRunnerWithWriters(stdout, stderr io.Writer) CaptureRunner {
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	return func(ctx context.Context, args []string, capture bool, env []string) (outStr, errStr string, rc int, err error) {
		spec := execSpec{
			name:    args[0],
			args:    args[1:],
			env:     env,
			timeout: CommandTimeout,
		}
		if !capture {
			spec.stdout = stdout
			spec.stderr = stderr
		}
		res, err := runExec(ctx, spec)
		if err != nil {
			if _, ok := errors.AsType[*exec.ExitError](err); ok {
				return string(res.stdout), string(res.stderr), res.exitCode, nil
			}
			return string(res.stdout), string(res.stderr), res.exitCode, err
		}
		return string(res.stdout), string(res.stderr), 0, nil
	}
}

func defaultCaptureRunner(ctx context.Context, args []string, capture bool, env []string) (stdout, stderr string, rc int, err error) {
	return captureRunnerWithWriters(os.Stdout, os.Stderr)(ctx, args, capture, env)
}

// ExtractServingRevisions returns sorted unique revisions receiving traffic or carrying a public tag.
func ExtractServingRevisions(serviceData *CloudRunService) ([]string, error) {
	if serviceData == nil || serviceData.Status.Traffic == nil {
		return nil, errors.New("invalid traffic format in service description")
	}
	seen := map[string]struct{}{}
	for _, item := range serviceData.Status.Traffic {
		if item.Percent < 0 || item.Percent > 100 {
			return nil, errors.New("invalid traffic percentage in service description")
		}
		if item.Percent > 0 || item.Tag != "" {
			if item.RevisionName == "" {
				return nil, errors.New("serving traffic entry has no revision name")
			}
			seen[item.RevisionName] = struct{}{}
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

func scanSingleRevision(ctx context.Context, rev, outputDir string, t DeploymentTarget, runner CaptureRunner) (digest string, gateFailed bool, err error) {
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
	_, eErr, eRC, err := runner(ctx, BuildTrivyEvidenceCommand(digest, evidencePath), true, nil)
	if err != nil {
		return "", false, err
	}
	if eRC != 0 {
		return "", false, fmt.Errorf("failed to generate advisory evidence for %s: %s", digest, strings.TrimSpace(eErr))
	}
	_, _, gRC, err := runner(ctx, []string{"mise", "run", "check:image:digest", digest}, false, nil)
	if err != nil {
		return "", false, err
	}
	return digest, gRC != 0, nil
}

// ScanDeployedRevisions resolves, records, and scans every serving or tagged Cloud Run revision.
func ScanDeployedRevisions(ctx context.Context, t DeploymentTarget, outputDir string, runner CaptureRunner, outW, errW io.Writer) error {
	if runner == nil {
		runner = captureRunnerWithWriters(outW, errW)
	}
	if err := os.MkdirAll(outputDir, 0o750); err != nil {
		return err
	}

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
	var serviceData CloudRunService
	if err := json.Unmarshal([]byte(stdout), &serviceData); err != nil {
		return fmt.Errorf("invalid JSON received from service describe: %w", err)
	}
	revisions, err := ExtractServingRevisions(&serviceData)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outputDir, "revisions.txt"), []byte(strings.Join(revisions, "\n")+"\n"), 0o600); err != nil {
		return err
	}

	var digestLines []string
	gateFailed := false
	for _, rev := range revisions {
		digest, failed, err := scanSingleRevision(ctx, rev, outputDir, t, runner)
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
