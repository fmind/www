package ops

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckImagesErrorPaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// Missing lock file.
	if err := CheckImageDerivatives(dir, filepath.Join(dir, "missing.json")); err == nil {
		t.Error("expected missing lock error")
	}
	// Corrupt lock JSON.
	badLock := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badLock, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckImageDerivatives(dir, badLock); err == nil {
		t.Error("expected corrupt lock error")
	}
	// Missing image dir.
	validLock := filepath.Join(dir, "ok.json")
	if err := os.WriteFile(validLock, []byte(`{"version":2,"recipe":{"algorithm":"pillow-webp-bicubic-no-upscale-v1","method":6,"quality":75},"widths":[800,1280],"quality":75,"sources":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckImageDerivatives(filepath.Join(dir, "nope"), validLock); err == nil {
		t.Error("expected missing root dir error")
	}
	// Empty dir with matching empty lock passes.
	emptyImg := filepath.Join(dir, "imgs")
	if err := os.MkdirAll(emptyImg, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := CheckImageDerivatives(emptyImg, validLock); err != nil {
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
	if err := CheckImageDerivatives(emptyImg, validLock); err == nil {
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

func TestCheckTestDiffAndGitRepo(t *testing.T) {
	if _, err := ValidateDiffRef("-bad"); err == nil {
		t.Error("flag-like ref should be rejected")
	}
	if ref, err := ValidateDiffRef("HEAD"); err != nil || ref != "HEAD" {
		t.Fatalf("ValidateDiffRef(HEAD) = %q %v", ref, err)
	}
	// In a clean temp git repo, CheckTestDiff passes and detects untracked weakening.
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=t@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s (%v)", args, string(out), err)
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "a.txt")
	runGit("commit", "-m", "init")

	t.Chdir(repo)
	if err := CheckTestDiff(t.Context(), "HEAD"); err != nil {
		t.Fatalf("clean repo CheckTestDiff failed: %v", err)
	}
	// Untracked Go test with skip call fails closed.
	skipCall := "t." + `Skip("no")`
	if err := os.WriteFile(filepath.Join(repo, "bad_test.go"), []byte("package p\nfunc TestX(t *testing.T) { "+skipCall+" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckTestDiff(t.Context(), "HEAD"); err == nil {
		t.Error("expected CheckTestDiff to catch untracked t.Skip")
	}
	// resolveDiffBase resolves explicit valid ref.
	if got := resolveDiffBase(t.Context(), "HEAD"); got != "HEAD" {
		t.Errorf("resolveDiffBase(HEAD) = %q", got)
	}
}

func TestScanDeployedEdgeCasesAndDefaultRunner(t *testing.T) {
	t.Parallel()
	// defaultCaptureRunner runs a harmless command and surfaces failures.
	out, _, rc, err := defaultCaptureRunner(t.Context(), []string{"true"}, false, nil)
	if err != nil || rc != 0 || out != "" {
		t.Fatalf("defaultCaptureRunner(true) = %q %d %v", out, rc, err)
	}
	if _, _, rc, _ := defaultCaptureRunner(t.Context(), []string{"false"}, false, nil); rc == 0 {
		t.Error("defaultCaptureRunner(false) expected non-zero rc")
	}
	if _, _, _, err := defaultCaptureRunner(t.Context(), []string{"nonexistent-www-ops-bin"}, false, nil); err == nil {
		t.Error("defaultCaptureRunner(missing) expected error")
	}

	// Empty serving revisions rejected.
	if _, err := ExtractServingRevisions(map[string]any{"status": map[string]any{"traffic": []any{}}}); err == nil {
		t.Error("empty traffic should fail ExtractServingRevisions")
	}

	// ScanDeployedRevisions with Trivy error and unpinned digest.
	outDir := t.TempDir()
	digest := "sha256:" + strings.Repeat("f", 64)
	runner := func(_ context.Context, args []string, _ bool, _ []string) (string, string, int, error) {
		switch {
		case args[0] == "gcloud" && args[2] == "services":
			return mustJSON(map[string]any{
				"status": map[string]any{"traffic": []any{map[string]any{"revisionName": "www-1", "percent": 100}}},
			}), "", 0, nil
		case args[0] == "gcloud" && args[2] == "revisions":
			return mustJSON(map[string]any{
				"spec": map[string]any{"containers": []any{map[string]any{"image": "europe-west1-docker.pkg.dev/www-fmind-dev/app/www@" + digest}}},
			}), "", 0, nil
		case args[0] == "trivy":
			return "", "scan boom", 2, errors.New("exit 2")
		default:
			return "", "", 1, errors.New("unexpected")
		}
	}
	if err := ScanDeployedRevisions(t.Context(), DeploymentTarget{Region: "europe-west1", ProjectID: "www-fmind-dev", Repository: "app", ServiceName: "www-fmind-dev"}, outDir, runner); err == nil {
		t.Error("expected scan failure when trivy returns error")
	}
	unpinnedRunner := func(_ context.Context, args []string, _ bool, _ []string) (string, string, int, error) {
		switch {
		case args[0] == "gcloud" && args[2] == "services":
			return mustJSON(map[string]any{
				"status": map[string]any{"traffic": []any{map[string]any{"revisionName": "www-1", "percent": 100}}},
			}), "", 0, nil
		case args[0] == "gcloud" && args[2] == "revisions":
			return mustJSON(map[string]any{
				"spec": map[string]any{"containers": []any{map[string]any{"image": "europe-west1-docker.pkg.dev/www-fmind-dev/app/www:latest"}}},
			}), "", 0, nil
		default:
			return "", "", 1, errors.New("unexpected")
		}
	}
	if err := ScanDeployedRevisions(t.Context(), DeploymentTarget{Region: "europe-west1", ProjectID: "www-fmind-dev", Repository: "app", ServiceName: "www-fmind-dev"}, outDir, unpinnedRunner); err == nil {
		t.Error("expected unpinned digest rejection")
	}
	_ = json.Valid([]byte("{}"))
}
