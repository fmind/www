package ops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	if _, err := runDocker(t.Context(), 5*time.Second, "fail"); err == nil {
		t.Error("runDocker fail expected error")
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
	if doc, err := DescribeService(t.Context(), target); err != nil || doc["metadata"] == nil {
		t.Fatalf("DescribeService fake gcloud failed: %v %v", doc, err)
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
	}); err != nil {
		t.Fatalf("CheckMainHead fake gh failed: %v", err)
	}

	// resolveDiffBase with GITHUB_BASE_REF and empty base.
	if base := resolveDiffBase(t.Context(), "HEAD"); base != "HEAD" {
		t.Errorf("resolveDiffBase(HEAD) = %q", base)
	}
	t.Setenv("GITHUB_BASE_REF", "main")
	if base := resolveDiffBase(t.Context(), ""); base != "origin/main" {
		t.Errorf("resolveDiffBase(GITHUB_BASE_REF=main) = %q, want origin/main", base)
	}
	t.Setenv("GITHUB_BASE_REF", "")
	if base := resolveDiffBase(t.Context(), ""); base != "origin/main" && base != "HEAD" {
		t.Errorf("resolveDiffBase('') = %q", base)
	}

	// waitHealth exported wrapper against healthy httptest server.
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer healthy.Close()
	if err := waitHealth(t.Context(), healthy.URL, "c", 2*time.Second); err != nil {
		t.Errorf("waitHealth healthy failed: %v", err)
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
	if err := verifyOneLockSource(imgRoot, imgDir, "a.webp", imgPath, lockEntry{SHA256: "bad"}, map[string]expectedTargetSpec{}); err == nil {
		t.Error("invalid hex digest should fail")
	}
	wrongSum := sha256.Sum256([]byte("other"))
	if err := verifyOneLockSource(imgRoot, imgDir, "a.webp", imgPath, lockEntry{SHA256: hex.EncodeToString(wrongSum[:])}, map[string]expectedTargetSpec{}); err == nil {
		t.Error("digest mismatch should fail")
	}
	realSum := sha256.Sum256([]byte("not-a-webp"))
	if err := verifyOneLockSource(imgRoot, imgDir, "a.webp", imgPath, lockEntry{SHA256: hex.EncodeToString(realSum[:])}, map[string]expectedTargetSpec{}); err == nil {
		t.Error("invalid webp dimensions should fail")
	}

	// ScanDeployedRevisions: gcloud non-zero rc, bad JSON, and full happy path with gate failure=true.
	outDir := t.TempDir()
	if err := ScanDeployedRevisions(t.Context(), target, outDir, func(context.Context, []string, bool, []string) (string, string, int, error) {
		return "", "denied", 1, nil
	}); err == nil {
		t.Error("gcloud rc=1 should fail")
	}
	if err := ScanDeployedRevisions(t.Context(), target, outDir, func(context.Context, []string, bool, []string) (string, string, int, error) {
		return "{bad", "", 0, nil
	}); err == nil {
		t.Error("invalid JSON from gcloud should fail")
	}
	digest := "sha256:" + strings.Repeat("e", 64)
	if err := ScanDeployedRevisions(t.Context(), target, outDir, func(_ context.Context, args []string, _ bool, _ []string) (string, string, int, error) {
		switch {
		case args[0] == "gcloud" && args[2] == "services":
			return mustJSON(map[string]any{"status": map[string]any{"traffic": []any{map[string]any{"revisionName": "www-1", "percent": 100}}}}), "", 0, nil
		case args[0] == "gcloud" && args[2] == "revisions":
			return target.ImageRepository() + "@" + digest + "\n", "", 0, nil
		case args[0] == "trivy":
			return "{}", "", 0, nil
		case args[0] == "mise":
			return "", "", 1, nil // gate failed
		default:
			return "", "", 1, nil
		}
	}); err == nil || !strings.Contains(err.Error(), "check:image:digest") {
		t.Errorf("expected check:image:digest failure error, got %v", err)
	}
	// RunAnalytics with fake gcloud (hits network / fails cleanly on bad host? no, test invalid end-date through RunAnalytics).
	if err := RunAnalytics(t.Context(), 1, "bad-date", "UTC"); err == nil {
		t.Error("RunAnalytics bad date should fail")
	}
	// verifyLockSources catches source listed in lock but missing from disk.
	if _, err := verifyLockSources(imgRoot, imgDir, lockDocument{Sources: map[string]lockEntry{"missing.webp": {}}}, map[string]string{}); err == nil {
		t.Error("missing source on disk should fail verifyLockSources")
	}
	// verifyLockTargets catches unexpected target on disk when lock is empty.
	if err := verifyLockTargets(imgRoot, imgDir, map[string]expectedTargetSpec{}, map[string]string{"extra-800.webp": filepath.Join(imgDir, "extra-800.webp")}); err == nil {
		t.Error("extra target should fail verifyLockTargets")
	}
	// verifyLockTargets catches non-regular target file / bad digest.
	if err := verifyLockTargets(imgRoot, imgDir, map[string]expectedTargetSpec{"a.webp": {full: imgPath, w: 1, h: 1, digest: "00"}}, map[string]string{"a.webp": imgPath}); err == nil {
		t.Error("digest mismatch should fail verifyLockTargets")
	}
	// VerifyDeployment with fake gcloud fails cleanly at VerifyService (invalid empty revision).
	if err := VerifyDeployment(t.Context(), func(k string) string {
		m := map[string]string{
			"REGION": "europe-west1", "PROJECT_ID": "www-fmind-dev", "REPOSITORY": "app",
			"SERVICE_NAME": "www", "IMAGE_REF": target.ImageRepository() + "@" + digest, "GITHUB_SHA": commit,
		}
		return m[k]
	}); err == nil {
		t.Error("VerifyDeployment with incomplete fake service doc should fail")
	}
	// ScanDeployedRevisions: invalid revision name and trivy rc=1.
	if err := ScanDeployedRevisions(t.Context(), target, outDir, func(_ context.Context, args []string, _ bool, _ []string) (string, string, int, error) {
		if args[0] == "gcloud" && args[2] == "services" {
			return mustJSON(map[string]any{"status": map[string]any{"traffic": []any{map[string]any{"revisionName": "evil-1", "percent": 100}}}}), "", 0, nil
		}
		return "", "", 0, nil
	}); err == nil {
		t.Error("invalid revision name should fail ScanDeployedRevisions")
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
	}); err == nil {
		t.Error("trivy rc=1 should fail ScanDeployedRevisions")
	}
	// SmokeImage with fake docker runner failing at container run.
	archive := filepath.Join(t.TempDir(), "www.tar")
	if err := os.WriteFile(archive, []byte("tar"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("IMAGE_PLATFORM", "linux/arm64")
	if err := SmokeImage(t.Context(), archive); err == nil {
		t.Error("SmokeImage with fake docker should fail closed on invalid output")
	}
	// defaultCaptureRunner without capture.
	if _, _, rc, err := defaultCaptureRunner(t.Context(), []string{"true"}, true, []string{"FOO=bar"}); err != nil || rc != 0 {
		t.Errorf("defaultCaptureRunner capture=true failed: %d %v", rc, err)
	}
	// Additional pure helper edge cases.
	if _, err := asMap(map[string]any{"k": "not-a-map"}, "k"); err == nil {
		t.Error("asMap non-map should fail")
	}
	if IsValidRevisionName("www-UPPER", "www") || IsValidRevisionName("www-", "www") {
		t.Error("invalid revision names must be rejected")
	}
	if _, _, _, err := loadExistingEditionState(imgRoot, "2099-01-01"); err != nil {
		t.Errorf("missing edition should return empty state: %v", err)
	}
	if _, err := resolveLocalArchiveImageID(t.Context(), "", nil, func(string) string { return "" }); err == nil {
		t.Error("missing default archive should fail")
	}
	if err := ParseConfiguredUser(`"65532:root"`); err == nil {
		t.Error("non-numeric gid should fail ParseConfiguredUser")
	}
	if _, err := ParsePublishedPort("127.0.0.1:0"); err == nil {
		t.Error("port 0 should fail ParsePublishedPort")
	}
	if err := ProbeMCP(t.Context(), healthy.URL, 2*time.Second); err == nil {
		t.Error("ProbeMCP on non-MCP JSON should fail")
	}
}
