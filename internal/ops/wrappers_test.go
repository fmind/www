package ops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestOpsCLIWrappersWithFakeBinaries(t *testing.T) {
	binDir := t.TempDir()
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	writeExe := func(name, script string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(binDir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// Fake docker for runDocker success and failure.
	writeExe("docker", `if [ "$1" = "fail" ]; then echo "boom" >&2; exit 2; fi; echo "ok-docker"`)
	if out, err := runDocker(t.Context(), 5*time.Second, "version"); err != nil || !strings.Contains(out, "ok-docker") {
		t.Fatalf("runDocker success failed: %q %v", out, err)
	}
	if _, err := runDocker(t.Context(), 5*time.Second, "fail"); err == nil || !strings.Contains(err.Error(), "docker fail failed") {
		t.Errorf("runDocker fail = %v, want docker fail failed", err)
	}

	// Fake gcloud for DescribeService and RunAnalytics token error.
	target := DeploymentTarget{Region: "europe-west1", ProjectID: "www-fmind-dev", Repository: "app", ServiceName: "www"}
	writeExe("gcloud", `
case "$*" in
  *configurations*) echo "default" ;;
  *auth/impersonate*|*access_token_file*|*credential_file*) echo "(unset)" ;;
  *account*) echo "u@example.com" ;;
  *print-access-token*) echo "tok-fake" ;;
  *services\ describe*) echo '{"metadata":{"generation":1}}' ;;
  *) exit 1 ;;
esac
`)
	if doc, err := DescribeService(t.Context(), target); err != nil || doc.Metadata.Generation == nil {
		t.Fatalf("DescribeService fake gcloud failed: %+v %v", doc, err)
	}

	// Fake gh for CheckMainHead.
	commit := strings.Repeat("a", 40)
	writeExe("gh", `echo "`+commit+`"`)
	if err := CheckMainHead(t.Context(), func(k string) string {
		switch k {
		case "GITHUB_SHA":
			return commit
		case "GITHUB_REPOSITORY":
			return "fmind/www"
		default:
			return ""
		}
	}, nil); err != nil {
		t.Fatalf("CheckMainHead fake gh failed: %v", err)
	}

	// waitHealthWithDocker against healthy httptest server.
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer healthy.Close()
	if err := waitHealthWithDocker(t.Context(), healthy.URL, "c", 2*time.Second, func(context.Context, time.Duration, ...string) (string, error) {
		return "true\n", nil
	}); err != nil {
		t.Errorf("waitHealthWithDocker healthy failed: %v", err)
	}

	// verifyOneLockSource error branches: bad hex digest, mismatched hash, missing file.
	imgDir := t.TempDir()
	imgPath := filepath.Join(imgDir, "a.webp")
	if err := os.WriteFile(imgPath, []byte("not-a-webp"), 0o644); err != nil {
		t.Fatal(err)
	}
	imgRoot, err := os.OpenRoot(imgDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = imgRoot.Close() }()
	if err := verifyOneLockSource(imgRoot, imgDir, "a.webp", imgPath, lockEntry{SHA256: "bad"}, map[string]expectedTargetSpec{}); err == nil || !strings.Contains(err.Error(), "invalid source digest") {
		t.Errorf("invalid hex digest = %v, want invalid source digest", err)
	}
	wrongSum := sha256.Sum256([]byte("other"))
	if err := verifyOneLockSource(imgRoot, imgDir, "a.webp", imgPath, lockEntry{SHA256: hex.EncodeToString(wrongSum[:])}, map[string]expectedTargetSpec{}); err == nil || !strings.Contains(err.Error(), "source digest differs") {
		t.Errorf("digest mismatch = %v, want source digest differs", err)
	}
	realSum := sha256.Sum256([]byte("not-a-webp"))
	if err := verifyOneLockSource(imgRoot, imgDir, "a.webp", imgPath, lockEntry{SHA256: hex.EncodeToString(realSum[:])}, map[string]expectedTargetSpec{}); err == nil || !strings.Contains(err.Error(), "cannot identify image") {
		t.Errorf("invalid webp dimensions = %v, want cannot identify image", err)
	}

	// ScanDeployedRevisions: gcloud non-zero rc, bad JSON, and full happy path with gate failure=true.
	outDir := t.TempDir()
	if err := ScanDeployedRevisions(t.Context(), target, outDir, func(context.Context, []string, bool, []string) (string, string, int, error) {
		return "", "denied", 1, nil
	}, nil, nil); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Errorf("gcloud rc=1 = %v, want denied", err)
	}
	if err := ScanDeployedRevisions(t.Context(), target, outDir, func(context.Context, []string, bool, []string) (string, string, int, error) {
		return "{bad", "", 0, nil
	}, nil, nil); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Errorf("invalid JSON from gcloud = %v, want invalid JSON error", err)
	}
	digest := "sha256:" + strings.Repeat("e", 64)
	if err := ScanDeployedRevisions(t.Context(), target, outDir, func(_ context.Context, args []string, _ bool, _ []string) (string, string, int, error) {
		switch {
		case args[0] == "gcloud" && args[2] == "services":
			return mustJSON(map[string]any{"status": map[string]any{"traffic": []any{map[string]any{"revisionName": "www-1", "percent": 100}}}}), "", 0, nil
		case args[0] == "gcloud" && args[2] == "revisions":
			return target.ImageRepository() + "@" + digest + "\n", "", 0, nil
		case args[0] == "trivy" && slices.Contains(args, "--format"):
			return "{}", "", 0, nil
		case args[0] == "trivy":
			return "", "", 1, nil // gate failed
		default:
			return "", "", 1, nil
		}
	}, nil, nil); err == nil || !strings.Contains(err.Error(), "trivy image gate") {
		t.Errorf("expected trivy image gate failure error, got %v", err)
	}
	// RunAnalytics validates date/window before invoking gcloud.
	origPath := os.Getenv("PATH")
	t.Setenv("PATH", "")
	if err := RunAnalytics(t.Context(), 1, "bad-date", "UTC", nil); err == nil || !strings.Contains(err.Error(), "invalid end-date") {
		t.Errorf("RunAnalytics bad date = %v, want invalid end-date before gcloud", err)
	}
	t.Setenv("PATH", origPath)
	// verifyLockSources catches source listed in lock but missing from disk.
	if _, err := verifyLockSources(imgRoot, imgDir, lockDocument{Sources: map[string]lockEntry{"missing.webp": {}}}, map[string]string{}); err == nil || !strings.Contains(err.Error(), "missing source image") {
		t.Errorf("missing source on disk = %v, want missing source image", err)
	}
	// verifyLockTargets catches unexpected target on disk when lock is empty.
	if err := verifyLockTargets(imgRoot, imgDir, map[string]expectedTargetSpec{}, map[string]string{"extra-800.webp": filepath.Join(imgDir, "extra-800.webp")}); err == nil || !strings.Contains(err.Error(), "unexpected derivative target") {
		t.Errorf("extra target = %v, want unexpected derivative target", err)
	}
	// verifyLockTargets catches non-regular target file / bad digest.
	if err := verifyLockTargets(imgRoot, imgDir, map[string]expectedTargetSpec{"a.webp": {full: imgPath, w: 1, h: 1, digest: "00"}}, map[string]string{"a.webp": imgPath}); err == nil || !strings.Contains(err.Error(), "target digest differs") {
		t.Errorf("digest mismatch = %v, want target digest differs", err)
	}
	// VerifyDeployment with fake gcloud fails cleanly at VerifyService (invalid empty revision).
	if err := VerifyDeployment(t.Context(), func(k string) string {
		m := map[string]string{
			"REGION": "europe-west1", "PROJECT_ID": "www-fmind-dev", "REPOSITORY": "app",
			"SERVICE_NAME": "www", "IMAGE_REF": target.ImageRepository() + "@" + digest, "GITHUB_SHA": commit,
		}
		return m[k]
	}, nil); err == nil || !strings.Contains(err.Error(), "not ready") {
		t.Errorf("VerifyDeployment incomplete doc = %v, want not ready", err)
	}
	// ScanDeployedRevisions: invalid revision name and trivy rc=1.
	if err := ScanDeployedRevisions(t.Context(), target, outDir, func(_ context.Context, args []string, _ bool, _ []string) (string, string, int, error) {
		if args[0] == "gcloud" && args[2] == "services" {
			return mustJSON(map[string]any{"status": map[string]any{"traffic": []any{map[string]any{"revisionName": "evil-1", "percent": 100}}}}), "", 0, nil
		}
		return "", "", 0, nil
	}, nil, nil); err == nil || !strings.Contains(err.Error(), "does not match service pattern") {
		t.Errorf("invalid revision name = %v, want service pattern error", err)
	}
	if err := ScanDeployedRevisions(t.Context(), target, outDir, func(_ context.Context, args []string, _ bool, _ []string) (string, string, int, error) {
		switch {
		case args[0] == "gcloud" && args[2] == "services":
			return mustJSON(map[string]any{"status": map[string]any{"traffic": []any{map[string]any{"revisionName": "www-1", "percent": 100}}}}), "", 0, nil
		case args[0] == "gcloud" && args[2] == "revisions":
			return target.ImageRepository() + "@" + digest + "\n", "", 0, nil
		case args[0] == "trivy":
			return "", "trivy failed", 1, nil
		default:
			return "", "", 0, nil
		}
	}, nil, nil); err == nil || !strings.Contains(err.Error(), "trivy failed") {
		t.Errorf("trivy rc=1 = %v, want trivy failed", err)
	}
	// SmokeImage with fake docker runner failing at container run.
	archive := filepath.Join(t.TempDir(), "www.tar")
	if err := os.WriteFile(archive, []byte("tar"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("IMAGE_PLATFORM", "linux/arm64")
	if err := SmokeImage(t.Context(), archive); err == nil || !strings.Contains(err.Error(), "loaded image reference") {
		t.Errorf("SmokeImage fake docker = %v, want loaded image reference error", err)
	}
	// captureRunnerWithWriters with capture enabled.
	if _, _, rc, err := captureRunnerWithWriters(io.Discard, io.Discard)(t.Context(), []string{"true"}, true, []string{"FOO=bar"}); err != nil || rc != 0 {
		t.Errorf("captureRunnerWithWriters capture=true failed: %d %v", rc, err)
	}
	// Additional pure helper edge cases.
	if IsValidRevisionName("www-UPPER", "www") || IsValidRevisionName("www-", "www") {
		t.Error("invalid revision names must be rejected")
	}
	if _, _, _, err := loadExistingEditionState(imgRoot, "2099-01-01"); err != nil {
		t.Errorf("missing edition should return empty state: %v", err)
	}
	if _, err := resolveLocalArchiveImageID(t.Context(), "", nil, func(string) string { return "" }); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("missing default archive = %v, want missing error", err)
	}
	if err := ParseConfiguredUser(`"65532:root"`); err == nil || !strings.Contains(err.Error(), "65532:65532") {
		t.Errorf("non-numeric gid = %v, want 65532:65532 error", err)
	}
	if _, err := ParsePublishedPort("127.0.0.1:0"); err == nil || !strings.Contains(err.Error(), "between 1 and 65535") {
		t.Errorf("port 0 = %v, want range error", err)
	}
	if err := ProbeMCP(t.Context(), healthy.URL, 2*time.Second); err == nil || !strings.Contains(err.Error(), "www server") {
		t.Errorf("ProbeMCP non-MCP JSON = %v, want www server error", err)
	}

	// Non-typo typos failure (e.g. broken .typos.toml) preserves stderr and wraps *exec.ExitError.
	writeExe("typos", `echo "error: failed to parse .typos.toml" >&2; exit 1`)
	typoErr := checkNewsTypos(t.Context(), filepath.Join(t.TempDir(), "draft.md"))
	_, hasExitErr := errors.AsType[*exec.ExitError](typoErr)
	if typoErr == nil || !strings.Contains(typoErr.Error(), "failed to parse .typos.toml") || !hasExitErr {
		t.Errorf("checkNewsTypos stderr/wrap mismatch: err=%v hasExitErr=%t", typoErr, hasExitErr)
	}

	// Remote deploy smoke gate pins linux/amd64 even when IMAGE_PLATFORM is linux/arm64.
	t.Setenv("IMAGE_PLATFORM", "linux/arm64")
	var pullArgs []string
	smokeErr := smokeImageWithDeps(
		t.Context(),
		"europe-west1-docker.pkg.dev/www-fmind-dev/app/www-fmind-dev@sha256:"+strings.Repeat("a", 64),
		platformEnv("linux/amd64", os.Getenv),
		func(_ context.Context, _ time.Duration, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "pull" {
				pullArgs = slices.Clone(args)
				return "", errors.New("stop after pull")
			}
			return "", nil
		},
		nil,
	)
	if smokeErr == nil || !strings.Contains(smokeErr.Error(), "stop after pull") {
		t.Errorf("unexpected smokeImageWithDeps error: %v", smokeErr)
	}
	if !slices.Contains(pullArgs, "--platform") || !slices.Contains(pullArgs, "linux/amd64") || slices.Contains(pullArgs, "linux/arm64") {
		t.Errorf("expected remote deploy smoke pull pinned to linux/amd64, got %v", pullArgs)
	}
}

func TestCheckImagesStemCollisionAndGateParity(t *testing.T) {
	t.Parallel()
	// Case-insensitive source stem collision in the same article directory fails.
	imgRoot := t.TempDir()
	artDir := filepath.Join(imgRoot, "demo-article")
	if err := os.MkdirAll(artDir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Cover.png", "cover.webp"} {
		if err := os.WriteFile(filepath.Join(artDir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := scanArticleImageTree(imgRoot); err == nil || !strings.Contains(err.Error(), "stem collision") {
		t.Fatalf("expected case-insensitive stem collision error, got %v", err)
	}

	// BuildTrivyImageGateCommand matches the exact trivy_image_gate tokens in mise.toml.
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	miseBytes, err := os.ReadFile(filepath.Join(root, DefaultMiseConfigPath))
	if err != nil {
		t.Fatalf("read mise.toml: %v", err)
	}
	rawGate := ""
	for line := range strings.SplitSeq(string(miseBytes), "\n") {
		if after, ok := strings.CutPrefix(strings.TrimSpace(line), "trivy_image_gate = "); ok {
			unq, uerr := strconv.Unquote(strings.TrimSpace(after))
			if uerr != nil {
				t.Fatalf("unquote trivy_image_gate %q: %v", after, uerr)
			}
			rawGate = unq
			break
		}
	}
	if rawGate == "" {
		t.Fatal("trivy_image_gate not found in mise.toml")
	}
	wantTokens := strings.Fields(rawGate)
	for i, tok := range wantTokens {
		if tok == "''" {
			wantTokens[i] = ""
		}
	}
	gateCmd := BuildTrivyImageGateCommand("europe-west1-docker.pkg.dev/www-fmind-dev/app/www-fmind-dev@sha256:" + strings.Repeat("a", 64))
	if !slices.Equal(gateCmd[4:len(gateCmd)-1], wantTokens) {
		t.Errorf("BuildTrivyImageGateCommand flags = %q, want exact mise.toml trivy_image_gate tokens %q", gateCmd[4:len(gateCmd)-1], wantTokens)
	}

	// checkRollbackRevisionScalingAnnotations allows any positive maxScale while keeping minScale/CPU strict.
	if err := checkRollbackRevisionScalingAnnotations(map[string]string{
		"autoscaling.knative.dev/minScale":  "0",
		"autoscaling.knative.dev/maxScale":  "3",
		"run.googleapis.com/cpu-throttling": "true",
	}); err != nil {
		t.Errorf("expected positive maxScale=3 to be allowed on rollback: %v", err)
	}
	for _, bad := range []map[string]string{
		{"autoscaling.knative.dev/minScale": "1", "autoscaling.knative.dev/maxScale": "5", "run.googleapis.com/cpu-throttling": "true"},
		{"autoscaling.knative.dev/minScale": "0", "autoscaling.knative.dev/maxScale": "5", "run.googleapis.com/cpu-throttling": "false"},
		{"autoscaling.knative.dev/minScale": "0", "autoscaling.knative.dev/maxScale": "0", "run.googleapis.com/cpu-throttling": "true"},
		{"autoscaling.knative.dev/minScale": "0", "run.googleapis.com/cpu-throttling": "true"},
	} {
		if err := checkRollbackRevisionScalingAnnotations(bad); err == nil {
			t.Errorf("expected rollback scaling check to reject %+v", bad)
		}
	}
}
