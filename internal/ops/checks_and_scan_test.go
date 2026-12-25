package ops

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckImagesErrorPaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// Missing lock file.
	if err := CheckImageDerivatives(dir, filepath.Join(dir, "missing.json"), nil); err == nil {
		t.Error("expected missing lock error")
	}
	// Corrupt lock JSON.
	badLock := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badLock, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckImageDerivatives(dir, badLock, nil); err == nil {
		t.Error("expected corrupt lock error")
	}
	// Missing image dir.
	validLock := filepath.Join(dir, "ok.json")
	if err := os.WriteFile(validLock, []byte(`{"version":2,"recipe":{"algorithm":"pillow-webp-bicubic-no-upscale-v1","method":6,"quality":75},"widths":[800,1280],"sources":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// Unknown top-level key rejected strictly like scripts/build_images.py.
	unknownKeyLock := filepath.Join(dir, "unknown.json")
	if err := os.WriteFile(unknownKeyLock, []byte(`{"version":2,"recipe":{"algorithm":"pillow-webp-bicubic-no-upscale-v1","method":6,"quality":75},"widths":[800,1280],"quality":75,"sources":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckImageDerivatives(dir, unknownKeyLock, nil); err == nil {
		t.Error("expected unknown top-level key in derivative lock to fail")
	}
	if err := CheckImageDerivatives(filepath.Join(dir, "nope"), validLock, nil); err == nil {
		t.Error("expected missing root dir error")
	}
	// Empty dir with matching empty lock passes.
	emptyImg := filepath.Join(dir, "imgs")
	if err := os.MkdirAll(emptyImg, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := CheckImageDerivatives(emptyImg, validLock, nil); err != nil {
		t.Errorf("empty matching lock should pass: %v", err)
	}
	// Executable file rejected by requireReadableNonExec.
	execFile := filepath.Join(dir, "run.webp")
	if err := os.WriteFile(execFile, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := requireReadableNonExec(execFile); err == nil {
		t.Error("executable file should fail requireReadableNonExec")
	}
	// Source present but missing from lock.
	if err := os.MkdirAll(filepath.Join(emptyImg, "art"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emptyImg, "art", "cover.webp"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckImageDerivatives(emptyImg, validLock, nil); err == nil {
		t.Error("unlisted source image should fail")
	}
	// Extra target derivative fails verifyLockTargets.
	if err := verifyLockTargets(nil, emptyImg, map[string]expectedTargetSpec{}, map[string]string{"art/extra-800.webp": filepath.Join(emptyImg, "art", "extra-800.webp")}); err == nil {
		t.Error("unexpected target derivative should fail")
	}
	// Missing expected target fails verifyLockTargets.
	if err := verifyLockTargets(nil, emptyImg, map[string]expectedTargetSpec{"art/missing-800.webp": {}}, map[string]string{}); err == nil {
		t.Error("missing target derivative should fail")
	}
}

func TestScanDeployedEdgeCasesAndCaptureRunner(t *testing.T) {
	t.Parallel()
	// captureRunnerWithWriters runs a harmless command and surfaces failures.
	capture := captureRunnerWithWriters(io.Discard, io.Discard)
	out, _, rc, err := capture(t.Context(), []string{"true"}, false, nil)
	if err != nil || rc != 0 || out != "" {
		t.Fatalf("captureRunnerWithWriters(true) = %q %d %v", out, rc, err)
	}
	if _, _, rc, _ := capture(t.Context(), []string{"false"}, false, nil); rc == 0 {
		t.Error("captureRunnerWithWriters(false) expected non-zero rc")
	}
	if _, _, _, err := capture(t.Context(), []string{"nonexistent-www-ops-bin"}, false, nil); err == nil {
		t.Error("captureRunnerWithWriters(missing) expected error")
	}

	// Empty serving revisions rejected.
	if _, err := ExtractServingRevisions(&CloudRunService{Status: CloudRunServiceStatus{Traffic: []CloudRunTrafficTarget{}}}); err == nil {
		t.Error("empty traffic should fail ExtractServingRevisions")
	}

	// ScanDeployedRevisions with Trivy error and unpinned digest.
	outDir := t.TempDir()
	digest := "sha256:" + strings.Repeat("f", 64)
	validRev := "www-fmind-dev-00001"
	validImg := "europe-west1-docker.pkg.dev/www-fmind-dev/app/www-fmind-dev@" + digest
	trivyCalled := false
	runner := func(_ context.Context, args []string, _ bool, _ []string) (string, string, int, error) {
		switch {
		case args[0] == "gcloud" && args[2] == "services":
			return mustJSON(map[string]any{
				"status": map[string]any{"traffic": []any{map[string]any{"revisionName": validRev, "percent": 100}}},
			}), "", 0, nil
		case args[0] == "gcloud" && args[2] == "revisions":
			return validImg + "\n", "", 0, nil
		case args[0] == "trivy":
			trivyCalled = true
			return "", "scan boom", 2, errors.New("exit 2")
		default:
			return "", "", 1, errors.New("unexpected")
		}
	}
	err = ScanDeployedRevisions(t.Context(), DeploymentTarget{Region: "europe-west1", ProjectID: "www-fmind-dev", Repository: "app", ServiceName: "www-fmind-dev"}, outDir, runner, nil, nil)
	if !trivyCalled || err == nil || !strings.Contains(err.Error(), "exit 2") {
		t.Errorf("expected trivy to run and fail, called=%t err=%v", trivyCalled, err)
	}
	unpinnedRunner := func(_ context.Context, args []string, _ bool, _ []string) (string, string, int, error) {
		switch {
		case args[0] == "gcloud" && args[2] == "services":
			return mustJSON(map[string]any{
				"status": map[string]any{"traffic": []any{map[string]any{"revisionName": validRev, "percent": 100}}},
			}), "", 0, nil
		case args[0] == "gcloud" && args[2] == "revisions":
			return "europe-west1-docker.pkg.dev/www-fmind-dev/app/www-fmind-dev:latest\n", "", 0, nil
		default:
			return "", "", 1, errors.New("unexpected")
		}
	}
	err = ScanDeployedRevisions(t.Context(), DeploymentTarget{Region: "europe-west1", ProjectID: "www-fmind-dev", Repository: "app", ServiceName: "www-fmind-dev"}, outDir, unpinnedRunner, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "unexpected image") {
		t.Errorf("expected unpinned digest rejection, got %v", err)
	}
}
